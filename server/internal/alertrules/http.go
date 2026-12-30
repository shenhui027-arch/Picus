package alertrules

import (
	"cmp"
	"context"
	"fmt"
	"maps"
	"net/http"
	"slices"
	"sort"
	"time"

	v1 "github.com/prometheus/client_golang/api/prometheus/v1"
	"github.com/prometheus/common/model"
	"github.com/prometheus/prometheus/model/rulefmt"

	"picus/internal/anomaly"
	"picus/internal/auth"
	"picus/internal/catalog"
	"picus/internal/catalogedit"
	"picus/internal/httpapi"
	"picus/internal/incidents"
	"picus/internal/telemetry"
)

const apiPrefix = "/api/v1/alert-rules"

func (s *Service) Register(r *httpapi.Router) {
	r.Handle("GET "+apiPrefix, "viewer", s.list)
	r.Handle("GET "+apiPrefix+"/file", "operator", s.downloadFile)
	r.Handle("POST "+apiPrefix+"/discover-metrics", "viewer", s.discoverMetricsHandler)
	r.Handle("POST "+apiPrefix+"/backtest", "viewer", s.backtestHandler)
	r.Handle("POST "+apiPrefix+"/ai-draft", "operator", s.aiDraftHandler)
	r.Handle("POST "+apiPrefix+"/noise-diagnose", "operator", s.noiseDiagnoseHandler)
	r.Handle("GET /api/v1/config-proposals", "viewer", s.listProposalsHandler)
	r.Handle("POST /api/v1/config-proposals", "operator", s.createProposalHandler)
	r.Handle("POST /api/v1/config-proposals/{id}/approve", "operator", s.approveProposalHandler)
	r.Handle("POST /api/v1/config-proposals/{id}/reject", "operator", s.rejectProposalHandler)
	r.Handle("POST /api/v1/config-proposals/{id}/reconcile", "operator", s.reconcileProposalHandler)
}

// Rule is one alert rule as the console lists it.
type Rule struct {
	Key              string                  `json:"key"`
	Source           string                  `json:"source"` // "builtin", "custom", "anomaly" or "external"
	CatalogSource    string                  `json:"catalog_source,omitempty"`
	CatalogLayers    []string                `json:"catalog_layers"`
	Version          int                     `json:"version"`
	Name             string                  `json:"name"`
	Expr             string                  `json:"expr"`
	For              string                  `json:"for"`
	Severity         string                  `json:"severity"`
	IncidentSeverity string                  `json:"incident_severity"`
	Labels           map[string]string       `json:"labels"`
	Annotations      map[string]string       `json:"annotations"`
	Group            string                  `json:"group"`
	File             string                  `json:"file"`
	Enabled          bool                    `json:"enabled"`
	State            string                  `json:"state"` // "inactive", "pending", "firing", "disabled", "unknown"
	FiringCount      int                     `json:"firing_count"`
	PendingCount     int                     `json:"pending_count"`
	Health           string                  `json:"health"` // "ok", "err", "unknown"
	LastError        string                  `json:"last_error"`
	LastEvaluation   *time.Time              `json:"last_evaluation"`
	Incidents        []incidents.IncidentRef `json:"incidents"`
	UpdatedAt        *time.Time              `json:"updated_at"`
	UpdatedBy        *string                 `json:"updated_by"`
	// Anomaly holds the parameters of a rule of the anomaly pack (source "anomaly"), read-only in the
	// console; nil for every other source.
	Anomaly *AnomalyInfo `json:"anomaly,omitempty"`
}

