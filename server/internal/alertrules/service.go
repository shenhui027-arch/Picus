// Package alertrules lists the alert rules Prometheus has loaded and lets administrators write their
// own. Custom rules live in the database; the enabled ones are rendered into one rule file in a
// directory Prometheus loads, and Prometheus is asked to reload after each change. That only works
// while the platform runs the Prometheus the data source points at; otherwise the rules are read only.
package alertrules

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	v1 "github.com/prometheus/client_golang/api/prometheus/v1"

	"picus/internal/config"
	"picus/internal/httpapi"
	"picus/internal/incidents"
	"picus/internal/telemetry"
	"picus/internal/textutil"
)

const reloadTimeout = 15 * time.Second

// Rules reads what Prometheus has loaded (the telemetry module).
type Rules interface {
	AlertRules(ctx context.Context) ([]v1.RuleGroup, error)
}

// Incidents tells which open incidents each alert is firing in (the incidents module).
type Incidents interface {
	OpenByAlertName(ctx context.Context) (map[string][]incidents.IncidentRef, error)
}

// Service serves /api/v1/alert-rules.
type Service struct {
	pool      *pgxpool.Pool
	rules     Rules
	incidents Incidents
	source    func(name string) config.Component // where Prometheus is; replaced by UseSources
	dir       string                             // where the rule file is written
	reloadURL string
	client    *http.Client
	log       *slog.Logger
	mu        sync.Mutex // one change at a time: each rewrites the whole file
}

func New(pool *pgxpool.Pool, rules Rules, incidentService Incidents, cfg config.Config, log *slog.Logger) *Service {
	return &Service{pool: pool, rules: rules, incidents: incidentService, source: cfg.Component,
		dir: cfg.RulesDir, reloadURL: cfg.PrometheusReloadURL,
		client: &http.Client{Timeout: reloadTimeout, CheckRedirect: httpapi.NoRedirect}, log: log}
}

// UseSources follows the data source settings, so pointing Prometheus elsewhere makes the rules read only.
func (s *Service) UseSources(r interface{ Source(string) config.Component }) { s.source = r.Source }

// mode says whether the custom rules can be written, and if not, why: "not_configured" or "external_source".
func (s *Service) mode() (bool, string) {
	if s.dir == "" || s.reloadURL == "" {
		return false, "not_configured"
	}
	reload, err1 := url.Parse(s.reloadURL)
	source, err2 := url.Parse(s.source("Prometheus").URL)
	if err1 != nil || err2 != nil || reload.Host == "" || reload.Host != source.Host {
		return false, "external_source"
	}
	return true, ""
}

func (s *Service) nameInUse(ctx context.Context, name string) error {
	groups, err := s.rules.AlertRules(ctx)
	if err != nil {
		return err
	}
	for _, g := range groups {
		if filepath.Base(g.File) == fileName {
			continue
		}
		for _, raw := range g.Rules {
			if ar, ok := raw.(v1.AlertingRule); ok && ar.Name == name {
				return refuse(http.StatusConflict, "name_conflict", "已有一条同名的内置规则；同名规则的告警会被归并到同一个事件，请换一个名称", nil)
			}
		}
	}
	return nil
}

// apply runs change and the audit in one transaction, then publishes the new rule file. The
// transaction commits only once Prometheus has taken the file; otherwise the file is put back.
func (s *Service) apply(ctx context.Context, change func(tx pgx.Tx) error) error {
	if editable, _ := s.mode(); !editable {
		return refuse(http.StatusConflict, "readonly", "当前接的不是平台自带的 Prometheus，告警规则只读", nil)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(context.WithoutCancel(ctx))
	if err := change(tx); err != nil {
		return err
	}
	enabled, err := listRules(ctx, tx, true)
	if err != nil {
		return err
	}
	content, err := render(enabled)
	if err != nil {
		return err
	}
	path := filepath.Join(s.dir, fileName)
	previous, err := os.ReadFile(path)
	existed := err == nil
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return writeFailed(err)
	}
	if existed && bytes.Equal(previous, content) {
		return tx.Commit(ctx) // a disabled rule changed: nothing for Prometheus to see
	}
	if err := writeAtomic(path, content); err != nil {
		return writeFailed(err)
	}
	err = s.reload(ctx)
	if err == nil {
		err = s.confirmLoaded(ctx, len(enabled))
	}
	if err != nil {
		return s.restore(ctx, path, previous, existed, err)
	}
	if err := tx.Commit(ctx); err != nil {
		return s.restore(ctx, path, previous, existed, err)
	}
	return nil
}

