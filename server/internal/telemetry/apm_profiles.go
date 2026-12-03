package telemetry

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"picus/internal/auth"
	"picus/internal/config"
	"picus/internal/httpapi"
)

var profileTypePattern = regexp.MustCompile(`^[a-zA-Z0-9_.-]+(?::[a-zA-Z0-9_.-]+){4,5}$`)

const pyroscopeQuerier = "/querier.v1.QuerierService/"

type profileFrame struct {
	Name string `json:"name"`
	Self int64  `json:"self"`
}

func (m *Module) apmProfiles(w http.ResponseWriter, r *http.Request, _ auth.User) {
	profiles := m.apm.Profiles
	if profiles.URL == "" {
		httpapi.WriteJSON(w, http.StatusOK, map[string]any{"configured": false})
		return
	}
	s := source{profiles.Provider}
	q := r.URL.Query()
	service := q.Get("service")
	if strings.TrimSpace(service) == "" {
		m.fail(w, r, s, badRequest("telemetry.apm_service_required", "请指定 service"))
		return
	}
	typ := cmp.Or(q.Get("profile_type"), profiles.ProfileType)
	if !profileTypePattern.MatchString(typ) || len(typ) > 256 {
		m.fail(w, r, s, badRequest("telemetry.profile_type_invalid", "profile_type 需要是数据源的剖析类型 ID"))
		return
	}
	tr, err := m.parseRange(r)
	if err != nil {
		m.fail(w, r, s, err)
		return
	}
	summary := q.Get("summary") == "1"
	limit, err := parseLimit(r, 10, 30)
	if err != nil {
		m.fail(w, r, s, err)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), m.timeout)
	defer cancel()
	store := config.Component{URL: profiles.URL}
	match, scope, err := m.profileSelector(ctx, profiles, typ, tr, service, q.Get("namespace"), q.Get("environment"))
	warnings := []string{}
	if err != nil {
		if ctx.Err() != nil {
			m.fail(w, r, s, ctx.Err())
			return
		}
		warnings = append(warnings, apmProfileLabelsUnavailable)
	}
	var graph json.RawMessage
	var frames []profileFrame
	var total int64
	parts := strings.Split(typ, ":")
	unit := parts[2]
	switch profiles.Provider {
	case "pyroscope":
		graph, frames, total, err = m.pyroscopeProfile(ctx, store, match, typ, tr, summary)
	case "parca":
		graph, frames, total, unit, err = m.parcaProfile(ctx, store, match, typ, tr, summary, unit)
	}
	if err != nil {
		m.fail(w, r, s, err)
		return
	}
	slices.SortFunc(frames, func(a, b profileFrame) int {
		return cmp.Or(cmp.Compare(b.Self, a.Self), cmp.Compare(a.Name, b.Name))
	})
	if frames == nil {
		frames = []profileFrame{}
	}
	body := map[string]any{
		"configured": true, "provider": profiles.Provider, "service": service, "profile_type": typ, "unit": unit,
		"window": apmWindow(tr), "has_data": total > 0, "total": total, "flamegraph": graph,
		"hotspots": frames[:min(limit, len(frames))], "aggregation_scope": scope, "warnings": warnings,
	}
	if !summary {
		body["profile_types"] = m.profileTypes(ctx, store, profiles.Provider, tr, profiles.ProfileType, typ)
	}
	httpapi.WriteJSON(w, http.StatusOK, body)
}

func profileTimeParams(tr timeRange) url.Values {
	return url.Values{"start": {tr.start.UTC().Format(time.RFC3339Nano)}, "end": {tr.end.UTC().Format(time.RFC3339Nano)}}
}

