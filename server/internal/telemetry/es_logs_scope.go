package telemetry

import (
	"bytes"
	"cmp"
	"context"
	"maps"
	"net/http"

	"picus/internal/config"
)

// A term matches any member of an array. The public log row and the service
// and level breakdowns each represent one value per document. Check the same
// query (including records outside the current PIT page) without scripts.
func esScopeFields(cfg config.LogSourceConfig, f esQueryFilter, aggs map[string]any) []string {
	fields := cfg.EffectiveFields()
	// A full breakdown (including missing and omitted buckets) already
	// provides the counts needed to check its dimension.
	var paths []string
	if aggs["by_service"] == nil {
		paths = append(paths, fields.Service)
	}
	if aggs["timeline"] == nil {
		paths = append(paths, fields.Level)
	}
	if cmp.Or(f.Environment, cfg.Environment) != "" {
		paths = append(paths, fields.Environment)
		if cfg.Fields.Environment == "" {
			paths = append(paths, "deployment.environment")
		}
	}
	if f.Host != "" {
		paths = append(paths, fields.Host)
	}
	if f.TraceID != "" {
		paths = append(paths, fields.TraceID)
	}
	return paths
}

func addESScopeChecks(body map[string]any, fields []string) {
	if len(fields) == 0 {
		return
	}
	requested, _ := body["aggs"].(map[string]any)
	aggs := make(map[string]any, len(requested)+len(fields))
	maps.Copy(aggs, requested)
	for _, field := range fields {
		aggs["scope_"+field] = map[string]any{
			"filter": map[string]any{"exists": map[string]any{"field": field}},
			"aggs":   map[string]any{"values": map[string]any{"value_count": map[string]any{"field": field}}},
		}
	}
	body["aggs"] = aggs
}

func (m *Module) esScopedSearch(ctx context.Context, store esStoreResolved, path string, body map[string]any, fields []string) (esSearchResponse, error) {
	var resp esSearchResponse
	status, raw, err := m.esRequestJSON(ctx, store.component, http.MethodPost, path, body, &resp)
	// A field can be searchable but lack doc values. Keep the original
	// query, PIT and limits, and serve only rows verified on this page.
	if len(fields) > 0 && body["aggs"] != nil && status == http.StatusBadRequest {
		reason := bytes.ToLower(raw)
		if bytes.Contains(reason, []byte("fielddata")) || bytes.Contains(reason, []byte("doc_values")) || bytes.Contains(reason, []byte("doc values")) {
			delete(body, "aggs")
			_, _, err = m.esRequestJSON(ctx, store.component, http.MethodPost, path, body, &resp)
		}
	}
	if err != nil {
		return esSearchResponse{}, err
	}
	if track, _ := body["track_total_hits"].(bool); track && (resp.Hits.Total.Relation != "eq" || resp.Hits.Total.Value < int64(len(resp.Hits.Hits))) {
		resp.discardScope()
		return resp, nil
	}
	for _, field := range fields {
		check := resp.Aggregations["scope_"+field]
		// Missing fields do not participate in either count. A surplus
		// proves some matching document contributed multiple values.
		if check.DocCount == nil || check.Values.Value == nil || *check.DocCount < 0 ||
			*check.DocCount > resp.Hits.Total.Value || *check.DocCount != *check.Values.Value {
			resp.discardScope()
			break
		}
	}
	return resp, nil
}

func (resp *esSearchResponse) discardScope() {
	// Even a service name can disclose a record from another environment.
	resp.unverifiedScope = true
	resp.Aggregations = nil
}

// Indexed aliases can be absent from _source. Do not pick the first value of
// a mixed field, even when the matching term happened to be first.
func (h esSearchHit) singleValues(fields []string) bool {
	for _, field := range fields {
		value := h.fieldString(field)
		raw, _ := lookupField(h.Source, field)
		source, _ := raw.([]any)
		for _, values := range [][]any{source, h.Fields[field]} {
			for _, v := range values {
				if v != nil && esFieldString(v) != value {
					return false
				}
			}
		}
	}
	return true
}

func (c *LogCoverage) markPartial() {
	if c.Complete {
		c.Status, c.Complete = "partial", false
	}
}
