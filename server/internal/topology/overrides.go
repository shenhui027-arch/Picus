package topology

import (
	"cmp"
	"maps"
	"math"
	"slices"
	"strings"
	"time"
	"unicode/utf8"
)

// Manual corrections of the component map. Automatic recognition can split one component in two
// or put it in the wrong system; people correct it with overrides that buildMapWith applies to the
// computed map. Overrides are keyed by component key and never change the stored graph.
//
//	merge_into  fold the component into another one (value: the target component key)
//	hide        leave the component out of the map
//	set_system  put the component in a manual system (value: the system name)
//	rename      show the component under another name (value: the name)

const (
	OverrideRename    = "rename"
	OverrideHide      = "hide"
	OverrideMergeInto = "merge_into"
	OverrideSetSystem = "set_system"

	// manualSystemPrefix starts the ID of a system people made with set_system.
	manualSystemPrefix = "manual:"

	maxOverrideKey   = 512
	maxOverrideName  = 80
	maxLayoutScope   = 200
	maxLayoutKeys    = 2000
	maxLayoutKeySize = 512
)

var overrideActions = []string{OverrideRename, OverrideHide, OverrideMergeInto, OverrideSetSystem}

// mapOverride is one stored correction.
type mapOverride struct {
	ID           int64     `json:"id"`
	ComponentKey string    `json:"component_key"`
	Action       string    `json:"action"`
	Value        string    `json:"value"`
	CreatedBy    string    `json:"created_by"`
	CreatedAt    time.Time `json:"created_at"`
}

type overrideRequest struct {
	ComponentKey string `json:"component_key"`
	Action       string `json:"action"`
	Value        string `json:"value"`
}

// overrideError is a rejected override request: an API error code and its Chinese message.
type overrideError struct{ code, message string }

func (e *overrideError) Error() string { return e.message }

// normalizeOverride trims the request and checks it. merges are the stored merge_into overrides
// (source key -> target key); the request may replace the one of its own key.
func normalizeOverride(req overrideRequest, merges map[string]string) (overrideRequest, *overrideError) {
	req.ComponentKey = strings.TrimSpace(req.ComponentKey)
	req.Action = strings.TrimSpace(req.Action)
	req.Value = strings.TrimSpace(req.Value)
	if !validComponentKey(req.ComponentKey) {
		return req, &overrideError{"topology.invalid_override_key", "组件标识不正确"}
	}
	switch req.Action {
	case OverrideRename, OverrideSetSystem:
		if req.Value == "" || utf8.RuneCountInString(req.Value) > maxOverrideName {
			return req, &overrideError{"topology.invalid_override_value", "名称不能为空，且不超过 80 个字"}
		}
	case OverrideHide:
		if req.Value != "" {
			return req, &overrideError{"topology.invalid_override_value", "隐藏不需要填写值"}
		}
	case OverrideMergeInto:
		if !validComponentKey(req.Value) || req.Value == req.ComponentKey {
			return req, &overrideError{"topology.invalid_override_value", "请选择另一个组件作为合并目标"}
		}
		seen := map[string]bool{req.ComponentKey: true}
		for next := req.Value; next != ""; next = merges[next] {
			if seen[next] {
				return req, &overrideError{"topology.override_cycle", "合并会形成循环"}
			}
			seen[next] = true
		}
	default:
		return req, &overrideError{"topology.invalid_override_action", "修正类型不正确"}
	}
	return req, nil
}

func validComponentKey(key string) bool {
	return key != "" && len(key) <= maxOverrideKey && strings.TrimSpace(key) == key &&
		!strings.ContainsFunc(key, func(r rune) bool { return r < 0x20 || r == 0x7f })
}

// validLayoutScope accepts 1 to 200 characters of [A-Za-z0-9:_./-].
func validLayoutScope(scope string) bool {
	if scope == "" || len(scope) > maxLayoutScope {
		return false
	}
	for _, r := range scope {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', strings.ContainsRune(":_./-", r):
		default:
			return false
		}
	}
	return true
}

