package alertrules

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"path/filepath"
	"sort"
	"strconv"
	"time"

	"github.com/jackc/pgx/v5"
	v1 "github.com/prometheus/client_golang/api/prometheus/v1"
	"github.com/prometheus/common/model"

	"picus/internal/auth"
	"picus/internal/httpapi"
	"picus/internal/incidents"
	"picus/internal/telemetry"
)

const apiPrefix = "/api/v1/alert-rules"

func (s *Service) Register(r *httpapi.Router) {
	r.Handle("GET "+apiPrefix, "viewer", s.list)
	r.Handle("POST "+apiPrefix, "admin", s.create)
	r.Handle("PUT "+apiPrefix+"/{id}", "admin", s.update)
	r.Handle("DELETE "+apiPrefix+"/{id}", "admin", s.remove)
}

// Rule is one alert rule as the console lists it.
type Rule struct {
	Key              string                  `json:"key"`
	ID               *int64                  `json:"id"`
	Source           string                  `json:"source"` // "builtin", "custom" or "external"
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
	UpdatedBy        string                  `json:"updated_by"`
}

type loadError struct {
	Code    string         `json:"code"`
	Message string         `json:"message"`
	Params  map[string]any `json:"params"`
}

func (s *Service) list(w http.ResponseWriter, r *http.Request, _ auth.User) {
	ctx := r.Context()
	editable, reason := s.mode()
	stored, err := listRules(ctx, s.pool, false)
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
	if err != nil {
		f, ok := telemetry.FailureOf(err)
		if !ok {
			httpapi.Fail(s.log, w, r, err)
			return
		}
		failed = &loadError{Code: f.Code, Message: f.Message, Params: f.Params}
	}
	items := merge(groups, stored, reason, firing)
	httpapi.WriteJSON(w, http.StatusOK, map[string]any{
		"items": items, "total": len(items), "editable": editable, "readonly_reason": reason,
		"severities": severities, "load_error": failed,
	})
}

