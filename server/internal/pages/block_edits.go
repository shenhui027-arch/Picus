package pages

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"math"
	"reflect"
	"slices"
	"strings"

	"picus/internal/redact"
)

// A proposal addresses an existing block of a pinned version. There is no slot
// for caller-supplied data, provenance, HTML, actions, or arbitrary JSON paths.
type BlockEdit struct {
	Key      string        `json:"key"`
	Title    *string       `json:"title,omitempty"`
	Takeaway *string       `json:"takeaway,omitempty"`
	Width    *string       `json:"width,omitempty"`
	Kind     *string       `json:"kind,omitempty"`
	Series   seriesIndices `json:"series,omitempty"`
	Window   *EditWindow   `json:"window,omitempty"`
	Sort     *EditSort     `json:"sort,omitempty"`
	Before   *string       `json:"before,omitempty"`
	After    *string       `json:"after,omitempty"`
	Hidden   *bool         `json:"hidden,omitempty"`
	Section  *string       `json:"section,omitempty"`
}

type seriesIndices []int

// Only an omitted series field keeps the original selection. JSON null
// must never silently pick the first line.
func (s *seriesIndices) UnmarshalJSON(raw []byte) error {
	var indices []*int
	if err := json.Unmarshal(raw, &indices); err != nil || indices == nil {
		return errInvalidEdit
	}
	values := make(seriesIndices, len(indices))
	for i, index := range indices {
		if index == nil {
			return errInvalidEdit
		}
		values[i] = *index
	}
	*s = values
	return nil
}

type EditWindow struct {
	FromMS *int64 `json:"from_ms"`
	ToMS   *int64 `json:"to_ms"`
}

type EditSort struct {
	Field string `json:"field"`
	Desc  bool   `json:"desc"`
}

// Older snapshots can contain more blocks than a newly published document.
const maxRevisionBlocks = 24

var errInvalidEdit = errors.New("invalid report edit")

// ApplyBlockEdits is shared by dry run and commit. Every mutation is
// copy-on-write, including nested arrays, so a rejected batch changes nothing.
func ApplyBlockEdits(snapshot *Snapshot, edits []BlockEdit, language string) error {
	return ApplyBlockEditsWithOrder(snapshot, edits, nil, language)
}

// ApplyBlockEditsWithOrder applies atomic copy-on-write block edits and optional
// drag-and-drop full-order rearrangement in one revision commit.
func ApplyBlockEditsWithOrder(snapshot *Snapshot, edits []BlockEdit, order []string, language string) error {
	maxEdits := min(maxRevisionBlocks, max(pageBlockLimit, len(snapshot.Blocks)))
	if (len(edits) == 0 && len(order) == 0) || len(edits) > maxEdits {
		return errInvalidEdit
	}
	blocks := slices.Clone(snapshot.Blocks)
	assignSnapshotKeys(blocks)
	seen := map[string]bool{}
	for _, edit := range edits {
		if seen[edit.Key] || strings.TrimSpace(edit.Key) == "" {
			return errInvalidEdit
		}
		if edit.Before != nil && edit.After != nil {
			return errInvalidEdit
		}
		if len(order) > 0 && (edit.Before != nil || edit.After != nil) {
			return errInvalidEdit
		}
		seen[edit.Key] = true
		i := slices.IndexFunc(blocks, func(b ResolvedBlock) bool { return b.Key == edit.Key })
		if i < 0 {
			return errNotFound
		}
		original := blocks[i]
		if original.State == "hidden" {
			return errForbidden
		}
		if err := edit.apply(&blocks[i], language); err != nil {
			return err
		}
		switch {
		case edit.Before != nil:
			j := slices.IndexFunc(blocks, func(b ResolvedBlock) bool { return b.Key == *edit.Before })
			if j < 0 || i == j {
				return errInvalidEdit
			}
			if i < j {
				j--
			}
			b := blocks[i]
			blocks = slices.Insert(slices.Delete(blocks, i, i+1), j, b)
		case edit.After != nil:
			j := slices.IndexFunc(blocks, func(b ResolvedBlock) bool { return b.Key == *edit.After })
			if j < 0 || i == j {
				return errInvalidEdit
			}
			if i < j {
				j--
			}
			b := blocks[i]
			blocks = slices.Insert(slices.Delete(blocks, i, i+1), j+1, b)
		case len(order) == 0 && reflect.DeepEqual(original, blocks[i]):
			return errRevisionConflict
		}
	}
	if len(order) > 0 {
		reordered, err := reorderBlocks(blocks, order)
		if err != nil {
			return err
		}
		blocks = reordered
	}
	if reflect.DeepEqual(blocks, snapshot.Blocks) {
		return errRevisionConflict
	}
	snapshot.Blocks = blocks
	return nil
}

