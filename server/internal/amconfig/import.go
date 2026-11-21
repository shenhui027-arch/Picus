package amconfig

import (
	"errors"
	"fmt"
	"maps"
	"net/mail"
	"net/url"
	"reflect"
	"slices"
	"strconv"
	"strings"

	"github.com/prometheus/alertmanager/config"
	"gopkg.in/yaml.v3"
	"picus/internal/alertmanager"
	"picus/internal/alertpolicy"
)

const (
	redactedSecret                 = "<secret>"
	missingChannelSecretReason     = "Alertmanager 接口不返回密钥，导入后需在通知渠道里补填"
	missingPassthroughSecretReason = "密钥被隐藏，下发前需要上传含密钥的原始文件重新导入"
)

type ChannelRef struct {
	Name string
	Kind string
}

type ChannelDraft struct {
	Name          string
	Kind          string
	Receiver      string      // the Alertmanager receiver it came from
	URL           string      `json:"-" yaml:"-"`
	Secret        string      `json:"-" yaml:"-"`
	Email         *EmailDraft `json:"-" yaml:"-"`
	MissingSecret bool
}

type EmailDraft struct {
	Host     string
	Port     int
	TLS      string
	From     string
	Username string
	To       []string
}

type ImportResult struct {
	Policies  []alertpolicy.PolicyEntry
	Channels  []ChannelDraft `json:"-" yaml:"-"`
	Inhibits  []alertpolicy.InhibitEntry
	Intervals []alertpolicy.IntervalEntry
	Residual  string `json:"-" yaml:"-"`
	Report    []ReportItem
	Warnings  []string `json:"warnings"`
}

type ReportItem struct {
	Kind   string `json:"kind"`
	Name   string `json:"name"`
	Action string `json:"action"`
	Reason string `json:"reason"`
}

type Preview struct {
	Policies  []alertpolicy.PolicyEntry   `json:"policies"`
	Channels  []channelPreview            `json:"channels"`
	Inhibits  []alertpolicy.InhibitEntry  `json:"inhibits"`
	Intervals []alertpolicy.IntervalEntry `json:"intervals"`
	Report    []ReportItem                `json:"report"`
	Warnings  []string                    `json:"warnings"`
}

type channelPreview struct {
	Name          string `json:"name"`
	Kind          string `json:"kind"`
	URL           string `json:"url"`
	HasSecret     bool   `json:"has_secret"`
	MissingSecret bool   `json:"missing_secret"`
}

func (i *ImportResult) Redacted() Preview {
	preview := Preview{
		Policies: i.Policies, Inhibits: i.Inhibits, Intervals: i.Intervals, Report: i.Report,
		Channels: make([]channelPreview, 0, len(i.Channels)),
		Warnings: append([]string{}, i.Warnings...),
	}
	for _, ch := range i.Channels {
		preview.Channels = append(preview.Channels, channelPreview{
			Name: ch.Name, Kind: ch.Kind, URL: targetHint(ch.URL), HasSecret: ch.Secret != "",
			MissingSecret: ch.MissingSecret,
		})
	}
	return preview
}

func targetHint(address string) string {
	u, err := url.Parse(address)
	if err != nil || u.Host == "" {
		return ""
	}
	hint := u.Scheme + "://" + u.Host
	segments := strings.Split(strings.Trim(u.EscapedPath(), "/"), "/")
	switch {
	case len(segments) > 1:
		return hint + "/" + segments[0] + "/…"
	case u.RawQuery != "" || segments[0] != "":
		return hint + "/…"
	}
	return hint
}

// Alertmanager's errors can contain YAML scalars, complete URLs, or matcher input.
func loadConfig(input string) (cfg *config.Config, err error) {
	invalid := errors.New("Alertmanager 配置校验失败，请检查 YAML 及接收器、路由和时间窗定义")
	defer func() {
		if recover() != nil {
			cfg, err = nil, invalid
		}
	}()
	cfg, err = config.Load(input)
	if err != nil {
		return nil, invalid
	}
	return cfg, nil
}

