package pages

import (
	"cmp"
	"encoding/json"
	"maps"
	"math/big"
	"reflect"
	"slices"
	"strconv"
	"strings"
)

type versionDiff struct {
	From       int           `json:"from"`
	To         int           `json:"to"`
	BeforePath string        `json:"before_path,omitempty"`
	AfterPath  string        `json:"after_path,omitempty"`
	Partial    bool          `json:"partial,omitempty"`
	Header     *headerDiff   `json:"header,omitempty"`
	Blocks     []blockChange `json:"blocks"`
}

type diffHeader struct {
	ResolvedHeader
	Object string `json:"object,omitempty"`
	Status string `json:"status"`
}

type headerDiff struct {
	Before diffHeader `json:"before"`
	After  diffHeader `json:"after"`
}

type blockChange struct {
	Key         string     `json:"key"`
	Changes     []string   `json:"changes"`
	Before      *diffBlock `json:"before,omitempty"`
	After       *diffBlock `json:"after,omitempty"`
	BeforeIndex *int       `json:"before_index,omitempty"`
	AfterIndex  *int       `json:"after_index,omitempty"`
}

type diffBlock struct {
	ResolvedBlock
	Provenance *FigureProvenance `json:"provenance,omitempty"`
}

// Attach only the public description of a visible figure, never the source
// record or the binding used to link rows in the interactive report.
func visibleDiffBlocks(s Snapshot, hide func(ResolvedBlock) bool) []diffBlock {
	blocks := slices.DeleteFunc(slices.Clone(s.Blocks), hide)
	projectVisibleTables(blocks, nil)
	figures := make(map[string]*FigureProvenance)
	for _, source := range s.Sources {
		if source.Kind == "show_ui" && source.Meta != nil && source.Meta.Provenance != nil {
			figures[source.Ref] = exportFigureProvenance(*source.Meta.Provenance)
		}
	}
	out := make([]diffBlock, len(blocks))
	for i, b := range blocks {
		if data := record(b.Data); b.Type == "chart" && data["binding"] != nil {
			view := maps.Clone(data)
			delete(view, "binding")
			b.Data = view
		}
		out[i].ResolvedBlock = b
		for _, ref := range b.Refs {
			if !b.Hidden && strings.HasPrefix(ref, "display:") {
				out[i].Provenance = figures[ref]
				break
			}
		}
	}
	return out
}

func compareVersions(before, after pageDetail) versionDiff {
	out := versionDiff{
		From:    before.Version,
		To:      after.Version,
		Partial: before.Partial || after.Partial,
		Blocks:  []blockChange{},
	}
	if before.headerVisible && after.headerVisible {
		hideBadge := func(b ResolvedField) bool {
			return before.hiddenBadges[badgeID(b)] || after.hiddenBadges[badgeID(b)]
		}
		left := diffHeader{before.Snapshot.Header, before.Object, before.Status}
		right := diffHeader{after.Snapshot.Header, after.Object, after.Status}
		left.Badges = slices.DeleteFunc(slices.Clone(left.Badges), hideBadge)
		right.Badges = slices.DeleteFunc(slices.Clone(right.Badges), hideBadge)
		if !reflect.DeepEqual(diffContent(left, left.Interpolations, false), diffContent(right, right.Interpolations, false)) {
			out.Header = &headerDiff{Before: left, After: right}
		}
	}

	// Drop a key on both sides if access to either version hides that block. Compare the
	// order of shared blocks so inserting or deleting a block doesn't report unrelated moves.
	hideBlock := func(b ResolvedBlock) bool { return before.hiddenBlocks[b.Key] || after.hiddenBlocks[b.Key] }
	left := visibleDiffBlocks(before.Snapshot, hideBlock)
	right := visibleDiffBlocks(after.Snapshot, hideBlock)
	positions := func(blocks []diffBlock) map[string]int {
		out := make(map[string]int, len(blocks))
		for i, b := range blocks {
			out[b.Key] = i
		}
		return out
	}
	leftPos, rightPos := positions(left), positions(right)
	leftRank := make(map[string]int)
	for i, b := range left {
		if _, ok := rightPos[b.Key]; ok {
			leftRank[b.Key] = len(leftRank)
		} else {
			out.Blocks = append(out.Blocks, blockChange{Key: b.Key, Changes: []string{"removed"}, Before: &left[i], BeforeIndex: &i})
		}
	}
	rightRank := 0
	for j, b := range right {
		i, ok := leftPos[b.Key]
		if !ok {
			out.Blocks = append(out.Blocks, blockChange{Key: b.Key, Changes: []string{"added"}, After: &right[j], AfterIndex: &j})
			continue
		}
		change := blockChange{Key: b.Key, Before: &left[i], After: &right[j], BeforeIndex: &i, AfterIndex: &j}
		if leftRank[b.Key] != rightRank {
			change.Changes = append(change.Changes, "moved")
		}
		rightRank++
		if !reflect.DeepEqual(diffContent(left[i], left[i].Interpolations, true), diffContent(b, b.Interpolations, true)) {
			change.Changes = append(change.Changes, "changed")
		}
		if len(change.Changes) != 0 {
			out.Blocks = append(out.Blocks, change)
		}
	}
	return out
}

