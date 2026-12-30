package telemetry

import (
	"cmp"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"picus/internal/config"
)

type fakeESDoc struct {
	Index    string
	ID       string
	ShardDoc int64
	TSNs     int64
	RawTS    string
	DateOnly bool // simulates a `date` (ms) index vs `date_nanos` index
	Source   map[string]any
	Indexed  map[string][]any // mapped paths that don't exist in _source
	GetSeqNo *int64           // real-time GET may be ahead of the indexed revision
}

func (d fakeESDoc) fieldString(name string) string {
	if values := d.Indexed[name]; len(values) > 0 {
		return fmt.Sprint(values[0])
	}
	if v, _ := lookupField(d.Source, name); v != nil {
		return fmt.Sprint(v)
	}
	return ""
}

// Model keyword doc values. Searches match any value, while terms count a
// distinct value once per document (even if the input repeats that value).
func (d fakeESDoc) fieldValues(name string) []string {
	switch name {
	case "_index":
		return []string{d.Index}
	case "_id":
		return []string{d.ID}
	}
	values, indexed := d.Indexed[name]
	if !indexed {
		v, _ := lookupField(d.Source, name)
		if list, ok := v.([]any); ok {
			values = list
		} else if v != nil {
			values = []any{v}
		}
	}
	var out []string
	for _, v := range values {
		if v != nil && !slices.Contains(out, fmt.Sprint(v)) {
			out = append(out, fmt.Sprint(v))
		}
	}
	return out
}

type fakeESCluster struct {
	*httptest.Server
	engine  string // "elasticsearch" or "opensearch"
	version string

	mu             sync.Mutex
	docs           []fakeESDoc
	pits           map[string][]fakeESDoc
	closedPITs     []string
	nextPIT        int
	requests       []string // "METHOD /path"
	writeAttempted bool

	forceStatus   int
	forceTimedOut bool
	forceDelay    time.Duration
	forceShards   *esShardsMeta
	openShards    esShardsMeta
	requireAuth   string
}

func newFakeESCluster(engine, version string, docs []fakeESDoc) *fakeESCluster {
	c := &fakeESCluster{
		engine:     engine,
		version:    version,
		docs:       slices.Clone(docs),
		pits:       map[string][]fakeESDoc{},
		openShards: esShardsMeta{Total: 2, Successful: 2},
	}
	c.Server = httptest.NewServer(http.HandlerFunc(c.serve))
	return c
}

func (c *fakeESCluster) addDoc(d fakeESDoc) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.docs = append(c.docs, d)
}

func (c *fakeESCluster) purgeDoc(index, id string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.docs = slices.DeleteFunc(c.docs, func(d fakeESDoc) bool {
		return d.Index == index && d.ID == id
	})
}

func (c *fakeESCluster) expireAllPITs() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.pits = map[string][]fakeESDoc{}
}