func (m *Module) profileSelector(ctx context.Context, profiles config.Profiles, typ string, tr timeRange, service, namespace, environment string) (string, string, error) {
	name := profiles.ServiceLabel + "=" + strconv.Quote(service)
	baseMatch := "{" + name + "}"
	if namespace == "" && environment == "" {
		return baseMatch, "service", nil
	}
	// Leave time for the profile query even when label discovery stalls.
	ctx, cancel := context.WithTimeout(ctx, m.timeout/3)
	defer cancel()
	store := config.Component{URL: profiles.URL}
	var raw struct {
		Names      []string `json:"names"`
		LabelNames []string `json:"labelNames"`
	}
	var err error
	if profiles.Provider == "pyroscope" {
		input, _ := json.Marshal(struct {
			Start    int64    `json:"start"`
			End      int64    `json:"end"`
			Matchers []string `json:"matchers"`
		}{tr.start.UnixMilli(), tr.end.UnixMilli(), []string{"{" + name + ",__profile_type__=" + strconv.Quote(typ) + "}"}})
		err = m.requestJSON(ctx, store, http.MethodPost, store.URL+pyroscopeQuerier+"LabelNames", input, &raw)
	} else {
		params := profileTimeParams(tr)
		params.Set("match", baseMatch)
		params.Set("profile_type", typ)
		err = m.getJSON(ctx, store, "/api/profiles/labels", params, &raw)
	}
	if err != nil {
		return baseMatch, "service", err
	}
	labels := slices.Concat(raw.Names, raw.LabelNames)
	catalog := activeServiceScope()
	nsLabels := slices.Concat(catalog.Namespace.Labels, catalog.Namespace.Attributes, []string{"namespace"})
	envLabels := slices.Concat(catalog.Environment.Labels, catalog.Environment.Attributes, []string{"environment", "env"})
	matchers := []string{name}
	add := func(value string, candidates []string) bool {
		if value == "" {
			return false
		}
		for _, label := range candidates {
			if label != profiles.ServiceLabel && slices.Contains(labels, label) {
				if profiles.Provider == "pyroscope" && strings.Contains(label, ".") {
					label = strconv.Quote(label)
				}
				matchers = append(matchers, label+"="+strconv.Quote(value))
				return true
			}
		}
		return false
	}
	hasNS, hasEnv := add(namespace, nsLabels), add(environment, envLabels)
	scope := "service"
	switch {
	case hasNS && hasEnv:
		scope = "identity"
	case hasNS:
		scope = "namespace"
	case hasEnv:
		scope = "environment"
	}
	return "{" + strings.Join(matchers, ",") + "}", scope, nil
}

func (m *Module) profileTypes(ctx context.Context, store config.Component, provider string, tr timeRange, defaultType, selected string) []string {
	types := []string{defaultType}
	add := func(id string) {
		if len(id) <= 256 && profileTypePattern.MatchString(id) && !slices.Contains(types, id) {
			types = append(types, id)
		}
	}
	add(selected)
	if provider == "pyroscope" {
		var raw struct {
			Types []struct{ ID string } `json:"profileTypes"`
		}
		input, _ := json.Marshal(map[string]int64{"start": tr.start.UnixMilli(), "end": tr.end.UnixMilli()})
		if m.requestJSON(ctx, store, http.MethodPost, store.URL+pyroscopeQuerier+"ProfileTypes", input, &raw) == nil {
			for _, item := range raw.Types {
				add(item.ID)
			}
		}
	} else {
		var raw struct {
			Types []struct {
				Name       string `json:"name"`
				SampleType string `json:"sampleType"`
				SampleUnit string `json:"sampleUnit"`
				PeriodType string `json:"periodType"`
				PeriodUnit string `json:"periodUnit"`
				Delta      bool   `json:"delta"`
			} `json:"types"`
		}
		if m.getJSON(ctx, store, "/api/profiles/types", profileTimeParams(tr), &raw) == nil {
			for _, item := range raw.Types {
				id := strings.Join([]string{item.Name, item.SampleType, item.SampleUnit, item.PeriodType, item.PeriodUnit}, ":")
				if item.Delta {
					id += ":delta"
				}
				add(id)
			}
		}
	}
	return types
}

