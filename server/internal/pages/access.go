package pages

import (
	"encoding/json"
	"slices"
	"sort"

	"picus/internal/auth"
)

type permit struct {
	Ref        string `json:"ref"`
	MinRole    string `json:"min_role"`
	SourceType string `json:"source_type"`
	SourceID   int64  `json:"source_id"`
	OwnerID    *int64 `json:"owner_id,omitempty"`
}

type snapshotAccess struct {
	Header     []string            `json:"header"`
	TitleKey   string              `json:"title_key,omitempty"`
	SummaryKey string              `json:"summary_key,omitempty"`
	Blocks     map[string][]string `json:"blocks"`
	Sources    []permit            `json:"sources"`
}

type badgeIdentity struct{ ref, pick, ofRef string }

func badgeID(b ResolvedField) badgeIdentity { return badgeIdentity{b.Ref, b.Pick, b.OfRef} }

func badgeVisible(b ResolvedField, allowed []string) bool {
	return slices.Contains(allowed, b.Ref) && (b.OfRef == "" || slices.Contains(allowed, b.OfRef))
}

func accessOf(s Snapshot) snapshotAccess {
	a := snapshotAccess{Header: s.Header.Refs, TitleKey: s.Header.TitleKey, SummaryKey: s.Header.SummaryKey, Blocks: make(map[string][]string, len(s.Blocks)),
		Sources: make([]permit, 0, len(s.Sources))}
	for _, b := range s.Blocks {
		if b.State != "hidden" {
			a.Blocks[b.Key] = b.Refs
		}
	}
	for _, src := range s.Sources {
		a.Sources = append(a.Sources, permit{src.Ref, src.MinRole, src.SourceType, src.SourceID, src.OwnerID})
	}
	return a
}

// Most native sources follow their viewer-wide detail routes. Managed approval sources require an
// administrator. Conversation dependencies retain the original ownership even on shared pages.
const permittedSource = `s.min_role = ANY($1::text[])
	AND (s.owner_id IS NULL OR s.owner_id = $2 OR $3)
	AND CASE s.source_type
		WHEN 'report' THEN EXISTS (SELECT FROM investigation_reports r JOIN incidents i ON i.id = r.incident_id WHERE r.id = s.source_id)
		WHEN 'inspection_run' THEN EXISTS (SELECT FROM inspection_runs WHERE id = s.source_id)
		WHEN 'incident' THEN EXISTS (SELECT FROM incidents WHERE id = s.source_id)
		WHEN 'conversation' THEN EXISTS (SELECT FROM assistant_conversations WHERE id = s.source_id AND user_id = $2)
		WHEN 'workflow_run' THEN EXISTS (SELECT FROM workflow_runs WHERE id = s.source_id)
		WHEN 'workflow' THEN EXISTS (SELECT FROM workflows WHERE id = s.source_id)
		WHEN 'approval' THEN EXISTS (SELECT FROM approval_requests WHERE id = s.source_id AND (source <> 'managed' OR $3))
		WHEN 'postmortem' THEN EXISTS (SELECT FROM postmortems WHERE id = s.source_id)
		ELSE false
	END`

// A failed investigation can have a stored page from a manual root cause that was undone.
const livePageSource = `CASE p.source_type
	WHEN 'report' THEN i.id IS NOT NULL AND r.status <> 'failed'
	WHEN 'inspection_run' THEN p.inspection_run_id IS NOT NULL
	WHEN 'postmortem' THEN p.postmortem_id IS NOT NULL
	WHEN 'conversation' THEN EXISTS (SELECT FROM assistant_conversations WHERE id = p.source_id)
	WHEN 'workflow_run' THEN EXISTS (SELECT FROM workflow_runs WHERE id = p.source_id)
		OR EXISTS (SELECT FROM jsonb_to_recordset(COALESCE(p.access->'sources', '[]'::jsonb)) AS src(source_type text, source_id bigint)
			JOIN workflows w ON w.id = src.source_id WHERE src.source_type = 'workflow')
	ELSE false
END`

func rolesOf(u auth.User) []string {
	roles := []string{}
	for _, role := range []string{"viewer", "operator", "admin"} {
		if u.Can(role) {
			roles = append(roles, role)
		}
	}
	return roles
}

func coversRefs(allowed []string, refs []string) bool {
	for _, ref := range refs {
		if !slices.Contains(allowed, ref) {
			return false
		}
	}
	return true
}

func (a snapshotAccess) visibleBlocks(allowed []string) map[string]bool {
	visible := make(map[string]bool, len(a.Blocks))
	for key, refs := range a.Blocks {
		if coversRefs(allowed, refs) {
			visible[key] = true
		}
	}
	return visible
}

