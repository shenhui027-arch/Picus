package telemetry

import (
	"bytes"
	"encoding/json"
	"errors"
	"slices"
	"strconv"
	"strings"
)

var openSearchLogDialect = esLogDialect{
	pitPath: "/_search/point_in_time",
	closePITBody: func(id string) any {
		return map[string][]string{"pit_id": {id}}
	},
	docField: "_doc",
	filterAnchor: func(body map[string]any, identity []any) {
		filters := append([]any{body["query"]}, identity...)
		body["query"] = map[string]any{"bool": map[string]any{"filter": filters}}
	},
	searchPage: searchOpenSearchPage,
	position: func(hit esSearchHit, next *esSearchHit) esLogPosition {
		pos := esLogPosition{SearchAfter: hit.Sort}
		if next == nil || sameESPosition(hit.Sort, next.Sort) {
			pos.TieKey = hit.tieKey()
		}
		return pos
	},
}

func (h esSearchHit) tieKey() string {
	return h.Index + "\x00" + h.ID
}

func sameESPosition(a, b []json.RawMessage) bool {
	return len(a) == 2 && len(b) == 2 && bytes.Equal(a[0], b[0]) && bytes.Equal(a[1], b[1])
}

func orderOpenSearchTies(hits []esSearchHit, pos esLogPosition, order string) []esSearchHit {
	compare := func(a, b string) int {
		if order == "desc" {
			return strings.Compare(b, a)
		}
		return strings.Compare(a, b)
	}
	for i := 0; i < len(hits); {
		j := i + 1
		for j < len(hits) && sameESPosition(hits[i].Sort, hits[j].Sort) {
			j++
		}
		if j > i+1 {
			slices.SortFunc(hits[i:j], func(a, b esSearchHit) int {
				return compare(a.tieKey(), b.tieKey())
			})
		}
		i = j
	}
	for pos.TieKey != "" && len(hits) > 0 && sameESPosition(hits[0].Sort, pos.SearchAfter) && compare(hits[0].tieKey(), pos.TieKey) <= 0 {
		hits = hits[1:]
	}
	return hits
}

// OpenSearch 2.19 has no _shard_doc. Inside a PIT, _doc is unique per shard,
// so only hits from different shards can tie. Order each such group locally
// by (index, id) without enabling fielddata on _id.
func searchOpenSearchPage(fetch esFetchHits, order string, limit int, pos esLogPosition) (esSearchResponse, error) {
	size := limit + 1
	after := pos.SearchAfter
	if pos.TieKey != "" {
		// Re-read the boundary group, including the anchor, in either direction.
		doc, err := strconv.ParseInt(string(pos.SearchAfter[1]), 10, 32)
		if err != nil {
			return esSearchResponse{}, &badResponseError{errors.New("invalid OpenSearch _doc sort value")}
		}
		if order == "asc" {
			doc--
		} else {
			doc++
		}
		after = []json.RawMessage{pos.SearchAfter[0], json.RawMessage(strconv.FormatInt(doc, 10))}
		size++
	}

	for {
		resp, err := fetch(size, after)
		if err != nil {
			return esSearchResponse{}, err
		}
		hits := orderOpenSearchTies(resp.Hits.Hits, pos, order)
		// A full response may end mid-group. Never page past unseen members.
		if len(resp.Hits.Hits) < size || len(hits) > limit && !sameESPosition(hits[limit-1].Sort, hits[len(hits)-1].Sort) {
			resp.Hits.Hits = hits[:min(len(hits), limit+1)]
			return resp, nil
		}
		// Grow only the extra rows geometrically, up to the default result window.
		const maxWindow = 10000
		if size >= maxWindow {
			return esSearchResponse{}, &badResponseError{errors.New("OpenSearch log tie exceeds result window")}
		}
		size = min(maxWindow, size+max(4, size-limit))
	}
}