func (m *Module) pyroscopeProfile(ctx context.Context, store config.Component, match, typ string, tr timeRange, summary bool) (json.RawMessage, []profileFrame, int64, error) {
	maxNodes := 1000
	if summary {
		maxNodes = 200
	}
	input, err := json.Marshal(map[string]any{
		"start": tr.start.UnixMilli(), "end": tr.end.UnixMilli(), "labelSelector": match, "profileTypeID": typ, "maxNodes": maxNodes,
	})
	if err != nil {
		return nil, nil, 0, err
	}
	var raw struct {
		Flamegraph json.RawMessage `json:"flamegraph"`
	}
	err = m.requestJSON(ctx, store, http.MethodPost, store.URL+pyroscopeQuerier+"SelectMergeStacktraces", input, &raw)
	if err != nil {
		return nil, nil, 0, err
	}
	var flame struct {
		Names  []string `json:"names"`
		Levels []struct {
			Values []flexStr `json:"values"`
		} `json:"levels"`
		Total flexStr `json:"total"`
	}
	if len(raw.Flamegraph) == 0 {
		return nil, nil, 0, &badResponseError{errors.New("Pyroscope flamegraph missing")}
	}
	if err := json.Unmarshal(raw.Flamegraph, &flame); err != nil {
		return nil, nil, 0, &badResponseError{err}
	}
	total, err := strconv.ParseInt(cmp.Or(string(flame.Total), "0"), 10, 64)
	if err != nil || total < 0 {
		return nil, nil, 0, &badResponseError{errors.New("invalid Pyroscope flamegraph total")}
	}
	if total == 0 {
		return raw.Flamegraph, nil, total, nil
	}
	// Each row is a sequence of [offset, total, self, nameIndex] tuples.
	hot := map[string]int64{}
	for depth, level := range flame.Levels {
		if len(level.Values)%4 != 0 {
			return nil, nil, 0, &badResponseError{errors.New("invalid Pyroscope flamegraph level")}
		}
		if depth == 0 {
			continue
		}
		for i := 0; i < len(level.Values); i += 4 {
			idx, indexErr := strconv.Atoi(string(level.Values[i+3]))
			self, selfErr := strconv.ParseInt(string(level.Values[i+2]), 10, 64)
			if indexErr != nil || selfErr != nil || idx < 0 || idx >= len(flame.Names) || self < 0 {
				return nil, nil, 0, &badResponseError{errors.New("invalid Pyroscope flamegraph frame")}
			}
			if self > 0 {
				hot[flame.Names[idx]] += self
			}
		}
	}
	frames := make([]profileFrame, 0, len(hot))
	for name, self := range hot {
		frames = append(frames, profileFrame{name, self})
	}
	if summary {
		return nil, frames, total, nil
	}
	return raw.Flamegraph, frames, total, nil
}

func (m *Module) parcaProfile(ctx context.Context, store config.Component, match, typ string, tr timeRange, summary bool, unit string) (json.RawMessage, []profileFrame, int64, string, error) {
	params := url.Values{
		"mode": {"MODE_MERGE"}, "merge.query": {typ + match},
		"merge.start": {tr.start.UTC().Format(time.RFC3339Nano)}, "merge.end": {tr.end.UTC().Format(time.RFC3339Nano)},
		"report_type": {"REPORT_TYPE_FLAMEGRAPH_TABLE"}, "node_trim_threshold": {"0.1"},
	}
	if summary {
		params.Set("report_type", "REPORT_TYPE_TOP")
	}
	var raw struct {
		Flamegraph json.RawMessage `json:"flamegraph"`
		Total      flexStr         `json:"total"`
		Top        *struct {
			Unit string `json:"unit"`
			List []struct {
				Meta struct {
					Function struct {
						Name string `json:"name"`
					} `json:"function"`
				} `json:"meta"`
				Flat flexStr `json:"flat"`
			} `json:"list"`
		} `json:"top"`
	}
	err := m.getJSON(ctx, store, "/api/profiles/query", params, &raw)
	var status *statusError
	if errors.As(err, &status) && status.status == http.StatusNotFound {
		// The gRPC gateway maps a no-profile NotFound to a JSON code 5.
		var rpc struct{ Code int }
		if json.Unmarshal([]byte(status.body), &rpc) == nil && rpc.Code == 5 {
			return nil, nil, 0, unit, nil
		}
	}
	if err != nil {
		return nil, nil, 0, unit, err
	}
	total, err := strconv.ParseInt(cmp.Or(string(raw.Total), "0"), 10, 64)
	if err != nil || total < 0 || (summary && raw.Top == nil) || (!summary && len(raw.Flamegraph) == 0) {
		return nil, nil, 0, unit, &badResponseError{errors.New("invalid Parca profile response")}
	}
	var frames []profileFrame
	if raw.Top != nil {
		unit = cmp.Or(raw.Top.Unit, unit)
		for _, node := range raw.Top.List {
			self, err := strconv.ParseInt(cmp.Or(string(node.Flat), "0"), 10, 64)
			if err != nil || self < 0 {
				return nil, nil, 0, unit, &badResponseError{errors.New("invalid Parca profile frame")}
			}
			if self > 0 {
				frames = append(frames, profileFrame{cmp.Or(node.Meta.Function.Name, "[unknown]"), self})
			}
		}
	}
	return raw.Flamegraph, frames, total, unit, nil
}