func filterSnapshot(s Snapshot, allowed []string) (Snapshot, bool, bool) {
	out := s
	out.Blocks = make([]ResolvedBlock, 0, len(s.Blocks))
	out.Sources = make([]Source, 0, len(s.Sources))
	out.Header.Badges = nil
	used := map[string]bool{}
	add := func(refs []string) {
		for _, ref := range refs {
			used[ref] = true
		}
	}
	headerAllowed := coversRefs(allowed, s.Header.Refs)
	partial := !headerAllowed
	if headerAllowed {
		add(s.Header.Refs)
	} else {
		out.Header = ResolvedHeader{}
	}
	for _, b := range s.Header.Badges {
		if badgeVisible(b, allowed) {
			out.Header.Badges = append(out.Header.Badges, b)
			used[b.Ref] = true
			if b.OfRef != "" {
				used[b.OfRef] = true
			}
		} else {
			partial = true
		}
	}
	for _, b := range s.Blocks {
		if b.State != "hidden" && coversRefs(allowed, b.Refs) {
			out.Blocks = append(out.Blocks, b)
			add(b.Refs)
		} else {
			partial = true
		}
	}
	for _, src := range s.Sources {
		if used[src.Ref] && slices.Contains(allowed, src.Ref) {
			out.Sources = append(out.Sources, src)
		}
	}
	if partial {
		out.Warnings = nil
		out.Header.Period = nil
	}
	return out, headerAllowed, partial
}

type CoverBlock struct {
	Key         string            `json:"key"`
	Type        string            `json:"type"`
	Kind        string            `json:"kind,omitempty"`
	Title       string            `json:"title,omitempty"`
	TitleKey    string            `json:"title_key,omitempty"`
	TitleParams map[string]string `json:"title_params,omitempty"`
	State       string            `json:"state"`
	Data        json.RawMessage   `json:"data,omitempty"`
	Truncated   bool              `json:"truncated,omitempty"`
}

// Retain lightweight data for each candidate. Selection happens after viewer filtering, so
// a hidden preferred block cannot mask a readable fallback.
func makeCover(blocks []ResolvedBlock, templateKey string, versions ...int) []CoverBlock {
	all := make([]CoverBlock, 0, len(blocks))
	preferred := make(map[string]bool, len(blocks))
	order := map[string]int{}
	version := 0
	if len(versions) > 0 {
		version = versions[0]
	}
	if t, ok := templateVersion(templateKey, version); ok {
		for i, key := range t.Cover {
			order[key] = i + 1
		}
	}
	for _, b := range blocks {
		if b.Hidden {
			continue
		}
		data, kind, truncated := thumbData(b)
		all = append(all, CoverBlock{Key: b.Key, Type: b.Type, Kind: kind, Title: b.Title, TitleKey: b.TitleKey, TitleParams: b.TitleParams,
			State: b.State, Data: data, Truncated: b.Truncated || truncated})
		preferred[b.Key] = b.Cover
	}
	sort.SliceStable(all, func(i, j int) bool {
		left, right := order[all[i].Key], order[all[j].Key]
		if left != right {
			return left > 0 && (right == 0 || left < right)
		}
		if preferred[all[i].Key] != preferred[all[j].Key] {
			return preferred[all[i].Key]
		}
		return coverPriority(all[i].Type) < coverPriority(all[j].Type)
	})
	for {
		raw, _ := json.Marshal(all)
		if len(raw) <= 4096 {
			return all
		}
		// Keep enough information to draw placeholders before dropping candidate entries.
		last := -1
		for i, b := range all {
			if len(b.Data) != 0 {
				last = i
			}
		}
		if last >= 0 {
			all[last].Data = nil
			all[last].Truncated = true
		} else {
			all = all[:len(all)-1]
		}
	}
}

func coverPriority(kind string) int {
	switch kind {
	case "stats", "callout", "scorecard", "comparison":
		return 0
	case "ranking", "table", "kv", "chart", "evidence", "compare_card", "what_if", "visual_canvas":
		return 1
	case "timeline", "topology", "sparkline", "waterfall":
		return 2
	default:
		return 3
	}
}