func (c *fakeESCluster) serve(w http.ResponseWriter, r *http.Request) {
	c.mu.Lock()
	c.requests = append(c.requests, r.Method+" "+r.URL.Path)
	forceStatus := c.forceStatus
	forceDelay := c.forceDelay
	requireAuth := c.requireAuth
	c.mu.Unlock()

	if forceDelay > 0 {
		select {
		case <-time.After(forceDelay):
		case <-r.Context().Done():
			return
		}
	}
	if requireAuth != "" && r.Header.Get("Authorization") != requireAuth {
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = io.WriteString(w, `{"error":"unauthorized"}`)
		return
	}
	if forceStatus != 0 {
		w.WriteHeader(forceStatus)
		_, _ = fmt.Fprintf(w, `{"error":"forced status %d"}`, forceStatus)
		return
	}

	w.Header().Set("Content-Type", "application/json")
	path := r.URL.Path

	// Cluster root GET /
	if r.Method == http.MethodGet && path == "/" {
		dist := "elasticsearch"
		tagline := "You Know, for Search"
		if c.engine == "opensearch" {
			dist = "opensearch"
			tagline = "The OpenSearch Project: https://opensearch.org/"
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"name":         "node-1",
			"cluster_name": "test-" + c.engine,
			"version":      map[string]any{"number": c.version, "distribution": dist},
			"tagline":      tagline,
		})
		return
	}

	// PIT create: ES = POST /{indices}/_pit, OpenSearch = POST /{indices}/_search/point_in_time
	if r.Method == http.MethodPost && (strings.HasSuffix(path, "/_pit") || strings.HasSuffix(path, "/_search/point_in_time")) {
		isOSPath := strings.HasSuffix(path, "/_search/point_in_time")
		if (c.engine == "opensearch") != isOSPath {
			w.WriteHeader(http.StatusBadRequest)
			_, _ = io.WriteString(w, `{"error":"wrong PIT endpoint for engine"}`)
			return
		}
		if r.URL.Query().Get("keep_alive") == "" {
			w.WriteHeader(http.StatusBadRequest)
			_, _ = io.WriteString(w, `{"error":"keep_alive required"}`)
			return
		}
		rawIdx := strings.TrimPrefix(path, "/")
		rawIdx = strings.TrimSuffix(rawIdx, "/_search/point_in_time")
		rawIdx = strings.TrimSuffix(rawIdx, "/_pit")
		patterns := strings.Split(rawIdx, ",")

		c.mu.Lock()
		c.nextPIT++
		pitID := fmt.Sprintf("pit-%s-%d", c.engine, c.nextPIT)
		var snap []fakeESDoc
		for _, d := range c.docs {
			if indexMatchesAllowlist(d.Index, patterns) {
				snap = append(snap, d)
			}
		}
		c.pits[pitID] = snap
		openShards := c.openShards
		c.mu.Unlock()

		if c.engine == "opensearch" {
			_ = json.NewEncoder(w).Encode(map[string]any{
				"pit_id":        pitID,
				"creation_time": time.Now().UnixMilli(),
				"_shards":       openShards,
			})
		} else {
			_ = json.NewEncoder(w).Encode(map[string]any{"id": pitID})
		}
		return
	}

	// PIT delete: ES = DELETE /_pit, OpenSearch = DELETE /_search/point_in_time
	if r.Method == http.MethodDelete && (path == "/_pit" || path == "/_search/point_in_time") {
		var body struct {
			ID    string   `json:"id"`
			PitID []string `json:"pit_id"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		ids := body.PitID
		if body.ID != "" {
			ids = append(ids, body.ID)
		}
		c.mu.Lock()
		for _, id := range ids {
			delete(c.pits, id)
			c.closedPITs = append(c.closedPITs, id)
		}
		c.mu.Unlock()
		_ = json.NewEncoder(w).Encode(map[string]any{"succeeded": true, "num_freed": len(ids)})
		return
	}

	// Direct document fetch: GET /{index}/_doc/{doc_id}
	if r.Method == http.MethodGet && strings.Contains(path, "/_doc/") {
		idxPart, idPart, _ := strings.Cut(strings.TrimPrefix(path, "/"), "/_doc/")
		index, _ := url.PathUnescape(idxPart)
		docID, _ := url.PathUnescape(idPart)
		c.mu.Lock()
		defer c.mu.Unlock()
		for _, d := range c.docs {
			if d.Index == index && d.ID == docID {
				_ = json.NewEncoder(w).Encode(map[string]any{
					"_index":        d.Index,
					"_id":           d.ID,
					"found":         true,
					"_source":       d.Source,
					"_seq_no":       d.GetSeqNo,
					"_primary_term": 1,
				})
				return
			}
		}
		w.WriteHeader(http.StatusNotFound)
		_ = json.NewEncoder(w).Encode(map[string]any{"_index": index, "_id": docID, "found": false})
		return
	}

	// Search: POST /_search or POST /{indices}/_search or GET /{indices}/_search
	if strings.HasSuffix(path, "/_search") && (r.Method == http.MethodPost || r.Method == http.MethodGet) {
		c.serveSearch(w, r)
		return
	}

	// Any other mutating method is flagged as a write violation.
	if r.Method != http.MethodGet {
		c.mu.Lock()
		c.writeAttempted = true
		c.mu.Unlock()
	}
	w.WriteHeader(http.StatusNotFound)
}

func (c *fakeESCluster) serveSearch(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Size int `json:"size"`
		Pit  *struct {
			ID        string `json:"id"`
			KeepAlive string `json:"keep_alive"`
		} `json:"pit"`
		Query            map[string]any    `json:"query"`
		PostFilter       map[string]any    `json:"post_filter"`
		Sort             []map[string]any  `json:"sort"`
		SearchAfter      []json.RawMessage `json:"search_after"`
		Aggs             map[string]any    `json:"aggs"`
		Fields           []string          `json:"fields"`
		Source           *bool             `json:"_source"`
		SeqNoPrimaryTerm bool              `json:"seq_no_primary_term"`
	}
	if r.Body != nil {
		dec := json.NewDecoder(r.Body)
		dec.UseNumber()
		_ = dec.Decode(&req)
	}

	c.mu.Lock()
	var pool []fakeESDoc
	var pitID string
	if req.Pit != nil && req.Pit.ID != "" {
		snap, ok := c.pits[req.Pit.ID]
		if !ok {
			c.mu.Unlock()
			w.WriteHeader(http.StatusNotFound)
			_, _ = io.WriteString(w, `{"error":{"type":"search_context_missing_exception","reason":"No search context found for id"}}`)
			return
		}
		pitID = req.Pit.ID
		pool = slices.Clone(snap)
	} else {
		rawIdx := strings.TrimPrefix(r.URL.Path, "/")
		rawIdx = strings.TrimSuffix(rawIdx, "/_search")
		patterns := strings.Split(rawIdx, ",")
		for _, d := range c.docs {
			if rawIdx == "" || indexMatchesAllowlist(d.Index, patterns) {
				pool = append(pool, d)
			}
		}
	}
	timedOut := c.forceTimedOut
	shards := esShardsMeta{Total: 3, Successful: 3}
	if c.forceShards != nil {
		shards = *c.forceShards
	}
	c.mu.Unlock()

	// Elasticsearch 8.19 can prune other indices before assigning PIT shard
	// ordinals. Model one shard per index here. A post_filter keeps the ordinals.
	if c.engine == "elasticsearch" && req.Pit != nil {
		q, _ := req.Query["bool"].(map[string]any)
		filters, _ := q["filter"].([]any)
		for _, raw := range filters {
			part, _ := raw.(map[string]any)
			term, _ := part["term"].(map[string]any)
			if _, scoped := term["_index"]; scoped {
				for i := range pool {
					pool[i].ShardDoc = int64(uint32(pool[i].ShardDoc))
				}
				break
			}
		}
	}
	var matched []fakeESDoc
	for _, d := range pool {
		if matchesFakeQuery(d, req.Query) && matchesFakeQuery(d, req.PostFilter) {
			matched = append(matched, d)
		}
	}

	// Elasticsearch returns a formatted timestamp when asked. OpenSearch 2.19
	// returns an integer and rejects the Elasticsearch sort format option.
	asc, formatted := false, false
	if len(req.Sort) > 0 {
		for _, v := range req.Sort[0] {
			if m, ok := v.(map[string]any); ok {
				asc = m["order"] == "asc"
				formatted = m["format"] == "strict_date_optional_time_nanos"
				if formatted != (c.engine == "elasticsearch") || m["numeric_type"] != "date_nanos" {
					http.Error(w, "wrong date sort for engine", http.StatusBadRequest)
					return
				}
			}
		}
	}

	slices.SortFunc(matched, func(a, b fakeESDoc) int {
		if asc {
			return cmp.Or(cmp.Compare(a.TSNs, b.TSNs), cmp.Compare(a.ShardDoc, b.ShardDoc))
		}
		return cmp.Or(cmp.Compare(b.TSNs, a.TSNs), cmp.Compare(b.ShardDoc, a.ShardDoc))
	})

	// search_after changes the page, not the hit count for the query.
	total := int64(len(matched))
	aggs := buildFakeAggs(matched, req.Aggs)
	if len(req.SearchAfter) >= 2 {
		var afterTS int64
		if formatted {
			var stamp time.Time
			if err := json.Unmarshal(req.SearchAfter[0], &stamp); err != nil {
				http.Error(w, "invalid date cursor", http.StatusBadRequest)
				return
			}
			afterTS = stamp.UnixNano()
		} else {
			afterTS, _ = strconv.ParseInt(string(req.SearchAfter[0]), 10, 64)
		}
		afterSD, _ := strconv.ParseInt(strings.TrimSpace(string(req.SearchAfter[1])), 10, 64)
		filtered := matched[:0]
		for _, d := range matched {
			var keep bool
			if asc {
				keep = d.TSNs > afterTS || (d.TSNs == afterTS && d.ShardDoc > afterSD)
			} else {
				keep = d.TSNs < afterTS || (d.TSNs == afterTS && d.ShardDoc < afterSD)
			}
			if keep {
				filtered = append(filtered, d)
			}
		}
		matched = filtered
	}

	page := matched
	if req.Size >= 0 && len(page) > req.Size {
		page = page[:req.Size]
	}

	hits := make([]map[string]any, 0, len(page))
	for _, d := range page {
		fields := make(map[string][]any)
		for _, path := range req.Fields {
			if values := d.Indexed[path]; len(values) > 0 {
				fields[path] = values
			} else if path == "@timestamp" {
				fields[path] = []any{d.RawTS}
			}
		}
		var stamp any = d.TSNs
		if formatted {
			stamp = time.Unix(0, d.TSNs).UTC()
		}
		hit := map[string]any{
			"_index": d.Index,
			"_id":    d.ID,
			"fields": fields,
			"sort":   []any{stamp, d.ShardDoc},
		}
		if req.Source == nil || *req.Source {
			hit["_source"] = d.Source
		}
		if req.SeqNoPrimaryTerm {
			hit["_seq_no"], hit["_primary_term"] = d.ShardDoc, 1
		}
		hits = append(hits, hit)
	}

	resp := map[string]any{
		"pit_id":    pitID,
		"timed_out": timedOut,
		"_shards":   shards,
		"hits": map[string]any{
			"total": map[string]any{"value": total, "relation": "eq"},
			"hits":  hits,
		},
	}
	if len(req.Aggs) > 0 {
		resp["aggregations"] = aggs
	}
	_ = json.NewEncoder(w).Encode(resp)
}

func matchesFakeQuery(d fakeESDoc, query map[string]any) bool {
	if len(query) == 0 {
		return true
	}
	boolMap, ok := query["bool"].(map[string]any)
	if !ok {
		return true
	}
	if filters, ok := boolMap["filter"].([]any); ok {
		for _, raw := range filters {
			clause, ok := raw.(map[string]any)
			if !ok {
				continue
			}
			if !matchesFakeClause(d, clause) {
				return false
			}
		}
	}
	if musts, ok := boolMap["must"].([]any); ok {
		for _, raw := range musts {
			clause, ok := raw.(map[string]any)
			if !ok {
				continue
			}
			if !matchesFakeClause(d, clause) {
				return false
			}
		}
	}
	if excluded, ok := boolMap["must_not"].([]any); ok {
		for _, raw := range excluded {
			if clause, ok := raw.(map[string]any); ok && matchesFakeClause(d, clause) {
				return false
			}
		}
	}
	if shoulds, ok := boolMap["should"].([]any); ok && len(shoulds) > 0 {
		anyMatch := false
		for _, raw := range shoulds {
			if clause, ok := raw.(map[string]any); ok && matchesFakeClause(d, clause) {
				anyMatch = true
				break
			}
		}
		if !anyMatch {
			return false
		}
	}
	return true
}

func matchesFakeClause(d fakeESDoc, clause map[string]any) bool {
	if exists, ok := clause["exists"].(map[string]any); ok {
		field, _ := exists["field"].(string)
		return len(d.fieldValues(field)) > 0
	}
	if rng, ok := clause["range"].(map[string]any); ok {
		for _, v := range rng {
			bounds, _ := v.(map[string]any)
			if gte, ok := bounds["gte"].(string); ok {
				if t, err := parseTimestampString(gte); err == nil && d.TSNs < t.UnixNano() {
					return false
				}
			}
			if lte, ok := bounds["lte"].(string); ok {
				if t, err := parseTimestampString(lte); err == nil && d.TSNs > t.UnixNano() {
					return false
				}
			}
		}
		return true
	}
	if term, ok := clause["term"].(map[string]any); ok {
		for field, val := range term {
			if !slices.Contains(d.fieldValues(field), fmt.Sprint(val)) {
				return false
			}
		}
		return true
	}
	if terms, ok := clause["terms"].(map[string]any); ok {
		for field, vals := range terms {
			got := d.fieldValues(field)
			arr, _ := vals.([]any)
			found := false
			for _, v := range arr {
				if slices.Contains(got, fmt.Sprint(v)) {
					found = true
					break
				}
			}
			if !found {
				return false
			}
		}
		return true
	}
	if mp, ok := clause["match_phrase"].(map[string]any); ok {
		for field, val := range mp {
			if !strings.Contains(strings.ToLower(d.fieldString(field)), strings.ToLower(fmt.Sprint(val))) {
				return false
			}
		}
		return true
	}
	if _, ok := clause["bool"]; ok {
		return matchesFakeQuery(d, clause)
	}
	return true
}

func buildFakeAggs(docs []fakeESDoc, aggs map[string]any) map[string]any {
	out := map[string]any{}
	for name, raw := range aggs {
		spec, _ := raw.(map[string]any)
		if filter, ok := spec["filter"].(map[string]any); ok {
			var filtered []fakeESDoc
			for _, d := range docs {
				if matchesFakeClause(d, filter) {
					filtered = append(filtered, d)
				}
			}
			result := buildFakeAggs(filtered, spec["aggs"].(map[string]any))
			result["doc_count"] = len(filtered)
			out[name] = result
		}
		if count, ok := spec["value_count"].(map[string]any); ok {
			var n int
			for _, d := range docs {
				n += len(d.fieldValues(count["field"].(string)))
			}
			out[name] = map[string]any{"value": n}
		}
		if terms, ok := spec["terms"].(map[string]any); ok {
			field, _ := terms["field"].(string)
			missing, _ := terms["missing"].(string)
			include, _ := terms["include"].([]any)
			exclude, _ := terms["exclude"].([]any)
			groups := map[string][]fakeESDoc{}
			for _, d := range docs {
				values := d.fieldValues(field)
				if len(values) == 0 && missing != "" {
					values = []string{missing}
				}
				for _, v := range values {
					if (include == nil || slices.Contains(include, any(v))) && !slices.Contains(exclude, any(v)) {
						groups[v] = append(groups[v], d)
					}
				}
			}
			buckets := make([]map[string]any, 0, len(groups))
			for k, subDocs := range groups {
				b := map[string]any{"key": k, "doc_count": int64(len(subDocs))}
				if sub, ok := spec["aggs"].(map[string]any); ok {
					for sn, sv := range buildFakeAggs(subDocs, sub) {
						b[sn] = sv
					}
				}
				buckets = append(buckets, b)
			}
			slices.SortFunc(buckets, func(a, b map[string]any) int {
				return cmp.Or(cmp.Compare(b["doc_count"].(int64), a["doc_count"].(int64)), cmp.Compare(a["key"].(string), b["key"].(string)))
			})
			var other int64
			if size, err := strconv.Atoi(fmt.Sprint(terms["size"])); err == nil && size < len(buckets) {
				for _, b := range buckets[size:] {
					other += b["doc_count"].(int64)
				}
				buckets = buckets[:size]
			}
			out[name] = map[string]any{"buckets": buckets, "sum_other_doc_count": other}
		}
		if hist, ok := spec["date_histogram"].(map[string]any); ok {
			if hist["fixed_interval"] == "60s" && hist["offset"] != nil {
				offset, _ := strconv.ParseInt(strings.TrimSuffix(hist["offset"].(string), "ms"), 10, 64)
				counts := map[int64]int{}
				for _, d := range docs {
					counts[(d.TSNs/1e6-offset)/60000*60000+offset]++
				}
				buckets := make([]map[string]any, 0, len(counts))
				for stamp, count := range counts {
					buckets = append(buckets, map[string]any{"key": stamp, "doc_count": count})
				}
				out[name] = map[string]any{"buckets": buckets}
				continue
			}
			bucketKey := (fixedNow.UnixMilli() / 60000) * 60000
			b := map[string]any{"key": bucketKey, "doc_count": int64(len(docs))}
			if sub, ok := spec["aggs"].(map[string]any); ok {
				for sn, sv := range buildFakeAggs(docs, sub) {
					b[sn] = sv
				}
			}
			out[name] = map[string]any{"buckets": []map[string]any{b}}
		}
	}
	return out
}

func newESTestModule(components ...config.Component) *Module {
	cfg := config.Config{Components: components}
	m := New(cfg, slog.New(slog.NewTextHandler(io.Discard, nil)))
	m.now = func() time.Time { return fixedNow }
	return m
}

func makeDoc(index, id string, shardDoc int64, ts time.Time, dateOnly bool, service, level, env, host, traceID, msg string) fakeESDoc {
	rawTS := ts.UTC().Format(time.RFC3339Nano)
	tsNs := ts.UnixNano()
	if dateOnly {
		ts = ts.Truncate(time.Millisecond)
		rawTS = ts.UTC().Format("2006-01-02T15:04:05.000Z")
		tsNs = ts.UnixNano()
	}
	src := map[string]any{
		"@timestamp": rawTS,
		"service":    map[string]any{"name": service},
		"log":        map[string]any{"level": level},
		"message":    msg,
	}
	if env != "" {
		src["service"].(map[string]any)["environment"] = env
	}
	if host != "" {
		src["host"] = map[string]any{"name": host}
	}
	if traceID != "" {
		src["trace"] = map[string]any{"id": traceID}
	}
	return fakeESDoc{Index: index, ID: id, ShardDoc: shardDoc, TSNs: tsNs, RawTS: rawTS, DateOnly: dateOnly, Source: src}
}

func TestESLogEnginesPITLifecycle(t *testing.T) {
	base := fixedNow.Add(-10 * time.Minute)
	docs := []fakeESDoc{
		makeDoc("logs-prod-2026.12.25", "d1", 1, base.Add(1*time.Second), false, "order-api", "info", "prod", "web-1", "", "msg 1"),
		makeDoc("logs-prod-2026.12.25", "d2", 2, base.Add(2*time.Second), false, "order-api", "error", "prod", "web-1", "", "msg 2"),
		makeDoc("logs-prod-2026.12.25", "d3", 3, base.Add(3*time.Second), false, "order-api", "warn", "prod", "web-1", "", "msg 3"),
	}

	for _, tc := range []struct {
		name, kind, version, wantCreate, wantDelete string
	}{
		{"ES 7.17", "elasticsearch", "7.17.24", "POST /logs-prod-*/_pit", "DELETE /_pit"},
		{"ES 8.19", "elasticsearch", "8.19.0", "POST /logs-prod-*/_pit", "DELETE /_pit"},
		{"OpenSearch 2.19", "opensearch", "2.19.0", "POST /logs-prod-*/_search/point_in_time", "DELETE /_search/point_in_time"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cluster := newFakeESCluster(tc.kind, tc.version, docs)
			defer cluster.Close()
			compName := "Elasticsearch"
			if tc.kind == "opensearch" {
				compName = "OpenSearch"
			}
			m := newESTestModule(config.Component{
				Name: compName, URL: cluster.URL, Label: tc.name,
				LogSource: &config.LogSourceConfig{Engine: tc.kind, Environment: "prod", Indices: []string{"logs-prod-*"}},
			})

			// Page 1 (limit=2): opens PIT, returns 2 rows + next_cursor, keeps PIT open.
			p1 := decode(t, call(m.logSearch, "/?source="+tc.kind+"&service=order-api&limit=2"+rangeQuery))
			if p1["status"] != "complete" || p1["total"] != float64(2) || p1["next_cursor"] == "" {
				t.Fatalf("page 1 = %v", p1)
			}
			// Page 2 (limit=2): reuses PIT, returns 1 row, next_cursor="", closes PIT.
			cursor := p1["next_cursor"].(string)
			p2 := decode(t, call(m.logSearch, "/?source="+tc.kind+"&service=order-api&limit=2&cursor="+url.QueryEscape(cursor)+rangeQuery))
			if p2["status"] != "complete" || p2["total"] != float64(1) || p2["next_cursor"] != "" {
				t.Fatalf("page 2 = %v", p2)
			}

			cluster.mu.Lock()
			reqs := slices.Clone(cluster.requests)
			closed := slices.Clone(cluster.closedPITs)
			wrote := cluster.writeAttempted
			cluster.mu.Unlock()
			if wrote {
				t.Fatal("unexpected write request against customer indices")
			}
			if !slices.Contains(reqs, tc.wantCreate) || !slices.Contains(reqs, tc.wantDelete) || len(closed) != 1 {
				t.Fatalf("requests=%v closedPITs=%v", reqs, closed)
			}
		})
	}
}

func TestESLogCursorBindsSnapshotAndSource(t *testing.T) {
	base := fixedNow.Add(-time.Minute)
	cluster := newFakeESCluster("opensearch", "2.19.0", []fakeESDoc{
		makeDoc("logs-test", "a", 1, base, false, "svc", "info", "prod", "", "", "one"),
		makeDoc("logs-test", "b", 2, base, false, "svc", "info", "prod", "", "", "two"),
	})
	defer cluster.Close()
	cluster.mu.Lock()
	cluster.openShards = esShardsMeta{Total: 2, Successful: 1, Failed: 1}
	cluster.mu.Unlock()
	comp := config.Component{Name: "OpenSearch", URL: cluster.URL, LogSource: &config.LogSourceConfig{Indices: []string{"logs-test"}}}
	m := newESTestModule(comp)
	const target = "/?source=opensearch&limit=1"
	first := decode(t, call(m.logSearch, target))
	if first["status"] != "partial_shards_failed" || first["next_cursor"] == "" {
		t.Fatalf("first page: %v", first)
	}
	next := target + "&cursor=" + url.QueryEscape(first["next_cursor"].(string))
	// A saved source may have new credentials at the very same endpoint.
	comp.Revision++
	m.source = config.Config{Components: []config.Component{comp}}.Component
	if rec := call(m.logSearch, next); rec.Code != http.StatusBadRequest || decode(t, rec)["code"] != "telemetry.invalid_cursor" {
		t.Fatalf("stale cursor: %d %s", rec.Code, rec.Body.String())
	}
	comp.Revision--
	m.source = config.Config{Components: []config.Component{comp}}.Component
	m.now = func() time.Time { return fixedNow.Add(20 * time.Second) }
	second := decode(t, call(m.logSearch, next))
	if second["status"] != "partial_shards_failed" || second["total"] != float64(1) || second["next_cursor"] != "" {
		t.Fatalf("next page: %v", second)
	}

	// A provider can include failure details even when its counters look complete.
	// Discarding the details from the cursor must not upgrade coverage to complete.
	var detailOnly esShardsMeta
	if err := json.Unmarshal([]byte(`{"total":1,"successful":1,"failures":[{"reason":{"reason":"provider detail"}}]}`), &detailOnly); err != nil {
		t.Fatal(err)
	}
	cluster.mu.Lock()
	cluster.openShards = detailOnly
	cluster.mu.Unlock()
	page := decode(t, call(m.logSearch, target))
	token, _ := page["next_cursor"].(string)
	cur, err := m.decodeESCursor(token)
	if err != nil || cur.PITShards == nil || len(cur.PITShards.Failures) != 0 {
		t.Fatalf("expected a partial marker without shard details: %v", err)
	}
	last := decode(t, call(m.logSearch, target+"&cursor="+url.QueryEscape(token)))
	if page["status"] != "partial_shards_failed" || last["status"] != page["status"] {
		t.Fatalf("coverage changed from %v to %v", page["status"], last["status"])
	}
}

func TestESLogCursorRecoversRevisionAfterSettingsFailure(t *testing.T) {
	stamp := fixedNow.Add(-time.Minute)
	cluster := newFakeESCluster("elasticsearch", "8.19.0", []fakeESDoc{
		makeDoc("logs-test", "a", 1, stamp, false, "svc", "info", "", "", "", "one"),
		makeDoc("logs-test", "b", 2, stamp, false, "svc", "info", "", "", "", "two"),
		makeDoc("logs-test", "c", 3, stamp, false, "svc", "info", "", "", "", "three"),
	})
	defer cluster.Close()
	var settings atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/logs-test/_settings/index.uuid" {
			if settings.Add(1) == 2 {
				w.WriteHeader(http.StatusServiceUnavailable)
				return
			}
			_, _ = io.WriteString(w, `{"logs-test":{"settings":{"index":{"uuid":"original"}}}}`)
			return
		}
		cluster.serve(w, r)
	}))
	defer server.Close()
	m := newESTestModule(config.Component{
		Name: "Elasticsearch", URL: server.URL,
		LogSource: &config.LogSourceConfig{Indices: []string{"logs-test"}},
	})
	cursor := ""
	for i, id := range []string{"a", "b", "c"} {
		page := decode(t, call(m.logSearch, "/?source=elasticsearch&order=asc&limit=1&cursor="+url.QueryEscape(cursor)+rangeQuery))
		items, _ := page["items"].([]any)
		cursor, _ = page["next_cursor"].(string)
		if page["status"] != "complete" || len(items) != 1 || (cursor == "") != (i == 2) {
			t.Fatalf("page %d: %v", i+1, page)
		}
		ref := items[0].(map[string]any)["record_ref"].(map[string]any)
		revision, _ := ref["revision"].(string)
		if ref["doc_id"] != id || (revision != "") != (i != 1) {
			t.Fatalf("page %d: unexpected record reference %v", i+1, ref)
		}
	}
}

func TestESLogMixedDateAndDateNanosPagination(t *testing.T) {
	base := time.Unix(1790001000, 123000000).UTC()
	docs := []fakeESDoc{
		// Same _id "shared-id" across two different indices (date + date_nanos) with identical timestamp!
		makeDoc("logs-prod-date", "shared-id", 10, base, true, "pay-api", "error", "prod", "h1", "", "date index shared id"),
		makeDoc("logs-prod-nanos", "shared-id", 11, base, false, "pay-api", "error", "prod", "h1", "", "nanos index shared id"),
		// 1 nanosecond apart in date_nanos index!
		makeDoc("logs-prod-nanos", "ns-1", 12, base.Add(1*time.Nanosecond), false, "pay-api", "info", "prod", "h1", "", "plus 1ns"),
		makeDoc("logs-prod-nanos", "ns-2", 13, base.Add(2*time.Nanosecond), false, "pay-api", "info", "prod", "h1", "", "plus 2ns"),
		// Identical nanosecond timestamp with distinct _shard_doc!
		makeDoc("logs-prod-nanos", "tie-a", 14, base.Add(2*time.Nanosecond), false, "pay-api", "warn", "prod", "h1", "", "plus 2ns tie a"),
		makeDoc("logs-prod-date", "ms-next", 15, base.Add(1*time.Millisecond), true, "pay-api", "info", "prod", "h1", "", "next ms"),
	}
	// The fixture is in ascending timestamp, then document position order.
	for _, tc := range []struct{ name, version string }{
		{"Elasticsearch", "7.17.28"}, {"Elasticsearch", "8.19.0"}, {"OpenSearch", "2.19.0"},
	} {
		for _, order := range []string{"asc", "desc"} {
			t.Run(tc.name+"-"+tc.version+"/"+order, func(t *testing.T) {
				engine := strings.ToLower(tc.name)
				cluster := newFakeESCluster(engine, tc.version, docs)
				defer cluster.Close()
				m := newESTestModule(config.Component{
					Name: tc.name, URL: cluster.URL,
					LogSource: &config.LogSourceConfig{Engine: engine, Environment: "prod", Indices: []string{"logs-prod-*"}},
				})
				want := slices.Clone(docs)
				if order == "desc" {
					slices.Reverse(want)
				}
				cursor := ""
				for i, doc := range want {
					target := "/?source=" + engine + "&service=pay-api&limit=1&order=" + order + rangeQuery + "&cursor=" + url.QueryEscape(cursor)
					body := decode(t, call(m.logSearch, target))
					rows, _ := body["items"].([]any)
					cursor, _ = body["next_cursor"].(string)
					if body["status"] != "complete" || len(rows) != 1 || (cursor == "") != (i == len(want)-1) {
						t.Fatalf("page %d: %v", i, body)
					}
					row := rows[0].(map[string]any)
					ref := row["record_ref"].(map[string]any)
					if ref["source"] != engine || ref["index"] != doc.Index || ref["doc_id"] != doc.ID || row["ns"] != strconv.FormatInt(doc.TSNs, 10) {
						t.Fatalf("page %d: got %v, want %s/%s at %d", i, row, doc.Index, doc.ID, doc.TSNs)
					}
					if i == 0 {
						cluster.addDoc(makeDoc("logs-prod-nanos", "late-arrival", 99, base.Add(500*time.Microsecond), false, "pay-api", "error", "prod", "h1", "", "late record"))
					}
				}
			})
		}
	}
}

func TestESLogEnvironmentIsolation(t *testing.T) {
	base := fixedNow.Add(-5 * time.Minute)
	prodCluster := newFakeESCluster("elasticsearch", "8.19.0", []fakeESDoc{
		makeDoc("logs-prod-2026", "p1", 1, base, false, "checkout", "error", "prod", "prod-1", "", "prod checkout error"),
	})
	defer prodCluster.Close()
	stagingCluster := newFakeESCluster("opensearch", "2.19.0", []fakeESDoc{
		makeDoc("logs-staging-2026", "s1", 1, base, false, "checkout", "error", "staging", "stg-1", "", "staging checkout error"),
	})
	defer stagingCluster.Close()

	m := newESTestModule(
		config.Component{
			Name: "Elasticsearch", URL: prodCluster.URL, Label: "es-prod",
			LogSource: &config.LogSourceConfig{Engine: "elasticsearch", Environment: "prod", Indices: []string{"logs-prod-*"}},
		},
		config.Component{
			Name: "OpenSearch", URL: stagingCluster.URL, Label: "os-staging",
			LogSource: &config.LogSourceConfig{Engine: "opensearch", Environment: "staging", Indices: []string{"logs-staging-*"}},
		},
	)

	// Auto-select routes prod -> Elasticsearch and staging -> OpenSearch without cross-env leakage.
	prodRes := decode(t, call(m.logSearch, "/?service=checkout&environment=prod"+rangeQuery))
	if prodRes["source_kind"] != "elasticsearch" || prodRes["total"] != float64(1) {
		t.Fatalf("prod query = %v", prodRes)
	}
	if prodRes["items"].([]any)[0].(map[string]any)["line"] != "prod checkout error" {
		t.Fatalf("wrong prod record: %v", prodRes)
	}

	stgRes := decode(t, call(m.logSearch, "/?service=checkout&environment=staging"+rangeQuery))
	if stgRes["source_kind"] != "opensearch" || stgRes["total"] != float64(1) {
		t.Fatalf("staging query = %v", stgRes)
	}
	if stgRes["items"].([]any)[0].(map[string]any)["line"] != "staging checkout error" {
		t.Fatalf("wrong staging record: %v", stgRes)
	}

	// Explicitly requesting staging against prod-bound Elasticsearch is rejected.
	mismatch := call(m.logSearch, "/?source=elasticsearch&service=checkout&environment=staging"+rangeQuery)
	if mismatch.Code != http.StatusBadRequest || decode(t, mismatch)["code"] != "telemetry.environment_mismatch" {
		t.Fatalf("cross-env request was not rejected: %d %s", mismatch.Code, mismatch.Body.String())
	}
}

func TestESLogPinnedEnvironmentBeforePagingAndAggregation(t *testing.T) {
	base := fixedNow.Add(-time.Minute)
	doc := func(id string, seq int64, level, env string) fakeESDoc {
		return makeDoc("logs-mixed", id, seq, base.Add(time.Duration(seq)*time.Second), false, "svc", level, env, "h1", "", id)
	}
	docs := []fakeESDoc{
		doc("dev", 6, "error", "dev"),
		doc("prod", 5, "info", "prod"),
		doc("conflict", 4, "error", "prod"),
		doc("missing", 3, "", ""),
		doc("otel-dev", 2, "error", ""),
		doc("otel-prod", 1, "INFO", ""),
	}
	docs[2].Source["deployment.environment"] = "dev"
	delete(docs[3].Source, "log")
	docs[4].Source["deployment.environment"] = "dev"
	docs[5].Source["deployment.environment"] = "prod"
	cluster := newFakeESCluster("elasticsearch", "8.19.0", docs)
	defer cluster.Close()
	m := newESTestModule(config.Component{
		Name: "Elasticsearch", URL: cluster.URL,
		LogSource: &config.LogSourceConfig{Engine: "elasticsearch", Environment: "prod", Indices: []string{"logs-mixed"}},
	})
	target := "/?source=elasticsearch&service=svc&environment=prod" + rangeQuery
	cursor := ""
	for i, want := range []string{"prod", "missing", "otel-prod"} {
		page := decode(t, call(m.logSearch, target+"&limit=1&cursor="+url.QueryEscape(cursor)))
		if page["hits_total"] != float64(3) || page["total"] != float64(1) {
			t.Fatalf("page %d: %v", i, page)
		}
		item := page["items"].([]any)[0].(map[string]any)
		cursor = page["next_cursor"].(string)
		if item["line"] != want || item["environment"] != "prod" || (cursor == "") != (i == 2) {
			t.Fatalf("expected %s on page %d: %v", want, i, page)
		}
	}

	var stats logStatsBody
	if err := json.Unmarshal(call(m.logStats, target).Body.Bytes(), &stats); err != nil {
		t.Fatal(err)
	}
	if stats.Total != 3 || len(stats.Services) != 1 || stats.Services[0].Count != 3 || len(stats.Points) != 1 ||
		!slices.Equal(stats.Levels, []statsLevel{{Level: "info", Count: 2}, {Level: "unknown", Count: 1}}) {
		t.Fatalf("stats: %+v", stats)
	}
	for _, counts := range []map[string]int64{stats.Services[0].Levels, stats.Points[0].Counts} {
		if len(counts) != 2 || counts["info"] != 2 || counts["unknown"] != 1 {
			t.Fatalf("unexpected level counts: %v", counts)
		}
	}
	volume := decode(t, call(m.logVolume, target))
	if volume["count"] != float64(3) || len(volume["items"].([]any)) != 2 {
		t.Fatalf("volume: %v", volume)
	}
	info := volume["items"].([]any)[0].(map[string]any)
	if pts := info["points"].([]any); info["level"] != "info" || len(pts) != 1 || pts[0].([]any)[1] != float64(2) {
		t.Fatalf("level counts split within same bucket: %v", info)
	}
	// A source binding also applies without an explicit environment on a direct record request.
	ref := "/?source=elasticsearch&index=logs-mixed&doc_id="
	if rec := call(m.logRecord, ref+"conflict"); rec.Code != http.StatusForbidden {
		t.Fatalf("conflicting record: %d %s", rec.Code, rec.Body.String())
	}
	ctx := decode(t, call(m.logContext, ref+"missing&before=1&after=1"))
	if ctx["available"] != true || ctx["before"].([]any)[0].(map[string]any)["line"] != "otel-prod" ||
		ctx["after"].([]any)[0].(map[string]any)["line"] != "prod" {
		t.Fatalf("context: %v", ctx)
	}

	// With no source binding, prod must be established by the document itself.
	m = newESTestModule(config.Component{
		Name: "Elasticsearch", URL: cluster.URL,
		LogSource: &config.LogSourceConfig{Engine: "elasticsearch", Indices: []string{"logs-mixed"}},
	})
	if page := decode(t, call(m.logSearch, target)); page["hits_total"] != float64(2) || page["total"] != float64(2) {
		t.Fatalf("unbound search: %v", page)
	}
	if got := decode(t, call(m.logStats, target)); got["total"] != float64(2) {
		t.Fatalf("unbound stats: %v", got)
	}
	for _, id := range []string{"missing", "conflict"} {
		if rec := call(m.logRecord, ref+id+"&environment=prod"); rec.Code != http.StatusForbidden {
			t.Fatalf("unbound %s: %d %s", id, rec.Code, rec.Body.String())
		}
	}
}

func TestESLogMultiValueScope(t *testing.T) {
	for _, engine := range []struct{ name, version, envField string }{
		{"Elasticsearch", "8.19.0", ""},
		{"OpenSearch", "2.19.0", "env.keyword"},
	} {
		t.Run(engine.name, func(t *testing.T) {
			kind := strings.ToLower(engine.name)
			doc := func(seq int64, name string, env ...any) fakeESDoc {
				d := makeDoc("logs-test", name, seq, fixedNow.Add(-time.Minute+time.Duration(seq)*time.Second), false, "api", "ERR", "", "", "", name)
				if engine.envField == "" {
					d.Source["service"].(map[string]any)["environment"] = env
				} else {
					d.Indexed = map[string][]any{engine.envField: env}
				}
				return d
			}
			cluster := newFakeESCluster(kind, engine.version, []fakeESDoc{
				doc(5, "single", "prod"), doc(4, "same", "prod", "prod"),
				doc(3, "empty", []any{}...), doc(2, "wrong", "dev"),
			})
			defer cluster.Close()
			cfg := &config.LogSourceConfig{Engine: kind, Indices: []string{"logs-test"}, Environment: "prod", Fields: config.LogFieldConfig{Environment: engine.envField}}
			m := newESTestModule(config.Component{Name: engine.name, URL: cluster.URL, LogSource: cfg})
			target := "/?source=" + kind + "&query=" + url.QueryEscape(`{app="api",env="prod"} | level="error"`) + rangeQuery
			want := float64(2)
			if engine.envField == "" {
				// A pinned implicit mapping can supply a missing environment.
				want++
			}
			page := decode(t, call(m.logQuery, target))
			stats := decode(t, call(m.logStats, target))
			if page["total"] != want || page["hits_total"] != want || page["status"] != "complete" ||
				stats["total"] != want || stats["status"] != "complete" ||
				stats["services"].([]any)[0].(map[string]any)["count"] != want {
				t.Fatalf("single-valued scope: page %v stats %v", page, stats)
			}
			// The mixed hit is outside the first page and its lookahead. A
			// second search with a keyword must still be scoped independently.
			cluster.addDoc(doc(1, "mixed", "dev", "prod"))
			first := decode(t, call(m.logSearch, target+"&limit=1"))
			if first["total"] != float64(1) || first["next_cursor"] == "" || first["hits_total"] != nil || first["status"] != "partial" {
				t.Fatalf("ambiguous later hit: %v", first)
			}
			last := decode(t, call(m.logSearch, target+"&cursor="+url.QueryEscape(first["next_cursor"].(string))))
			if last["total"] != want-1 || last["hits_total"] != nil || last["status"] != "partial" || last["next_cursor"] != "" {
				t.Fatalf("mixed hit was published or promoted to an exact count: %v", last)
			}
			for name, handler := range map[string]handlerFunc{
				"search": m.logSearch, "query": m.logQuery, "samples": m.logSamples,
				"stats": m.logStats, "volume": m.logVolume, "facets": m.logFacets, "labels": m.logLabels,
			} {
				body := decode(t, call(handler, target+"&keyword=mixed"))
				if body["status"] != "partial" || body["coverage"].(map[string]any)["complete"] != false || body["hits_total"] != nil || body["count"] != nil {
					t.Fatalf("%s unexpectedly verified an ambiguous scope: %v", name, body)
				}
				switch name {
				case "stats":
					if body["total"] != nil || len(body["services"].([]any))+len(body["levels"].([]any))+len(body["points"].([]any)) != 0 {
						t.Fatalf("unverified stats: %v", body)
					}
				case "facets", "labels":
					for _, item := range body["items"].([]any) {
						if len(item.(map[string]any)["values"].([]any)) != 0 {
							t.Fatalf("%s disclosed out-of-scope labels: %v", name, body)
						}
					}
				default:
					if body["total"] != float64(0) {
						t.Fatalf("%s exposed ambiguous rows: %v", name, body)
					}
				}
			}
			if narrowed := decode(t, call(m.logStats, target+"&keyword=single")); narrowed["status"] != "complete" || narrowed["total"] != float64(1) {
				t.Fatalf("original keyword lost: %v", narrowed)
			}
			for i, pair := range []struct{ field, value string }{{"service.name", "api"}, {"log.level", "ERR"}} {
				d := doc(int64(i+6), "array-"+pair.field, "prod")
				d.Source[pair.field] = []any{pair.value, "other"}
				cluster.addDoc(d)
				q := target + "&keyword=" + d.ID
				rows := decode(t, call(m.logSearch, q))
				stats := decode(t, call(m.logStats, q))
				if rows["total"] != float64(0) || rows["status"] != "partial" || stats["total"] != nil || stats["status"] != "partial" {
					t.Fatalf("mixed %s: rows %v stats %v", pair.field, rows, stats)
				}
			}
		})
	}
}

func TestESLogSeverityFacetsAndLabels(t *testing.T) {
	cluster := newFakeESCluster("elasticsearch", "8.19.0", nil)
	defer cluster.Close()
	m := newESTestModule(config.Component{Name: "Elasticsearch", URL: cluster.URL, LogSource: &config.LogSourceConfig{
		Indices: []string{"logs-test"},
	}})
	var seq int64
	add := func(service, level string) {
		seq++
		d := makeDoc("logs-test", fmt.Sprint(seq), seq, fixedNow.Add(-time.Minute), false, service, level, "", "", "", "event")
		if level == "" {
			delete(d.Source, "log")
		}
		cluster.addDoc(d)
	}
	add("api", "")
	add("api", "FATAL")
	for i := range 20 {
		for range 2 {
			add("api", fmt.Sprintf("custom-%03d", i))
		}
	}
	target := "/?source=elasticsearch&service=api" + rangeQuery
	check := func(query, status string) []facetValue {
		t.Helper()
		var resp struct {
			LogEvidence
			Items []facet
		}
		rec := call(m.logFacets, query)
		if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil || resp.Status != status ||
			resp.Coverage == nil || resp.Coverage.Complete != (status == "complete") || len(resp.Items) != 2 {
			t.Fatalf("facets, want %s: %s", status, rec.Body.String())
		}
		return resp.Items[1].Values
	}
	for _, status := range []string{"complete", "partial"} {
		if status == "partial" {
			add("api", "rare-custom")
		}
		values := check(target, status)
		if len(values) != 21 || values[20] != (facetValue{Value: "FATAL", Count: 1}) {
			t.Fatalf("raw selectable levels: %v", values)
		}
		hits := decode(t, call(m.logSearch, target+"&level="+url.QueryEscape(values[20].Value)))
		if hits["hits_total"] != float64(1) || hits["items"].([]any)[0].(map[string]any)["level"] != "fatal" {
			t.Fatalf("facet failed to select its source record: %v", hits)
		}
	}
	// Service-only truncation also makes the facet result partial.
	for i := range 21 {
		add(fmt.Sprintf("svc-%02d", i), "WARN")
	}
	check("/?source=elasticsearch&level=warn"+rangeQuery, "partial")
	for i := 20; i < 200; i++ {
		for range 2 {
			add("api", fmt.Sprintf("custom-%03d", i))
		}
	}
	labels := decode(t, call(m.logLabels, target+"&label=severity_text"))
	values := labels["items"].([]any)[0].(map[string]any)["values"].([]any)
	if len(values) != 200 || !slices.Contains(values, any("FATAL")) || labels["status"] != "partial" ||
		labels["coverage"].(map[string]any)["complete"] != false {
		t.Fatalf("capped level labels: %v", labels)
	}
}

func TestESLogScopeWithoutDocValues(t *testing.T) {
	cluster := newFakeESCluster("elasticsearch", "8.19.0", []fakeESDoc{
		makeDoc("logs-test", "1", 1, fixedNow.Add(-time.Minute), false, "api", "INFO", "prod", "", "", "ready"),
		makeDoc("logs-test", "2", 2, fixedNow.Add(-time.Minute), false, "other", "INFO", "prod", "", "", "outside"),
	})
	defer cluster.Close()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/_search") {
			raw, _ := io.ReadAll(r.Body)
			var request struct{ Aggs map[string]any }
			if json.Unmarshal(raw, &request) == nil && len(request.Aggs) != 0 {
				http.Error(w, `{"error":{"type":"illegal_argument_exception","reason":"fielddata is disabled"}}`, http.StatusBadRequest)
				return
			}
			r.Body = io.NopCloser(strings.NewReader(string(raw)))
		}
		cluster.serve(w, r)
	}))
	defer server.Close()
	m := newESTestModule(config.Component{Name: "Elasticsearch", URL: server.URL, LogSource: &config.LogSourceConfig{
		Indices: []string{"logs-test"}, Environment: "prod",
	}})
	target := "/?source=elasticsearch&service=api" + rangeQuery
	page := decode(t, call(m.logSearch, target))
	stats := decode(t, call(m.logStats, target))
	if page["status"] != "partial" || page["hits_total"] != nil || page["total"] != float64(1) ||
		page["items"].([]any)[0].(map[string]any)["line"] != "ready" || stats["status"] != "partial" ||
		stats["total"] != nil || len(stats["services"].([]any)) != 0 {
		t.Fatalf("unverifiable fields: page %v stats %v", page, stats)
	}
}

func TestESLogConfiguredFieldsOutsideSource(t *testing.T) {
	const traceID = "0123456789abcdef0123456789abcdef"
	fields := config.LogFieldConfig{
		Timestamp: "event.time", Environment: "env.keyword", Service: "app.raw",
		Level: "severity.keyword", Host: "node.keyword", TraceID: "trace.raw", Message: "text.raw",
	}
	doc := func(id string, seq int64, env, host string) fakeESDoc {
		stamp := fixedNow.Add(-time.Minute + time.Duration(seq)*time.Second + 123*time.Nanosecond)
		d := makeDoc("logs-mixed", id, seq, stamp, false, "", "", "", "", "", id)
		d.GetSeqNo = &seq
		d.Source = map[string]any{"text": id, "env": env, "opaque": true}
		d.Indexed = map[string][]any{
			fields.Timestamp: {d.TSNs}, fields.Environment: {env}, fields.Service: {"api"},
			fields.Level: {"ERR"}, fields.Host: {host}, fields.TraceID: {traceID}, fields.Message: {id},
		}
		return d
	}
	for _, engine := range []string{"Elasticsearch", "OpenSearch"} {
		t.Run(engine, func(t *testing.T) {
			kind := strings.ToLower(engine)
			docs := []fakeESDoc{
				doc("before", 1, "prod", "n1"), doc("other-host", 2, "prod", "n2"),
				doc("anchor", 3, "prod", "n1"), doc("wrong-env", 4, "dev", "n1"),
			}
			cluster := newFakeESCluster(kind, map[string]string{"elasticsearch": "8.19.0", "opensearch": "2.19.0"}[kind], docs)
			defer cluster.Close()
			m := newESTestModule(config.Component{
				Name: engine, URL: cluster.URL,
				LogSource: &config.LogSourceConfig{Engine: kind, Environment: "prod", Indices: []string{"logs-mixed"}, Fields: fields},
			})
			target := "/?source=" + kind + "&service=api&host=n1" + rangeQuery
			page := decode(t, call(m.logSearch, target))
			if page["hits_total"] != float64(2) || page["total"] != float64(2) {
				t.Fatalf("mapped hits: %v", page)
			}
			checkItem := func(item map[string]any, want fakeESDoc) {
				t.Helper()
				if item["line"] != want.ID || item["service"] != "api" || item["host"] != "n1" || item["level"] != "error" ||
					item["trace_id"] != traceID || item["environment"] != "prod" || item["timestamp"] != want.RawTS {
					t.Fatalf("mapped %s: %v", want.ID, item)
				}
			}
			checkItem(page["items"].([]any)[0].(map[string]any), docs[2])
			samples := decode(t, call(m.logSamples, target+"&order=peak&template_service=api&template_level=error"))
			if samples["total"] != float64(2) || samples["items"].([]any)[0].(map[string]any)["line"] != "before" {
				t.Fatalf("mapped samples: %v", samples)
			}
			ref := "/?source=" + kind + "&index=logs-mixed&doc_id="
			record := decode(t, call(m.logRecord, ref+"anchor&context=1"))
			if record["available"] != true {
				t.Fatalf("mapped record: %v", record)
			}
			checkItem(record["item"].(map[string]any), docs[2])
			original := record["document"].(map[string]any)
			if len(original) != 3 || original["text"] != "anchor" || original["env"] != "prod" || original["opaque"] != true {
				t.Fatalf("original document modified: %v", original)
			}
			before := record["context"].(map[string]any)["before"].([]any)
			if len(before) != 1 {
				t.Fatalf("mapped context: %v", record)
			}
			checkItem(before[0].(map[string]any), docs[0])

			mixed := doc("mixed", 5, "prod", "n1")
			mixed.Indexed[fields.Environment] = []any{"prod", "dev"}
			cluster.addDoc(mixed)
			missing := doc("missing", 6, "prod", "n1")
			delete(missing.Indexed, fields.Environment)
			cluster.addDoc(missing)
			for _, id := range []string{"wrong-env", "mixed", "missing"} {
				if rec := call(m.logRecord, ref+id); rec.Code != http.StatusForbidden {
					t.Fatalf("unverified environment %s: %d %s", id, rec.Code, rec.Body.String())
				}
			}
			stale := doc("stale", 7, "prod", "n1")
			*stale.GetSeqNo = stale.ShardDoc + 1
			cluster.addDoc(stale)
			unknown := doc("unknown", 8, "prod", "n1")
			unknown.GetSeqNo = nil
			cluster.addDoc(unknown)
			for _, id := range []string{"stale", "unknown"} {
				if rec := decode(t, call(m.logRecord, ref+id)); rec["available"] != false || rec["document"] != nil {
					t.Fatalf("unverified revision %s: %v", id, rec)
				}
			}
		})
	}
}

func TestESLogExpiredCursorAndDirectRecordFetch(t *testing.T) {
	base := fixedNow.Add(-5 * time.Minute)
	docs := []fakeESDoc{
		makeDoc(".ds-logs-prod-app-2026.12.25-000001", "doc-orig-1", 1, base.Add(2*time.Second), false, "order-api", "error", "prod", "web-1", "0123456789abcdef0123456789abcdef", "original evidence line"),
		makeDoc(".ds-logs-prod-app-2026.12.25-000001", "doc-orig-2", 2, base.Add(1*time.Second), false, "order-api", "info", "prod", "web-1", "", "second line"),
	}
	cluster := newFakeESCluster("elasticsearch", "8.19.0", docs)
	defer cluster.Close()

	m := newESTestModule(config.Component{
		Name: "Elasticsearch", URL: cluster.URL, Label: "es-prod",
		LogSource: &config.LogSourceConfig{Engine: "elasticsearch", Environment: "prod", Indices: []string{"logs-prod-*"}},
	})

	// Fetch page 1 with limit=1 to obtain cursor and record_ref.
	p1 := decode(t, call(m.logSearch, "/?source=elasticsearch&limit=1"+rangeQuery))
	cursor := p1["next_cursor"].(string)
	ref := p1["items"].([]any)[0].(map[string]any)["record_ref"].(map[string]any)
	index, docID := ref["index"].(string), ref["doc_id"].(string)

	// Expire PIT on server -> page 2 must report cursor_expired (HTTP 410).
	cluster.expireAllPITs()
	expiredRec := call(m.logSearch, "/?source=elasticsearch&limit=1&cursor="+url.QueryEscape(cursor)+rangeQuery)
	if expiredRec.Code != http.StatusGone || decode(t, expiredRec)["code"] != "telemetry.cursor_expired" {
		t.Fatalf("expired cursor response: %d %s", expiredRec.Code, expiredRec.Body.String())
	}

	// Original record MUST still be retrievable directly via GET /{index}/_doc/{doc_id} (no _search!).
	cluster.mu.Lock()
	beforeReqs := len(cluster.requests)
	cluster.mu.Unlock()

	recResp := decode(t, call(m.logRecord, "/?source=elasticsearch&index="+url.QueryEscape(index)+"&doc_id="+url.QueryEscape(docID)))
	if recResp["available"] != true || recResp["item"].(map[string]any)["line"] != "original evidence line" {
		t.Fatalf("record fetch after PIT expiry failed: %v", recResp)
	}
	cluster.mu.Lock()
	recordReqs := slices.Clone(cluster.requests[beforeReqs:])
	cluster.mu.Unlock()
	if len(recordReqs) != 1 || !strings.HasPrefix(recordReqs[0], "GET ") || !strings.Contains(recordReqs[0], "/_doc/") {
		t.Fatalf("record fetch must call direct GET /_doc only, got %v", recordReqs)
	}

	// Purge document -> MUST explicitly return available:false, reason:"record_unavailable" (never re-search!).
	cluster.purgeDoc(index, docID)
	cluster.mu.Lock()
	beforePurgeReqs := len(cluster.requests)
	cluster.mu.Unlock()
	purgedResp := decode(t, call(m.logRecord, "/?source=elasticsearch&index="+url.QueryEscape(index)+"&doc_id="+url.QueryEscape(docID)))
	if purgedResp["available"] != false || purgedResp["reason"] != "record_unavailable" {
		t.Fatalf("purged record response: %v", purgedResp)
	}
	cluster.mu.Lock()
	purgeReqs := slices.Clone(cluster.requests[beforePurgeReqs:])
	cluster.mu.Unlock()
	for _, rq := range purgeReqs {
		if strings.Contains(rq, "_search") {
			t.Fatalf("purged record must NEVER fall back to _search: %v", purgeReqs)
		}
	}

	// Disallowed index (system index or other env) must be blocked with 403.
	for _, forbiddenIdx := range []string{".security-7", "logs-staging-2026.12.25", "logs-prod-*"} {
		forbid := call(m.logRecord, "/?source=elasticsearch&index="+url.QueryEscape(forbiddenIdx)+"&doc_id=x")
		if forbid.Code != http.StatusForbidden || decode(t, forbid)["code"] != "telemetry.index_not_allowed" {
			t.Fatalf("disallowed index %q was not rejected: %d %s", forbiddenIdx, forbid.Code, forbid.Body.String())
		}
	}
}

func TestESLogRecordRevision(t *testing.T) {
	const index = ".ds-logs-prod-app-2026.12.25-000001"
	stamp := fixedNow.Add(-time.Minute)
	doc := func(id string, seq int64, ts time.Time, line string) fakeESDoc {
		d := makeDoc(index, id, seq, ts, false, "api", "info", "prod", "web-1", "", line)
		d.GetSeqNo = &seq // serveSearch uses ShardDoc as the indexed _seq_no.
		return d
	}
	original := doc("anchor", 0, stamp, "original evidence")
	before := doc("before", 1, stamp.Add(-time.Second), "previous line")
	updated := doc("anchor", 2, stamp, "replacement evidence")
	rewritten := doc("anchor", 2, stamp, "original evidence")
	for _, engine := range []string{"Elasticsearch", "OpenSearch"} {
		kind := strings.ToLower(engine)
		for _, tc := range []struct {
			name       string
			current    *fakeESDoc
			recreated  bool
			legacy     bool
			settings   int
			afterGET   bool
			wantReason string
		}{
			{name: "unchanged after PIT expiry", current: &original},
			{name: "same timestamp overwritten", current: &updated, wantReason: "record_changed"},
			{name: "same content rewritten", current: &rewritten, wantReason: "record_changed"},
			{name: "same name recreated", current: &original, recreated: true, wantReason: "record_changed"},
			{name: "purged", wantReason: "record_unavailable"},
			{name: "legacy reference", current: &updated, legacy: true, wantReason: "record_revision_missing"},
			{name: "settings forbidden", current: &original, settings: http.StatusForbidden, wantReason: "record_revision_missing"},
			{name: "settings unavailable", current: &original, settings: http.StatusNotFound, wantReason: "record_revision_missing"},
			{name: "overwritten between GET and context PIT", current: &original, afterGET: true, wantReason: "record_changed"},
		} {
			t.Run(engine+"/"+tc.name, func(t *testing.T) {
				cluster := newFakeESCluster(kind, map[string]string{"elasticsearch": "8.19.0", "opensearch": "2.19.0"}[kind], []fakeESDoc{original, before})
				defer cluster.Close()
				var saved, gotAnchor atomic.Bool
				server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					switch r.Method + " " + r.URL.Path {
					case "GET /logs-prod-*/_settings/index.uuid", "GET /" + index + "/_settings/index.uuid":
						if tc.settings != 0 {
							http.Error(w, http.StatusText(tc.settings), tc.settings)
							return
						}
						uuid := "N7cuZkdMSbS7rqFrwqV8LQ"
						if tc.recreated && saved.Load() {
							uuid = "H1CLbgOhTFy4ia0Bc1oXrg"
						}
						_, _ = fmt.Fprintf(w, `{%q:{"settings":{"index":{"uuid":%q}}}}`, index, uuid)
						return
					case "GET /" + index + "/_doc/anchor":
						gotAnchor.Store(true)
					case "POST /logs-prod-*/_pit", "POST /logs-prod-*/_search/point_in_time":
						if tc.afterGET && gotAnchor.Swap(false) {
							cluster.mu.Lock()
							cluster.docs[0] = updated
							cluster.mu.Unlock()
						}
					}
					cluster.serve(w, r)
				}))
				defer server.Close()
				m := newESTestModule(config.Component{
					Name: engine, URL: server.URL,
					LogSource: &config.LogSourceConfig{Engine: kind, Environment: "prod", Indices: []string{"logs-prod-*"}},
				})
				page := decode(t, call(m.logSearch, "/?source="+kind+"&environment=prod&limit=1"+rangeQuery))
				items, _ := page["items"].([]any)
				cursor, _ := page["next_cursor"].(string)
				if page["status"] != "complete" || len(items) != 1 || cursor == "" {
					t.Fatalf("expected a searchable first page: %v", page)
				}
				item := items[0].(map[string]any)
				ref, _ := item["record_ref"].(map[string]any)
				revision, _ := ref["revision"].(string)
				hasRevision := strings.TrimSpace(revision) != ""
				if item["line"] != "original evidence" || ref["source"] != kind || ref["environment"] != "prod" ||
					ref["index"] != index || ref["doc_id"] != "anchor" || hasRevision != (tc.settings == 0) {
					t.Fatalf("unexpected search evidence: %v", item)
				}
				saved.Store(true)
				cluster.expireAllPITs()
				if tc.current == nil {
					cluster.purgeDoc(index, "anchor")
				}
				if tc.legacy {
					revision = ""
				}
				q := url.Values{"revision": {revision}}
				for _, key := range []string{"source", "environment", "index", "doc_id"} {
					q.Set(key, ref[key].(string))
				}
				target := "/?" + q.Encode()
				for _, route := range []struct {
					name    string
					handler handlerFunc
					extra   string
				}{
					{"record", m.logRecord, ""},
					{"context", m.logContext, "&before=1&after=1"},
					{"record with context", m.logRecord, "&context=1"},
				} {
					if tc.afterGET && route.extra == "" {
						continue
					}
					if tc.current != nil {
						cluster.mu.Lock()
						cluster.docs[0] = *tc.current
						cluster.mu.Unlock()
					}
					rec := call(route.handler, target+route.extra)
					got := decode(t, rec)
					if rec.Code != http.StatusOK || got["available"] != (tc.wantReason == "") {
						t.Fatalf("%s: status %d, body %v", route.name, rec.Code, got)
					}
					if tc.wantReason != "" {
						if got["reason"] != tc.wantReason || got["document"] != nil || got["item"] != nil || got["anchor"] != nil ||
							got["context"] != nil || strings.Contains(rec.Body.String(), "replacement evidence") || strings.Contains(rec.Body.String(), "previous line") {
							t.Fatalf("%s: expected only an unavailable reference (%s), got %v", route.name, tc.wantReason, got)
						}
						continue
					}
					if route.name != "context" {
						document, _ := got["document"].(map[string]any)
						if document["message"] != "original evidence" {
							t.Fatalf("%s: missing original document: %v", route.name, got)
						}
					}
					if got["record_ref"].(map[string]any)["revision"] != revision {
						t.Fatalf("%s: lost verified revision", route.name)
					}
					if route.extra != "" {
						ctx := got
						if route.name != "context" {
							ctx, _ = got["context"].(map[string]any)
						}
						anchor, _ := ctx["anchor"].(map[string]any)
						lines, _ := ctx["before"].([]any)
						if anchor["line"] != "original evidence" || len(lines) != 1 || lines[0].(map[string]any)["line"] != "previous line" {
							t.Fatalf("%s: missing original context: %v", route.name, got)
						}
						neighbor := lines[0].(map[string]any)["record_ref"].(map[string]any)
						if v, _ := neighbor["revision"].(string); v == "" || v == revision {
							t.Fatalf("%s: neighbor must carry its own revision", route.name)
						}
					}
				}
			})
		}
	}
}

func TestESLogExplicitCoverageAndErrors(t *testing.T) {
	base := fixedNow.Add(-5 * time.Minute)
	cluster := newFakeESCluster("elasticsearch", "8.19.0", []fakeESDoc{
		makeDoc("logs-prod-2026", "d1", 1, base, false, "order-api", "info", "prod", "h1", "", "ok line"),
	})
	defer cluster.Close()

	m := newESTestModule(config.Component{
		Name: "Elasticsearch", URL: cluster.URL, Label: "es-prod",
		LogSource: &config.LogSourceConfig{Engine: "elasticsearch", Environment: "prod", Indices: []string{"logs-prod-*"}},
	})

	// 1. Verified complete zero hits.
	zero := decode(t, call(m.logSearch, "/?source=elasticsearch&service=nonexistent"+rangeQuery))
	cov := zero["coverage"].(map[string]any)
	if zero["total"] != float64(0) || zero["status"] != "complete" || cov["complete"] != true || cov["shards_failed"] != float64(0) {
		t.Fatalf("complete zero hits = %v", zero)
	}

	// 2. Partial shard failure.
	cluster.mu.Lock()
	cluster.forceShards = &esShardsMeta{
		Total: 5, Successful: 3, Failed: 2,
		Failures: []struct {
			Shard  int    `json:"shard"`
			Index  string `json:"index"`
			Node   string `json:"node"`
			Reason struct {
				Type   string `json:"type"`
				Reason string `json:"reason"`
			} `json:"reason"`
		}{{Shard: 4, Index: "logs-prod-2026", Node: "node-2", Reason: struct {
			Type   string `json:"type"`
			Reason string `json:"reason"`
		}{Type: "shard_not_available", Reason: "node left"}}},
	}
	cluster.mu.Unlock()
	partial := decode(t, call(m.logSearch, "/?source=elasticsearch&service=order-api"+rangeQuery))
	pCov := partial["coverage"].(map[string]any)
	if partial["status"] != "partial_shards_failed" || pCov["complete"] != false ||
		pCov["shards_total"] != float64(5) || pCov["shards_failed"] != float64(2) || len(pCov["shard_errors"].([]any)) != 1 {
		t.Fatalf("partial shard failure = %v", partial)
	}

	// 3. Backend timed_out: true (never conflated with complete zero hits).
	cluster.mu.Lock()
	cluster.forceShards = nil
	cluster.forceTimedOut = true
	cluster.mu.Unlock()
	timedOut := decode(t, call(m.logSearch, "/?source=elasticsearch&service=nonexistent"+rangeQuery))
	if timedOut["status"] != "timeout" || timedOut["coverage"].(map[string]any)["complete"] != false || timedOut["coverage"].(map[string]any)["timed_out"] != true {
		t.Fatalf("backend timed_out = %v", timedOut)
	}

	// 4. HTTP 403 forbidden.
	cluster.mu.Lock()
	cluster.forceTimedOut = false
	cluster.forceStatus = http.StatusForbidden
	cluster.mu.Unlock()
	forbidRec := call(m.logSearch, "/?source=elasticsearch&service=order-api"+rangeQuery)
	forbidBody := decode(t, forbidRec)
	if forbidRec.Code != http.StatusForbidden || forbidBody["status"] != "forbidden" || forbidBody["coverage"].(map[string]any)["complete"] != false {
		t.Fatalf("forbidden response = %d %v", forbidRec.Code, forbidBody)
	}

	// 5. Upstream request and gateway timeouts, then a local deadline.
	for _, code := range []int{http.StatusRequestTimeout, http.StatusGatewayTimeout} {
		cluster.mu.Lock()
		cluster.forceStatus = code
		cluster.mu.Unlock()
		rec := call(m.logSearch, "/?source=elasticsearch&service=order-api"+rangeQuery)
		body := decode(t, rec)
		if rec.Code != http.StatusGatewayTimeout || body["status"] != "timeout" || body["coverage"].(map[string]any)["timed_out"] != true {
			t.Errorf("timeout from HTTP %d = %d %v", code, rec.Code, body)
		}
	}
	cluster.mu.Lock()
	cluster.forceStatus = 0
	cluster.forceDelay = 300 * time.Millisecond
	cluster.mu.Unlock()
	m.timeout = 50 * time.Millisecond
	toRec := call(m.logSearch, "/?source=elasticsearch&service=order-api"+rangeQuery)
	toBody := decode(t, toRec)
	if toRec.Code != http.StatusGatewayTimeout || toBody["status"] != "timeout" || toBody["coverage"].(map[string]any)["timed_out"] != true {
		t.Fatalf("timeout response = %d %v", toRec.Code, toBody)
	}
}

func TestESLogIncompleteSearchCannotAdvanceSnapshot(t *testing.T) {
	const rows = `"hits":{"hits":[{"_index":"logs-1","_id":"a","sort":[1790001000123000001,1]},{"_index":"logs-1","_id":"b","sort":[1790001000123000002,2]}]}`
	for _, tc := range []struct {
		name, response, status string
	}{
		{"shard failure", `{"_shards":{"total":2,"successful":1,"failed":1},` + rows + `}`, "partial_shards_failed"},
		{"timeout", `{"timed_out":true,"_shards":{"total":1,"successful":1},` + rows + `}`, "timeout"},
		{"unaccounted shard", `{"_shards":{"total":2,"successful":1,"failed":0},"hits":{"hits":[]}}`, "partial_shards_failed"},
		{"missing coverage", `{"hits":{"hits":[]}}`, "unreachable"},
		{"missing sort", `{"_shards":{"total":2,"successful":2},"hits":{"hits":[{"_index":"logs-1","_id":"a"},{"_index":"logs-1","_id":"b"}]}}`, "unreachable"},
		{"invalid tie breaker", `{"_shards":{"total":2,"successful":2},` + strings.Replace(rows, ",1]", `,"bad"]`, 1) + `}`, "unreachable"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var closed atomic.Bool
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.Method + " " + r.URL.Path {
				case "POST /logs-*/_pit":
					_, _ = io.WriteString(w, `{"id":"snapshot"}`)
				case "POST /_search":
					_, _ = io.WriteString(w, tc.response)
				case "DELETE /_pit":
					closed.Store(true)
				default:
					http.NotFound(w, r)
				}
			}))
			defer server.Close()
			m := newESTestModule(config.Component{Name: "Elasticsearch", URL: server.URL, LogSource: &config.LogSourceConfig{Indices: []string{"logs-*"}}})
			page := decode(t, call(m.logSearch, "/?source=elasticsearch&limit=1"+rangeQuery))
			cursor, _ := page["next_cursor"].(string)
			if page["status"] != tc.status || page["coverage"].(map[string]any)["complete"] != false || cursor != "" || !closed.Load() {
				t.Fatalf("status=%v coverage=%v cursor present=%t closed=%t", page["status"], page["coverage"], cursor != "", closed.Load())
			}
		})
	}
}

func TestESLogAmbiguousContextAnchor(t *testing.T) {
	for _, tc := range []struct{ name, version, serviceField string }{
		{"Elasticsearch", "8.19.0", ""},
		{"OpenSearch", "2.19.0", "app.keyword"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			kind := strings.ToLower(tc.name)
			doc := func(id string, seq int64, mixed bool) fakeESDoc {
				d := makeDoc("logs-test", id, seq, fixedNow.Add(-time.Minute+time.Duration(seq)*time.Second), false, "api", "INFO", "prod", "n1", "", id)
				values := []any{"api"}
				if mixed {
					values = append(values, "other")
				}
				if tc.serviceField == "" {
					d.Source["service"].(map[string]any)["name"] = values
				} else {
					d.GetSeqNo = &seq
					d.Indexed = map[string][]any{tc.serviceField: values}
				}
				return d
			}
			cluster := newFakeESCluster(kind, tc.version, []fakeESDoc{doc("safe", 1, false), doc("mixed", 2, true), doc("later", 3, false)})
			defer cluster.Close()
			m := newESTestModule(config.Component{Name: tc.name, URL: cluster.URL, LogSource: &config.LogSourceConfig{
				Engine: kind, Indices: []string{"logs-test"}, Environment: "prod", Fields: config.LogFieldConfig{Service: tc.serviceField},
			}})
			target := "/?source=" + kind + "&index=logs-test&doc_id="
			raw := decode(t, call(m.logRecord, target+"mixed&context=1"))
			if raw["available"] != true || raw["document"].(map[string]any)["message"] != "mixed" ||
				raw["item"] != nil || raw["context"] != nil || raw["status"] != "partial" || raw["coverage"].(map[string]any)["complete"] != false {
				t.Fatalf("mixed source promoted to one service: %v", raw)
			}
			blocked := decode(t, call(m.logContext, target+"mixed"))
			if blocked["available"] != false || blocked["status"] != "partial" || blocked["anchor"] != nil || blocked["before"] != nil || blocked["after"] != nil {
				t.Fatalf("mixed anchor returned neighbors: %v", blocked)
			}
			neighbors := decode(t, call(m.logContext, target+"safe&after=2"))
			after := neighbors["after"].([]any)
			if neighbors["status"] != "partial" || len(after) != 1 || after[0].(map[string]any)["line"] != "later" {
				t.Fatalf("mixed neighbor used: %v", neighbors)
			}
			// The realtime GET and PIT can observe different versions.
			store, err := m.resolveESStore(kind, "prod")
			if err != nil {
				t.Fatal(err)
			}
			record, err := m.fetchESRecord(t.Context(), store, "logs-test", "safe", "prod")
			if err != nil || record.Item == nil {
				t.Fatalf("initial anchor: %+v, %v", record, err)
			}
			cluster.purgeDoc("logs-test", "safe")
			cluster.addDoc(doc("safe", 1, true))
			got, err := m.fetchESContext(t.Context(), store, *record.Item, 2, 2, 60)
			if err != nil || got.Coverage.Complete || got.Coverage.Status != "partial" || len(got.Before)+len(got.SameTime)+len(got.After) != 0 {
				t.Fatalf("unverified PIT anchor: %+v, %v", got, err)
			}
		})
	}
}

func TestESLogInlineContextCarriesPartialCoverage(t *testing.T) {
	cluster := newFakeESCluster("opensearch", "2.19.0", []fakeESDoc{
		makeDoc("logs-1", "a", 1, fixedNow.Add(-time.Minute), false, "api", "info", "", "", "", "anchor"),
	})
	defer cluster.Close()
	const partial = `{"total":2,"successful":1,"failed":1,"failures":[{"reason":{"reason":"backend: Bearer synthetic-token"}}]}`
	if err := json.Unmarshal([]byte(partial), &cluster.openShards); err != nil {
		t.Fatal(err)
	}
	m := newESTestModule(config.Component{
		Name: "OpenSearch", URL: cluster.URL, AuthHeader: "Bearer synthetic-token",
		LogSource: &config.LogSourceConfig{Indices: []string{"logs-*"}},
	})
	record := decode(t, call(m.logRecord, "/?source=opensearch&index=logs-1&doc_id=a&context=1"))
	coverage := record["coverage"].(map[string]any)
	if record["available"] != true || record["status"] != "partial_shards_failed" || coverage["complete"] != false || coverage["shards_failed"] != float64(1) {
		t.Fatalf("record must not hide incomplete neighbors: %v", record)
	}
	if problems, _ := coverage["shard_errors"].([]any); len(problems) != 1 || strings.Contains(fmt.Sprint(record), "synthetic-token") {
		t.Fatal("PIT failure must be reported once with redacted details")
	}
}

func TestESLogContextLinesAndSecurity(t *testing.T) {
	base := fixedNow.Add(-5 * time.Minute)
	docs := []fakeESDoc{
		makeDoc("logs-prod-2026", "b2", 1, base.Add(-2*time.Second), false, "order-api", "info", "prod", "web-1", "", "before 2"),
		makeDoc("logs-prod-2026", "b1", 2, base.Add(-1*time.Second), false, "order-api", "warn", "prod", "web-1", "", "before 1"),
		makeDoc("logs-prod-2026", "anchor", 3, base, false, "order-api", "error", "prod", "web-1", "", "anchor boom"),
		makeDoc("logs-prod-2026", "a1", 4, base.Add(1*time.Second), false, "order-api", "info", "prod", "web-1", "", "after 1"),
		makeDoc("logs-prod-2026", "other-host", 5, base.Add(500*time.Millisecond), false, "order-api", "info", "prod", "web-2", "", "other host line"),
	}
	cluster := newFakeESCluster("elasticsearch", "8.19.0", docs)
	cluster.requireAuth = "ApiKey " + base64.StdEncoding.EncodeToString([]byte("id123:secret456"))
	defer cluster.Close()

	m := newESTestModule(config.Component{
		Name: "Elasticsearch", URL: cluster.URL, Label: "es-prod", AuthHeader: cluster.requireAuth,
		LogSource: &config.LogSourceConfig{Engine: "elasticsearch", Environment: "prod", Indices: []string{"logs-prod-*"}},
	})

	ctxResp := decode(t, call(m.logContext, "/?source=elasticsearch&index=logs-prod-2026&doc_id=anchor&before=2&after=2&window_seconds=30"))
	before := ctxResp["before"].([]any)
	after := ctxResp["after"].([]any)
	if ctxResp["available"] != true || len(before) != 2 || len(after) != 1 {
		t.Fatalf("context = %v", ctxResp)
	}
	if before[0].(map[string]any)["line"] != "before 2" || before[1].(map[string]any)["line"] != "before 1" || after[0].(map[string]any)["line"] != "after 1" {
		t.Fatalf("context lines wrong order or leaked other host: before=%v after=%v", before, after)
	}

	// Raw DSL parameter must be rejected.
	dslRec := call(m.logSearch, "/?source=elasticsearch&dsl="+url.QueryEscape(`{"query":{"match_all":{}}}`)+rangeQuery)
	if dslRec.Code != http.StatusBadRequest || decode(t, dslRec)["code"] != "telemetry.raw_dsl_forbidden" {
		t.Fatalf("raw DSL not rejected: %d %s", dslRec.Code, dslRec.Body.String())
	}

	// Tampered cursor must be rejected.
	badCur := call(m.logSearch, "/?source=elasticsearch&cursor=tampered.sig"+rangeQuery)
	if badCur.Code != http.StatusBadRequest || decode(t, badCur)["code"] != "telemetry.invalid_cursor" {
		t.Fatalf("tampered cursor not rejected: %d %s", badCur.Code, badCur.Body.String())
	}
}

func TestESLogContextSeparatesSameTimeAcrossIndices(t *testing.T) {
	base := time.Unix(1790001000, 123000000).UTC()
	doc := func(index, id string, shard int64, offset time.Duration) fakeESDoc {
		if index == "logs-nanos" {
			shard += 1 << 32
		}
		return makeDoc(index, id, shard, base.Add(offset), index == "logs-date", "svc", "info", "prod", "h1", "", index+"/"+id)
	}
	docs := []fakeESDoc{
		doc("logs-nanos", "before", 8, -time.Nanosecond),
		doc("logs-date", "shared", 1, 0),
		doc("logs-nanos", "shared", 1, 0),
		doc("logs-nanos", "peer", 3, 0),
		doc("logs-nanos", "after", 9, time.Nanosecond),
	}
	// A date index can retain extra digits in _source that it did not index.
	docs[1].Source["@timestamp"] = base.Add(500 * time.Microsecond).Format(time.RFC3339Nano)
	cluster := newFakeESCluster("elasticsearch", "8.19.0", docs)
	defer cluster.Close()
	m := newESTestModule(config.Component{
		Name: "Elasticsearch", URL: cluster.URL,
		LogSource: &config.LogSourceConfig{Engine: "elasticsearch", Environment: "prod", Indices: []string{"logs-*"}},
	})
	lines := func(v any) []string {
		t.Helper()
		raw, ok := v.([]any)
		if !ok {
			t.Fatalf("expected a log array, got %v", v)
		}
		var out []string
		for _, item := range raw {
			out = append(out, item.(map[string]any)["line"].(string))
		}
		return out
	}
	const ref = "/?source=elasticsearch&index=logs-nanos&doc_id=shared"
	peers := []string{"logs-date/shared", "logs-nanos/peer"}
	ctx := decode(t, call(m.logContext, ref+"&before=2&after=2"))
	if ctx["status"] != "complete" || !slices.Equal(lines(ctx["before"]), []string{"logs-nanos/before"}) ||
		!slices.Equal(lines(ctx["same_time"]), peers) || !slices.Equal(lines(ctx["after"]), []string{"logs-nanos/after"}) ||
		ctx["same_time_truncated"] == true {
		t.Fatalf("unexpected context around shared ID: %v", ctx)
	}
	cluster.addDoc(doc("logs-date", "earlier-peer", 0, 0))
	cluster.addDoc(doc("logs-nanos", "later-peer", 4, 0))
	rec := decode(t, call(m.logRecord, ref+"&context=1"))
	bounded := rec["context"].(map[string]any)
	if bounded["same_time_truncated"] != true || !slices.Equal(lines(bounded["same_time"]), peers) ||
		len(lines(bounded["before"])) != 0 || len(lines(bounded["after"])) != 0 {
		t.Fatalf("unexpected limited context: %v", rec)
	}
	cluster.mu.Lock()
	defer cluster.mu.Unlock()
	if cluster.nextPIT != 2 || len(cluster.closedPITs) != 2 || len(cluster.pits) != 0 {
		t.Fatalf("each context should use and close one PIT: opened=%d closed=%v", cluster.nextPIT, cluster.closedPITs)
	}
}

func TestESLogPeakAndCoincidentSamples(t *testing.T) {
	stamp := fixedNow.Add(-4 * time.Minute)
	const msg = "database timeout"
	cluster := newFakeESCluster("elasticsearch", "8.19.0", []fakeESDoc{
		makeDoc("logs-test", "early", 1, stamp.Add(-time.Minute), false, "gateway", "info", "", "", "", "ready"),
		makeDoc("logs-test", "a", 2, stamp, false, "svc-a", "error", "", "", "", msg),
		makeDoc("logs-test", "b", 3, stamp, false, "svc-b", "error", "", "", "", msg),
		makeDoc("logs-test", "c1", 4, stamp, false, "svc-c", "error", "", "", "", msg),
		makeDoc("logs-test", "c2", 5, stamp, false, "svc-c", "error", "", "", "", msg),
	})
	defer cluster.Close()
	m := newESTestModule(config.Component{
		Name: "Elasticsearch", URL: cluster.URL,
		LogSource: &config.LogSourceConfig{Indices: []string{"logs-test"}},
	})
	target := "/?source=elasticsearch" + rangeQuery
	peak := decode(t, call(m.logSamples, target+"&order=peak"))
	if peak["total"] != float64(4) || peak["start"] != float64(stamp.Unix()) {
		t.Fatalf("peak minute: %v", peak)
	}
	var overview logOverview
	if err := json.Unmarshal(call(m.logOverview, target+"&baseline=1789990000-1789993600").Body.Bytes(), &overview); err != nil {
		t.Fatal(err)
	}
	seen, ambiguous := 0, false
	for _, tmpl := range overview.Templates {
		for _, sample := range tmpl.Samples {
			if sample.Line == msg {
				if tmpl.Service == "svc-c" {
					if sample.RecordRef != nil {
						t.Fatalf("ambiguous sample linked to %v", sample.RecordRef)
					}
					ambiguous = true
					continue
				}
				if sample.RecordRef == nil || "svc-"+sample.RecordRef.DocID != tmpl.Service {
					t.Fatalf("wrong record for %s: %+v", tmpl.Service, sample.RecordRef)
				}
				seen++
			}
		}
	}
	if seen != 2 || !ambiguous {
		t.Fatalf("missing evidence: %+v", overview)
	}
}

func TestESLogTemplateSamplesKeepOverviewScope(t *testing.T) {
	const query = `{service_name=~"api|worker",env="prod",instance="web\"}1"}`
	const msg = "connection timed out on request 123"
	base := fixedNow.Add(-4 * time.Minute)
	doc := func(id, svc, level, env, host, line string) fakeESDoc {
		return makeDoc("logs-test", id, 1, base, false, svc, level, env, host, "", line)
	}
	docs := []fakeESDoc{
		doc("right", "api", "ERR", "prod", `web"}1`, msg),
		doc("env", "api", "error", "dev", `web"}1`, msg),
		doc("host", "api", "error", "prod", "web2", msg),
		doc("excluded", "api", "error", "prod", `web"}1`, "connection refused on request 123"),
	}
	// The wrong stream alone can fill the entire sample page and win the peak.
	for i := range 501 {
		docs = append(docs,
			makeDoc("logs-test", "other-"+strconv.Itoa(i), int64(i+2), base.Add(-time.Minute), false, "worker", "error", "prod", `web"}1`, "", msg),
			makeDoc("logs-test", "quiet-"+strconv.Itoa(i), int64(i+503), base.Add(-time.Minute), false, "api", "INFO", "prod", `web"}1`, "", msg))
	}
	for _, engine := range []string{"Elasticsearch", "OpenSearch"} {
		t.Run(engine, func(t *testing.T) {
			kind := strings.ToLower(engine)
			version := "8.19.0"
			if kind == "opensearch" {
				version = "2.19.0"
			}
			cluster := newFakeESCluster(kind, version, docs)
			defer cluster.Close()
			comp := config.Component{Name: engine, URL: cluster.URL, LogSource: &config.LogSourceConfig{Engine: kind, Indices: []string{"logs-*"}}}
			m := newESTestModule(comp)
			q := url.Values{"source": {kind}, "query": {query}, "index": {"logs-test"}, "keyword": {"timed out"}}
			overview := decode(t, call(m.logOverview, "/?"+q.Encode()+rangeQuery+"&baseline=1789990000-1789993600"))
			templates, _ := overview["templates"].([]any)
			var tmpl map[string]any
			for _, raw := range templates {
				item := raw.(map[string]any)
				if item["service"] == "api" && item["level"] == "error" {
					tmpl = item
				}
			}
			if tmpl == nil {
				t.Fatalf("no matching template: %v", overview)
			}
			q.Set("query", tmpl["query"].(string))
			q.Set("template", tmpl["template"].(string))
			q.Set("template_service", tmpl["service"].(string))
			q.Set("template_level", tmpl["level"].(string))
			anchor, _ := tmpl["anchor"].(string)
			snapshot, _ := overview["source_snapshot"].(string)
			q.Set("anchor", anchor)
			q.Set("source_snapshot", snapshot)
			for _, order := range []string{"first", "latest", "peak"} {
				q.Set("order", order)
				rec := call(m.logSamples, "/?"+q.Encode()+rangeQuery)
				var body logSamplesBody
				if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil || rec.Code != http.StatusOK {
					t.Fatalf("%s: %s (%v)", order, rec.Body.String(), err)
				}
				if body.Read != 1 || len(body.Items) != 1 || body.Items[0].RecordRef == nil || body.Items[0].RecordRef.DocID != "right" {
					t.Fatalf("%s crossed the overview scope: read=%d matched=%d total=%d", order, body.Read, body.Matched, body.Total)
				}
			}
			comp.Revision++
			m.source = config.Config{Components: []config.Component{comp}}.Component
			if rec := call(m.logSamples, "/?"+q.Encode()+rangeQuery); rec.Code != http.StatusBadRequest {
				t.Fatalf("sample followed a replaced data source: %d", rec.Code)
			}
		})
	}
}

