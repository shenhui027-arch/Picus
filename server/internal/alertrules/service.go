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
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	v1 "github.com/prometheus/client_golang/api/prometheus/v1"

	"picus/internal/config"
	"picus/internal/httpapi"
	"picus/internal/incidents"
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
	if err := s.reload(ctx); err != nil {
		s.restore(ctx, path, previous, existed)
		return err
	}
	if err := tx.Commit(ctx); err != nil {
		s.restore(ctx, path, previous, existed)
		return err
	}
	return nil
}

// restore puts the previous file back (or removes the new one) and asks Prometheus to load it again.
func (s *Service) restore(ctx context.Context, path string, previous []byte, existed bool) {
	var err error
	if existed {
		err = writeAtomic(path, previous)
	} else {
		err = os.Remove(path)
	}
	if err != nil {
		s.log.Error("restore alert rule file", "path", path, "error", err)
		return
	}
	if err := s.reload(context.WithoutCancel(ctx)); err != nil {
		s.log.Warn("reload Prometheus after restoring the alert rule file", "error", err)
	}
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
	detail := truncate(err.Error(), 300)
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
		return reloadFailed("地址不合法")
	}
	if source := s.source("Prometheus"); source.AuthHeader != "" {
		if base, err := url.Parse(source.URL); err == nil && base.Host == req.URL.Host {
			req.Header.Set("Authorization", source.AuthHeader)
		}
	}
	resp, err := s.client.Do(req)
	if err != nil {
		s.log.Warn("reload Prometheus", "error", err)
		return reloadFailed(connectionReason(err))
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

func reloadFailed(detail string) error {
	detail = truncate(detail, 300)
	return refuse(http.StatusBadGateway, "reload_failed", "Prometheus 没能加载新的规则："+detail, map[string]any{"detail": detail})
}

// connectionReason words a transport error without its addresses.
func connectionReason(err error) string {
	switch {
	case errors.Is(err, context.DeadlineExceeded) || strings.Contains(err.Error(), "Client.Timeout"):
		return fmt.Sprintf("%d 秒内没有响应", int(reloadTimeout.Seconds()))
	case errors.Is(err, syscall.ECONNREFUSED):
		return "连接被拒绝"
	case errors.As(err, new(*net.DNSError)):
		return "域名解析失败"
	}
	return "连接失败"
}