func reorderBlocks(blocks []ResolvedBlock, order []string) ([]ResolvedBlock, error) {
	if len(order) != len(blocks) {
		return nil, errInvalidEdit
	}
	byKey := make(map[string]ResolvedBlock, len(blocks))
	for _, b := range blocks {
		if b.State == "hidden" {
			return nil, errForbidden
		}
		byKey[b.Key] = b
	}
	reordered := make([]ResolvedBlock, 0, len(order))
	seen := make(map[string]bool, len(order))
	for _, key := range order {
		if strings.TrimSpace(key) == "" || seen[key] {
			return nil, errInvalidEdit
		}
		b, ok := byKey[key]
		if !ok {
			return nil, errNotFound
		}
		seen[key] = true
		reordered = append(reordered, b)
	}
	return reordered, nil
}

func (e BlockEdit) apply(b *ResolvedBlock, language string) error {
	if e.Takeaway == nil && e.Title == nil && e.Kind == nil && e.Width == nil && e.Sort == nil &&
		e.Series == nil && e.Window == nil && e.Before == nil && e.After == nil && e.Hidden == nil && e.Section == nil {
		return errInvalidEdit
	}
	replace := func(at string, value *string, limit int, dst *string) error {
		if value == nil {
			return nil
		}
		text, hits := redact.String(strings.TrimSpace(*value))
		if hits != 0 || text == "" || !validDraftText(text, limit) || strings.ContainsAny(text, "{}[]") {
			return errInvalidEdit
		}
		if *dst != text {
			*dst = text
			b.Interpolations = slices.DeleteFunc(slices.Clone(b.Interpolations), func(it Interpolation) bool { return it.At == at })
		}
		return nil
	}
	if err := replace("title", e.Title, blockTitleLimit(b.Type, language), &b.Title); err != nil {
		return err
	}
	if e.Title != nil {
		b.TitleKey, b.TitleParams = "", nil
	}
	if err := replace("takeaway", e.Takeaway, headerSummaryLimit, &b.Takeaway); err != nil {
		return err
	}
	if e.Width != nil {
		if !oneOf(*e.Width, "full", "half", "two-thirds", "one-third") {
			return errInvalidEdit
		}
		b.Width = *e.Width
	}
	if e.Hidden != nil {
		b.Hidden = *e.Hidden
	}
	if e.Section != nil {
		sec := strings.TrimSpace(*e.Section)
		if sec == "" {
			b.Section = ""
		} else {
			masked, hits := redact.String(sec)
			if hits != 0 || !validStudioString(masked, 64, false) || strings.ContainsAny(masked, "{}[]") {
				return errInvalidEdit
			}
			b.Section = masked
		}
	}
	if e.Sort == nil && e.Kind == nil && e.Series == nil && e.Window == nil {
		return nil
	}
	if b.State != "ok" {
		return errInvalidEdit
	}
	data := maps.Clone(record(b.Data))
	if data == nil {
		return errInvalidEdit
	}
	b.Data = data
	if e.Sort != nil {
		if b.Type != "table" || e.Kind != nil || e.Series != nil || e.Window != nil || data["figure"] != nil {
			return errInvalidEdit
		}
		return e.Sort.apply(data)
	}
	if b.Type != "chart" {
		return errInvalidEdit
	}
	kind := cmp.Or(str(data["kind"]), "line")
	if e.Kind != nil {
		target := *e.Kind
		switch {
		case oneOf(kind, "line", "area") && oneOf(target, "line", "area"):
			if target == "area" && len(list(data["axis_units"])) > 1 {
				return errInvalidEdit
			}
		case oneOf(kind, "pie", "donut") && oneOf(target, "pie", "donut"):
		case oneOf(kind, "gauge", "progress") && oneOf(target, "gauge", "progress"):
		default:
			return errInvalidEdit
		}
		data["kind"] = target
	}
	if e.Series == nil && e.Window == nil {
		return nil
	}
	if !oneOf(kind, "line", "area") || len(list(data["axis_units"])) > 1 && e.Series != nil {
		return errInvalidEdit
	}
	return e.projectSeries(b)
}

