package telemetry

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
)

// Only the PIT protocol and the ordering of hits inside a snapshot vary by engine.
type esLogDialect struct {
	pitPath      string
	closePITBody func(id string) any
	docField     string
	dateFormat   string
	filterAnchor func(body map[string]any, identity []any)
	searchPage   func(fetch esFetchHits, order string, limit int, pos esLogPosition) (esSearchResponse, error)
	// A context anchor has no lookahead hit, so its position must work in both directions.
	position func(hit esSearchHit, next *esSearchHit) esLogPosition
}

type esFetchHits func(size int, after []json.RawMessage) (esSearchResponse, error)

type esLogPosition struct {
	SearchAfter []json.RawMessage `json:"sa"`
	TieKey      string            `json:"tie,omitempty"`
}

func esDialectFor(engine string) *esLogDialect {
	if engine == "opensearch" {
		return &openSearchLogDialect
	}
	return &elasticsearchLogDialect
}

func (m *Module) openPIT(ctx context.Context, store esStoreResolved, indices []string) (string, *esShardsMeta, error) {
	path := "/" + escapeIndicesPath(indices) + store.dialect.pitPath + "?keep_alive=" + esPITKeepAlive
	var resp struct {
		ID     string        `json:"id"`
		PitID  string        `json:"pit_id"`
		Shards *esShardsMeta `json:"_shards"`
	}
	if _, _, err := m.esRequestJSON(ctx, store.component, http.MethodPost, path, nil, &resp); err != nil {
		return "", nil, err
	}
	pitID := cmp.Or(resp.ID, resp.PitID)
	if pitID == "" {
		return "", nil, &badResponseError{errors.New("cluster did not return a point-in-time id")}
	}
	// Only incomplete snapshots need a coverage marker on subsequent pages.
	if !resp.Shards.partial() {
		return pitID, nil, nil
	}
	resp.Shards.redactFailures(store.component.AuthHeader)
	return pitID, resp.Shards, nil
}

func (m *Module) closePIT(store esStoreResolved, pitID string) {
	if pitID == "" {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), esPITCloseTimeout)
	defer cancel()
	_, _, _ = m.esRequestJSON(ctx, store.component, http.MethodDelete, store.dialect.pitPath, store.dialect.closePITBody(pitID), nil)
}

type esHitOptions struct {
	anchor     *LogRecordRef
	lookahead  bool
	trackTotal bool
	scope      []string
}

func (m *Module) searchESHits(ctx context.Context, store esStoreResolved, pit *string, query map[string]any, order string, limit int, pos esLogPosition, opts esHitOptions) (esSearchResponse, error) {
	stamp := map[string]string{"order": order, "numeric_type": "date_nanos"}
	if format := store.dialect.dateFormat; format != "" {
		stamp["format"] = format
	}
	fields := esFieldsToFetch(store.cfg, nil)
	for _, path := range opts.scope {
		if !slices.Contains(fields, path) {
			fields = append(fields, path)
		}
	}
	body := map[string]any{
		"query":               query,
		"track_total_hits":    opts.trackTotal,
		"seq_no_primary_term": true,
		"fields":              fields,
		"sort": []any{
			map[string]any{store.cfg.EffectiveFields().Timestamp: stamp},
			map[string]any{store.dialect.docField: order},
		},
	}
	// Context reads still need mapped values for their anchor and neighbors,
	// but do not publish a query-wide total.
	var checks []string
	if opts.trackTotal {
		checks = opts.scope
		addESScopeChecks(body, checks)
	}
	if ref := opts.anchor; ref != nil {
		store.dialect.filterAnchor(body, []any{
			map[string]any{"term": map[string]any{"_index": ref.Index}},
			map[string]any{"term": map[string]any{"_id": ref.DocID}},
		})
	}
	fetch := func(size int, after []json.RawMessage) (esSearchResponse, error) {
		if len(after) > 0 {
			body["search_after"] = after
		}
		body["size"] = size
		body["pit"] = map[string]any{"id": *pit, "keep_alive": esPITKeepAlive}
		resp, err := m.esScopedSearch(ctx, store, "/_search", body, checks)
		if err != nil {
			return esSearchResponse{}, err
		}
		if resp.PitID != "" {
			*pit = resp.PitID
		}
		return resp, nil
	}
	if !opts.lookahead {
		return fetch(limit, pos.SearchAfter)
	}
	return store.dialect.searchPage(fetch, order, limit, pos)
}