func TestESLogTemplateSamplesKeepInferredLevels(t *testing.T) {
	const msg = "ERROR {failed request}"
	base := fixedNow.Add(-4 * time.Minute)
	docs := []fakeESDoc{
		makeDoc("logs-test", "missing", 1, base, false, "", "", "", "", "", msg),
		makeDoc("logs-test", "empty", 2, base, false, "", "unmapped", "", "", "", msg),
		makeDoc("logs-test", "other", 3, base, false, "api", "error", "", "", "", msg),
		makeDoc("logs-test", "quiet", 4, base, false, "", "info", "", "", "", msg),
	}
	delete(docs[0].Source, "service")
	delete(docs[0].Source, "log")
	cluster := newFakeESCluster("elasticsearch", "8.19.0", docs)
	defer cluster.Close()
	m := newESTestModule(config.Component{Name: "Elasticsearch", URL: cluster.URL, LogSource: &config.LogSourceConfig{Indices: []string{"logs-test"}}})
	q := url.Values{"template": {msg}, "template_service": {""}, "template_level": {"error"}, "anchor": {"{failed request}"}}
	body := decode(t, call(m.logSamples, "/?"+q.Encode()+rangeQuery))
	if body["read"] != float64(2) || body["total"] != float64(2) {
		t.Fatalf("expected empty and missing services, both with inferred levels: %v", body)
	}
}