func thumbData(block ResolvedBlock) (json.RawMessage, string, bool) {
	raw, _ := json.Marshal(block.Data)
	kind := ""
	if block.Type == "text" {
		return nil, kind, false
	}
	var data any
	if json.Unmarshal(raw, &data) != nil || data == nil {
		return nil, kind, false
	}
	if obj, ok := data.(map[string]any); ok {
		kind, _ = obj["kind"].(string)
		if block.Type == "callout" {
			delete(obj, "points")
		}
		if oneOf(block.Type, "chart", "sparkline") {
			delete(obj, "coverage")
		}
		if block.Type == "visual_canvas" {
			delete(obj, "html")
			delete(obj, "css")
			delete(obj, "svg")
			delete(obj, "script")
			delete(obj, "figure")
			delete(obj, "data_binding")
		}
	}
	bounded, truncated := thumbValue(data, 0)
	if obj, ok := data.(map[string]any); ok {
		if thumb, ok := bounded.(map[string]any); ok && oneOf(block.Type, "chart", "sparkline") {
			if categories := list(thumb["categories"]); len(categories) > 0 {
				for _, value := range categories {
					delete(record(value), "labels")
				}
			}
			if raw := list(obj["series"]); len(raw) > 0 {
				var series []map[string]any
				seenAxis := map[float64]bool{}
				for _, value := range raw {
					row := record(value)
					axis := count(row["axis"])
					if len(series) == 3 || len(list(obj["axis_units"])) == 2 && seenAxis[axis] {
						continue
					}
					source := samplesOf(list(row["points"]))
					points := sampleExtrema(source, 5)
					pairs := make([][2]any, 0, len(points))
					for _, p := range points {
						pairs = append(pairs, [2]any{p.at, p.value})
					}
					entry := choose(row, "axis", "unit", "label_key", "label_params", "semantic", "polarity", "role", "step_ms", "sampling")
					if gaps := thumbSeriesGaps(row, source, points); gaps != nil {
						entry["coverage"] = map[string]any{"gaps": gaps}
					}
					entry["label"], entry["points"] = truncate(str(row["label"]), 32), pairs
					seenAxis[axis] = true
					series = append(series, entry)
				}
				thumb["series"] = series
			}
			if kind == "heatmap" {
				var cells []map[string]any
				var xs, ys []string
				for _, value := range list(obj["points"]) {
					point := record(value)
					x, y := itemID(point["x"]), itemID(point["y"])
					if !slices.Contains(xs, x) && len(xs) >= 4 || !slices.Contains(ys, y) && len(ys) >= 3 {
						continue
					}
					xs, ys = appendRef(xs, x), appendRef(ys, y)
					cells = append(cells, choose(point, "x", "y", "value"))
				}
				thumb["points"] = cells
			}
		}
	}
	raw, _ = json.Marshal(bounded)
	if len(raw) > 1000 {
		return nil, kind, true
	}
	return raw, kind, truncated
}

// One break per retained segment is enough for a five-point thumbnail. For
// older lines with only a step, check the points before thumbnail sampling.
func thumbSeriesGaps(row map[string]any, source, sampled []sample) [][2]float64 {
	var gaps [][2]float64
	if saved := list(record(row["coverage"])["gaps"]); saved != nil {
		if !exportDecode(saved, &gaps) {
			return nil
		}
	} else if step := count(row["step_ms"]); step > 0 && len(source) > len(sampled) && row["sampling"] != "irregular" &&
		slices.ContainsFunc(source, func(p sample) bool { return p.value != nil }) {
		gaps = seriesCoverage([2]float64{}, step, nil, source, len(source)).Gaps
	} else {
		return nil
	}
	visible := make([][2]float64, 0)
	for i := 1; i < len(sampled); i++ {
		for _, gap := range gaps {
			if gap[0] > sampled[i-1].at && gap[0] < sampled[i].at {
				visible = append(visible, gap)
				break
			}
		}
	}
	return visible
}

func thumbValue(value any, depth int) (any, bool) {
	switch v := value.(type) {
	case string:
		r := []rune(v)
		if len(r) > 48 {
			return string(r[:48]), true
		}
	case []any:
		if depth > 3 {
			return nil, len(v) > 0
		}
		limit := min(len(v), 5)
		trimmed := make([]any, limit)
		truncated := len(v) > limit
		for i := range trimmed {
			item, cut := thumbValue(v[i], depth+1)
			trimmed[i], truncated = item, truncated || cut
		}
		return trimmed, truncated
	case map[string]any:
		if depth > 4 {
			return nil, len(v) > 0
		}
		trimmed := make(map[string]any, len(v))
		truncated := false
		for k, entry := range v {
			switch k {
			case "body", "summary", "supports", "against", "rca_messages", "reason", "finding", "line", "message", "command", "params", "label_params", "attributes":
				truncated = true
			case "label_key":
				trimmed[k] = entry
			default:
				item, cut := thumbValue(entry, depth+1)
				trimmed[k], truncated = item, truncated || cut
			}
		}
		return trimmed, truncated
	}
	return value, false
}

func visibleCover(raw []byte, visible map[string]bool) ([]CoverBlock, error) {
	var candidates []CoverBlock
	if err := json.Unmarshal(raw, &candidates); err != nil {
		return nil, err
	}
	cover := make([]CoverBlock, 0, 3)
	for _, b := range candidates {
		if visible[b.Key] {
			cover = append(cover, b)
			if len(cover) == 3 {
				break
			}
		}
	}
	return cover, nil
}