// merge lists Prometheus' alerting rules, then the custom rules it has not loaded.
func merge(groups []v1.RuleGroup, stored []Stored, reason string, firing map[string][]incidents.IncidentRef) []Rule {
	byName := map[string]Stored{}
	for _, r := range stored {
		byName[r.Name] = r
	}
	loaded := map[string]bool{}
	items := []Rule{}
	for _, g := range groups {
		custom := reason != "external_source" && filepath.Base(g.File) == fileName
		for i, raw := range g.Rules {
			ar, ok := raw.(v1.AlertingRule)
			if !ok {
				continue
			}
			item := Rule{
				Key: fmt.Sprintf("%s#%s#%d", g.File, g.Name, i), Source: "builtin", Name: ar.Name, Expr: ar.Query,
				Severity: string(ar.Labels["severity"]), Labels: map[string]string{}, Annotations: map[string]string{},
				Group: g.Name, File: g.File, Enabled: true, State: ar.State, Health: string(ar.Health), LastError: ar.LastError,
			}
			if reason == "external_source" {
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
				if row, ok := byName[ar.Name]; ok {
					fillStored(&item, row)
				}
			}
			items = append(items, item)
		}
	}
	for _, row := range stored {
		if loaded[row.Name] {
			continue
		}
		item := Rule{
			Key: "custom:" + row.Name, Source: "custom", Name: row.Name, Group: groupName,
			State: "unknown", Health: "unknown",
		}
		fillStored(&item, row)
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

// Prometheus rewrites expressions, so the database supplies the custom rule's content.
func fillStored(item *Rule, row Stored) {
	item.Expr, item.For, item.Severity = row.Expr, row.For, row.Severity
	item.Labels, item.Enabled = row.Labels, row.Enabled
	item.ID, item.UpdatedAt, item.UpdatedBy = &row.ID, &row.UpdatedAt, row.UpdatedBy
	item.Annotations = map[string]string{}
	if row.Summary != "" {
		item.Annotations["summary"] = row.Summary
	}
	if row.Description != "" {
		item.Annotations["description"] = row.Description
	}
}

func (s *Service) create(w http.ResponseWriter, r *http.Request, user auth.User) {
	var in Input
	if !httpapi.ReadJSON(w, r, &in) {
		return
	}
	rule, err := validate(in)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	if err := s.nameInUse(r.Context(), rule.Name); err != nil {
		s.fail(w, r, err)
		return
	}
	var saved Stored
	err = s.apply(r.Context(), func(tx pgx.Tx) error {
		count, err := countRules(r.Context(), tx)
		if err != nil {
			return err
		}
		if count >= maxRules {
			return refuse(http.StatusConflict, "too_many_rules", "自定义规则最多 500 条", map[string]any{"max": maxRules})
		}
		if saved, err = insertRule(r.Context(), tx, rule, user.Username); err != nil {
			return err
		}
		return auth.AuditDetailIn(r.Context(), tx, user.Username, "alertrule.create", target(saved.ID), map[string]any{"name": saved.Name, "enabled": saved.Enabled})
	})
	s.answer(w, r, http.StatusCreated, saved, err)
}

func (s *Service) update(w http.ResponseWriter, r *http.Request, user auth.User) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	var in Input
	if !httpapi.ReadJSON(w, r, &in) {
		return
	}
	rule, err := validate(in)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	previous, err := getRule(r.Context(), s.pool, id)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	if rule.Name != previous.Name {
		if err := s.nameInUse(r.Context(), rule.Name); err != nil {
			s.fail(w, r, err)
			return
		}
	}
	var saved Stored
	err = s.apply(r.Context(), func(tx pgx.Tx) error {
		if saved, err = updateRule(r.Context(), tx, id, rule, user.Username); err != nil {
			return err
		}
		return auth.AuditDetailIn(r.Context(), tx, user.Username, "alertrule.update", target(id), map[string]any{"name": saved.Name, "enabled": saved.Enabled})
	})
	s.answer(w, r, http.StatusOK, saved, err)
}

func (s *Service) remove(w http.ResponseWriter, r *http.Request, user auth.User) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	err := s.apply(r.Context(), func(tx pgx.Tx) error {
		removed, err := deleteRule(r.Context(), tx, id)
		if err != nil {
			return err
		}
		return auth.AuditDetailIn(r.Context(), tx, user.Username, "alertrule.delete", target(id), map[string]any{"name": removed.Name})
	})
	if err != nil {
		s.fail(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Service) answer(w http.ResponseWriter, r *http.Request, status int, saved Stored, err error) {
	if err != nil {
		s.fail(w, r, err)
		return
	}
	httpapi.WriteJSON(w, status, saved)
}

func (s *Service) fail(w http.ResponseWriter, r *http.Request, err error) {
	var refusal *apiError
	failure, upstream := telemetry.FailureOf(err)
	switch {
	case errors.As(err, &refusal) && refusal.params != nil:
		httpapi.WriteErrorParams(w, refusal.status, refusal.code, refusal.message, refusal.params)
	case refusal != nil:
		httpapi.WriteErrorCode(w, refusal.status, refusal.code, refusal.message)
	case upstream && failure.Params != nil:
		httpapi.WriteErrorParams(w, failure.Status, failure.Code, failure.Message, failure.Params)
	case upstream:
		httpapi.WriteErrorCode(w, failure.Status, failure.Code, failure.Message)
	case errors.Is(err, context.Canceled) && r.Context().Err() != nil:
	default:
		httpapi.Fail(s.log, w, r, err)
	}
}

func target(id int64) string { return "alert_rule:" + strconv.FormatInt(id, 10) }

func pathID(w http.ResponseWriter, r *http.Request) (int64, bool) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id <= 0 {
		httpapi.WriteErrorCode(w, http.StatusNotFound, "alertrules.not_found", "规则不存在或已被删除")
		return 0, false
	}
	return id, true
}