// layoutPoint is where a component sits on the canvas.
type layoutPoint struct {
	X *float64 `json:"x"`
	Y *float64 `json:"y"`
}

// checkLayout rejects layouts with too many keys, bad keys or coordinates that are missing or not finite.
func checkLayout(positions map[string]layoutPoint) *overrideError {
	if positions == nil {
		return &overrideError{"topology.invalid_layout", "缺少布局坐标"}
	}
	if len(positions) > maxLayoutKeys {
		return &overrideError{"topology.layout_too_large", "布局最多保存 2000 个组件"}
	}
	for key, p := range positions {
		if key == "" || len(key) > maxLayoutKeySize || p.X == nil || p.Y == nil ||
			math.IsNaN(*p.X) || math.IsInf(*p.X, 0) || math.IsNaN(*p.Y) || math.IsInf(*p.Y, 0) {
			return &overrideError{"topology.invalid_layout", "布局坐标不正确"}
		}
	}
	return nil
}

// mapOverrides applies the overrides inside buildMapWith. Each step is called where the map is
// built: fold (merge_into and hide) right after the components, systems (set_system) after the
// systems, names (rename) last. Overrides whose component is missing are left out and reported as stale.
type mapOverrides struct {
	byAction map[string][]mapOverride
	applied  map[int64]bool
	touched  map[string][]string // component key -> actions that changed it
}

func newMapOverrides(list []mapOverride) *mapOverrides {
	o := &mapOverrides{byAction: map[string][]mapOverride{}, applied: map[int64]bool{}, touched: map[string][]string{}}
	for _, item := range list {
		o.byAction[item.Action] = append(o.byAction[item.Action], item)
	}
	for _, items := range o.byAction {
		slices.SortFunc(items, func(a, b mapOverride) int { return cmp.Compare(a.ID, b.ID) })
	}
	return o
}

func (o *mapOverrides) mark(item mapOverride, key string) {
	o.applied[item.ID] = true
	if !slices.Contains(o.touched[key], item.Action) {
		o.touched[key] = append(o.touched[key], item.Action)
	}
}

// fold merges components into their targets and drops hidden ones. A chain A→B→C ends at C; a
// target that does not exist or a cycle leaves the override out. The keys of a folded component's
// nodes point to the target; those of a hidden one point nowhere, so its edges are skipped.
func (o *mapOverrides) fold(components map[string]*MapComponent, keys map[int64]string) {
	merges := map[string]mapOverride{}
	for _, item := range o.byAction[OverrideMergeInto] {
		if components[item.ComponentKey] != nil && components[item.Value] != nil {
			merges[item.ComponentKey] = item
		}
	}
	final := func(key string) (string, bool) {
		seen := map[string]bool{key: true}
		for {
			next, ok := merges[key]
			if !ok {
				return key, true
			}
			if seen[next.Value] {
				return "", false
			}
			seen[next.Value] = true
			key = next.Value
		}
	}
	targets := map[string]string{}
	for _, source := range slices.Sorted(maps.Keys(merges)) {
		if target, ok := final(source); ok {
			targets[source] = target
		}
	}
	severity := map[string]int{statusOK: 1, statusWarn: 2, statusBad: 3}
	for _, source := range slices.Sorted(maps.Keys(targets)) {
		target := targets[source]
		from, to := components[source], components[target]
		to.NodeIDs = append(to.NodeIDs, from.NodeIDs...)
		to.HostIDs = append(to.HostIDs, from.HostIDs...)
		to.Instances += from.Instances
		if severity[from.Status] > severity[to.Status] {
			to.Status, to.Reason = from.Status, from.Reason
		}
		delete(components, source)
		o.mark(merges[source], target)
	}
	for _, target := range targets {
		c := components[target]
		slices.Sort(c.NodeIDs)
		c.NodeIDs = slices.Compact(c.NodeIDs)
		slices.Sort(c.HostIDs)
		c.HostIDs = slices.Compact(c.HostIDs)
	}
	for id, key := range keys {
		if target, ok := targets[key]; ok {
			keys[id] = target
		}
	}
	hidden := map[string]bool{}
	for _, item := range o.byAction[OverrideHide] {
		if components[item.ComponentKey] != nil {
			hidden[item.ComponentKey] = true
			o.applied[item.ID] = true
		}
	}
	if len(hidden) == 0 {
		return
	}
	for key := range hidden {
		delete(components, key)
		delete(o.touched, key)
	}
	for id, key := range keys {
		if hidden[key] {
			delete(keys, id)
		}
	}
}

