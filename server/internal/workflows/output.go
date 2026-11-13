package workflows

import (
	"encoding/json"
	"fmt"
	"slices"
	"sort"
	"strconv"
	"unicode/utf8"
)

const maxCutPaths = 64

// encodeOutput also caps stored step input. Large objects keep their top-level keys; cut records
// the paths that lost data, relative to the output root. An empty path marks the whole output.
func encodeOutput(value any) (raw []byte, cut [][]string, err error) {
	if value == nil {
		return nil, nil, nil
	}
	raw, err = json.Marshal(value)
	if err != nil || len(raw) <= maxOutputBytes {
		return raw, nil, err
	}
	return shrink(raw)
}

type reduction struct {
	size  int
	path  []string
	apply func()
}

// shrink reduces the largest strings and lists first, for at most sixteen passes. When that
// cannot fit the object, data and then the largest remaining top-level members become short
// truncation markers. Top-level keys are never removed. Condition output is already bounded and
// never reaches this path, so its boolean result remains available to the branch reader.
func shrink(raw []byte) ([]byte, [][]string, error) {
	var value any
	if err := decodeJSON(raw, &value); err != nil {
		return nil, nil, err
	}
	object, ok := value.(map[string]any)
	if !ok {
		return nil, nil, fmt.Errorf("oversized workflow value must be an object")
	}
	var cut [][]string
	for pass := 0; pass < 16; pass++ {
		var candidates []reduction
		for _, key := range sortedNames(object) {
			collectReductions(object[key], []string{key}, func(v any) { object[key] = v }, &candidates)
		}
		if len(candidates) == 0 {
			break
		}
		sort.SliceStable(candidates, func(i, j int) bool { return candidates[i].size > candidates[j].size })
		for _, candidate := range candidates {
			candidate.apply()
			cut = mergeCutPaths(cut, [][]string{candidate.path})
			var err error
			raw, err = json.Marshal(object)
			if err != nil {
				return nil, cut, err
			}
			if len(raw) <= maxOutputBytes {
				return raw, cut, nil
			}
		}
	}
	const marker = "[truncated]"
	if _, exists := object["data"]; exists {
		object["data"] = marker
		cut = mergeCutPaths(cut, [][]string{{"data"}})
		raw, err := json.Marshal(object)
		if err != nil || len(raw) <= maxOutputBytes {
			return raw, cut, err
		}
	}
	var members []reduction
	for _, key := range sortedNames(object) {
		member, err := json.Marshal(object[key])
		if err != nil {
			return nil, cut, err
		}
		members = append(members, reduction{size: len(member), path: []string{key}, apply: func() { object[key] = marker }})
	}
	sort.SliceStable(members, func(i, j int) bool { return members[i].size > members[j].size })
	for _, member := range members {
		member.apply()
		cut = mergeCutPaths(cut, [][]string{member.path})
		raw, err := json.Marshal(object)
		if err != nil || len(raw) <= maxOutputBytes {
			return raw, cut, err
		}
	}
	return nil, cut, fmt.Errorf("workflow object keys exceed output limit")
}

func collectReductions(value any, path []string, replace func(any), candidates *[]reduction) {
	switch v := value.(type) {
	case string:
		if len(v) > 1024 {
			shortened := cutText(v, 1024) + "…"
			if shortened != v {
				*candidates = append(*candidates, reduction{size: len(v), path: slices.Clone(path), apply: func() { replace(shortened) }})
			}
		}
	case []any:
		if len(v) > 4 {
			raw, _ := json.Marshal(v)
			*candidates = append(*candidates, reduction{size: len(raw), path: slices.Clone(path), apply: func() { replace(v[:len(v)/2]) }})
			return // Visit retained children on the next pass, after their parent's list was cut.
		}
		for i, child := range v {
			collectReductions(child, append(path, strconv.Itoa(i)), func(value any) { v[i] = value }, candidates)
		}
	case map[string]any:
		for _, key := range sortedNames(v) {
			collectReductions(v[key], append(path, key), func(value any) { v[key] = value }, candidates)
		}
	}
}

// mergeCutPaths keeps a bounded set; too many paths collapse to the output root.
func mergeCutPaths(groups ...[][]string) [][]string {
	cut := make([][]string, 0)
	for _, group := range groups {
		for _, path := range group {
			if len(path) == 0 {
				return [][]string{{}}
			}
			if slices.ContainsFunc(cut, func(existing []string) bool { return slices.Equal(existing, path) }) {
				continue
			}
			cut = append(cut, path)
			if len(cut) > maxCutPaths {
				return [][]string{{}}
			}
		}
	}
	return cut
}

func cutText(s string, limit int) string {
	if len(s) <= limit {
		return s
	}
	end := limit
	for end > 0 && !utf8.RuneStart(s[end]) {
		end--
	}
	return s[:end]
}
