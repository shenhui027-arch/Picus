package config

import (
	"regexp"
	"strings"
	"time"
)

// Alerting is how Picus hands the alerts it detects itself (host security findings, abnormal
// restarts) to Alertmanager, so the silences, inhibitions and routes kept there apply to them too.
// They come back through the alert webhook like any other alert. Without an Alertmanager, or when
// it cannot be reached, Picus raises them directly and keeps trying to hand them over.
type Alerting struct {
	// Peers are the other members of an Alertmanager cluster: every alert is posted to
	// datasources.alertmanager.url and to each of them, with the same credentials.
	Peers []string `yaml:"alertmanager_peers"`
	// ResendInterval is how often a firing alert is posted again. Each post says the alert ends
	// four intervals later unless posted again, so Alertmanager's resolve_timeout does not matter.
	ResendInterval time.Duration `yaml:"resend_interval"`
	// RouteTimeout is how long an alert may take to come back through the webhook when Alertmanager's
	// running configuration cannot be read; otherwise the wait follows the route's group_wait and
	// group_interval (alertpush.routeCheck). Conservative: Alertmanager's default group_interval is 5m.
	RouteTimeout time.Duration     `yaml:"route_timeout"`
	Rules        AlertRuleDelivery `yaml:"rules"`
}

type AlertRuleDelivery struct {
	// RulerURL 是配置接口的根地址，下发时 POST <RulerURL>/<namespace>。
	// 留空时，探测到 Mimir 就用 <数据源地址>/config/v1/rules，确认不是 Mimir 才使用规则文件。
	RulerURL  string `yaml:"ruler_url"`
	Namespace string `yaml:"namespace"` // 默认 picus
	Tenant    string `yaml:"tenant"`    // 多租户时的 X-Scope-OrgID，空则不带
}

var (
	ruleNamespace = regexp.MustCompile(`^[A-Za-z0-9_.-]+$`)
	ruleTenant    = regexp.MustCompile(`^[-A-Za-z0-9!_.*'()]{1,150}$`)
)

func defaultAlerting() Alerting {
	return Alerting{
		ResendInterval: time.Minute,
		RouteTimeout:   6 * time.Minute,
		Rules:          AlertRuleDelivery{Namespace: "picus"},
	}
}

func (a *Alerting) check(bad func(string, ...any)) {
	for i, peer := range a.Peers {
		a.Peers[i] = strings.TrimRight(strings.TrimSpace(peer), "/")
		if a.Peers[i] == "" || !httpURL(a.Peers[i]) {
			bad("alerting.alertmanager_peers 的每一项应为 http:// 或 https:// 开头的地址：%q", peer)
		}
	}
	if a.ResendInterval <= 0 {
		bad("alerting.resend_interval 应大于 0：%s", a.ResendInterval)
	}
	if a.RouteTimeout <= 0 {
		bad("alerting.route_timeout 应大于 0：%s", a.RouteTimeout)
	}
	a.Rules.RulerURL = strings.TrimSpace(a.Rules.RulerURL)
	if !httpURL(a.Rules.RulerURL) {
		bad("alerting.rules.ruler_url 应为空或为完整的 HTTP(S) 地址")
	}
	if !ruleNamespace.MatchString(a.Rules.Namespace) {
		bad("alerting.rules.namespace 应为非空，只能包含字母、数字、短横线、下划线和点")
	}
	if tenant := a.Rules.Tenant; tenant != "" && (!ruleTenant.MatchString(tenant) || tenant == "." || tenant == "..") {
		bad("alerting.rules.tenant 应为空或为 1～150 个字符，只能包含字母、数字和 !-_.*'()，且不能为 . 或 ..")
	}
}