// AnomalyInfo is what the console shows of an anomaly rule. It is toggled through the catalog API
// (PUT /api/v1/catalog/anomaly-rules/entries/{rule} with {name, enabled}), not through this list.
type AnomalyInfo struct {
	Rule           string         `json:"rule"`     // anomaly-rules key
	Category       string         `json:"category"` // latency, error_rate, saturation, backlog, growth
	Form           string         `json:"form"`
	Family         string         `json:"family,omitempty"`
	Title          string         `json:"title"`
	Signal         string         `json:"signal"` // Signal.Expr
	By             []string       `json:"by"`
	Unit           string         `json:"unit"`
	BaselineWindow string         `json:"baseline_window"` // Prometheus duration, e.g. 1d
	Quantile       float64        `json:"quantile"`
	ExcludeRecent  string         `json:"exclude_recent"`
	MinCoverage    float64        `json:"min_coverage"`
	Weekly         bool           `json:"weekly"`
	WeeklyWindow   string         `json:"weekly_window,omitempty"`
	Ratio          float64        `json:"ratio"`
	AbsoluteMin    float64        `json:"absolute_min"`
	VolumeMin      *float64       `json:"volume_min"` // nil without a volume guard
	NewNormalAfter string         `json:"new_normal_after,omitempty"`
	Growth         *AnomalyGrowth `json:"growth,omitempty"`
	// Records are the recording rules generated for the rule (anomaly.RecordName), for "在指标中查看".
	Records map[string]string `json:"records"`
	// Mode is anomaly.ModeActive or anomaly.ModeShadow; toggled through the catalog API like enabled
	// (PUT /api/v1/catalog/anomaly-rules/entries/{rule} with {name, mode}).
	Mode string `json:"mode"`
	// Noise is how loud the rule has been; nil when the statistics could not be read.
	Noise *AnomalyNoise `json:"noise,omitempty"`
	// ShadowIsolation is present for shadow rules, including disabled ones.
	ShadowIsolation *ShadowIsolation `json:"shadow_isolation,omitempty"`
}

// AnomalyGrowth holds the resolved parameters specific to growth detection.
type AnomalyGrowth struct {
	Window       string  `json:"window"` // Prometheus duration, e.g. 6h
	StartWindow  string  `json:"start_window"`
	DayWindow    string  `json:"day_window"`
	MaxGap       string  `json:"max_gap"`
	MinRiseRatio float64 `json:"min_rise_ratio"`
}

type loadError struct {
	Code    string         `json:"code"`
	Message string         `json:"message"`
	Params  map[string]any `json:"params"`
}

func (s *Service) list(w http.ResponseWriter, r *http.Request, _ auth.User) {
	ctx := r.Context()
	d := s.delivery(ctx)
	editable, reason := d.Mode != "none", ""
	if !editable {
		reason = "not_configured"
	}
	unlock := catalog.Lock(Dir)
	value := activeRules.Load()
	versions, err := catalogedit.LatestVersions(ctx, s.pool, Dir)
	unlock()
	if err != nil {
		httpapi.Fail(s.log, w, r, err)
		return
	}
	firing, err := s.incidents.OpenByAlertName(ctx)
	if err != nil {
		httpapi.Fail(s.log, w, r, err)
		return
	}
	var failed *loadError
	groups, err := s.rules.AlertRules(ctx)
	info := struct {
		Mode      string       `json:"mode"`
		Namespace string       `json:"namespace,omitempty"`
		Drift     *driftResult `json:"drift"`
	}{Mode: d.Mode, Namespace: d.Namespace}
	if err != nil {
		if d.Mode == "file" || d.Mode == "ruler" || d.Mode == "unknown" {
			failed = s.externalLoadError(err)
		} else if f, ok := telemetry.FailureOf(err); ok {
			failed = &loadError{Code: f.Code, Message: f.Message, Params: f.Params}
		} else {
			httpapi.Fail(s.log, w, r, err)
			return
		}
	}
	switch d.Mode {
	case "file":
		if failed != nil {
			info.Drift = &driftResult{State: "unreadable", Differences: []string{}, Message: failed.Message, Unverified: []string{}}
		} else {
			result := s.fileDrift(ctx, value, groups)
			info.Drift = &result
		}
	case "ruler":
		result := s.drift(ctx, d)
		info.Drift = &result
	}
	var rules []customRule
	if value != nil {
		rules = value.rules
	}
	unlock = catalog.Lock(anomaly.RulesDir)
	pack := anomaly.Active()
	anomalyVersions, err := catalogedit.LatestVersions(ctx, s.pool, anomaly.RulesDir)
	unlock()
	if err != nil {
		httpapi.Fail(s.log, w, r, err)
		return
	}
	anomalyItems, err := s.listedAnomalies(ctx, pack, groups, anomalyVersions)
	if err != nil {
		httpapi.Fail(s.log, w, r, err)
		return
	}
	alertNames := make(map[string]string, len(anomalyItems))
	for _, item := range anomalyItems {
		alertNames[item.Anomaly.Rule] = item.Name
	}
	noise, err := anomalyNoise(ctx, s.pool, alertNames)
	if err != nil {
		s.log.Warn("read anomaly noise", "error", err)
	}
	for _, item := range anomalyItems {
		if stats, ok := noise[item.Anomaly.Rule]; ok {
			item.Anomaly.Noise = &stats
		}
	}
	items := merge(groups, rules, anomalyItems, versions, d.Mode, firing)
	httpapi.WriteJSON(w, http.StatusOK, map[string]any{
		"items": items, "total": len(items), "editable": editable, "readonly_reason": reason,
		"severities": severities, "load_error": failed, "delivery": info,
	})
}

