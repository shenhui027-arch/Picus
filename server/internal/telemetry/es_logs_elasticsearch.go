package telemetry

var elasticsearchLogDialect = esLogDialect{
	pitPath: "/_pit",
	closePITBody: func(id string) any {
		return map[string]string{"id": id}
	},
	docField: "_shard_doc",
	filterAnchor: func(body map[string]any, identity []any) {
		// An _index query can prune shards and renumber _shard_doc even inside
		// one PIT. Keep the same query as both neighbors when locating the anchor.
		body["post_filter"] = map[string]any{"bool": map[string]any{"filter": identity}}
	},
	searchPage: func(fetch esFetchHits, _ string, limit int, pos esLogPosition) (esSearchResponse, error) {
		return fetch(limit+1, pos.SearchAfter)
	},
	position: func(hit esSearchHit, _ *esSearchHit) esLogPosition {
		return esLogPosition{SearchAfter: hit.Sort}
	},
}