// Project after the two versions' permissions have been intersected, before
// comparing or returning either side. Never rewrite the persisted edit input.
func projectVisibleTables(blocks []ResolvedBlock, detail *pageDetail) {
	for i := range blocks {
		b := &blocks[i]
		switch b.Type {
		case "table":
			b.Interpolations = visibleTableInterpolations(b.Interpolations)
			view := visibleTableData(b.Data)
			if detail != nil && view != nil {
				if binding := detail.tableBinding(*b, len(list(view["rows"]))); binding != nil {
					view["binding"] = binding
				}
			}
			b.Data = view
		case "visual_canvas", "compare_card", "what_if":
			b.Interpolations = visibleTableInterpolations(b.Interpolations)
			b.Data = visibleNativeBlockData(b.Type, b.Data)
		}
	}
}

func visibleTableInterpolations(values []Interpolation) []Interpolation {
	return slices.DeleteFunc(slices.Clone(values), func(v Interpolation) bool {
		return v.At != "title" && v.At != "takeaway"
	})
}

func diffContent(value any, interpolations []Interpolation, block bool) any {
	// Version content was already decoded from JSON. Round-trip typed fields as well as
	// generic block data so both use the same comparison rules.
	raw, _ := json.Marshal(value)
	var obj map[string]any
	_ = json.Unmarshal(raw, &obj)
	delete(obj, "interpolations")
	delete(obj, "key")
	values := make([]any, 0, len(interpolations))
	for i := len(interpolations) - 1; i >= 0; i-- {
		entry := interpolations[i]
		at := strings.TrimPrefix(entry.At, "header.")
		path := strings.FieldsFunc(at, func(r rune) bool { return r == '.' || r == '[' || r == ']' })
		if block && at != "title" && at != "takeaway" {
			path = append([]string{"data"}, path...)
		}
		replaceDiffText(obj, path, entry)
		values = append(values, []any{at, diffNumber(entry.Value, entry.Unit)})
	}
	if len(values) > 0 {
		obj["interpolations"] = values
	}
	return normalizeDiff(obj, "")
}

func replaceDiffText(node any, path []string, entry Interpolation) any {
	if len(path) == 0 {
		s, ok := node.(string)
		if !ok || entry.Start < 0 || entry.Start >= entry.End || entry.End > len(s) || s[entry.Start:entry.End] != entry.Text {
			return node
		}
		rest := s[entry.End:]
		if unit := readUnit(rest); unit != "" && entry.Unit != "" {
			if _, compatible := convertUnit(entry.Value, entry.Unit, unit); compatible {
				rest = rest[unitsAtStart.FindStringIndex(rest)[1]:]
			}
		}
		return s[:entry.Start] + "{{value}}" + rest
	}
	switch node := node.(type) {
	case map[string]any:
		if child, ok := node[path[0]]; ok {
			node[path[0]] = replaceDiffText(child, path[1:], entry)
		}
	case []any:
		if i, err := strconv.Atoi(path[0]); err == nil && i >= 0 && i < len(node) {
			node[i] = replaceDiffText(node[i], path[1:], entry)
		}
	}
	return node
}