func (s *Service) listedAnomalies(ctx context.Context, pack *anomaly.Pack, groups []v1.RuleGroup, versions map[string]catalogedit.VersionInfo) ([]Rule, error) {
	if pack == nil {
		return nil, nil
	}
	// Render disabled rules for display without changing the catalog or the published group.
	display := anomaly.Pack{Rules: slices.Clone(pack.Rules)}
	for i := range display.Rules {
		display.Rules[i].Enabled = true
	}
	generated, err := anomaly.Generate(&display)
	if err != nil {
		return nil, err
	}
	alerts := make(map[string]rulefmt.Rule, len(pack.Rules))
	records := make(map[string]bool)
	for _, rule := range generated.Rules {
		if rule.Alert != "" {
			alerts[rule.Alert] = rule
		} else {
			records[rule.Record] = true
		}
	}
	type loadedAlert struct {
		file string
		rule v1.AlertingRule
	}
	loaded := make(map[string]loadedAlert)
	for _, group := range groups {
		if group.Name != anomaly.GroupName {
			continue
		}
		for _, raw := range group.Rules {
			if alert, ok := raw.(v1.AlertingRule); ok {
				loaded[alert.Name] = loadedAlert{file: group.File, rule: alert}
			}
		}
	}
	items := make([]Rule, 0, len(pack.Rules))
	for _, resolved := range pack.Rules {
		r, p := resolved.Rule, resolved.Profile
		name := anomaly.AlertName(r.Name)
		alert, version := alerts[name], versions[r.Name]
		params := &AnomalyInfo{
			Rule: r.Name, Category: string(r.Category), Form: string(r.Form), Family: r.Family, Title: r.Title,
			Signal: r.Signal.Expr, By: r.Signal.By, Unit: r.Signal.Unit, Mode: cmp.Or(r.Mode, anomaly.ModeActive),
			BaselineWindow: p.Baseline.Window.String(), Quantile: p.Baseline.Quantile,
			ExcludeRecent: p.Baseline.ExcludeRecent.String(), MinCoverage: p.Baseline.MinCoverage,
			Weekly: p.Seasonal.Weekly, Ratio: p.Detect.Ratio, AbsoluteMin: *p.Detect.AbsoluteMin, Records: map[string]string{},
		}
		if resolved.Shadow {
			params.ShadowIsolation = s.shadowIsolation(ctx, resolved)
		}
		if p.Seasonal.Weekly {
			params.WeeklyWindow = p.Seasonal.Window.String()
		}
		if r.Volume != nil {
			params.VolumeMin = &r.Volume.Min
		}
		if p.Detect.NewNormalAfter > 0 {
			params.NewNormalAfter = p.Detect.NewNormalAfter.String()
		}
		if r.Category == anomaly.CategoryGrowth {
			g := p.Growth
			params.Growth = &AnomalyGrowth{
				Window: g.Window.String(), StartWindow: g.StartWindow.String(),
				DayWindow: g.DayWindow.String(), MaxGap: g.MaxGap.String(), MinRiseRatio: g.MinRiseRatio,
			}
		}
		for _, part := range []string{anomaly.PartValue, anomaly.PartVolume, anomaly.PartBaseline, anomaly.PartBaselineW,
			anomaly.PartUpper, anomaly.PartCoverage, anomaly.PartBreach, anomaly.PartStart, anomaly.PartSlope,
			anomaly.PartRise, anomaly.PartYesterday} {
			record := anomaly.RecordName(r.Name, part)
			if records[record] {
				params.Records[part] = record
			}
		}
		item := Rule{
			Key: "anomaly:" + r.Name, Source: "anomaly", Group: anomaly.GroupName, Name: name,
			Expr: alert.Expr, For: alert.For.String(), Labels: alert.Labels, Annotations: alert.Annotations,
			Severity: resolved.Severity, Enabled: resolved.Enabled, State: "unknown", Health: "unknown",
			CatalogLayers: resolved.CatalogLayers, Version: version.Version, UpdatedAt: version.UpdatedAt,
			UpdatedBy: version.UpdatedBy, Anomaly: params,
		}
		if n := len(item.CatalogLayers); n > 0 {
			item.CatalogSource = item.CatalogLayers[n-1]
		}
		if !item.Enabled {
			item.State = "disabled"
		} else if live, ok := loaded[name]; ok {
			item.File = live.file
			fillLive(&item, live.rule)
		}
		items = append(items, item)
	}
	return items, nil
}

