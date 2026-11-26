package alertrules

import (
	"fmt"
	"maps"
	"net/http"
	"sort"
	"time"

	v1 "github.com/prometheus/client_golang/api/prometheus/v1"
	"github.com/prometheus/common/model"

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
	Rule           string   `json:"rule"`     // anomaly-rules key
	Category       string   `json:"category"` // latency, error_rate, saturation, backlog
	Form           string   `json:"form"`
	Family         string   `json:"family,omitempty"`
	Title          string   `json:"title"`
	Signal         string   `json:"signal"` // Signal.Expr
	By             []string `json:"by"`
	Unit           string   `json:"unit"`
	BaselineWindow string   `json:"baseline_window"` // Prometheus duration, e.g. 1d
	Quantile       float64  `json:"quantile"`
	ExcludeRecent  string   `json:"exclude_recent"`
	MinCoverage    float64  `json:"min_coverage"`
	Weekly         bool     `json:"weekly"`
	WeeklyWindow   string   `json:"weekly_window,omitempty"`
	Ratio          float64  `json:"ratio"`
	AbsoluteMin    float64  `json:"absolute_min"`
	VolumeMin      *float64 `json:"volume_min"` // nil without a volume guard
	NewNormalAfter string   `json:"new_normal_after,omitempty"`
	// Records are the recording rules the alert reads (anomaly.RecordName), for "在指标中查看".
	Records map[string]string `json:"records"`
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
	// TODO(codex): 列出异常规则：对 anomaly.Active().Rules 每条（含停用的）生成一个 Rule：Key "anomaly:"+规则名，
	//   Source "anomaly"，Name anomaly.AlertName，Expr/For/Labels/Annotations 取 anomaly.Generate 里该条告警，
	//   Group anomaly.GroupName，Enabled，State/Health/LastEvaluation/FiringCount 从 groups 里同组同名告警读
	//   （停用为 "disabled"），Incidents 用 firing[告警名]，Anomaly 填 AnomalyInfo（Records 填 Part* → 记录名）。
	//   版本信息用 catalogedit.LatestVersions(ctx, s.pool, anomaly.RulesDir)。merge() 里来自 anomaly.GroupName
	//   组的告警不能再当成 builtin/external 重复列出。CatalogSource/CatalogLayers 按 anomaly-rules 的层填。
	items := merge(groups, rules, versions, d.Mode, firing)
	httpapi.WriteJSON(w, http.StatusOK, map[string]any{
		"items": items, "total": len(items), "editable": editable, "readonly_reason": reason,
		"severities": severities, "load_error": failed, "delivery": info,
	})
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
		message = "连不上 Prometheus"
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
	content, err := fileContent()
	if err != nil {
		httpapi.Fail(s.log, w, r, err)
		return
	}
	w.Header().Set("Content-Type", "application/yaml")
	w.Header().Set("Content-Disposition", `attachment; filename="`+fileName+`"`)
	_, _ = w.Write(content)
}

// merge lists Prometheus' alerting rules, then the custom rules it has not loaded.
func merge(groups []v1.RuleGroup, rules []customRule, versions map[string]catalogedit.VersionInfo, mode string, firing map[string][]incidents.IncidentRef) []Rule {
	byName := make(map[string]customRule, len(rules))
	for _, r := range rules {
		byName[r.Name] = r
	}
	loaded := map[string]bool{}
	items := []Rule{}
	for _, g := range groups {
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
				Group: g.Name, File: g.File, Enabled: true, State: ar.State, Health: string(ar.Health), LastError: ar.LastError,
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
			for _, alert := range ar.Alerts {
				switch alert.State {
				case v1.AlertStateFiring:
					item.FiringCount++
				case v1.AlertStatePending:
					item.PendingCount++
				}
			}
			if !ar.LastEvaluation.IsZero() {
				at := ar.LastEvaluation
				item.LastEvaluation = &at
			}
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
		if item.State == "firing" && firing[item.Name] != nil {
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
