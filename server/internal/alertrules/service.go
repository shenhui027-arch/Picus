// Package alertrules lists alert rules and delivers enabled catalog rules to Prometheus or a ruler.
package alertrules

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"math"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	v1 "github.com/prometheus/client_golang/api/prometheus/v1"
	"github.com/prometheus/common/model"
	"github.com/prometheus/prometheus/model/rulefmt"
	"github.com/prometheus/prometheus/promql/parser"
	"gopkg.in/yaml.v3"

	"picus/internal/alertmanager"
	"picus/internal/anomaly"
	"picus/internal/catalog"
	"picus/internal/catalogedit"
	"picus/internal/config"
	"picus/internal/httpapi"
	"picus/internal/incidents"
	"picus/internal/llm"
	"picus/internal/telemetry"
	"picus/internal/textutil"
)

const reloadTimeout = 15 * time.Second

// Models provides the default language model for AI rule drafting and noise diagnosis.
// *llm.Service satisfies it directly.
type Models interface {
	Default(ctx context.Context, purpose string) (llm.Client, llm.Model, error)
}

// CatalogEditor applies an approved catalog proposal entry to site YAML + database history.
type CatalogEditor interface {
	ApplyEntry(ctx context.Context, dir, key string, value json.RawMessage, baseVersion int, executionID, actor, note string, dependency *catalogedit.EntryDependency) (int, error)
	ConfirmEntry(ctx context.Context, executionID, dir, key string, version int, actor string) (bool, error)
}

// SilenceCreator sends a proposal only once. A lost reply is reconciled by reading silences.
type SilenceCreator interface {
	CreateSilenceOnce(context.Context, alertmanager.NewSilence) (string, error)
	Silences(context.Context) ([]alertmanager.Silence, error)
}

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
	pool         *pgxpool.Pool
	rules        Rules
	incidents    Incidents
	am           alertmanagerRouting
	models       Models
	catalog      CatalogEditor
	silences     SilenceCreator
	source       atomic.Pointer[func(string) config.Component]
	dir          string
	reloadURL    string
	client       *http.Client
	log          *slog.Logger
	ruleDelivery config.AlertRuleDelivery

	publishMu        sync.Mutex               // the custom and anomaly catalogs publish to the same destination
	publishedBlocked atomic.Pointer[[]string] // sorted and immutable, nil before the first successful publish
	probeMu          sync.Mutex
	probe            *mimirProbe
	shadowRoutes     shadowRoutingCache
}

// UseModels connects the LLM service for AI rule drafting and noise explanation enrichment.
func (s *Service) UseModels(m Models) { s.models = m }

// UseCatalog connects the catalog editor used when approving alert/anomaly/policy/redaction proposals.
func (s *Service) UseCatalog(c CatalogEditor) { s.catalog = c }

// UseSilences connects the silence creator used when approving silence proposals.
func (s *Service) UseSilences(sc SilenceCreator) { s.silences = sc }

func New(pool *pgxpool.Pool, rules Rules, incidentService Incidents, am alertmanagerRouting, cfg config.Config, log *slog.Logger) *Service {
	s := &Service{pool: pool, rules: rules, incidents: incidentService, am: am,
		dir: cfg.RulesDir, reloadURL: cfg.PrometheusReloadURL, ruleDelivery: cfg.Alerting.Rules,
		client: httpapi.NewSafeClient(reloadTimeout), log: log}
	if s.ruleDelivery.Namespace == "" {
		s.ruleDelivery.Namespace = "picus"
	}
	source := cfg.Component
	s.source.Store(&source)
	activeService.Store(s)
	// A change of the anomaly catalogs (anomaly-profiles, anomaly-rules) is delivered the same way.
	anomaly.UsePublisher(s.publish)
	return s
}

// UseSources follows changes to the Prometheus data source settings.
func (s *Service) UseSources(r interface{ Source(string) config.Component }) {
	source := r.Source
	s.source.Store(&source)
}

func (s *Service) prometheusSource() config.Component {
	if source := s.source.Load(); source != nil {
		return (*source)("Prometheus")
	}
	return config.Component{}
}

type delivery struct {
	Mode      string
	RulerURL  string
	Namespace string
	Tenant    string
}

