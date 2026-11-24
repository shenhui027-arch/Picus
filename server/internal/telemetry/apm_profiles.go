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
	match := "{" + profiles.ServiceLabel + "=" + strconv.Quote(service) + "}"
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
	httpapi.WriteJSON(w, http.StatusOK, map[string]any{
		"configured": true, "provider": profiles.Provider, "service": service, "profile_type": typ, "unit": unit,
		"window": apmWindow(tr), "has_data": total > 0, "total": total, "flamegraph": graph,
		"hotspots": frames[:min(limit, len(frames))],
	})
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
	err = m.requestJSON(ctx, store, http.MethodPost, store.URL+"/querier.v1.QuerierService/SelectMergeStacktraces", input, &raw)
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
	if total == 0 || !summary {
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
	return nil, frames, total, nil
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
