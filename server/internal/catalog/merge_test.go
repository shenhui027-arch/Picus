package catalog

import (
	"slices"
	"testing"
)

func TestMergeKeepsOrderAndAppliesRepeatedAdditions(t *testing.T) {
	type item struct {
		key, label string
		values     []int
	}
	base := []item{{key: "a"}, {key: "b", label: "old", values: []int{1}}}
	additions := []item{
		{key: "b", label: "new", values: []int{2, 1}},
		{key: "c"},
		{key: "b", values: []int{2, 3}},
	}
	merged, err := Merge(base, additions, func(x item) string { return x.key },
		func(current, add item, exists bool, _ int) (item, error) {
			if !exists {
				return add, nil
			}
			if add.label != "" {
				current.label = add.label
			}
			current.values = AppendUnique(current.values, add.values, func(value int) int { return value })
			return current, nil
		})
	if err != nil {
		t.Fatal(err)
	}
	var keys []string
	for _, x := range merged {
		keys = append(keys, x.key)
	}
	if !slices.Equal(keys, []string{"a", "b", "c"}) {
		t.Fatalf("keys = %v", keys)
	}
	if got := merged[1]; got.label != "new" || !slices.Equal(got.values, []int{1, 2, 3}) {
		t.Errorf("merged b = %+v", got)
	}
	merged[1].values[0] = 99
	if got := base[1]; got.label != "old" || !slices.Equal(got.values, []int{1}) {
		t.Errorf("base b = %+v", got)
	}
}
