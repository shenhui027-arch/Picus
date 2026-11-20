package catalog

import "slices"

// Merge applies additions by key. Existing elements keep their positions and new keys
// are appended in input order. Apply receives each addition's original index for diagnostics.
// Apply defines how to merge fields and must not modify the inputs' referenced data.
func Merge[T any, K comparable](base, additions []T, key func(T) K, apply func(current, addition T, exists bool, index int) (T, error)) ([]T, error) {
	out := slices.Clone(base)
	positions := make(map[K]int, len(base)+len(additions))
	for i, item := range out {
		k := key(item)
		if _, exists := positions[k]; !exists {
			positions[k] = i
		}
	}
	var issues Errors
	for i, item := range additions {
		k := key(item)
		pos, exists := positions[k]
		var current T
		if exists {
			current = out[pos]
		}
		merged, err := apply(current, item, exists, i)
		if err != nil {
			issues.Add(err)
			continue
		}
		if exists {
			out[pos] = merged
		} else {
			positions[k] = len(out)
			out = append(out, merged)
		}
	}
	if err := issues.Err(); err != nil {
		return nil, err
	}
	return out, nil
}

// AppendUnique appends new keys in input order, keeping the first value for each key.
func AppendUnique[T any, K comparable](base, additions []T, key func(T) K) []T {
	out := slices.Clone(base)
	seen := make(map[K]bool, len(base)+len(additions))
	for _, item := range base {
		seen[key(item)] = true
	}
	for _, item := range additions {
		k := key(item)
		if !seen[k] {
			seen[k] = true
			out = append(out, item)
		}
	}
	return out
}
