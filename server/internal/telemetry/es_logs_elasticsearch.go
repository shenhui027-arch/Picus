package telemetry

var elasticsearchLogDialect = esLogDialect{
	pitPath: "/_pit",
	closePITBody: func(id string) any {
		return map[string]string{"id": id}
	},
	docField: "_shard_doc",
	searchPage: func(fetch esFetchHits, _ string, limit int, pos esLogPosition) (esSearchResponse, error) {
		return fetch(limit+1, pos.SearchAfter)
	},
	position: func(hit esSearchHit, _ *esSearchHit) esLogPosition {
		return esLogPosition{SearchAfter: hit.Sort}
	},
}