func editNumber(v any) (float64, bool) {
	if n, ok := v.(json.Number); ok {
		f, err := n.Float64()
		return f, err == nil && !math.IsInf(f, 0) && !math.IsNaN(f)
	}
	return numberValue(v)
}

func (s EditSort) apply(data map[string]any) error {
	if s.Field == "" || !slices.ContainsFunc(list(data["columns"]), func(col any) bool { return str(record(col)["key"]) == s.Field }) {
		return errInvalidEdit
	}
	rows := list(data["rows"])
	if len(rows) == 0 {
		return errInvalidEdit
	}
	// Equal values and missing cells cannot identify a row. Sort its original
	// index once, then apply that permutation to both the cells and their keys.
	order := make([]int, len(rows))
	for i := range order {
		if record(rows[i]) == nil {
			return errInvalidEdit
		}
		order[i] = i
	}
	slices.SortStableFunc(order, func(left, right int) int {
		a, b := record(rows[left])[s.Field], record(rows[right])[s.Field]
		if a == nil || b == nil {
			return cmp.Compare(boolInt(a == nil), boolInt(b == nil))
		}
		x, xok := editNumber(a)
		y, yok := editNumber(b)
		diff := 0
		switch {
		case xok && yok:
			diff = cmp.Compare(x, y)
		case xok != yok:
			diff = cmp.Compare(boolInt(yok), boolInt(xok))
		default:
			diff = strings.Compare(fmt.Sprint(a), fmt.Sprint(b))
		}
		if s.Desc {
			return -diff
		}
		return diff
	})
	binding := record(data["binding"])
	if raw, bound := binding["row_keys"]; bound {
		keys := list(raw)
		if len(keys) != len(rows) {
			return errInvalidEdit
		}
		ordered := make([]any, len(keys))
		seen := make(map[string]bool, len(keys))
		for i, src := range order {
			key := str(keys[src])
			if strings.TrimSpace(key) == "" || seen[key] {
				return errInvalidEdit
			}
			seen[key] = true
			ordered[i] = key
		}
		binding = maps.Clone(binding)
		binding["row_keys"] = ordered
		data["binding"] = binding
	}
	sorted := make([]any, len(rows))
	for i, src := range order {
		sorted[i] = maps.Clone(record(rows[src]))
	}
	data["rows"] = sorted
	return nil
}

// Each valid query bound overrides the corresponding observed sample bound.
func editWindowBounds(raw any, first, last float64) (float64, float64) {
	window := record(raw)
	bound := func(v any) (float64, bool) {
		if _, ok := v.(json.Number); ok {
			return editNumber(v)
		}
		return timestamp(v)
	}
	if start, ok := bound(window["start"]); ok {
		first = start
	}
	if end, ok := bound(window["end"]); ok {
		last = end
	}
	if pair := list(raw); len(pair) == 2 {
		if start, ok := editNumber(pair[0]); ok {
			first = start
		}
		if end, ok := editNumber(pair[1]); ok {
			last = end
		}
	}
	return first, last
}

