package topology

import (
	"fmt"
	"math"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"testing"

	"picus/internal/topology/discover"
)

// overrideFixture: entry nginx calls web-a and web-b; both use mysql; web-b also calls audit.
func overrideFixture() *graph {
	f := newFixture()
	mapFixtureNode(f, 1, MapKindService, "nginx", "", 0)[discover.AttrEntry] = true
	f.node(2, MapKindService, "web-a", 0)
	f.node(3, MapKindService, "web-b", 0)
	mapFixtureNode(f, 4, MapKindMiddleware, "mysql", "mysql", 0)
	f.node(5, MapKindService, "audit", 0)
	mapFixtureEdge(f, 1, 1, 2, relationCalls, "traces", nil)
	mapFixtureEdge(f, 2, 1, 3, relationCalls, "traces", nil)
	f.edge(3, 2, 4, relationTalksTo, nil, 0)
	f.edge(4, 3, 4, relationTalksTo, nil, 0)
	mapFixtureEdge(f, 5, 3, 5, relationCalls, "traces", nil)
	return build(f.snap, staleAfter, true, false)
}

func hasComponent(view MapView, key string) bool {
	return slices.ContainsFunc(view.Components, func(c MapComponent) bool { return c.Key == key })
}

func linkPairs(view MapView) []string {
	var out []string
	for _, l := range view.Links {
		out = append(out, l.From+" -> "+l.To)
	}
	return out
}

func TestOverrideMergeJoinsLinks(t *testing.T) {
	g := overrideFixture()
	view := buildMapWith(g, nil, "", []mapOverride{
		{ID: 1, ComponentKey: "service://web-b", Action: OverrideMergeInto, Value: "service://web-a"},
	})
	if hasComponent(view, "service://web-b") {
		t.Fatalf("merged source still shown: %+v", view.Components)
	}
	c := mapComponent(t, view, "service://web-a")
	if !slices.Equal(c.NodeIDs, []int64{2, 3}) || c.Instances != 2 || !slices.Equal(c.Overrides, []string{OverrideMergeInto}) {
		t.Fatalf("merged component = %+v", c)
	}
	want := []string{"service://nginx -> service://web-a", "service://web-a -> service://audit", "service://web-a -> unit:4"}
	if got := linkPairs(view); !slices.Equal(got, want) {
		t.Fatalf("links = %v, want %v", got, want)
	}
	if !slices.Equal(view.Links[0].EdgeIDs, []string{"e1", "e2"}) {
		t.Fatalf("joined link edges = %v", view.Links[0].EdgeIDs)
	}
	if len(view.StaleOverrides) != 0 {
		t.Fatalf("stale = %v", view.StaleOverrides)
	}
	if mapComponent(t, buildMap(g, nil), "service://web-b").Overrides != nil {
		t.Fatal("overrides marked without overrides")
	}
}

func TestOverrideMergeChainAndCycle(t *testing.T) {
	g := overrideFixture()
	view := buildMapWith(g, nil, "", []mapOverride{
		{ID: 1, ComponentKey: "service://web-b", Action: OverrideMergeInto, Value: "service://web-a"},
		{ID: 2, ComponentKey: "service://web-a", Action: OverrideMergeInto, Value: "service://audit"},
		{ID: 3, ComponentKey: "service://nginx", Action: OverrideMergeInto, Value: "service://missing"},
	})
	if hasComponent(view, "service://web-a") || hasComponent(view, "service://web-b") {
		t.Fatalf("chain not folded: %+v", view.Components)
	}
	if c := mapComponent(t, view, "service://audit"); !slices.Equal(c.NodeIDs, []int64{2, 3, 5}) || c.Instances != 3 {
		t.Fatalf("chain target = %+v", c)
	}
	if got := linkPairs(view); !slices.Equal(got, []string{"service://audit -> unit:4", "service://nginx -> service://audit"}) {
		t.Fatalf("links = %v", got)
	}
	if !slices.Equal(view.StaleOverrides, []int64{3}) {
		t.Fatalf("stale = %v, want the missing target", view.StaleOverrides)
	}

	cycle := buildMapWith(g, nil, "", []mapOverride{
		{ID: 1, ComponentKey: "service://web-a", Action: OverrideMergeInto, Value: "service://web-b"},
		{ID: 2, ComponentKey: "service://web-b", Action: OverrideMergeInto, Value: "service://web-a"},
	})
	if !hasComponent(cycle, "service://web-a") || !hasComponent(cycle, "service://web-b") ||
		!slices.Equal(cycle.StaleOverrides, []int64{1, 2}) {
		t.Fatalf("cycle applied: components %+v stale %v", cycle.Components, cycle.StaleOverrides)
	}
}