func (s *Service) delivery(ctx context.Context) delivery {
	source := s.prometheusSource()
	if source.URL == "" {
		return delivery{Mode: "none"}
	}
	base, sourceErr := url.Parse(source.URL)
	if s.dir != "" && s.reloadURL != "" && sourceErr == nil {
		if reload, err := url.Parse(s.reloadURL); err == nil && reload.Host != "" && reload.Host == base.Host {
			return delivery{Mode: "bundled"}
		}
	}

	rulerURL := s.ruleDelivery.RulerURL
	if rulerURL == "" {
		if sourceErr != nil {
			return delivery{Mode: "unknown"}
		}
		mimir, known := s.isMimir(ctx, source, base)
		if !known {
			return delivery{Mode: "unknown"}
		}
		if mimir {
			rulerURL = base.JoinPath("config/v1/rules").String()
		}
	}
	if rulerURL != "" {
		return delivery{Mode: "ruler", RulerURL: rulerURL, Namespace: s.ruleDelivery.Namespace, Tenant: s.ruleDelivery.Tenant}
	}
	return delivery{Mode: "file"}
}

type mimirProbe struct {
	url        string
	done       chan struct{}
	mimir      bool
	until      time.Time // set only for a definitive probe result
	retryAfter time.Time // set only after the probe's own timeout
}

func (s *Service) isMimir(ctx context.Context, source config.Component, base *url.URL) (mimir, known bool) {
	s.probeMu.Lock()
	if current := s.probe; current != nil {
		select {
		case <-current.done:
			if current.url == source.URL {
				now := time.Now()
				if now.Before(current.until) {
					s.probeMu.Unlock()
					return current.mimir, true
				}
				if now.Before(current.retryAfter) {
					s.probeMu.Unlock()
					return false, false
				}
			}
		default:
			s.probeMu.Unlock()
			if current.url != source.URL {
				return false, false
			}
			// Share the running probe, respecting the waiting request's own deadline.
			select {
			case <-current.done:
				return current.mimir, !current.until.IsZero()
			case <-ctx.Done():
				return false, false
			}
		}
	}
	current := &mimirProbe{url: source.URL, done: make(chan struct{})}
	s.probe = current
	s.probeMu.Unlock()

	probeCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	mimir, known = s.probeMimir(probeCtx, source, base)
	current.mimir = mimir
	if known {
		current.until = time.Now().Add(10 * time.Minute)
	} else if probeCtx.Err() == context.DeadlineExceeded && ctx.Err() == nil {
		// Catalog saves are serialized and would otherwise each wait for a dead source.
		current.retryAfter = time.Now().Add(15 * time.Second)
	}
	close(current.done)
	return mimir, known
}

func (s *Service) probeMimir(ctx context.Context, source config.Component, base *url.URL) (mimir, known bool) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, base.JoinPath("api/v1/status/buildinfo").String(), nil)
	if err != nil {
		return false, false
	}
	if source.AuthHeader != "" {
		req.Header.Set("Authorization", source.AuthHeader)
	}
	resp, err := s.client.Do(req)
	if err != nil {
		return false, false
	}
	defer resp.Body.Close()
	switch resp.StatusCode / 100 {
	case 4:
		return false, true
	case 2:
		var info struct {
			Status string `json:"status"`
			Data   *struct {
				Application string `json:"application"`
			} `json:"data"`
		}
		const maxBuildInfoBytes = 64 << 10
		data, err := io.ReadAll(io.LimitReader(resp.Body, maxBuildInfoBytes+1))
		if err != nil || len(data) > maxBuildInfoBytes || json.Unmarshal(data, &info) != nil {
			return false, false
		}
		if info.Data == nil || (info.Status != "" && info.Status != "success") {
			return false, false
		}
		return strings.Contains(strings.ToLower(info.Data.Application), "mimir"), true
	default:
		return false, false
	}
}

func customGroup(g v1.RuleGroup, mode string) bool {
	if mode == "bundled" {
		return filepath.Base(g.File) == fileName
	}
	return isPicusGroup(g.Name)
}