// restore puts the previous file back (or removes the new one) and asks Prometheus to load it again.
// It returns cause, the failure that made the restore necessary, unless the restore itself fell
// short: then the administrator is told which half did, because what Prometheus runs may no
// longer be what is saved.
func (s *Service) restore(ctx context.Context, path string, previous []byte, existed bool, cause error) error {
	var err error
	if existed {
		err = writeAtomic(path, previous)
	} else {
		err = os.Remove(path)
	}
	if err != nil {
		s.log.Error("restore alert rule file", "path", path, "error", err)
		return restoreFailed(cause, "restore_failed", "没能把规则文件恢复成上一份，它与已保存的规则不一致")
	}
	if err := s.reload(context.WithoutCancel(ctx)); err != nil {
		s.log.Warn("reload Prometheus after restoring the alert rule file", "error", err)
		return restoreFailed(cause, "restore_reload_failed", "规则文件已回到上一份，但 Prometheus 没有重新加载；在下次重载之前，它加载的规则可能与已保存的不一致")
	}
	return cause
}

// restoreFailed reports a change that was not saved and could not be fully undone.
func restoreFailed(cause error, code, text string) error {
	detail := textutil.ClipRunes(cause.Error(), 300)
	params := map[string]any{"detail": detail}
	var apiErr *apiError
	if errors.As(cause, &apiErr) {
		params["cause_code"] = apiErr.code
		if apiErr.params != nil {
			params["cause_params"] = apiErr.params
		}
	}
	return refuse(http.StatusInternalServerError, code, "规则没有保存（"+detail+"）。"+text, params)
}

// Sync writes the rule file from the database when it differs from what is on disk, at startup.
// Failures are logged only: Prometheus may not be up yet, and it loads the file itself when it starts.
func (s *Service) Sync(ctx context.Context) {
	if editable, _ := s.mode(); !editable {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	enabled, err := listRules(ctx, s.pool, true)
	if err != nil {
		s.log.Error("sync alert rules", "error", err)
		return
	}
	content, err := render(enabled)
	if err != nil {
		s.log.Error("sync alert rules", "error", err)
		return
	}
	path := filepath.Join(s.dir, fileName)
	if previous, err := os.ReadFile(path); err == nil && bytes.Equal(previous, content) {
		return
	}
	if err := writeAtomic(path, content); err != nil {
		s.log.Error("sync alert rules", "path", path, "error", err)
		return
	}
	if err := s.reload(ctx); err != nil {
		s.log.Warn("sync alert rules: reload Prometheus", "error", err)
	}
}

func writeFailed(err error) error {
	detail := textutil.ClipRunes(err.Error(), 300)
	return refuse(http.StatusInternalServerError, "write_failed", "写入规则文件失败："+detail, map[string]any{"detail": detail})
}

// writeAtomic replaces path with content in one rename. The temporary name does not end in .yml, so
// a Prometheus reload that happens meanwhile never loads a half-written file.
func writeAtomic(path string, content []byte) error {
	tmp, err := os.CreateTemp(filepath.Dir(path), "."+fileName+".*.tmp")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name()) // gone after the rename; cleans up on failure
	if _, err := tmp.Write(content); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	// Prometheus reads it as another user.
	if err := os.Chmod(tmp.Name(), 0o644); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), path)
}