func TestOverrideHideDropsLinks(t *testing.T) {
	g := overrideFixture()
	view := buildMapWith(g, nil, "", []mapOverride{
		{ID: 1, ComponentKey: "service://web-b", Action: OverrideHide},
		{ID: 2, ComponentKey: "service://gone", Action: OverrideHide},
	})
	if hasComponent(view, "service://web-b") {
		t.Fatal("hidden component shown")
	}
	for _, l := range view.Links {
		if l.From == "service://web-b" || l.To == "service://web-b" {
			t.Fatalf("hidden component still linked: %+v", l)
		}
	}
	if got := linkPairs(view); !slices.Equal(got, []string{"service://nginx -> service://web-a", "service://web-a -> unit:4"}) {
		t.Fatalf("links = %v", got)
	}
	if !slices.Equal(view.StaleOverrides, []int64{2}) {
		t.Fatalf("stale = %v", view.StaleOverrides)
	}
}

func TestOverrideSetSystemAndRename(t *testing.T) {
	g := overrideFixture()
	before := buildMap(g, nil)
	if len(before.Systems) != 1 || !before.Systems[0].Derived {
		t.Fatalf("derived systems = %+v", before.Systems)
	}
	overrides := []mapOverride{
		{ID: 1, ComponentKey: "service://web-b", Action: OverrideSetSystem, Value: "审计"},
		{ID: 2, ComponentKey: "service://audit", Action: OverrideSetSystem, Value: "审计"},
		{ID: 3, ComponentKey: "service://audit", Action: OverrideRename, Value: "审计服务"},
		{ID: 4, ComponentKey: "service://nowhere", Action: OverrideRename, Value: "x"},
	}
	view := buildMapWith(g, nil, "", overrides)
	const manual = "manual:审计"
	if len(view.Systems) != 2 || view.Systems[0].ID != before.Systems[0].ID || view.Systems[1].ID != manual ||
		view.Systems[1].Name != "审计" || view.Systems[1].Derived ||
		!slices.Equal(view.Systems[1].EntryIDs, []string{"service://web-b"}) {
		t.Fatalf("systems = %+v", view.Systems)
	}
	audit := mapComponent(t, view, "service://audit")
	if audit.Name != "审计服务" || !slices.Equal(audit.SystemIDs, []string{manual}) ||
		!slices.Equal(audit.Overrides, []string{OverrideRename, OverrideSetSystem}) {
		t.Fatalf("audit = %+v", audit)
	}
	if !slices.Equal(view.StaleOverrides, []int64{4}) {
		t.Fatalf("stale = %v", view.StaleOverrides)
	}

	filtered := buildMapWith(g, nil, manual, overrides)
	if len(filtered.Systems) != 1 || filtered.Systems[0].ID != manual || len(filtered.Components) != 2 ||
		!slices.Equal(linkPairs(filtered), []string{"service://web-b -> service://audit"}) {
		t.Fatalf("filtered = %+v", filtered)
	}
	if !slices.Equal(filtered.StaleOverrides, []int64{4}) {
		t.Fatalf("filtered stale = %v", filtered.StaleOverrides)
	}

	// Moving every member out removes the derived system.
	var all []mapOverride
	for i, key := range []string{"service://nginx", "service://web-a", "service://web-b", "service://audit", "unit:4"} {
		all = append(all, mapOverride{ID: int64(i + 1), ComponentKey: key, Action: OverrideSetSystem, Value: "全部"})
	}
	view = buildMapWith(g, nil, "", all)
	if len(view.Systems) != 1 || view.Systems[0].ID != "manual:全部" ||
		!slices.Equal(view.Systems[0].EntryIDs, []string{"service://nginx"}) {
		t.Fatalf("systems after moving every member = %+v", view.Systems)
	}
}

func TestOverrideSetSystemJoinsExistingName(t *testing.T) {
	g := overrideFixture()
	before := buildMap(g, nil)
	derived := before.Systems[0]
	view := buildMapWith(g, nil, "", []mapOverride{
		{ID: 1, ComponentKey: "service://audit", Action: OverrideSetSystem, Value: "审计"},
		{ID: 2, ComponentKey: "service://web-b", Action: OverrideSetSystem, Value: derived.Name},
	})
	if len(view.Systems) != 2 {
		t.Fatalf("systems = %+v", view.Systems)
	}
	webB := mapComponent(t, view, "service://web-b")
	if !slices.Equal(webB.SystemIDs, []string{derived.ID}) {
		t.Fatalf("web-b joined %v, want the existing %s", webB.SystemIDs, derived.ID)
	}
}