// externalLoadError keeps upstream response text out of the viewer-visible list.
func (s *Service) externalLoadError(err error) *loadError {
	const unreadable = "读不到 Prometheus 已加载的规则"
	failure, ok := telemetry.FailureOf(err)
	if !ok {
		return &loadError{Code: "alertrules.rules_unreadable", Message: unreadable}
	}
	message := unreadable
	switch failure.Code {
	case "telemetry.source_unreachable":
		message = "连接 Prometheus 异常"
	case "telemetry.query_timeout":
		message = "读取 Prometheus 已加载的规则超时"
	case "telemetry.query_invalid", "telemetry.query_rejected", "telemetry.upstream_error":
		message = "Prometheus 未能返回已加载的规则"
	case "telemetry.bad_response":
		message = "Prometheus 返回的规则内容无效"
	case "telemetry.response_too_large":
		message = "Prometheus 返回的规则超过大小限制"
	}
	params := maps.Clone(failure.Params)
	if detail, ok := params["detail"].(string); ok {
		s.log.Warn("read Prometheus alert rules", "code", failure.Code, "detail", detail)
		params["detail"] = unreadable
	}
	return &loadError{Code: failure.Code, Message: message, Params: params}
}

func (s *Service) downloadFile(w http.ResponseWriter, r *http.Request, _ auth.User) {
	content, err := s.fileContent(r.Context())
	if err != nil {
		httpapi.Fail(s.log, w, r, err)
		return
	}
	w.Header().Set("Content-Type", "application/yaml")
	w.Header().Set("Content-Disposition", `attachment; filename="`+fileName+`"`)
	_, _ = w.Write(content)
}