// reload asks Prometheus to load its configuration and rule files again. It answers once the
// reload is done, with an error text when a file could not be loaded.
func (s *Service) reload(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, reloadTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, s.reloadURL, nil)
	if err != nil {
		return refuse(http.StatusBadGateway, "reload_url_invalid", "Prometheus 没能加载新的规则：地址不合法", nil)
	}
	if source := s.source("Prometheus"); source.AuthHeader != "" {
		if base, err := url.Parse(source.URL); err == nil && base.Host == req.URL.Host {
			req.Header.Set("Authorization", source.AuthHeader)
		}
	}
	resp, err := s.client.Do(req)
	if err != nil {
		s.log.Warn("reload Prometheus", "error", err)
		return reloadUnreachable(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode/100 == 2 {
		return nil
	}
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
	detail := strings.TrimSpace(string(body))
	if detail == "" {
		detail = resp.Status
	}
	return reloadFailed(detail)
}

func (s *Service) confirmLoaded(ctx context.Context, want int) error {
	groups, err := s.rules.AlertRules(ctx)
	if err != nil {
		return rulesUnreadable(err)
	}
	got := 0
	for _, g := range groups {
		if filepath.Base(g.File) != fileName {
			continue
		}
		for _, raw := range g.Rules {
			if _, ok := raw.(v1.AlertingRule); ok {
				got++
			}
		}
	}
	if got != want {
		return refuse(http.StatusBadGateway, "not_loaded", fmt.Sprintf("Prometheus 重载成功，但没有加载平台写入的规则文件（应有 %d 条，实际 %d 条）；请检查它的 rule_files 是否包含规则目录", want, got), map[string]any{"expected": want, "loaded": got})
	}
	return nil
}

// rulesUnreadable reports that the rules Prometheus loaded could not be read back after a reload. The
// store's own failure is passed on as its code and params, so the console words it; the text is the fallback.
func rulesUnreadable(err error) error {
	message := "读不到已加载的规则"
	detail := err.Error()
	params := map[string]any{}
	if failure, ok := telemetry.FailureOf(err); ok {
		if failure.Message != "" {
			message = failure.Message
		}
		if failure.Code != "" {
			detail = failure.Message
			params["cause_code"] = failure.Code
			if failure.Params != nil {
				params["cause_params"] = failure.Params
			}
		}
	}
	params["detail"] = textutil.ClipRunes(detail, 300)
	return refuse(http.StatusBadGateway, "rules_unreadable", "Prometheus 没能加载新的规则："+textutil.ClipRunes(message, 300), params)
}

func reloadFailed(detail string) error {
	detail = textutil.ClipRunes(detail, 300)
	return refuse(http.StatusBadGateway, "reload_failed", "Prometheus 没能加载新的规则："+detail, map[string]any{"detail": detail})
}

// reloadUnreachable words a transport error of the reload by its cause, without the addresses it carries;
// a timeout keeps the seconds the reload waited.
func reloadUnreachable(err error) error {
	cause := telemetry.ConnectionCause(err)
	if cause == "timeout" {
		secs := int(reloadTimeout.Seconds())
		return refuse(http.StatusBadGateway, "reload_timeout", fmt.Sprintf("Prometheus 没能加载新的规则：%d 秒内没有响应", secs), map[string]any{"seconds": secs})
	}
	return refuse(http.StatusBadGateway, "reload_unreachable", "Prometheus 没能加载新的规则：连不上 Prometheus（"+telemetry.ConnectionPhrase(cause)+"）", map[string]any{"reason": cause})
}

// ErrorCodes returns the rule errors the console needs to translate.
func ErrorCodes() []string {
	return []string{
		"annotation_too_long",
		"expr_invalid",
		"expr_required",
		"expr_too_long",
		"for_invalid",
		"label_invalid",
		"label_value_too_long",
		"name_conflict",
		"name_invalid",
		"name_required",
		"name_taken",
		"not_found",
		"not_loaded",
		"readonly",
		"reload_failed",
		"reload_timeout",
		"reload_unreachable",
		"reload_url_invalid",
		"restore_failed",
		"restore_reload_failed",
		"rule_invalid",
		"rules_unreadable",
		"severity_invalid",
		"too_many_labels",
		"too_many_rules",
		"write_failed",
	}
}