// Read the validated YAML for residuals. Marshaling config.Config would redact the credentials.
// Expand aliases and merge keys before taking subtrees that formerly shared anchors.
func configFields(input string) (map[string]any, error) {
	var node yaml.Node
	if err := yaml.Unmarshal([]byte(input), &node); err != nil {
		return nil, errors.New("无法读取 Alertmanager 配置字段")
	}
	if len(node.Content) == 0 {
		return nil, nil
	}
	value, err := rawValue(node.Content[0], make(map[*yaml.Node]bool))
	if err != nil {
		return nil, errors.New("无法读取 Alertmanager 配置字段")
	}
	if value == nil {
		return nil, nil
	}
	fields, ok := value.(map[string]any)
	if !ok {
		return nil, errors.New("Alertmanager 配置必须是 YAML 映射")
	}
	return fields, nil
}

func rawValue(node *yaml.Node, aliases map[*yaml.Node]bool) (any, error) {
	switch node.Kind {
	case yaml.AliasNode:
		if node.Alias == nil || aliases[node.Alias] {
			return nil, errors.New("无效或循环引用的 YAML 别名")
		}
		aliases[node.Alias] = true
		value, err := rawValue(node.Alias, aliases)
		delete(aliases, node.Alias)
		return value, err
	case yaml.MappingNode:
		var nodes map[string]yaml.Node
		if err := node.Decode(&nodes); err != nil {
			return nil, err
		}
		fields := make(map[string]any, len(nodes))
		for key, child := range nodes {
			value, err := rawValue(&child, aliases)
			if err != nil {
				return nil, err
			}
			fields[key] = value
		}
		return fields, nil
	case yaml.SequenceNode:
		values := make([]any, 0, len(node.Content))
		for _, child := range node.Content {
			value, err := rawValue(child, aliases)
			if err != nil {
				return nil, err
			}
			values = append(values, value)
		}
		return values, nil
	case yaml.ScalarNode:
		if node.Tag == "!!null" {
			return nil, nil
		}
		// yaml.v3 requires a node pointer when the node is stored in an interface value.
		return &yaml.Node{Kind: node.Kind, Tag: node.Tag, Value: node.Value, Style: node.Style}, nil
	}
	return nil, errors.New("无效的 YAML 节点")
}