func (s *Service) publish(ctx context.Context) (err error) {
	s.publishMu.Lock()
	defer s.publishMu.Unlock()

	d := s.delivery(ctx)
	switch d.Mode {
	case "none":
		return refuse(http.StatusConflict, "not_configured", "没有配置 Prometheus 数据源，告警规则只读", nil)
	case "unknown":
		return refuse(http.StatusBadGateway, "ruler_probe_failed", "无法确认外接 Prometheus 是否为 Mimir，规则没有保存；请稍后重试，或在 application.yaml 的 alerting.rules.ruler_url 显式填写 Ruler 地址", nil)
	}
	value := activeRules.Load()
	custom := expectedRuleGroup(value)
	group, count, blocked, err := s.anomalyGroup(ctx)
	if err != nil {
		return err
	}
	defer func() {
		if err == nil {
			s.publishedBlocked.Store(&blocked)
		}
	}()
	var rules []customRule
	if value != nil {
		rules = value.rules
	}
	if err := s.checkNames(ctx, rules, group, d.Mode); err != nil {
		return err
	}

	switch d.Mode {
	case "ruler":
		return s.publishRuler(ctx, d, custom, group)
	case "file":
		return nil
	}

	content, err := renderFile(custom, group)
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
		return nil
	}
	if err := writeAtomic(path, content); err != nil {
		return writeFailed(err)
	}
	err = s.reload(ctx)
	if err == nil {
		err = s.confirmLoaded(ctx, len(custom.Rules)+count)
	}
	if err != nil {
		return s.restore(ctx, path, previous, existed, err)
	}
	return nil
}

func (s *Service) checkNames(ctx context.Context, rules []customRule, anomalyRules rulefmt.RuleGroup, mode string) error {
	if len(rules) == 0 && len(anomalyRules.Rules) == 0 {
		return nil
	}
	groups, err := s.rules.AlertRules(ctx)
	if err != nil {
		if failure, ok := telemetry.FailureOf(err); ok {
			return &catalog.PublishError{Status: failure.Status, Code: failure.Code, Message: failure.Message, Params: failure.Params}
		}
		return rulesUnreadable(err)
	}
	builtin := make(map[string]bool)
	for _, g := range groups {
		if customGroup(g, mode) {
			continue
		}
		for _, raw := range g.Rules {
			if ar, ok := raw.(v1.AlertingRule); ok {
				builtin[ar.Name] = true
			}
		}
	}
	for _, rule := range rules {
		if builtin[rule.Name] {
			return refuse(http.StatusConflict, "name_conflict", "已有一条同名的内置规则；同名规则的告警会被归并到同一个事件，请换一个名称", nil)
		}
		if _, exists := anomaly.RuleForAlert(rule.Name); exists {
			return refuse(http.StatusConflict, "name_conflict", "已有一条同名的异常检测规则，请换一个名称", nil)
		}
	}
	for _, rule := range anomalyRules.Rules {
		if rule.Alert != "" && builtin[rule.Alert] {
			return refuse(http.StatusConflict, "name_conflict", fmt.Sprintf("异常告警 %s 与内置规则重名；同名规则的告警会被归并到同一个事件", rule.Alert), nil)
		}
	}
	return nil
}