// merge lists Prometheus' alerting rules, then the custom rules it has not loaded.
func merge(groups []v1.RuleGroup, rules []customRule, anomalies []Rule, versions map[string]catalogedit.VersionInfo, mode string, firing map[string][]incidents.IncidentRef) []Rule {
	byName := make(map[string]customRule, len(rules))
	for _, r := range rules {
		byName[r.Name] = r
	}
	loaded := map[string]bool{}
	items := append([]Rule{}, anomalies...)
	for _, g := range groups {
		if g.Name == anomaly.GroupName {
			continue
		}
		custom := customGroup(g, mode)
		for i, raw := range g.Rules {
			ar, ok := raw.(v1.AlertingRule)
			if !ok {
				continue
			}
			row := byName[ar.Name]
			if custom && !row.Enabled {
				continue
			}
			item := Rule{
				Key: fmt.Sprintf("%s#%s#%d", g.File, g.Name, i), Source: "builtin", CatalogLayers: []string{}, Name: ar.Name, Expr: ar.Query,
				Severity: string(ar.Labels["severity"]), Labels: map[string]string{}, Annotations: map[string]string{},
				Group: g.Name, File: g.File, Enabled: true,
			}
			if mode == "file" || mode == "ruler" || mode == "unknown" {
				item.Source = "external"
			}
			if d := model.Duration(time.Duration(ar.Duration * float64(time.Second))); d > 0 {
				item.For = d.String()
			}
			for name, value := range ar.Labels {
				if name != "severity" {
					item.Labels[string(name)] = string(value)
				}
			}
			for name, value := range ar.Annotations {
				item.Annotations[string(name)] = string(value)
			}
			fillLive(&item, ar)
			if custom {
				item.Source, item.Key = "custom", "custom:"+ar.Name
				loaded[ar.Name] = true
				fillCustom(&item, row, versions[row.Name])
			}
			items = append(items, item)
		}
	}
	for _, row := range rules {
		if loaded[row.Name] {
			continue
		}
		item := Rule{
			Key: "custom:" + row.Name, Source: "custom", Name: row.Name, Group: groupName,
			State: "unknown", Health: "unknown",
		}
		fillCustom(&item, row, versions[row.Name])
		if !row.Enabled {
			item.State = "disabled"
		}
		items = append(items, item)
	}
	for i := range items {
		item := &items[i]
		item.IncidentSeverity = incidents.SeverityOf(item.Severity)
		item.Incidents = []incidents.IncidentRef{}
		if (item.State == "firing" || item.Source == "anomaly") && firing[item.Name] != nil {
			item.Incidents = firing[item.Name]
		}
	}
	rank := map[string]int{"firing": 0, "pending": 1}
	sort.SliceStable(items, func(i, j int) bool {
		ri, ok := rank[items[i].State]
		if !ok {
			ri = 2
		}
		rj, ok := rank[items[j].State]
		if !ok {
			rj = 2
		}
		if ri != rj {
			return ri < rj
		}
		if items[i].Name != items[j].Name {
			return items[i].Name < items[j].Name
		}
		return items[i].Key < items[j].Key
	})
	return items
}

func fillLive(item *Rule, rule v1.AlertingRule) {
	item.State, item.Health, item.LastError = rule.State, string(rule.Health), rule.LastError
	for _, alert := range rule.Alerts {
		switch alert.State {
		case v1.AlertStateFiring:
			item.FiringCount++
		case v1.AlertStatePending:
			item.PendingCount++
		}
	}
	if !rule.LastEvaluation.IsZero() {
		at := rule.LastEvaluation
		item.LastEvaluation = &at
	}
}

// Prometheus rewrites expressions, so the catalog supplies the custom rule's content.
func fillCustom(item *Rule, row customRule, version catalogedit.VersionInfo) {
	item.Expr, item.For, item.Severity = row.Expr, row.For, row.Severity
	item.Labels, item.Enabled = row.Labels, row.Enabled
	item.CatalogLayers = row.layers
	item.CatalogSource, item.Version = row.layers[len(row.layers)-1], version.Version
	item.UpdatedAt, item.UpdatedBy = version.UpdatedAt, version.UpdatedBy
	item.Annotations = map[string]string{}
	if row.Summary != "" {
		item.Annotations["summary"] = row.Summary
	}
	if row.Description != "" {
		item.Annotations["description"] = row.Description
	}
}