type diffMeasurement struct{ dimension, value string }

func diffReading(value any, unit string, raw any, original string) any {
	if n, ok := numberValue(raw); ok && original != "" && value != nil {
		return diffNumber(n, original)
	}
	return diffNumber(value, unit)
}

func diffNumber(v any, unit string) any {
	n, ok := v.(float64)
	if !ok || unit == "" {
		return v
	}
	if unit == "pct" || unit == "percent" {
		unit = "%" // Legacy report labels for percentages, not fractions.
	}
	scale, ok := unitScales[unit]
	if !ok {
		return diffMeasurement{unit, strconv.FormatFloat(n, 'g', -1, 64)}
	}
	// Use decimal values for scaling so 1.234 s and 1234 ms compare exactly.
	value, _ := new(big.Rat).SetString(strconv.FormatFloat(n, 'g', -1, 64))
	factor, _ := new(big.Rat).SetString(strconv.FormatFloat(scale.factor, 'g', -1, 64))
	return diffMeasurement{scale.dimension, value.Mul(value, factor).RatString()}
}

func normalizeDiff(node any, inheritedUnit string) any {
	switch node := node.(type) {
	case []any:
		for i, child := range node {
			node[i] = normalizeDiff(child, inheritedUnit)
		}
	case map[string]any:
		for _, field := range []string{"title", "summary", "label", "finding"} {
			if str(node[field+"_key"]) != "" {
				delete(node, field)
			}
		}
		if str(node["label_key"]) != "" && node["result"] != nil {
			delete(node, "text") // localized checklist label
		}
		for _, field := range []string{"ref", "refs", "of_ref", "relative_time", "time_ago"} {
			delete(node, field)
		}
		unit := cmp.Or(str(node["unit"]), inheritedUnit)
		original := str(node["original_unit"])
		if value, ok := node["value"]; ok {
			node["value"] = diffReading(value, unit, node["original_value"], original)
		}
		// The visible series determines sample membership and gaps. Only a
		// matching frozen sample can supply a more precise original value.
		originals := list(node["original_points"])
		for i, point := range list(node["points"]) {
			pair := list(point)
			if len(pair) != 2 || pair[1] == nil {
				continue
			}
			var raw any
			if i < len(originals) {
				sample := list(originals[i])
				if at, ok := numberValue(pair[0]); ok && len(sample) == 2 && sample[0] == at {
					raw = sample[1]
				}
			}
			pair[1] = diffReading(pair[1], unit, raw, original)
		}
		if axes := list(node["axis_units"]); len(axes) == 2 {
			for _, value := range list(node["series"]) {
				series := record(value)
				if series != nil && str(series["unit"]) == "" {
					axis := 0
					if count(series["axis"]) == 1 {
						axis = 1
					}
					series["unit"] = str(axes[axis])
				}
				if label, ok := strings.CutSuffix(str(series["label"]), " ("+str(series["unit"])+")"); ok {
					series["label"] = label
				}
			}
		}
		if node["before"] != nil && node["after"] != nil {
			delete(node, "delta")
			delete(node, "change")
		}
		for _, field := range []string{"unit", "original_unit", "original_value", "original_points", "axis_units"} {
			delete(node, field)
		}
		for field, child := range node {
			// A declared table column such as "unit" is itself visible data.
			if field == "labels" || strings.HasSuffix(field, "_params") || field == "data" && node["type"] == "table" {
				continue
			}
			node[field] = normalizeDiff(child, unit)
		}
	}
	return node
}