// publishRuler snapshots both groups before writing either. Rule evaluation catches up asynchronously.
func (s *Service) publishRuler(ctx context.Context, d delivery, groups ...rulefmt.RuleGroup) error {
	source := s.prometheusSource()
	previous := make([][]byte, len(groups))
	content := make([][]byte, len(groups))
	for i, group := range groups {
		if len(group.Rules) > 0 {
			data, err := yaml.Marshal(group)
			if err != nil {
				return refuse(http.StatusBadGateway, "ruler_invalid_response", "无法生成 Ruler 的规则组配置", nil)
			}
			content[i] = data
		}
		_, data, failure := s.rulerGroup(ctx, d, source, group.Name)
		if failure != nil {
			return failure
		}
		previous[i] = data
	}
	for i, group := range groups {
		method := http.MethodPost
		want := group
		if content[i] == nil {
			method = http.MethodDelete
			want = rulefmt.RuleGroup{}
		}
		_, failure := s.rulerRequest(ctx, d, source, group.Name, method, content[i])
		if failure == nil {
			actual, data, readFailure := s.rulerGroup(ctx, d, source, group.Name)
			failure = readFailure
			if failure == nil {
				result := compareGroup(want, actual)
				if result.State == "in_sync" && (data == nil) == (content[i] == nil) {
					continue
				}
				failure = refuse(http.StatusBadGateway, "ruler_not_applied", "Ruler 中的规则组与本次下发的配置不一致", map[string]any{"differences": result.Differences})
			}
		}

		var restoreFailures []string
		for j := i; j >= 0; j-- {
			method := http.MethodDelete
			if previous[j] != nil {
				method = http.MethodPost
			}
			name := groups[j].Name
			if _, err := s.rulerRequest(context.WithoutCancel(ctx), d, source, name, method, previous[j]); err != nil {
				restoreFailures = append(restoreFailures, name+"："+err.Message)
			}
		}
		if len(restoreFailures) > 0 {
			detail := strings.Join(restoreFailures, "，")
			return refuse(http.StatusBadGateway, "ruler_restore_failed", "Ruler 下发失败，没能恢复上一份规则组："+detail,
				map[string]any{"cause_code": failure.Code, "cause_params": failure.Params, "detail": detail})
		}
		return failure
	}
	return nil
}

func (s *Service) rulerGroup(ctx context.Context, d delivery, source config.Component, name string) (rulefmt.RuleGroup, []byte, *catalog.PublishError) {
	var group rulefmt.RuleGroup
	data, failure := s.rulerRequest(ctx, d, source, name, http.MethodGet, nil)
	if failure != nil || data == nil {
		return group, data, failure
	}
	if err := yaml.Unmarshal(data, &group); err != nil || group.Name != name {
		return group, nil, refuse(http.StatusBadGateway, "ruler_invalid_response", "Ruler 返回的规则组内容无效", nil)
	}
	return group, data, nil
}

func (s *Service) rulerRequest(ctx context.Context, d delivery, source config.Component, name, method string, content []byte) ([]byte, *catalog.PublishError) {
	namespace := d.Namespace
	// Keep dot-only namespaces as path segments when joining the URL.
	if namespace == "." || namespace == ".." {
		namespace = strings.ReplaceAll(namespace, ".", "%2E")
	}
	parts := []string{namespace}
	if method != http.MethodPost {
		parts = append(parts, name)
	}
	endpoint, err := url.JoinPath(d.RulerURL, parts...)
	if err != nil {
		return nil, refuse(http.StatusBadGateway, "ruler_url_invalid", "Ruler 配置接口地址不合法", nil)
	}
	req, err := http.NewRequestWithContext(ctx, method, endpoint, bytes.NewReader(content))
	if err != nil {
		return nil, refuse(http.StatusBadGateway, "ruler_url_invalid", "Ruler 配置接口地址不合法", nil)
	}
	if d.Tenant != "" {
		req.Header.Set("X-Scope-OrgID", d.Tenant)
	}
	if base, err := url.Parse(source.URL); err == nil && source.AuthHeader != "" && base.Host == req.URL.Host {
		req.Header.Set("Authorization", source.AuthHeader)
	}
	if method == http.MethodPost {
		req.Header.Set("Content-Type", "application/yaml")
	}
	resp, err := s.client.Do(req)
	if err != nil {
		reason := telemetry.ConnectionCause(err)
		return nil, refuse(http.StatusBadGateway, "ruler_unreachable", "连接 Ruler 异常（"+telemetry.ConnectionPhrase(reason)+"）", map[string]any{"reason": reason})
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotFound && method != http.MethodPost {
		return nil, nil
	}
	if resp.StatusCode/100 != 2 {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		detail := strings.TrimSpace(string(body))
		if detail == "" {
			detail = resp.Status
		}
		if resp.Request != nil {
			req = resp.Request // Includes Basic auth added by the client for URL userinfo.
		}
		if header := req.Header.Get("Authorization"); header != "" {
			detail = strings.ReplaceAll(detail, header, "***")
			if _, credential, ok := strings.Cut(header, " "); ok && credential != "" {
				detail = strings.ReplaceAll(detail, credential, "***")
			}
		}
		if _, password, ok := req.BasicAuth(); ok && password != "" {
			detail = strings.ReplaceAll(detail, password, "***")
		}
		detail = textutil.ClipRunes(detail, 300)
		return nil, refuse(http.StatusBadGateway, "ruler_rejected", "Ruler 拒绝了请求："+detail, map[string]any{"detail": detail})
	}
	if method != http.MethodGet {
		return nil, nil
	}
	const maxGroupBytes = 128 << 20
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxGroupBytes+1))
	if err != nil {
		reason := telemetry.ConnectionCause(err)
		return nil, refuse(http.StatusBadGateway, "ruler_unreachable", "没能读完 Ruler 返回的规则组（"+telemetry.ConnectionPhrase(reason)+"）", map[string]any{"reason": reason})
	}
	if len(data) > maxGroupBytes {
		return nil, refuse(http.StatusBadGateway, "ruler_invalid_response", "Ruler 返回的规则组超过大小限制", nil)
	}
	return data, nil
}