// systems moves components into manual systems. Their entries are the members no other member
// links to; a derived system left without members goes away.
func (o *mapOverrides) systems(components map[string]*MapComponent, links []MapLink, systems []MapSystem) []MapSystem {
	members := map[string][]string{}
	moved := map[string]bool{}
	for _, item := range o.byAction[OverrideSetSystem] {
		c := components[item.ComponentKey]
		if c == nil {
			continue
		}
		moved[c.Key] = true // the store keeps one set_system per component
		members[item.Value] = append(members[item.Value], c.Key)
		o.mark(item, c.Key)
	}
	if len(moved) == 0 {
		return systems
	}
	// A name the map already has joins that system; any other name makes a manual one.
	existing := map[string]string{}
	for _, s := range systems {
		if _, taken := existing[s.Name]; !taken {
			existing[s.Name] = s.ID
		}
	}
	for name, keys := range members {
		id := cmp.Or(existing[name], manualSystemPrefix+name)
		for _, key := range keys {
			components[key].SystemIDs = []string{id}
		}
	}
	for i := range systems {
		systems[i].EntryIDs = slices.DeleteFunc(systems[i].EntryIDs, func(key string) bool { return moved[key] })
	}
	used := map[string]bool{}
	for _, c := range components {
		for _, id := range c.SystemIDs {
			used[id] = true
		}
	}
	systems = slices.DeleteFunc(systems, func(s MapSystem) bool { return s.Derived && !used[s.ID] })
	for _, name := range slices.Sorted(maps.Keys(members)) {
		if existing[name] != "" {
			continue
		}
		keys := members[name]
		id := manualSystemPrefix + name
		inGroup := map[string]bool{}
		for _, key := range keys {
			inGroup[key] = true
		}
		incoming := map[string]bool{}
		for _, link := range links {
			if inGroup[link.From] && inGroup[link.To] && link.From != link.To {
				incoming[link.To] = true
			}
		}
		entries := []string{}
		for _, key := range keys {
			if !incoming[key] {
				entries = append(entries, key)
			}
		}
		slices.Sort(entries)
		systems = append(systems, MapSystem{ID: id, Name: name, EntryIDs: slices.Compact(entries)})
	}
	slices.SortFunc(systems, func(a, b MapSystem) int { return cmp.Compare(a.ID, b.ID) })
	return systems
}

// names renames components and records on every component which overrides changed it.
func (o *mapOverrides) names(components map[string]*MapComponent) {
	for _, item := range o.byAction[OverrideRename] {
		if c := components[item.ComponentKey]; c != nil {
			c.Name = item.Value
			o.mark(item, c.Key)
		}
	}
	for key, actions := range o.touched {
		if c := components[key]; c != nil {
			slices.Sort(actions)
			c.Overrides = actions
		}
	}
}

// stale lists the overrides that were not applied, in id order.
func (o *mapOverrides) stale() []int64 {
	var out []int64
	for _, items := range o.byAction {
		for _, item := range items {
			if !o.applied[item.ID] {
				out = append(out, item.ID)
			}
		}
	}
	slices.Sort(out)
	return out
}