func TestESLogQLPreservesPredicatesOrRejectsBeforeSearch(t *testing.T) {
	base := fixedNow.Add(-time.Minute)
	docs := []fakeESDoc{
		makeDoc("logs-test", "both", 1, base, false, "api", "error", "", `web"}1|=!=`, "0123456789abcdef", `timeout database "primary"`),
		makeDoc("logs-test", "first", 2, base, false, "api", "error", "", "", "", "timeout"),
		makeDoc("logs-test", "second", 3, base, false, "api", "error", "", "", "", "database"),
		makeDoc("logs-test", "health", 4, base, false, "api", "error", "", "", "", "timeout database healthcheck"),
		makeDoc("logs-test", "retry", 5, base, false, "api", "info", "", "", "", "timeout database retry"),
		makeDoc("logs-test", "other", 6, base, false, "api.v2", "error", "", "", "", "timeout database"),
		makeDoc("logs-test", "empty", 7, base, false, "", "error", "", "", "", "timeout database"),
		makeDoc("logs-test", "missing", 8, base, false, "", "error", "", "", "", "timeout database"),
	}
	delete(docs[7].Source, "service")
	for _, engine := range []string{"Elasticsearch", "OpenSearch"} {
		t.Run(engine, func(t *testing.T) {
			kind := strings.ToLower(engine)
			version := "8.19.0"
			if kind == "opensearch" {
				version = "2.19.0"
			}
			cluster := newFakeESCluster(kind, version, docs)
			defer cluster.Close()
			m := newESTestModule(config.Component{
				Name: engine, URL: cluster.URL,
				LogSource: &config.LogSourceConfig{Engine: kind, Indices: []string{"logs-test"}},
			})
			for _, query := range []string{
				`{service_name="api",unknown="x"}`,
				`{service_name!="api"}`,
				`{service_name="api",host!="db"}`,
				`{service_name="api",app="other"}`,
				`{service_name=~"api|worker.*"}`,
				`{service_name="api"} | detected_level=~"error|warn.*"`,
				`{service_name="api"} | level="error" | level="info"`,
				`{service_name="api"} | trace_id="invalid"`,
				`{service_name="api"} |= "timeout" != "healthcheck" |= "database" != "retry"`,
				`{service_name="api"} |= "database \"primary\""`,
				`{service_name="api"} |= "timeout" |~ "database"`,
				`{service_name="api"} !~ "healthcheck"`,
				`{service_name="api"} | json |= "timeout"`,
				`{service_name="api"} |= "timeout" trailing`,
				`{service_name="api"} |= "bad\q"`,
				`{service_name="api"`,
			} {
				rec := call(m.logQuery, "/?query="+url.QueryEscape(query)+rangeQuery)
				if rec.Code != http.StatusBadRequest || decode(t, rec)["code"] != "telemetry.unsupported_logql" {
					t.Fatalf("unsupported query %q: %d %s", query, rec.Code, rec.Body.String())
				}
			}
			for name, handler := range map[string]handlerFunc{
				"search": m.logSearch, "query": m.logQuery, "overview": m.logOverview, "samples": m.logSamples,
				"stats": m.logStats, "volume": m.logVolume, "facets": m.logFacets, "labels": m.logLabels,
			} {
				for _, query := range []string{`{service_name="api"} |= "TIME"`, `{service_name="api"} | level="error" != "out"`} {
					q := url.Values{"source": {kind}, "query": {query}, "keyword": {"database"}}
					rec := call(handler, "/?"+q.Encode()+rangeQuery)
					if rec.Code != http.StatusBadRequest || decode(t, rec)["code"] != "telemetry.unsupported_logql" {
						t.Fatalf("%s accepted line filter %q: %d %s", name, query, rec.Code, rec.Body.String())
					}
				}
			}
			rec := call(m.logQuery, "/?service=other&query="+url.QueryEscape(`{service_name="api"}`)+rangeQuery)
			if rec.Code != http.StatusBadRequest {
				t.Fatalf("conflicting service filters: %d %s", rec.Code, rec.Body.String())
			}
			cluster.mu.Lock()
			requests := slices.Clone(cluster.requests)
			cluster.mu.Unlock()
			if len(requests) != 0 {
				t.Fatalf("unsupported queries reached the cluster: %v", requests)
			}

			for _, tc := range []struct {
				query string
				want  int
			}{
				{`database "primary"`, 1},
				{`{service_name="api",host="web\"}1|=!="} | trace_id="0123456789abcdef"`, 1},
				{`{service_name=~"api|api\\.v2"} | detected_level=~"error|fatal"`, 5},
				{`{service_name=~".+"}`, 6},
			} {
				body := decode(t, call(m.logQuery, "/?query="+url.QueryEscape(tc.query)+rangeQuery))
				if body["hits_total"] != float64(tc.want) {
					t.Fatalf("query %q, want %d hits: %v", tc.query, tc.want, body)
				}
			}
		})
	}
}