type driftResult struct {
	State       string   `json:"state"`
	Differences []string `json:"differences"`
	Message     string   `json:"message"`
	Unverified  []string `json:"unverified"`
}

func (r *driftResult) addDifference(difference string) {
	if len(r.Differences) < 20 {
		r.Differences = append(r.Differences, difference)
	}
	r.State = "drifted"
}

func (s *Service) drift(ctx context.Context, d delivery) driftResult {
	unlock := catalog.Lock(Dir)
	value := activeRules.Load()
	unlock()
	anomalies, _, _, err := s.anomalyGroup(ctx)
	if err != nil {
		s.log.Warn("generate expected anomaly rules for drift", "error", err)
		return driftResult{State: "unreadable", Differences: []string{}, Message: "无法生成预期的异常规则", Unverified: []string{}}
	}
	result := driftResult{State: "in_sync", Differences: []string{}, Unverified: []string{}}
	source := s.prometheusSource()
	for _, want := range []rulefmt.RuleGroup{expectedRuleGroup(value), anomalies} {
		name := want.Name
		actual, data, failure := s.rulerGroup(ctx, d, source, name)
		if failure != nil {
			// The list is open to viewers: the ruler's own words go to the log only.
			message := "读不到 Ruler 规则组"
			switch failure.Code {
			case "alertrules.ruler_unreachable":
				message = "连接 Ruler 异常"
			case "alertrules.ruler_url_invalid":
				message = "Ruler 配置接口地址不合法"
			case "alertrules.ruler_invalid_response":
				message = "Ruler 返回的规则组内容无效"
			case "alertrules.ruler_rejected":
				message = "Ruler 拒绝了请求"
			}
			s.log.Warn("read Ruler rule group", "group", name, "code", failure.Code, "message", failure.Message)
			if result.Message == "" {
				result.Message = message
			}
			continue
		}
		if len(want.Rules) == 0 {
			want = rulefmt.RuleGroup{}
		}
		diff := compareGroup(want, actual)
		if diff.State == "in_sync" && len(want.Rules) == 0 && data != nil {
			diff.addDifference("规则组仍存在")
		}
		result.addGroupDifferences(name, diff)
	}
	if result.Message != "" {
		result.State = "unreadable"
	}
	return result
}

func (r *driftResult) addGroupDifferences(name string, group driftResult) {
	for _, text := range group.Differences {
		if name == anomaly.GroupName {
			text = "异常规则 " + strings.TrimPrefix(text, "规则 ")
		}
		r.addDifference(text)
	}
}

