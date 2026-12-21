package pages

import (
	"bytes"
	"cmp"
	"encoding/json"
	"net/url"
	"slices"
	"strings"
)

type highlight struct {
	IDs   []string        `json:"ids,omitempty"`
	Text  string          `json:"text,omitempty"`
	Start json.RawMessage `json:"start,omitempty"`
	End   json.RawMessage `json:"end,omitempty"`
}

func parseHighlight(raw json.RawMessage) (highlight, error) {
	var h highlight
	if len(raw) == 0 {
		return h, nil
	}
	raw = bytes.TrimSpace(raw)
	invalid := Issue{At: "highlight", Code: "schema_invalid", Hint: "invalid highlight selector"}
	if len(raw) == 0 {
		return h, invalid
	}
	switch raw[0] {
	case '"':
		var id string
		if json.Unmarshal(raw, &id) != nil {
			return h, invalid
		}
		h.IDs = []string{id}
	case '[':
		if json.Unmarshal(raw, &h.IDs) != nil {
			return h, invalid
		}
	case '{':
		if strictJSON(raw, &h) != nil {
			return h, invalid
		}
	default:
		return h, invalid
	}
	if len(h.IDs) > 20 || !short(h.Text, 120) {
		return h, invalid
	}
	for _, id := range h.IDs {
		if !present(id) || !short(id, 120) {
			return h, invalid
		}
	}
	if len(h.Start) > 0 || len(h.End) > 0 {
		start, startOK := encodedTime(h.Start)
		end, endOK := encodedTime(h.End)
		if !startOK || !endOK || start > end {
			return h, invalid
		}
	}
	return h, nil
}

func encodedTime(raw json.RawMessage) (float64, bool) {
	var v any
	if json.Unmarshal(raw, &v) != nil {
		return 0, false
	}
	return timestamp(v)
}

type event struct {
	At          float64        `json:"at"`
	Kind        string         `json:"kind"`
	Label       string         `json:"label,omitempty"`
	LabelKey    string         `json:"label_key,omitempty"`
	LabelParams map[string]any `json:"label_params,omitempty"`
	Ref         string         `json:"ref"`
	Index       int            `json:"index"`
	sourceKind  string
	// Phase is the incident phase of a postmortem event (onset, detect, diagnose, mitigate, recover,
	// review); other sources leave it empty.
	Phase string `json:"phase,omitempty"`
}

func timelineOf(s Source, data map[string]any) []event {
	out := []event{}
	add := func(at any, kind, label string, index int) {
		if ms, ok := timestamp(at); ok {
			out = append(out, event{At: ms, Kind: kind, Label: truncate(label, 80), Ref: s.Ref, Index: index})
		}
	}
	switch s.Kind {
	case "get_restarts":
		for i, raw := range list(data["items"]) {
			row := record(raw)
			add(row["down_at"], "restart", str(row["name"]), 2*i)
			add(row["up_at"], "recovery", str(row["name"]), 2*i+1)
		}
	case "get_rca_candidates":
		add(data["alert_at"], "first_alert", "", 0)
		add(record(data["window"])["start"], "window_start", "", 1)
		add(record(data["window"])["end"], "window_end", "", 2)
		for i, raw := range list(data["candidates"]) {
			row := record(raw)
			add(record(row["onset"])["start"], "root_cause", str(row["object"]), i+3)
		}
	default:
		for i, raw := range list(data["events"]) {
			row := record(raw)
			if ms, ok := timestamp(row["at"]); ok {
				out = append(out, event{At: ms, Kind: str(row["kind"]), Label: truncate(str(row["label"]), 80),
					LabelKey: str(row["label_key"]), LabelParams: record(row["label_params"]), Ref: s.Ref, Index: i})
				if s.Kind == "postmortem" {
					out[len(out)-1].Phase = str(row["phase"])
				}
			}
		}
	}
	return out
}

func (r *resolver) timeline(b Block) (any, bool, string, error) {
	events := []event{}
	clipped := false
	for _, ref := range b.Sources {
		s, _ := r.source(ref)
		if !Registered("timeline", s.Kind, "events") {
			return nil, false, "", Issue{Code: "pick_invalid", Hint: "source does not supply timeline events"}
		}
		data, err := r.object(s)
		if err != nil {
			return nil, false, "", err
		}
		for _, event := range timelineOf(s, data) {
			event.sourceKind = s.Kind
			events = append(events, event)
		}
		clipped = clipped || count(data["total"]) > float64(len(list(data["items"]))) && s.Kind == "get_restarts"
	}
	for _, mark := range b.Marks {
		i := slices.IndexFunc(events, func(e event) bool { return e.Ref == mark.Ref && e.Index == mark.Index })
		if i < 0 {
			return nil, false, "", Issue{Code: "pick_invalid", Hint: "timeline mark points to a missing time"}
		}
		events[i].Label = mark.Label
		events[i].LabelKey, events[i].LabelParams = "", nil
	}
	total := len(events)
	priority := func(e event) int {
		if e.Phase != "" {
			return 0
		}
		switch e.Kind {
		case "first_alert", "onset", "root_cause", "recovery", "resolved":
			return 0
		case "alert":
			return 1
		}
		return 2
	}
	if total > 20 {
		slices.SortStableFunc(events, func(a, b event) int { return cmp.Compare(priority(a), priority(b)) })
		events = events[:20]
	}
	slices.SortStableFunc(events, func(a, b event) int { return cmp.Compare(a.At, b.At) })
	return map[string]any{"events": events, "total": total, "omitted": total - len(events)}, clipped || total > len(events), resultState(len(events)), nil
}

