package amconfig

import (
	"cmp"
	"fmt"
	"maps"
	"reflect"
	"slices"
	"strings"
	"time"

	"github.com/prometheus/alertmanager/config"
	"github.com/prometheus/alertmanager/timeinterval"
	"picus/internal/alertpolicy"
)

func Equivalent(a, b string) (bool, []string, error) {
	left, err := loadConfig(a)
	if err != nil {
		return false, nil, fmt.Errorf("第一份配置：%w", err)
	}
	right, err := loadConfig(b)
	if err != nil {
		return false, nil, fmt.Errorf("第二份配置：%w", err)
	}
	var differences []string
	add := func(format string, args ...any) {
		if len(differences) < 20 {
			differences = append(differences, fmt.Sprintf(format, args...))
		}
	}
	fields := func(name string, a, b reflect.Value) {
		for i := 0; i < a.NumField(); i++ {
			field, _, _ := strings.Cut(a.Type().Field(i).Tag.Get("yaml"), ",")
			if field != "" && !equalValue(a.Field(i), b.Field(i)) {
				add("%s的 %s 不同", name, field)
			}
		}
	}
	fields("全局配置", reflect.ValueOf(*left.Global), reflect.ValueOf(*right.Global))

	receiverMaps := func(list []config.Receiver) map[string]config.Receiver {
		out := make(map[string]config.Receiver, len(list))
		for _, receiver := range list {
			out[receiver.Name] = receiver
		}
		return out
	}
	aReceivers, bReceivers := receiverMaps(left.Receivers), receiverMaps(right.Receivers)
	for _, name := range unionKeys(aReceivers, bReceivers) {
		a, aOK := aReceivers[name]
		b, bOK := bReceivers[name]
		if !aOK || !bOK {
			add("接收器 %q 只出现在一份配置中", name)
		} else {
			fields(fmt.Sprintf("接收器 %q", name), reflect.ValueOf(a), reflect.ValueOf(b))
		}
	}

	aRoutes, bRoutes := routeSemantics(left.Route), routeSemantics(right.Route)
	for _, name := range unionKeys(aRoutes, bRoutes) {
		a, b := aRoutes[name], bRoutes[name]
		if a == nil || b == nil {
			add("路由 %s 只出现在一份配置中", name)
			continue
		}
		for _, field := range slices.Sorted(maps.Keys(a)) {
			if !reflect.DeepEqual(a[field], b[field]) {
				add("路由 %s 的 %s 不同", name, field)
			}
		}
	}

	if len(left.InhibitRules) != len(right.InhibitRules) {
		add("抑制规则数量不同")
	}
	for i := 0; i < min(len(left.InhibitRules), len(right.InhibitRules)); i++ {
		a, b := left.InhibitRules[i], right.InhibitRules[i]
		if !slices.Equal(canonicalMatchers(a.SourceMatch, a.SourceMatchRE, a.SourceMatchers),
			canonicalMatchers(b.SourceMatch, b.SourceMatchRE, b.SourceMatchers)) ||
			!slices.Equal(canonicalMatchers(a.TargetMatch, a.TargetMatchRE, a.TargetMatchers),
				canonicalMatchers(b.TargetMatch, b.TargetMatchRE, b.TargetMatchers)) ||
			!slices.Equal(stringSet(a.Equal), stringSet(b.Equal)) {
			add("第 %d 条抑制规则的匹配条件或相等标签不同", i+1)
		}
	}
	aIntervals, bIntervals := intervalSemantics(left), intervalSemantics(right)
	for _, name := range unionKeys(aIntervals, bIntervals) {
		a, aOK := aIntervals[name]
		b, bOK := bIntervals[name]
		if !aOK || !bOK {
			add("时间窗 %q 只出现在一份配置中", name)
		} else if !slices.EqualFunc(a, b, func(a, b timeinterval.TimeInterval) bool {
			aLoc, bLoc := "UTC", "UTC"
			if a.Location != nil {
				aLoc = a.Location.String()
			}
			if b.Location != nil {
				bLoc = b.Location.String()
			}
			a.Location, b.Location = nil, nil
			return aLoc == bLoc && reflect.DeepEqual(a, b)
		}) {
			add("时间窗 %q 的日期、时间范围或时区不同", name)
		}
	}
	if !slices.Equal(left.Templates, right.Templates) {
		add("模板路径或加载顺序不同")
	}
	return len(differences) == 0, differences, nil
}

func unionKeys[V any](a, b map[string]V) []string {
	keys := slices.AppendSeq(slices.Collect(maps.Keys(a)), maps.Keys(b))
	return stringSet(keys)
}