func (s *Service) fileDrift(ctx context.Context, value *ruleCatalog, groups []v1.RuleGroup) driftResult {
	result := driftResult{State: "in_sync", Differences: []string{}, Unverified: []string{"group_interval", "group_query_offset"}}
	anomalies, _, _, err := s.anomalyGroup(ctx)
	if err != nil {
		s.log.Warn("generate expected anomaly rules for drift", "error", err)
		result.State, result.Message = "unreadable", "无法生成预期的异常规则"
		return result
	}
	fieldsByGroup := make(map[[2]string]telemetry.RuleGroupFields)
	if reader, ok := s.rules.(interface {
		AlertRuleFields(context.Context) ([]telemetry.RuleGroupFields, error)
	}); ok {
		fields, err := reader.AlertRuleFields(ctx)
		if err != nil {
			code := "alertrules.rules_unreadable"
			if failure, ok := telemetry.FailureOf(err); ok {
				code = failure.Code
			}
			s.log.Warn("read supplemental Prometheus alert rule fields", "code", code)
		} else {
			for _, group := range fields {
				if isPicusGroup(group.Name) {
					fieldsByGroup[[2]string{group.Name, group.File}] = group
				}
			}
		}
	}

	var missingLimit, missingKeep bool
	for _, want := range []rulefmt.RuleGroup{expectedRuleGroup(value), anomalies} {
		var actual []rulefmt.Rule
		missingKeepFiringFor := make(map[int]bool)
		var groupCount, limitsRead, alertCount int
		var limitDiffers bool
		for _, group := range groups {
			if group.Name != want.Name {
				continue
			}
			groupCount++
			fields := fieldsByGroup[[2]string{group.Name, group.File}]
			if fields.Limit != nil {
				limitsRead++
				limitDiffers = limitDiffers || want.Limit != *fields.Limit
			}
			keepByName := make(map[string]*float64, len(fields.Rules))
			for _, rule := range fields.Rules {
				keepByName[rule.Name] = rule.KeepFiringFor
			}
			for _, raw := range group.Rules {
				switch rule := raw.(type) {
				case v1.AlertingRule:
					alertCount++
					var keepFiringFor model.Duration
					if seconds := keepByName[rule.Name]; seconds != nil {
						keepFiringFor = model.Duration(math.Round(*seconds * float64(time.Second)))
					} else {
						missingKeepFiringFor[len(actual)] = true
					}
					labels := make(map[string]string, len(rule.Labels))
					for name, label := range rule.Labels {
						labels[string(name)] = string(label)
					}
					annotations := make(map[string]string, len(rule.Annotations))
					for name, annotation := range rule.Annotations {
						annotations[string(name)] = string(annotation)
					}
					actual = append(actual, rulefmt.Rule{
						Alert: rule.Name, Expr: rule.Query, For: model.Duration(math.Round(rule.Duration * float64(time.Second))),
						KeepFiringFor: keepFiringFor, Labels: labels, Annotations: annotations,
					})
				case v1.RecordingRule:
					actual = append(actual, rulefmt.Rule{Record: rule.Name, Expr: rule.Query})
				}
			}
		}
		if want.Name == anomaly.GroupName && groupCount == 0 && len(want.Rules) == 0 {
			continue
		}
		var diff driftResult
		if limitDiffers {
			diff.addDifference("规则组的告警数量上限不同")
		}
		missingLimit = missingLimit || groupCount == 0 || limitsRead != groupCount
		missingKeep = missingKeep || alertCount == 0 || len(missingKeepFiringFor) > 0
		diff.compareRules(want.Rules, actual, missingKeepFiringFor)
		result.addGroupDifferences(want.Name, diff)
	}
	if missingLimit {
		result.Unverified = append(result.Unverified, "group_limit")
	}
	if missingKeep {
		result.Unverified = append(result.Unverified, "keep_firing_for")
	}
	slices.Sort(result.Unverified)
	return result
}

func expectedRuleGroup(value *ruleCatalog) rulefmt.RuleGroup {
	if value == nil {
		return rulefmt.RuleGroup{Name: groupName}
	}
	return value.group
}

// Picus 当前省略 interval、query_offset、limit、组 labels 和 keep_firing_for，期望值取自 ruleCatalog.group。
// 缺省 interval 使用规则引擎的全局评估间隔（Prometheus 的 global.evaluation_interval 默认为 1m）。
// 缺省 query_offset 使用全局偏移（Prometheus 的 global.rule_query_offset）。
// 远端显式设置即构成漂移，即使数值等于全局默认值。例外：interval 显式写 0 时规则引擎同样用全局值，
// 与缺省等价（rulefmt 也无法区分）；query_offset 显式写 0 会覆盖全局偏移，算漂移。
// 文件模式只能读到 interval、query_offset 的生效值，始终标记为未核验。
// 缺省 limit 为 0（不限），组 labels 为空。缺省 keep_firing_for 为 0，条件消失即结束 firing，显式 0s 与缺省等价。
func compareGroup(want, actual rulefmt.RuleGroup) driftResult {
	result := driftResult{State: "in_sync", Differences: []string{}, Unverified: []string{}}
	if want.Interval != actual.Interval {
		result.addDifference("规则组的评估间隔不同")
	}
	if (want.QueryOffset == nil) != (actual.QueryOffset == nil) ||
		(want.QueryOffset != nil && *want.QueryOffset != *actual.QueryOffset) {
		result.addDifference("规则组的查询偏移不同")
	}
	if want.Limit != actual.Limit {
		result.addDifference("规则组的告警数量上限不同")
	}
	if !maps.Equal(want.Labels, actual.Labels) {
		result.addDifference("规则组的标签不同")
	}
	result.compareRules(want.Rules, actual.Rules, nil)
	return result
}