func TestNormalizeOverride(t *testing.T) {
	merges := map[string]string{"service://b": "service://c"}
	long := strings.Repeat("名", 81)
	for _, tc := range []struct {
		name string
		req  overrideRequest
		code string
	}{
		{"rename", overrideRequest{" service://a ", "rename", " 新名字 "}, ""},
		{"rename empty", overrideRequest{"service://a", "rename", "  "}, "topology.invalid_override_value"},
		{"rename too long", overrideRequest{"service://a", "rename", long}, "topology.invalid_override_value"},
		{"rename 80", overrideRequest{"service://a", "rename", long[len("名"):]}, ""},
		{"hide", overrideRequest{"unit:3", "hide", ""}, ""},
		{"hide with value", overrideRequest{"unit:3", "hide", "x"}, "topology.invalid_override_value"},
		{"merge", overrideRequest{"service://a", "merge_into", "service://b"}, ""},
		{"merge self", overrideRequest{"service://a", "merge_into", "service://a"}, "topology.invalid_override_value"},
		{"merge empty", overrideRequest{"service://a", "merge_into", ""}, "topology.invalid_override_value"},
		{"merge two-cycle", overrideRequest{"service://c", "merge_into", "service://b"}, "topology.override_cycle"},
		{"merge chain ok", overrideRequest{"service://c", "merge_into", "service://a"}, ""},
		{"merge replaces own", overrideRequest{"service://b", "merge_into", "service://d"}, ""},
		{"set_system", overrideRequest{"service://a", "set_system", "订单"}, ""},
		{"set_system empty", overrideRequest{"service://a", "set_system", ""}, "topology.invalid_override_value"},
		{"unknown action", overrideRequest{"service://a", "delete", ""}, "topology.invalid_override_action"},
		{"empty key", overrideRequest{" ", "hide", ""}, "topology.invalid_override_key"},
		{"control key", overrideRequest{"a\x00b", "hide", ""}, "topology.invalid_override_key"},
		{"long key", overrideRequest{strings.Repeat("k", 513), "hide", ""}, "topology.invalid_override_key"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, bad := normalizeOverride(tc.req, merges)
			code := ""
			if bad != nil {
				code = bad.code
			}
			if code != tc.code {
				t.Fatalf("code = %q, want %q", code, tc.code)
			}
			if bad == nil && (got.ComponentKey != strings.TrimSpace(tc.req.ComponentKey) || got.Value != strings.TrimSpace(tc.req.Value)) {
				t.Fatalf("not trimmed: %+v", got)
			}
		})
	}
	// A chain that would close through stored merges is a cycle too.
	chain := map[string]string{"service://b": "service://c", "service://c": "service://d"}
	if _, bad := normalizeOverride(overrideRequest{"service://d", "merge_into", "service://b"}, chain); bad == nil || bad.code != "topology.override_cycle" {
		t.Fatalf("long cycle accepted: %v", bad)
	}
}

func TestLayoutChecks(t *testing.T) {
	for scope, want := range map[string]bool{
		"all": true, "app:12": true, "manual:shop/v1.2_x-y": true, "": false, "a b": false, "订单": false,
		strings.Repeat("a", 200): true, strings.Repeat("a", 201): false, "a?b": false,
	} {
		if got := validLayoutScope(scope); got != want {
			t.Errorf("validLayoutScope(%q) = %t, want %t", scope, got, want)
		}
	}
	point := func(x, y float64) layoutPoint { return layoutPoint{X: &x, Y: &y} }
	big := map[string]layoutPoint{}
	for i := range maxLayoutKeys + 1 {
		big[fmt.Sprintf("unit:%d", i)] = point(1, 2)
	}
	for name, tc := range map[string]struct {
		positions map[string]layoutPoint
		code      string
	}{
		"ok":        {map[string]layoutPoint{"service://a": point(-10.5, 3e6)}, ""},
		"empty ok":  {map[string]layoutPoint{}, ""},
		"missing":   {nil, "topology.invalid_layout"},
		"nan":       {map[string]layoutPoint{"a": point(math.NaN(), 0)}, "topology.invalid_layout"},
		"inf":       {map[string]layoutPoint{"a": point(0, math.Inf(1))}, "topology.invalid_layout"},
		"no y":      {map[string]layoutPoint{"a": {X: new(float64)}}, "topology.invalid_layout"},
		"empty key": {map[string]layoutPoint{"": point(0, 0)}, "topology.invalid_layout"},
		"too many":  {big, "topology.layout_too_large"},
	} {
		bad := checkLayout(tc.positions)
		code := ""
		if bad != nil {
			code = bad.code
		}
		if code != tc.code {
			t.Errorf("%s: code = %q, want %q", name, code, tc.code)
		}
	}
}

