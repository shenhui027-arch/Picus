package amconfig

import (
	"cmp"
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/prometheus/alertmanager/pkg/labels"
	"github.com/prometheus/common/model"
	"gopkg.in/yaml.v3"
	"picus/internal/alertpolicy"
	"picus/internal/anomaly"
)

// ungroupedLabel keeps all alerts in one group by grouping on a label that is absent.
const ungroupedLabel = "picus_ungrouped"

type GenerateInput struct {
	WebhookURL          string
	TokenFile           string
	Token               string
	Policies            *alertpolicy.Policies
	Inhibits            []alertpolicy.InhibitEntry
	Intervals           []alertpolicy.IntervalEntry
	Residual            string
	PicusGroupWait      time.Duration
	PicusGroupInterval  time.Duration
	PicusRepeatInterval time.Duration
}

func Generate(in GenerateInput) (string, error) {
	fields, err := configFields(in.Residual)
	if err != nil {
		return "", err
	}
	authorization := map[string]any{"type": "Bearer"}
	if in.TokenFile != "" {
		authorization["credentials_file"] = in.TokenFile
	} else {
		authorization["credentials"] = cmp.Or(in.Token, "<填写 security.alert_webhook_token>")
	}
	receivers := []any{map[string]any{
		"name": "picus",
		"webhook_configs": []any{map[string]any{
			"url": in.WebhookURL, "send_resolved": true,
			"http_config": map[string]any{"authorization": authorization},
		}},
	}}
	root := map[string]any{
		"receiver":        "picus",
		"group_by":        []string{"alertname", "service", "instance"},
		"group_wait":      model.Duration(cmp.Or(in.PicusGroupWait, 15*time.Second)).String(),
		"group_interval":  model.Duration(cmp.Or(in.PicusGroupInterval, time.Minute)).String(),
		"repeat_interval": model.Duration(cmp.Or(in.PicusRepeatInterval, 4*time.Hour)).String(),
	}
	output := map[string]any{"route": root}
	for _, name := range []string{"global", "templates"} {
		if field, exists := fields[name]; exists {
			output[name] = field
		}
	}
	remaining, ok := fields["receivers"].([]any)
	if fields["receivers"] != nil && !ok {
		return "", errors.New("透传接收器必须是列表")
	}
	names := make(map[string]bool, len(remaining))
	for _, value := range remaining {
		receiver, _ := value.(map[string]any)
		name, _ := receiver["name"].(*yaml.Node)
		if name == nil {
			return "", errors.New("透传接收器缺少名称")
		}
		if name.Value == "picus" {
			return "", errors.New("透传接收器名称 picus 与统一接收器重名")
		}
		names[name.Value] = true
	}
	routes := []any{map[string]any{
		"matchers": []string{anomaly.LabelShadow + `="true"`}, "receiver": "picus",
	}}
	if in.Policies != nil && slices.ContainsFunc(in.Policies.Entries, func(e alertpolicy.PolicyEntry) bool { return e.Passthrough != "" }) {
		tree, useNull, err := passthroughRoute(in.Policies.Entries)
		if err != nil {
			return "", err
		}
		routes = append(routes, map[string]any{"receiver": "picus", "continue": true}, tree)
		if useNull {
			if names["picus-null"] {
				return "", errors.New("透传接收器名称 picus-null 与空接收器重名")
			}
			receivers = append(receivers, map[string]any{"name": "picus-null"})
		}
	}
	root["routes"] = routes
	output["receivers"] = append(receivers, remaining...)
	var inhibits []map[string]any
	for _, rule := range in.Inhibits {
		if !rule.Enabled {
			continue
		}
		source, err := matcherStrings(rule.Source)
		if err != nil {
			return "", err
		}
		source = append(source, anomaly.LabelShadow+`!="true"`)
		target, err := matcherStrings(rule.Target)
		if err != nil {
			return "", err
		}
		inhibits = append(inhibits, map[string]any{
			"source_matchers": source, "target_matchers": target, "equal": rule.Equal,
		})
	}
	if len(inhibits) > 0 {
		output["inhibit_rules"] = inhibits
	}
	if len(in.Intervals) > 0 {
		intervals := make([]map[string]any, 0, len(in.Intervals))
		for _, entry := range in.Intervals {
			entry.Times = slices.Clone(entry.Times)
			for i := range entry.Times {
				if entry.Times[i].Location == nil {
					entry.Times[i].Location = entry.Location
				}
			}
			doc, err := entry.MarshalYAML()
			if err != nil {
				return "", errors.New("无法序列化静默时段")
			}
			intervals = append(intervals, map[string]any{
				"name": entry.Name, "time_intervals": doc.(map[string]any)["times"],
			})
		}
		output["time_intervals"] = intervals
	}
	data, err := yaml.Marshal(output)
	if err != nil {
		return "", errors.New("无法序列化生成的 Alertmanager 配置")
	}
	if _, err := loadConfig(string(data)); err != nil {
		return "", err
	}
	return string(data), nil
}

