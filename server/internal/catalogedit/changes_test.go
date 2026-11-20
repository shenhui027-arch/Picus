package catalogedit

import (
	"encoding/json"
	"reflect"
	"testing"
)

func TestChanges(t *testing.T) {
	for _, tc := range []struct {
		name          string
		before, after string
		want          []Change
	}{
		{"missing", "", "null", []Change{}},
		{"scalar", "80", "90", []Change{{Kind: "changed", Before: 80, After: 90}}},
		{"scalar added", "null", "false", []Change{{Kind: "added", After: false}}},
		{"scalar removed", "0", "", []Change{{Kind: "removed", Before: 0}}},
		{"mapping", "params: {cutoff: 80, old: true}", "params: {cutoff: 90, old: null, absent: null}", []Change{
			{Path: "params.cutoff", Kind: "changed", Before: 80, After: 90},
			{Path: "params.old", Kind: "removed", Before: true},
		}},
		{"added entry", "", "id: x\nparams: {cutoff: 90}", []Change{
			{Path: "id", Kind: "added", After: "x"},
			{Path: "params.cutoff", Kind: "added", After: 90},
		}},
		{"removed entry", "id: x\nparams: {cutoff: 90}", "", []Change{
			{Path: "id", Kind: "removed", Before: "x"},
			{Path: "params.cutoff", Kind: "removed", Before: 90},
		}},
		{"nested null map", "params: null", "params: {nested: {enabled: false}}", []Change{
			{Path: "params.nested.enabled", Kind: "added", After: false},
		}},
		{"set", "aliases: [x, y, q]", "aliases: [z, x, w]", []Change{
			{Path: "aliases", Kind: "added", Item: true, After: "z"},
			{Path: "aliases", Kind: "added", Item: true, After: "w"},
			{Path: "aliases", Kind: "removed", Item: true, Before: "y"},
			{Path: "aliases", Kind: "removed", Item: true, Before: "q"},
		}},
		{"set ignores order", "aliases: [x, y, y, 1]", "aliases: [1.0, y, x]", []Change{}},
		{"set added from null", "aliases: null", "aliases: [x]", []Change{
			{Path: "aliases", Kind: "added", Item: true, After: "x"},
		}},
		{"set removed to missing", "aliases: [x]", "{}", []Change{
			{Path: "aliases", Kind: "removed", Item: true, Before: "x"},
		}},
		{"keyed", "roles: [{name: x, id: same, port: 10}, {name: y, id: gone, port: 20}]",
			"roles: [{name: z, id: new, port: 30}, {name: x, id: same, port: 11}]", []Change{
				{Path: "roles[name=x].port", Kind: "changed", Before: 10, After: 11},
				{Path: "roles", Kind: "removed", Item: true, Before: map[string]any{"name": "y", "id": "gone", "port": 20}},
				{Path: "roles", Kind: "added", Item: true, After: map[string]any{"name": "z", "id": "new", "port": 30}},
			}},
		{"common numeric identity", "roles: [{name: false, id: 1, data: x}]", "roles: [{name: false, id: 1, data: y}]", []Change{
			{Path: "roles[id=1].data", Kind: "changed", Before: "x", After: "y"},
		}},
		{"keyed from missing", "{}", "roles: [{role: leader}]", []Change{
			{Path: "roles", Kind: "added", Item: true, After: map[string]any{"role": "leader"}},
		}},
		{"keyed to null", "roles: [{port: 80}]", "roles: null", []Change{
			{Path: "roles", Kind: "removed", Item: true, Before: map[string]any{"port": 80}},
		}},
		{"mixed identities", "entries: [{id: x}, {name: y}]", "entries: [{id: z}, {name: y}]", []Change{
			{Path: "entries", Kind: "changed", Before: []any{map[string]any{"id": "x"}, map[string]any{"name": "y"}},
				After: []any{map[string]any{"id": "z"}, map[string]any{"name": "y"}}},
		}},
		{"unkeyed list with missing side", "steps: [{min: 80}]", "steps: null", []Change{
			{Path: "steps", Kind: "changed", Before: []any{map[string]any{"min": 80}}, After: []any{}},
		}},
		{"mixed list", "steps: null", "steps: [{id: x}, 2]", []Change{
			{Path: "steps", Kind: "changed", Before: []any{}, After: []any{map[string]any{"id": "x"}, 2}},
		}},
		{"unkeyed numbers compare as JSON", "steps: [{min: 80}]", "steps: [{min: 80.0}]", []Change{}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			data := func(s string) []byte {
				if s == "" {
					return nil
				}
				return []byte(s)
			}
			if got := Changes(data(tc.before), data(tc.after)); !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("got %#v, want %#v", got, tc.want)
			}
		})
	}
}

func TestChangeJSONOmitsAbsentFields(t *testing.T) {
	changes := []Change{
		{Path: "enabled", Kind: "added", After: false},
		{Path: "steps", Kind: "removed", Item: true, Before: 0},
	}
	got, err := json.Marshal(changes)
	const want = `[{"path":"enabled","kind":"added","after":false},{"path":"steps","kind":"removed","item":true,"before":0}]`
	if err != nil || string(got) != want {
		t.Fatalf("json = %s, err = %v, want %s", got, err, want)
	}
}