func topology(b Block, data map[string]any) (any, bool, string, error) {
	h, _ := parseHighlight(b.Highlight)
	raw := list(data["nodes"])
	nodes := map[string]map[string]any{}
	names := map[string]string{}
	ids := []string{}
	for _, item := range raw {
		row := record(item)
		id, name := itemID(row["id"]), str(row["name"])
		if id == "" {
			continue
		}
		if _, exists := names[name]; exists {
			names[name] = ""
		} else {
			names[name] = id
		}
		ids, nodes[id] = append(ids, id), row
	}
	idOf := func(value string) string {
		if _, ok := nodes[value]; ok {
			return value
		}
		return names[value]
	}
	center := idOf(b.Center)
	if center == "" {
		return nil, false, "missing", nil
	}
	type edge struct{ from, to, relation, state string }
	edges := []edge{}
	adj := map[string][]string{}
	for _, item := range append(slices.Clone(list(data["edges"])), list(data["pending_edges"])...) {
		row := record(item)
		from := cmp.Or(itemID(row["from_id"]), idOf(itemID(row["from"])))
		to := cmp.Or(itemID(row["to_id"]), idOf(itemID(row["to"])))
		if nodes[from] == nil || nodes[to] == nil || from == to {
			continue
		}
		edges = append(edges, edge{from, to, str(row["relation"]), str(row["state"])})
		adj[from], adj[to] = append(adj[from], to), append(adj[to], from)
	}
	order := []string{center}
	parent := map[string]string{center: ""}
	depth := map[string]int{center: 0}
	for i := 0; i < len(order); i++ {
		id := order[i]
		if depth[id] >= b.Depth {
			continue
		}
		for _, next := range adj[id] {
			if _, seen := parent[next]; seen {
				continue
			}
			parent[next], depth[next] = id, depth[id]+1
			order = append(order, next)
		}
	}
	selected := map[string]bool{center: true}
	highlighted := map[string]bool{}
	for _, target := range h.IDs {
		id := idOf(target)
		if id == "" {
			return nil, false, "", Issue{Code: "pick_invalid", Hint: "topology highlight is absent or ambiguous"}
		}
		if _, reachable := parent[id]; !reachable {
			continue
		}
		path := []string{}
		for at := id; at != "" && !selected[at]; at = parent[at] {
			path = append(path, at)
		}
		if len(selected)+len(path) <= 8 {
			for _, pathID := range path {
				selected[pathID] = true
			}
			highlighted[id] = true
		}
	}
	for _, id := range order {
		if len(selected) == 8 {
			break
		}
		selected[id] = true
	}
	cards := []map[string]any{}
	for _, id := range order {
		if selected[id] {
			card := choose(nodes[id], "id", "name", "kind", "status", "presence", "subtype")
			card["hops"], card["highlight"] = depth[id], highlighted[id]
			cards = append(cards, card)
		}
	}
	links := []map[string]string{}
	for _, e := range edges {
		if selected[e.from] && selected[e.to] {
			links = append(links, map[string]string{"from": e.from, "to": e.to, "relation": e.relation, "state": e.state})
		}
	}
	route := "/topology?node=" + url.QueryEscape(center)
	return map[string]any{"center": center, "nodes": cards, "edges": links, "path": route}, len(selected) < len(ids) || data["omitted"] != nil, "ok", nil
}