func passthroughRoute(entries []alertpolicy.PolicyEntry) (map[string]any, bool, error) {
	var root *alertpolicy.PolicyEntry
	names := make(map[string]bool, len(entries))
	children := make(map[string][]alertpolicy.PolicyEntry)
	invalid := errors.New("通知策略必须是一棵以 default 为根的树")
	for _, entry := range entries {
		if entry.Name == "" || names[entry.Name] {
			return nil, false, invalid
		}
		names[entry.Name] = true
		if entry.Name == "default" {
			root = &entry
		} else {
			children[entry.Parent] = append(children[entry.Parent], entry)
		}
	}
	if root == nil || root.Parent != "" || len(root.Matchers) != 0 {
		return nil, false, invalid
	}
	if len(root.GroupBy) == 0 {
		root.GroupBy = []string{ungroupedLabel}
	}
	root.GroupWait = cmp.Or(root.GroupWait, "30s")
	root.GroupInterval = cmp.Or(root.GroupInterval, "5m")
	root.RepeatInterval = cmp.Or(root.RepeatInterval, "4h")
	useNull := false
	walked := 0
	var walk func(alertpolicy.PolicyEntry) (map[string]any, error)
	walk = func(entry alertpolicy.PolicyEntry) (map[string]any, error) {
		walked++
		route := make(map[string]any)
		switch {
		case entry.Passthrough != "":
			route["receiver"] = entry.Passthrough
		case entry.Name == "default" || entry.Channels != nil:
			route["receiver"] = "picus-null"
			useNull = true
		}
		if entry.Continue {
			route["continue"] = true
		}
		if len(entry.Matchers) > 0 {
			matchers, err := matcherStrings(entry.Matchers)
			if err != nil {
				return nil, err
			}
			route["matchers"] = matchers
		}
		for _, list := range []struct {
			key    string
			values []string
		}{
			{"group_by", entry.GroupBy}, {"active_time_intervals", entry.ActiveTimeIntervals},
			{"mute_time_intervals", entry.MuteTimeIntervals},
		} {
			if len(list.values) != 0 {
				route[list.key] = list.values
			}
		}
		for _, duration := range []struct{ key, value string }{
			{"group_wait", entry.GroupWait}, {"group_interval", entry.GroupInterval},
			{"repeat_interval", entry.RepeatInterval},
		} {
			if duration.value != "" {
				route[duration.key] = duration.value
			}
		}
		siblings := children[entry.Name]
		slices.SortFunc(siblings, func(a, b alertpolicy.PolicyEntry) int {
			return cmp.Or(cmp.Compare(a.Order, b.Order), strings.Compare(a.Name, b.Name))
		})
		var routes []map[string]any
		for _, child := range siblings {
			route, err := walk(child)
			if err != nil {
				return nil, err
			}
			routes = append(routes, route)
		}
		if len(routes) != 0 {
			route["routes"] = routes
		}
		return route, nil
	}
	tree, err := walk(*root)
	if err != nil {
		return nil, false, err
	}
	if walked != len(entries) {
		return nil, false, invalid
	}
	return tree, useNull, nil
}

func matcherStrings(matchers []alertpolicy.Matcher) ([]string, error) {
	out := make([]string, 0, len(matchers))
	for _, matcher := range matchers {
		kind, ok := map[string]labels.MatchType{
			"=": labels.MatchEqual, "!=": labels.MatchNotEqual, "=~": labels.MatchRegexp, "!~": labels.MatchNotRegexp,
		}[matcher.Op]
		if !ok || strings.TrimSpace(matcher.Label) == "" {
			return nil, errors.New("通知策略或抑制规则包含无效的标签匹配条件")
		}
		m := labels.Matcher{Type: kind, Name: matcher.Label, Value: matcher.Value}
		out = append(out, m.String())
	}
	return out, nil
}