func (e BlockEdit) projectSeries(b *ResolvedBlock) error {
	data := record(b.Data)
	// Time series carry their own identities in labels. A discrete row key
	// or aggregate cannot be reinterpreted as a series or a narrower window.
	binding := record(data["binding"])
	if binding["row_keys"] != nil || binding["aggregate"] != nil || binding["denominator"] != nil {
		return errInvalidEdit
	}
	if binding != nil {
		data["binding"] = maps.Clone(binding)
	}
	lines := list(data["series"])
	indices := e.Series
	if indices == nil {
		indices = make([]int, len(lines))
		for i := range lines {
			indices[i] = i
		}
	}
	if len(indices) == 0 || len(indices) > len(lines) {
		return errInvalidEdit
	}
	out := make([]any, 0, len(indices))
	changed := len(indices) != len(lines)
	partial := false
	seen := map[int]bool{}
	samples := 0
	first, last := math.Inf(1), math.Inf(-1)
	if w := e.Window; w != nil {
		if data["time_x"] == false || w.FromMS == nil || w.ToMS == nil || *w.FromMS < 0 || *w.ToMS < *w.FromMS || *w.ToMS > 253402300799999 {
			return errInvalidEdit
		}
	}
	for position, i := range indices {
		if i < 0 || i >= len(lines) || seen[i] || record(lines[i]) == nil {
			return errInvalidEdit
		}
		seen[i] = true
		changed = changed || i != position
		line := maps.Clone(record(lines[i]))
		if labels := record(line["labels"]); labels != nil {
			line["labels"] = maps.Clone(labels)
		}
		if w := e.Window; w != nil {
			rawPoints := list(line["points"])
			originals := list(line["original_points"])
			if line["original_points"] != nil && (originals == nil || len(originals) != len(rawPoints)) {
				return errInvalidEdit
			}
			points := make([]any, 0, len(rawPoints))
			var selectedOriginals []any
			if originals != nil {
				selectedOriginals = make([]any, 0, len(originals))
			}
			for j, raw := range rawPoints {
				p := list(raw)
				if len(p) != 2 {
					return errInvalidEdit
				}
				x, ok := editNumber(p[0])
				if !ok {
					return errInvalidEdit
				}
				// Unit-normalized version comparisons read original_points. Keep
				// exactly the displayed timestamps, including any gap markers.
				var original []any
				if originals != nil {
					original = list(originals[j])
					if len(original) != 2 || (original[1] == nil) != (p[1] == nil) {
						return errInvalidEdit
					}
					if at, ok := editNumber(original[0]); !ok || at != x {
						return errInvalidEdit
					}
				}
				first, last = min(first, x), max(last, x)
				if x >= float64(*w.FromMS) && x <= float64(*w.ToMS) {
					points = append(points, slices.Clone(p))
					if original != nil {
						selectedOriginals = append(selectedOriginals, slices.Clone(original))
					}
					if p[1] != nil {
						samples++
					}
				}
			}
			line["points"] = points
			if originals != nil {
				line["original_points"] = selectedOriginals
			}
			changed = changed || len(points) != len(rawPoints)
			partial = partial || trueValue(record(line["coverage"])["partial"])
			if coverage := windowSeriesCoverage(line, points, *w.FromMS, *w.ToMS); coverage != nil {
				line["coverage"] = coverage
			} else {
				delete(line, "coverage")
			}
		}
		out = append(out, line)
	}
	if w := e.Window; w != nil {
		// A view may narrow an existing query window, never extend it.
		first, last = editWindowBounds(data["window"], first, last)
		if samples == 0 || float64(*w.FromMS) < first || float64(*w.ToMS) > last {
			return errInvalidEdit
		}
		changed = changed || float64(*w.FromMS) != first || float64(*w.ToMS) != last
	}
	// Only invalidate facts after validating the entire selection. A proposal
	// can repeat the current series and bounds alongside a presentation edit.
	if !changed {
		return nil
	}
	if w := e.Window; w != nil {
		start, end := chartTime(float64(*w.FromMS)), chartTime(float64(*w.ToMS))
		data["window"] = map[string]any{"start": start, "end": end}
		delete(data, "annotations")
		if b.Subject != nil {
			subject := *b.Subject
			subject.Window = start + " – " + end
			b.Subject = &subject
		}
	}
	data["series"] = out
	// Preserve the fact that the source itself was incomplete.
	if n, _ := editNumber(record(data["coverage"])["partial"]); partial || n > 0 {
		data["partial"] = true
	}
	delete(data, "coverage")
	delete(data, "highlight")
	if e.Takeaway == nil {
		b.Takeaway = ""
	}
	b.Interpolations = slices.DeleteFunc(slices.Clone(b.Interpolations), func(i Interpolation) bool { return i.At == "takeaway" })
	if data["partial"] == true {
		b.Truncated = true
	}
	return nil
}