func waterfall(b Block, data map[string]any) (any, bool, string, error) {
	h, _ := parseHighlight(b.Highlight)
	marked := func(id string) bool { return slices.Contains(h.IDs, id) }
	raw := list(data[b.Pick])
	rows := []map[string]any{}
	ids := map[string]bool{}
	if b.Pick == "ranges" {
		for _, item := range raw {
			row := record(item)
			start, startOK := timestamp(row["start"])
			end, endOK := timestamp(row["end"])
			if !startOK || !endOK || end < start {
				continue
			}
			id := itemID(row["id"])
			entry := choose(row, "id", "label", "kind", "service", "status")
			entry["start"], entry["end"], entry["duration_ms"], entry["highlight"] = start, end, end-start, marked(id)
			rows, ids[id] = append(rows, entry), true
		}
		if !validHighlights(h, ids) {
			return nil, false, "", Issue{Code: "pick_invalid", Hint: "range highlight does not exist"}
		}
		slices.SortStableFunc(rows, func(a, b map[string]any) int {
			return cmp.Compare(boolInt(trueValue(b["highlight"])), boolInt(trueValue(a["highlight"])))
		})
		total := len(rows)
		rows = rows[:min(total, 30)]
		slices.SortStableFunc(rows, func(a, b map[string]any) int { return cmp.Compare(count(a["start"]), count(b["start"])) })
		return map[string]any{"rows": rows, "total": total, "pick": b.Pick}, total > len(rows), resultState(len(rows)), nil
	}
	byID := map[string]map[string]any{}
	for _, item := range raw {
		row := record(item)
		if id := str(row["span_id"]); id != "" {
			byID[id], ids[id] = row, true
		}
	}
	if !validHighlights(h, ids) {
		return nil, false, "", Issue{Code: "pick_invalid", Hint: "span highlight does not exist"}
	}
	chosen := map[string]bool{}
	selectPath := func(id string) {
		var path []string
		for at := id; at != "" && !chosen[at] && byID[at] != nil && !slices.Contains(path, at); at = str(byID[at]["parent_id"]) {
			path = append(path, at)
		}
		if len(path)+len(chosen) <= 30 {
			for _, at := range path {
				chosen[at] = true
			}
			return
		}
		if len(chosen) < 30 && marked(id) {
			chosen[id] = true
		}
	}
	for _, id := range h.IDs {
		selectPath(id)
	}
	order := slices.Clone(raw)
	slices.SortStableFunc(order, func(a, b any) int {
		left, right := record(a), record(b)
		if diff := cmp.Compare(boolInt(right["status"] == "error"), boolInt(left["status"] == "error")); diff != 0 {
			return diff
		}
		return cmp.Compare(count(right["duration_ms"]), count(left["duration_ms"]))
	})
	for _, item := range order {
		selectPath(str(record(item)["span_id"]))
	}
	for _, item := range raw {
		row := record(item)
		id := str(row["span_id"])
		if chosen[id] {
			out := choose(row, "span_id", "parent_id", "service", "operation", "kind", "offset_ms", "duration_ms", "clock_skew_ms", "status", "status_message", "attributes")
			out["highlight"] = marked(id)
			rows = append(rows, out)
		}
	}
	slices.SortStableFunc(rows, func(a, b map[string]any) int { return cmp.Compare(count(a["offset_ms"]), count(b["offset_ms"])) })
	out := choose(data, "trace_id", "start", "duration_ms", "environment", "partial")
	if start, ok := timestamp(out["start"]); ok {
		out["start"] = start
	}
	out["rows"], out["pick"], out["total"] = rows, b.Pick, max(float64(len(raw)), count(data["span_count"]))
	if traceID := str(data["trace_id"]); traceID != "" {
		q := url.Values{"tab": {"traces"}, "trace": {traceID}}
		if env := str(data["environment"]); env != "" {
			q.Set("environment", env)
		}
		out["path"] = "/explore?" + q.Encode()
	}
	return out, len(raw) > len(rows) || count(data["omitted_spans"]) > 0 || trueValue(data["partial"]), resultState(len(rows)), nil
}

func validHighlights(h highlight, ids map[string]bool) bool {
	for _, id := range h.IDs {
		if !ids[id] {
			return false
		}
	}
	return true
}

func logExcerpt(b Block, data map[string]any) (any, bool, string, error) {
	h, _ := parseHighlight(b.Highlight)
	text := cmp.Or(h.Text, strings.Join(h.IDs, " "))
	src := list(data["lines"])
	indexes := b.Rows
	if len(indexes) == 0 {
		indexes = make([]int, min(8, len(src)))
		for i := range indexes {
			indexes[i] = i
		}
	}
	rows := []map[string]any{}
	clipped := len(indexes) < len(src) || trueValue(data["has_more"]) || trueValue(data["more"]) || count(data["lines_clipped"]) > 0
	highlightFound := false
	for _, i := range indexes {
		if i >= len(src) {
			return nil, false, "", Issue{Code: "pick_invalid", Hint: "log line index is not present"}
		}
		row := record(src[i])
		rawLine := str(row["line"])
		out := choose(row, "level", "service", "host", "trace_id")
		if out["host"] == nil {
			if host := str(record(data["common_labels"])["host"]); host != "" {
				out["host"] = host
			}
		}
		out["index"], out["line"] = i, truncate(rawLine, 1600)
		if at, ok := timestamp(row["time"]); ok {
			out["at"] = at
		}
		if text != "" && strings.Contains(str(out["line"]), text) {
			out["highlight"], highlightFound = text, true
		}
		rows = append(rows, out)
		clipped = clipped || !short(rawLine, 1600)
	}
	if text != "" && !highlightFound && len(rows) > 0 {
		return nil, false, "", Issue{Code: "pick_invalid", Hint: "highlight text does not occur in selected lines"}
	}
	return map[string]any{"lines": rows, "total": len(src)}, clipped, resultState(len(rows)), nil
}