func stringSet(values []string) []string {
	if len(values) == 0 {
		return nil
	}
	out := slices.Clone(values)
	slices.Sort(out)
	return slices.Compact(out)
}

func canonicalMatchers(equal map[string]string, regex config.MatchRegexps, matchers config.Matchers) []alertpolicy.Matcher {
	out := policyMatchers(equal, regex, matchers)
	slices.SortFunc(out, func(a, b alertpolicy.Matcher) int {
		return cmp.Or(strings.Compare(a.Label, b.Label), strings.Compare(a.Op, b.Op), strings.Compare(a.Value, b.Value))
	})
	return slices.Compact(out)
}

func routeSemantics(root *config.Route) map[string]map[string]any {
	out := make(map[string]map[string]any)
	var walk func(*config.Route, string, string, []string, [3]time.Duration)
	walk = func(r *config.Route, path, receiver string, groups []string, timers [3]time.Duration) {
		if r.Receiver != "" {
			receiver = r.Receiver
		}
		if len(r.GroupByStr) > 0 {
			groups = stringSet(r.GroupByStr)
			if len(groups) == 1 && groups[0] == ungroupedLabel {
				groups = nil
			}
		}
		if r.GroupWait != nil {
			timers[0] = time.Duration(*r.GroupWait)
		}
		if r.GroupInterval != nil {
			timers[1] = time.Duration(*r.GroupInterval)
		}
		if r.RepeatInterval != nil {
			timers[2] = time.Duration(*r.RepeatInterval)
		}
		out[path] = map[string]any{
			"receiver": receiver, "group_by": groups, "group_wait": timers[0],
			"group_interval": timers[1], "repeat_interval": timers[2],
			"matchers": canonicalMatchers(r.Match, r.MatchRE, r.Matchers), "continue": r.Continue,
			"active_time_intervals": stringSet(r.ActiveTimeIntervals), "mute_time_intervals": stringSet(r.MuteTimeIntervals),
		}
		for i, child := range r.Routes {
			walk(child, fmt.Sprintf("%s/%d", path, i+1), receiver, groups, timers)
		}
	}
	walk(root, "根节点", "", nil, [3]time.Duration{30 * time.Second, 5 * time.Minute, 4 * time.Hour})
	return out
}

func intervalSemantics(cfg *config.Config) map[string][]timeinterval.TimeInterval {
	out := make(map[string][]timeinterval.TimeInterval)
	for _, entry := range cfg.MuteTimeIntervals {
		out[entry.Name] = entry.TimeIntervals
	}
	for _, entry := range cfg.TimeIntervals {
		out[entry.Name] = entry.TimeIntervals
	}
	return out
}

// Compare the parsed fields directly. Alertmanager's marshaler redacts every secret,
// so serialized equality would hide differences between two actual credentials.
func equalValue(a, b reflect.Value) bool {
	if !a.IsValid() || !b.IsValid() {
		return a.IsValid() == b.IsValid()
	}
	if a.Type() != b.Type() {
		return false
	}
	switch a.Kind() {
	case reflect.Pointer, reflect.Interface:
		if a.IsNil() || b.IsNil() {
			return a.IsNil() && b.IsNil()
		}
		return equalValue(a.Elem(), b.Elem())
	case reflect.Struct:
		if a.Type() == reflect.TypeFor[config.SecretURL]() {
			left := a.Interface().(config.SecretURL).URL
			right := b.Interface().(config.SecretURL).URL
			// v0.28.1 decodes a redacted URL into a non-nil empty URL.
			if (left != nil && left.Host == "") || (right != nil && right.Host == "") {
				return true
			}
		}
		for i := 0; i < a.NumField(); i++ {
			if !equalValue(a.Field(i), b.Field(i)) {
				return false
			}
		}
		return true
	case reflect.Map:
		if a.Len() != b.Len() {
			return false
		}
		it := a.MapRange()
		for it.Next() {
			if !equalValue(it.Value(), b.MapIndex(it.Key())) {
				return false
			}
		}
		return true
	case reflect.Slice, reflect.Array:
		if a.Len() != b.Len() {
			return false
		}
		for i := 0; i < a.Len(); i++ {
			if !equalValue(a.Index(i), b.Index(i)) {
				return false
			}
		}
		return true
	case reflect.String:
		return a.String() == b.String() || a.String() == redactedSecret || b.String() == redactedSecret
	case reflect.Func:
		// Parsed configurations carry no meaningful functions; two are alike when both are set or both are not.
		return a.IsNil() == b.IsNil()
	default:
		if !a.Comparable() {
			return false
		}
		return a.Equal(b)
	}
}