func Import(input string, existing []ChannelRef) (*ImportResult, error) {
	cfg, err := loadConfig(input)
	if err != nil {
		return nil, err
	}
	raw, err := configFields(input)
	if err != nil {
		return nil, err
	}
	out := &ImportResult{Warnings: []string{}}
	report := func(kind, name, action, reason string) {
		out.Report = append(out.Report, ReportItem{Kind: kind, Name: name, Action: action, Reason: reason})
	}
	var hasHiddenSecret func(any) bool
	hasHiddenSecret = func(value any) bool {
		switch value := value.(type) {
		case *yaml.Node:
			return value.Value == redactedSecret
		case []any:
			return slices.ContainsFunc(value, hasHiddenSecret)
		case map[string]any:
			for _, child := range value {
				if hasHiddenSecret(child) {
					return true
				}
			}
		}
		return false
	}
	residual := make(map[string]any)
	channelNames := map[string]bool{"*": true}
	for _, channel := range existing {
		channelNames[channel.Name] = true
	}
	channels := make(map[string][]string)
	passthrough := make(map[string]string)
	receiverNames := make(map[string]bool, len(cfg.Receivers))
	for _, receiver := range cfg.Receivers {
		receiverNames[receiver.Name] = true
	}
	global, _ := raw["global"].(map[string]any)
	smtpUse := make(map[string]string)
	rawReceivers, _ := raw["receivers"].([]any)
	if len(rawReceivers) != len(cfg.Receivers) {
		return nil, errors.New("无法对应原始接收器与校验后的配置")
	}
	defaults := config.DefaultGlobalConfig()
	var remaining []map[string]any
	var missingResidualSecret bool
	for index, receiver := range cfg.Receivers {
		name := receiver.Name
		channels[name] = []string{}
		var missingChannelSecret bool
		addChannel := func(ch ChannelDraft) {
			base := strings.TrimSpace(name)
			if base == "" {
				base = "receiver-" + strconv.Itoa(index+1)
			}
			ch.Name, ch.Receiver = base, name
			for suffix := 2; channelNames[ch.Name]; suffix++ {
				ch.Name = base + "-" + strconv.Itoa(suffix)
			}
			if ch.URL == redactedSecret || ch.Secret == redactedSecret {
				ch.URL, ch.Secret = "", ""
				ch.MissingSecret = true
				missingChannelSecret = true
			}
			channelNames[ch.Name] = true
			channels[name] = append(channels[name], ch.Name)
			out.Channels = append(out.Channels, ch)
		}
		kept := make(map[string]any)
		definition, _ := rawReceivers[index].(map[string]any)
		if definition == nil {
			report("receiver", name, "dropped", "空接收器没有投递配置")
			continue
		}
		kept["name"] = definition["name"]
		rawEmail, _ := definition["email_configs"].([]any)
		rawWebhooks, _ := definition["webhook_configs"].([]any)
		if len(rawEmail) != len(receiver.EmailConfigs) || len(rawWebhooks) != len(receiver.WebhookConfigs) {
			return nil, errors.New("无法对应原始邮件或 Webhook 配置与校验后的配置")
		}
		for i, email := range receiver.EmailConfigs {
			draft, reason := emailDraft(email)
			entry, ok := rawEmail[i].(map[string]any)
			if !ok {
				return nil, errors.New("邮件配置必须是 YAML 映射")
			}
			item := fmt.Sprintf("%s / email_configs[%d]", name, i)
			for _, field := range []string{"from", "hello", "smarthost", "auth_username", "auth_password",
				"auth_password_file", "auth_secret", "auth_identity", "require_tls", "tls_config"} {
				globalKey := "smtp_" + field
				value, exists := global[globalKey]
				local := entry[field]
				scalar, _ := local.(*yaml.Node)
				if !exists || (local != nil && (scalar == nil || scalar.Value != "")) {
					continue
				}
				if (field == "auth_password" || field == "auth_password_file") &&
					((field == "auth_password" && email.AuthPassword == "") ||
						(field == "auth_password_file" && email.AuthPasswordFile == "")) {
					continue
				}
				if draft == nil {
					entry[field] = value
					smtpUse[globalKey] = "kept"
				} else if slices.Contains([]string{"from", "smarthost", "auth_username", "auth_password", "require_tls"}, field) &&
					smtpUse[globalKey] != "kept" {
					smtpUse[globalKey] = "converted"
				}
			}
			if draft == nil {
				list, _ := kept["email_configs"].([]any)
				kept["email_configs"] = append(list, entry)
				report("receiver_config", item, "passthrough", reason)
			} else {
				addChannel(ChannelDraft{Kind: "email", Email: draft, Secret: string(email.AuthPassword)})
				reason := "转为 Picus 邮件通道，由 Picus 决定内容和发送行为"
				if string(email.AuthPassword) == redactedSecret {
					reason = missingChannelSecretReason
				}
				report("receiver_config", item, "converted", reason)
			}
		}
		for i, webhook := range receiver.WebhookConfigs {
			item := fmt.Sprintf("%s / webhook_configs[%d]", name, i)
			entry, _ := rawWebhooks[i].(map[string]any)
			value, _ := entry["url"].(*yaml.Node)
			hiddenURL := value != nil && value.Value == redactedSecret
			reason := ""
			if !hiddenURL && (webhook.URL == nil || webhook.URL.URL == nil || webhook.URL.URL.Host == "") {
				reason = "URL 来自文件，保留原定义"
			}
			if !hiddenURL && reason == "" && strings.HasSuffix(webhook.URL.URL.Path, alertmanager.PicusWebhookPath) {
				if !slices.Contains(channels[name], "*") {
					channels[name] = append(channels[name], "*")
				}
				report("receiver_config", item, "dropped", "已有的 Picus 回调由统一接收路由替换")
				continue
			}
			if reason == "" && !reflect.DeepEqual(webhook.HTTPConfig, defaults.HTTPConfig) {
				reason = "Picus 通道无法承载自定义的 HTTP 客户端设置"
			}
			if reason != "" {
				list, _ := kept["webhook_configs"].([]any)
				kept["webhook_configs"] = append(list, rawWebhooks[i])
				report("receiver_config", item, "passthrough", reason)
				continue
			}
			if hiddenURL {
				addChannel(ChannelDraft{Kind: "webhook", URL: redactedSecret})
				report("receiver_config", item, "converted", missingChannelSecretReason)
				continue
			}
			u := webhook.URL.URL
			kind := "webhook"
			switch strings.ToLower(u.Hostname()) {
			case "oapi.dingtalk.com":
				kind = "dingtalk"
			case "open.feishu.cn", "open.larksuite.com":
				kind = "feishu"
			case "qyapi.weixin.qq.com":
				kind = "wecom"
			}
			addChannel(ChannelDraft{Kind: kind, URL: u.String()})
			report("receiver_config", item, "converted", "转为 Picus 通道，由 Picus 决定消息与请求选项")
		}
		for _, field := range slices.Sorted(maps.Keys(definition)) {
			if field == "name" || field == "email_configs" || field == "webhook_configs" {
				continue
			}
			kept[field] = definition[field]
			report("receiver_config", name+" / "+field, "passthrough", "保留 Alertmanager 原配置")
		}
		if len(kept) > 1 {
			passthroughName := name
			reason := "保留透传配置，可转换的投递配置已单独处理"
			if name == "picus" || name == "picus-null" {
				base := name + "-original"
				passthroughName = base
				for suffix := 2; receiverNames[passthroughName]; suffix++ {
					passthroughName = base + "-" + strconv.Itoa(suffix)
				}
				receiverNames[passthroughName] = true
				kept["name"] = passthroughName
				reason += fmt.Sprintf("。接收器重名，透传接收器改名为 %q", passthroughName)
			}
			for field, value := range kept {
				if field != "name" && hasHiddenSecret(value) {
					missingResidualSecret = true
					reason += "。" + missingPassthroughSecretReason
					break
				}
			}
			if missingChannelSecret {
				reason += "。" + missingChannelSecretReason
			}
			passthrough[name] = passthroughName
			remaining = append(remaining, kept)
			report("receiver", name, "passthrough", reason)
		} else if len(channels[name]) != 0 {
			reason := "通知策略引用对应的 Picus 通道"
			if missingChannelSecret {
				reason = missingChannelSecretReason
			}
			report("receiver", name, "converted", reason)
		} else {
			report("receiver", name, "dropped", "接收器没有投递配置，策略保留空通道列表")
		}
	}
	if len(remaining) > 0 {
		residual["receivers"] = remaining
	}
	remainingGlobal := make(map[string]any)
	for _, field := range slices.Sorted(maps.Keys(global)) {
		if !strings.HasPrefix(field, "smtp_") {
			value := global[field]
			remainingGlobal[field] = value
			reason := "保留 Alertmanager 全局配置"
			if hasHiddenSecret(value) {
				missingResidualSecret = true
				reason = missingPassthroughSecretReason
			}
			report("global", field, "kept", reason)
			continue
		}
		switch smtpUse[field] {
		case "kept":
			report("global", field, "kept", "移入依赖该设置的透传邮件配置")
		case "converted":
			report("global", field, "converted", "已合并到对应的 Picus 邮件通道")
		default:
			report("global", field, "dropped", "没有需要保留此全局设置的投递配置")
		}
	}
	if len(remainingGlobal) > 0 {
		residual["global"] = remainingGlobal
	}
	if missingResidualSecret {
		out.Warnings = append(out.Warnings, "Alertmanager 透传配置的"+missingPassthroughSecretReason)
	}
	if templates, exists := raw["templates"]; exists {
		residual["templates"] = templates
		report("templates", "templates", "kept", "保留模板路径及其顺序")
	}
	var walk func(*config.Route, string, string, int)
	walk = func(route *config.Route, name, parent string, order int) {
		entry := alertpolicy.PolicyEntry{
			Name: name, Parent: parent, Order: order, Continue: route.Continue,
			Matchers: policyMatchers(route.Match, route.MatchRE, route.Matchers),
			GroupBy:  route.GroupByStr, ActiveTimeIntervals: route.ActiveTimeIntervals, MuteTimeIntervals: route.MuteTimeIntervals,
		}
		if route.GroupByAll {
			entry.GroupBy = []string{"..."}
		}
		if route.GroupWait != nil {
			entry.GroupWait = route.GroupWait.String()
		}
		if route.GroupInterval != nil {
			entry.GroupInterval = route.GroupInterval.String()
		}
		if route.RepeatInterval != nil {
			entry.RepeatInterval = route.RepeatInterval.String()
		}
		if route.Receiver != "" {
			names := channels[route.Receiver]
			entry.Channels = &names
			entry.Passthrough = passthrough[route.Receiver]
		}
		out.Policies = append(out.Policies, entry)
		report("route", name, "converted", "转为通知策略节点，保留分支顺序与继承语义")
		for i, child := range route.Routes {
			prefix := name
			if name == "default" {
				prefix = "route"
			}
			walk(child, prefix+"-"+strconv.Itoa(i+1), name, i+1)
		}
	}
	walk(cfg.Route, "default", "", 0)
	route, _ := raw["route"].(map[string]any)
	if _, specified := route["repeat_interval"]; !specified {
		report("repeat_interval", "default", "dropped", "原配置按 Alertmanager 默认每 4h 重复，导入后默认策略不重复提醒，需要时在默认策略填写重复间隔")
	}
	for i, rule := range cfg.InhibitRules {
		name := "inhibit-" + strconv.Itoa(i+1)
		out.Inhibits = append(out.Inhibits, alertpolicy.InhibitEntry{
			Name: name, Enabled: true, Equal: rule.Equal,
			Source: policyMatchers(rule.SourceMatch, rule.SourceMatchRE, rule.SourceMatchers),
			Target: policyMatchers(rule.TargetMatch, rule.TargetMatchRE, rule.TargetMatchers),
		})
		report("inhibit_rule", name, "converted", "转为启用的抑制规则")
	}
	for _, interval := range cfg.TimeIntervals {
		out.Intervals = append(out.Intervals, alertpolicy.IntervalEntry{Name: interval.Name, Times: interval.TimeIntervals})
		report("time_interval", interval.Name, "converted", "转为静默时段")
	}
	for _, interval := range cfg.MuteTimeIntervals {
		out.Intervals = append(out.Intervals, alertpolicy.IntervalEntry{Name: interval.Name, Times: interval.TimeIntervals})
		report("time_interval", interval.Name, "converted", "从旧版 mute_time_intervals 转为静默时段")
	}
	data, err := yaml.Marshal(residual)
	if err != nil {
		return nil, errors.New("无法序列化 Alertmanager 透传配置")
	}
	out.Residual = string(data)
	return out, nil
}

