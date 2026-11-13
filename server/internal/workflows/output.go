package workflows

import (
	"encoding/json"
	"fmt"
	"sort"
	"unicode/utf8"
)

// encodeOutput also caps stored step input. Large objects keep their top-level keys so callers
// can still read retained members; the bool records whether any data had to be discarded.
func encodeOutput(value any) ([]byte, bool, error) {
	if value == nil {
		return nil, false, nil
	}
	raw, err := json.Marshal(value)
	if err != nil || len(raw) <= maxOutputBytes {
		return raw, false, err
	}
	raw, err = shrink(raw)
	return raw, true, err
}

type reduction struct {
	size  int
	apply func()
}

// shrink reduces the largest strings and lists first, for at most sixteen passes. When that
// cannot fit the object, data and then the largest remaining top-level members become short
// truncation markers. Top-level keys are never removed. Condition output is already bounded and
// never reaches this path, so its boolean result remains available to the branch reader.
func shrink(raw []byte) ([]byte, error) {
	var value any
	if err := decodeJSON(raw, &value); err != nil {
		return nil, err
	}
	object, ok := value.(map[string]any)
	if !ok {
		return nil, fmt.Errorf("oversized workflow value must be an object")
	}
	for pass := 0; pass < 16; pass++ {
		var candidates []reduction
		for _, key := range sortedNames(object) {
			collectReductions(object[key], func(v any) { object[key] = v }, &candidates)
		}
		if len(candidates) == 0 {
			break
		}
		sort.SliceStable(candidates, func(i, j int) bool { return candidates[i].size > candidates[j].size })
		for _, candidate := range candidates {
			candidate.apply()
			var err error
			raw, err = json.Marshal(object)
			if err != nil {
				return nil, err
			}
			if len(raw) <= maxOutputBytes {
				return raw, nil
			}
		}
	}
	const marker = "[truncated]"
	if _, exists := object["data"]; exists {
		object["data"] = marker
		raw, err := json.Marshal(object)
		if err != nil || len(raw) <= maxOutputBytes {
			return raw, err
		}
	}
	var members []reduction
	for _, key := range sortedNames(object) {
		member, err := json.Marshal(object[key])
		if err != nil {
			return nil, err
		}
		members = append(members, reduction{size: len(member), apply: func() { object[key] = marker }})
	}
	sort.SliceStable(members, func(i, j int) bool { return members[i].size > members[j].size })
	for _, member := range members {
		member.apply()
		raw, err := json.Marshal(object)
		if err != nil || len(raw) <= maxOutputBytes {
			return raw, err
		}
	}
	return nil, fmt.Errorf("workflow object keys exceed output limit")
}

func collectReductions(value any, replace func(any), candidates *[]reduction) {
	switch v := value.(type) {
	case string:
		if len(v) > 1024 {
			shortened := cutText(v, 1024) + "…"
			if shortened != v {
				*candidates = append(*candidates, reduction{size: len(v), apply: func() { replace(shortened) }})
			}
		}
	case []any:
		if len(v) > 4 {
			raw, _ := json.Marshal(v)
			*candidates = append(*candidates, reduction{size: len(raw), apply: func() { replace(v[:len(v)/2]) }})
			return // Visit retained children on the next pass, after their parent's list was cut.
		}
		for i, child := range v {
			collectReductions(child, func(value any) { v[i] = value }, candidates)
		}
	case map[string]any:
		for _, key := range sortedNames(v) {
			collectReductions(v[key], func(value any) { v[key] = value }, candidates)
		}
	}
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