// The HTTP flow against the database; skipped without PICUS_TEST_DATABASE_URL.
func TestOverridesAndLayoutsHTTP(t *testing.T) {
	e := setup(t)
	var saved mapOverride
	body := map[string]string{"component_key": "service://web-b", "action": "merge_into", "value": "service://web-a"}
	if code := e.do("POST", "/api/v1/topology/overrides", "viewer", body, nil); code != http.StatusForbidden {
		t.Fatalf("viewer save: %d", code)
	}
	if code := e.do("POST", "/api/v1/topology/overrides", "operator", body, &saved); code != http.StatusOK ||
		saved.ID == 0 || saved.CreatedBy != operatorName || saved.Value != "service://web-a" {
		t.Fatalf("save: %d %+v", code, saved)
	}
	var failure struct {
		Code string `json:"code"`
	}
	back := map[string]string{"component_key": "service://web-a", "action": "merge_into", "value": "service://web-b"}
	if code := e.do("POST", "/api/v1/topology/overrides", "operator", back, &failure); code != http.StatusBadRequest {
		t.Fatalf("cycle: %d %+v", code, failure)
	}
	body["value"] = "service://web-c"
	var replaced mapOverride
	if code := e.do("POST", "/api/v1/topology/overrides", "operator", body, &replaced); code != http.StatusOK ||
		replaced.ID != saved.ID || replaced.Value != "service://web-c" {
		t.Fatalf("upsert: %d %+v", code, replaced)
	}
	var list struct {
		Items []mapOverride `json:"items"`
	}
	if code := e.do("GET", "/api/v1/topology/overrides", "viewer", nil, &list); code != http.StatusOK ||
		len(list.Items) != 1 || list.Items[0].Value != "service://web-c" {
		t.Fatalf("list: %d %+v", code, list)
	}
	path := "/api/v1/topology/overrides/" + strconv.FormatInt(saved.ID, 10)
	if code := e.do("DELETE", path, "operator", nil, nil); code != http.StatusNoContent {
		t.Fatalf("delete: %d", code)
	}
	if code := e.do("DELETE", path, "operator", nil, nil); code != http.StatusNotFound {
		t.Fatalf("delete again: %d", code)
	}

	var layout struct {
		Scope     string                        `json:"scope"`
		Positions map[string]map[string]float64 `json:"positions"`
		UpdatedAt *string                       `json:"updated_at"`
	}
	if code := e.do("GET", "/api/v1/topology/layouts/app:1", "viewer", nil, &layout); code != http.StatusOK ||
		layout.Scope != "app:1" || layout.Positions == nil || len(layout.Positions) != 0 || layout.UpdatedAt != nil {
		t.Fatalf("empty layout: %d %+v", code, layout)
	}
	put := map[string]any{"positions": map[string]any{"service://a": map[string]float64{"x": 1.5, "y": -2}}}
	if code := e.do("PUT", "/api/v1/topology/layouts/app:1", "operator", put, nil); code != http.StatusOK {
		t.Fatalf("put: %d", code)
	}
	if code := e.do("GET", "/api/v1/topology/layouts/app:1", "viewer", nil, &layout); code != http.StatusOK ||
		layout.Positions["service://a"]["x"] != 1.5 || layout.UpdatedAt == nil {
		t.Fatalf("saved layout: %d %+v", code, layout)
	}
	if code := e.do("PUT", "/api/v1/topology/layouts/bad%20scope", "operator", put, nil); code != http.StatusBadRequest {
		t.Fatalf("bad scope: %d", code)
	}
	if code := e.do("DELETE", "/api/v1/topology/layouts/app:1", "operator", nil, nil); code != http.StatusNoContent {
		t.Fatalf("reset: %d", code)
	}
	if n := e.count(`SELECT count(*) FROM topology_layouts`); n != 0 {
		t.Fatalf("layouts after reset = %d", n)
	}
}