func TestESLogTelemetryOverviewSamplesAndTraceCorrelation(t *testing.T) {
	base := fixedNow.Add(-5 * time.Minute)
	const traceID = "0123456789abcdef0123456789abcdef"
	docs := []fakeESDoc{
		makeDoc("logs-prod-2026", "t1", 1, base.Add(1*time.Second), false, "order-api", "error", "prod", "web-1", traceID, "payment timeout on order 1001"),
		makeDoc("logs-prod-2026", "t2", 2, base.Add(2*time.Second), false, "order-api", "error", "prod", "web-1", traceID, "payment timeout on order 1002"),
		makeDoc("logs-prod-2026", "t3", 3, base.Add(3*time.Second), false, "order-api", "info", "prod", "web-1", "", "health check ok"),
	}
	cluster := newFakeESCluster("elasticsearch", "8.19.0", docs)
	defer cluster.Close()

	tempo := newFakeStore(map[string]canned{
		"/api/v2/traces/" + traceID: {200, fmt.Sprintf(`{"batches":[{"resource":{"attributes":[{"key":"service.name","value":{"stringValue":"order-api"}},{"key":"deployment.environment.name","value":{"stringValue":"prod"}}]},"scopeSpans":[{"spans":[{"traceId":"%s","spanId":"0102030405060708","name":"POST /pay","kind":2,"startTimeUnixNano":"%d","endTimeUnixNano":"%d"}]}]}]}`,
			traceID, base.UnixNano(), base.Add(5*time.Second).UnixNano())},
	})
	defer tempo.Close()

	// Loki is intentionally unconfigured so telemetry auto-routes to Elasticsearch.
	m := newESTestModule(
		config.Component{Name: "Tempo", URL: tempo.URL},
		config.Component{
			Name: "Elasticsearch", URL: cluster.URL, Label: "es-prod",
			LogSource: &config.LogSourceConfig{Engine: "elasticsearch", Environment: "prod", Indices: []string{"logs-prod-*"}},
		},
	)

	// 1. /logs/query with a LogQL selector and a structured keyword.
	qBody := decode(t, call(m.logQuery, "/?query="+url.QueryEscape(`{service_name="order-api"}`)+"&keyword=timeout"+rangeQuery))
	if qBody["source_kind"] != "elasticsearch" || qBody["total"] != float64(2) || qBody["status"] != "complete" {
		t.Fatalf("logQuery auto-route = %v", qBody)
	}

	errorQuery := `{service_name="order-api"} | detected_level=~"error|fatal|critical"`
	if body := decode(t, call(m.logQuery, "/?query="+url.QueryEscape(errorQuery)+rangeQuery)); body["total"] != float64(2) {
		t.Fatalf("level alternatives ignored in pipeline: %v", body)
	}

	// 2. /logs/overview mines templates with record_ref provenance.
	ovBody := decode(t, call(m.logOverview, "/?query="+url.QueryEscape(`{service_name="order-api"}`)+rangeQuery+"&baseline=1789990000-1789993600"))
	if ovBody["source_kind"] != "elasticsearch" || ovBody["status"] != "complete" || len(ovBody["templates"].([]any)) == 0 {
		t.Fatalf("logOverview = %v", ovBody)
	}

	// 3. /logs/samples returns samples with record_ref.
	smBody := decode(t, call(m.logSamples, "/?query="+url.QueryEscape(`{service_name="order-api"}`)+"&order=latest&limit=2"+rangeQuery))
	if smBody["source_kind"] != "elasticsearch" || smBody["total"] != float64(2) {
		t.Fatalf("logSamples = %v", smBody)
	}

	// 4. /logs/stats, /logs/volume, /logs/facets, /logs/labels.
	if st := decode(t, call(m.logStats, "/?query="+url.QueryEscape(`{service_name="order-api"}`)+rangeQuery)); st["total"] != float64(3) || st["source_kind"] != "elasticsearch" {
		t.Fatalf("logStats = %v", st)
	}
	if vol := decode(t, call(m.logVolume, "/?query="+url.QueryEscape(`{service_name="order-api"}`)+rangeQuery)); vol["count"] != float64(3) {
		t.Fatalf("logVolume = %v", vol)
	}
	if fac := decode(t, call(m.logFacets, "/?query="+url.QueryEscape(`{service_name="order-api"}`)+rangeQuery)); len(fac["items"].([]any)) != 2 {
		t.Fatalf("logFacets = %v", fac)
	}
	if lbl := decode(t, call(m.logLabels, "/?"+rangeQuery[1:])); lbl["source_kind"] != "elasticsearch" {
		t.Fatalf("logLabels = %v", lbl)
	}

	// 5. APM trace-to-logs correlation (/traces/{id}/logs).
	req := httptest.NewRequest(http.MethodGet, "/?service=order-api", nil)
	req.SetPathValue("id", traceID)
	rec := httptest.NewRecorder()
	m.traceLogs(rec, req, userForTest)
	trBody := decode(t, rec)
	if rec.Code != http.StatusOK || trBody["source_kind"] != "elasticsearch" || trBody["total"] != float64(2) || trBody["service_error_log_count"] != float64(2) {
		t.Fatalf("traceLogs = %d %v", rec.Code, trBody)
	}

	// 6. /config and /apm/capabilities expose ES/OpenSearch log source metadata.
	cfgBody := decode(t, call(m.config, "/"))
	if cfgBody["default_log_source"] != "elasticsearch" || len(cfgBody["log_sources"].([]any)) != 1 {
		t.Fatalf("config = %v", cfgBody)
	}
	capBody := decode(t, call(m.apmCapabilities, "/?"+rangeQuery[1:]))
	if capBody["elasticsearch_configured"] != true || capBody["logs_configured"] != true || capBody["loki_configured"] != false {
		t.Fatalf("apmCapabilities = %v", capBody)
	}
}