func emailDraft(email *config.EmailConfig) (*EmailDraft, string) {
	if email.AuthPasswordFile != "" || email.AuthSecret != "" || email.AuthIdentity != "" {
		return nil, "认证方式需要引用文件或由 Alertmanager 处理"
	}
	if !reflect.DeepEqual(email.TLSConfig, config.DefaultGlobalConfig().SMTPTLSConfig) || email.Hello != "localhost" {
		return nil, "Picus 邮件通道无法承载自定义的 SMTP 问候或 TLS 设置"
	}
	port, err := strconv.Atoi(email.Smarthost.Port)
	if err != nil || port < 1 || port > 65535 || email.Smarthost.Host == "" {
		return nil, "邮件服务器地址无法表示为 Picus 的主机与端口"
	}
	recipients, err := mail.ParseAddressList(email.To)
	if err != nil {
		return nil, "收件人包含模板或无法解析为固定地址列表"
	}
	draft := &EmailDraft{
		Host: email.Smarthost.Host, Port: port, TLS: "none", From: email.From, Username: email.AuthUsername,
		To: make([]string, 0, len(recipients)),
	}
	switch {
	case port == 465:
		draft.TLS = "tls"
	case email.RequireTLS != nil && *email.RequireTLS:
		draft.TLS = "starttls"
	}
	for _, address := range recipients {
		draft.To = append(draft.To, address.Address)
	}
	return draft, ""
}

func policyMatchers(equal map[string]string, regex config.MatchRegexps, modern config.Matchers) []alertpolicy.Matcher {
	var out []alertpolicy.Matcher
	for _, label := range slices.Sorted(maps.Keys(equal)) {
		out = append(out, alertpolicy.Matcher{Label: label, Op: "=", Value: equal[label]})
	}
	for _, label := range slices.Sorted(maps.Keys(regex)) {
		// The legacy regexp exposes its compiled, anchored form through String.
		value := strings.TrimSuffix(strings.TrimPrefix(regex[label].String(), "^(?:"), ")$")
		out = append(out, alertpolicy.Matcher{Label: label, Op: "=~", Value: value})
	}
	for _, matcher := range modern {
		out = append(out, alertpolicy.Matcher{Label: matcher.Name, Op: matcher.Type.String(), Value: matcher.Value})
	}
	return out
}