func (r *driftResult) compareRules(expected, actual []rulefmt.Rule, missingKeepFiringFor map[int]bool) {
	wanted := make(map[string]rulefmt.Rule, len(expected))
	for _, rule := range expected {
		wanted[rule.Alert+rule.Record] = rule
	}
	for index, got := range actual {
		name := got.Alert + got.Record
		want, ok := wanted[name]
		if !ok || want.Record != got.Record {
			r.addDifference("多出规则 " + name)
			continue
		}
		delete(wanted, name)
		prefix := "规则 " + name + " 的"
		if normalExpr(want.Expr) != normalExpr(got.Expr) {
			r.addDifference(prefix + "表达式不同")
		}
		if got.Record != "" && missingKeepFiringFor != nil {
			// The runtime comparison only needs the recording expression.
			continue
		}
		if want.For != got.For {
			r.addDifference(prefix + "持续时间不同")
		}
		if !missingKeepFiringFor[index] && want.KeepFiringFor != got.KeepFiringFor {
			r.addDifference(prefix + "恢复保持时间（keep_firing_for）不同")
		}
		if !maps.Equal(want.Labels, got.Labels) {
			r.addDifference(prefix + "标签不同")
		}
		if !maps.Equal(want.Annotations, got.Annotations) {
			r.addDifference(prefix + "注解不同")
		}
	}
	for _, name := range slices.Sorted(maps.Keys(wanted)) {
		r.addDifference("规则 " + name + " 未加载")
	}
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
	var apiErr *catalog.PublishError
	if errors.As(cause, &apiErr) {
		params["cause_code"] = apiErr.Code
		if apiErr.Params != nil {
			params["cause_params"] = apiErr.Params
		}
	}
	return refuse(http.StatusInternalServerError, code, "规则没有保存（"+detail+"）。"+text, params)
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
	if source := s.prometheusSource(); source.AuthHeader != "" {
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

// confirmLoaded counts the alerting rules in both groups of the managed file.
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
	return refuse(http.StatusBadGateway, "reload_unreachable", "新规则加载失败，连接 Prometheus 异常（"+telemetry.ConnectionPhrase(cause)+"）", map[string]any{"reason": cause})
}

// ErrorCodes returns the rule errors the console needs to translate.
func ErrorCodes() []string {
	return []string{
		"annotation_too_long",
		"anomaly_invalid",
		"expr_invalid",
		"expr_required",
		"expr_too_long",
		"for_invalid",
		"label_invalid",
		"label_value_too_long",
		"name_conflict",
		"name_invalid",
		"name_required",
		"not_configured",
		"not_loaded",
		"reload_failed",
		"reload_timeout",
		"reload_unreachable",
		"reload_url_invalid",
		"restore_failed",
		"restore_reload_failed",
		"rule_invalid",
		"ruler_invalid_response",
		"ruler_not_applied",
		"ruler_probe_failed",
		"ruler_rejected",
		"ruler_restore_failed",
		"ruler_unreachable",
		"ruler_url_invalid",
		"rules_unreadable",
		"severity_invalid",
		"too_many_labels",
		"too_many_rules",
		"write_failed",
	}
}

// normalExpr is an expression as Prometheus reports it at /api/v1/rules: parsed and printed again,
// so a difference in spacing or parentheses is not drift.
func normalExpr(expr string) string {
	if parsed, err := parser.ParseExpr(expr); err == nil {
		return parsed.String()
	}
	return strings.TrimSpace(expr)
}
