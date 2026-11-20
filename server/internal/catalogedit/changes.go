package catalogedit

import (
	"bytes"
	"encoding/json"
	"fmt"
	"maps"
	"math"
	"reflect"
	"slices"

	"gopkg.in/yaml.v3"
)

type Change struct {
	Path   string `json:"path"`
	Kind   string `json:"kind"`
	Item   bool   `json:"item,omitempty"`
	Before any    `json:"before,omitempty"`
	After  any    `json:"after,omitempty"`
}

// Changes compares the fields of two YAML entries. Nil denotes a missing entry.
func Changes(before, after []byte) []Change {
	changes := []Change{}
	a, errA := YAMLValue(before)
	b, errB := YAMLValue(after)
	if errA != nil || errB != nil {
		return changes
	}
	return diff(changes, "", a, b)
}

// YAMLValue decodes YAML into a value that can be serialized as JSON.
func YAMLValue(data []byte) (any, error) {
	if data == nil {
		return nil, nil
	}
	var value any
	if err := yaml.Unmarshal(data, &value); err != nil {
		return nil, err
	}
	return jsonValue(value)
}

func jsonValue(value any) (any, error) {
	switch v := value.(type) {
	case map[string]any:
		for key, child := range v {
			next, err := jsonValue(child)
			if err != nil {
				return nil, err
			}
			v[key] = next
		}
	case map[any]any:
		out := make(map[string]any, len(v))
		for key, child := range v {
			name := fmt.Sprint(key)
			if _, exists := out[name]; exists {
				return nil, fmt.Errorf("映射键 %q 转为 JSON 后重复", name)
			}
			next, err := jsonValue(child)
			if err != nil {
				return nil, err
			}
			out[name] = next
		}
		return out, nil
	case []any:
		for i, child := range v {
			next, err := jsonValue(child)
			if err != nil {
				return nil, err
			}
			v[i] = next
		}
	case float64:
		if math.IsInf(v, 0) || math.IsNaN(v) {
			return fmt.Sprint(v), nil
		}
	}
	return value, nil
}

func diff(out []Change, path string, before, after any) []Change {
	if reflect.DeepEqual(before, after) {
		return out
	}
	a, mapA := before.(map[string]any)
	b, mapB := after.(map[string]any)
	if (mapA || before == nil) && (mapB || after == nil) {
		keys := make(map[string]any, len(a)+len(b))
		maps.Copy(keys, a)
		maps.Copy(keys, b)
		for _, key := range slices.Sorted(maps.Keys(keys)) {
			child := key
			if path != "" {
				child = path + "." + key
			}
			out = diff(out, child, a[key], b[key])
		}
		return out
	}
	left, listA := before.([]any)
	right, listB := after.([]any)
	if (listA || before == nil) && (listB || after == nil) {
		return diffList(out, path, left, right)
	}
	switch {
	case before == nil:
		return append(out, Change{Path: path, Kind: "added", After: after})
	case after == nil:
		return append(out, Change{Path: path, Kind: "removed", Before: before})
	case reflect.DeepEqual(scalarValue(before), scalarValue(after)):
		return out
	default:
		return append(out, Change{Path: path, Kind: "changed", Before: before, After: after})
	}
}

func diffList(out []Change, path string, before, after []any) []Change {
	if scalarList(before) && scalarList(after) {
		left, right := scalarSet(before), scalarSet(after)
		for _, value := range after {
			if !left[scalarValue(value)] {
				out = append(out, Change{Path: path, Kind: "added", Item: true, After: value})
			}
		}
		for _, value := range before {
			if !right[scalarValue(value)] {
				out = append(out, Change{Path: path, Kind: "removed", Item: true, Before: value})
			}
		}
		return out
	}
	for _, name := range []string{"name", "id", "family", "role", "port"} {
		leftKeys, left := indexList(before, name)
		rightKeys, right := indexList(after, name)
		if left == nil || right == nil {
			continue
		}
		for _, key := range leftKeys {
			if next, exists := right[key]; exists {
				out = diff(out, fmt.Sprintf("%s[%s=%s]", path, name, key), left[key], next)
			} else {
				out = append(out, Change{Path: path, Kind: "removed", Item: true, Before: left[key]})
			}
		}
		for _, key := range rightKeys {
			if _, exists := left[key]; !exists {
				out = append(out, Change{Path: path, Kind: "added", Item: true, After: right[key]})
			}
		}
		return out
	}
	if before == nil {
		before = []any{}
	}
	if after == nil {
		after = []any{}
	}
	left, leftErr := json.Marshal(before)
	right, rightErr := json.Marshal(after)
	if leftErr == nil && rightErr == nil && bytes.Equal(left, right) {
		return out
	}
	return append(out, Change{Path: path, Kind: "changed", Before: before, After: after})
}

func scalarList(values []any) bool {
	return !slices.ContainsFunc(values, func(v any) bool { return v != nil && !reflect.TypeOf(v).Comparable() })
}

func scalarSet(values []any) map[any]bool {
	set := make(map[any]bool, len(values))
	for _, value := range values {
		set[scalarValue(value)] = true
	}
	return set
}

// JSON has one number type, even when YAML parsed a value as an integer.
func scalarValue(value any) any {
	switch v := value.(type) {
	case int:
		return float64(v)
	case int64:
		return float64(v)
	case uint64:
		return float64(v)
	default:
		return v
	}
}

func indexList(values []any, field string) ([]string, map[string]any) {
	keys := make([]string, 0, len(values))
	byKey := make(map[string]any, len(values))
	for _, value := range values {
		entry, ok := value.(map[string]any)
		if !ok {
			return nil, nil
		}
		var key string
		switch id := scalarValue(entry[field]).(type) {
		case string:
			key = id
		case float64:
			key = "0"
			if id != 0 {
				data, _ := json.Marshal(id)
				key = string(data)
			}
		default:
			return nil, nil
		}
		if _, exists := byKey[key]; !exists {
			keys = append(keys, key)
		}
		byKey[key] = value
	}
	return keys, byKey
}
