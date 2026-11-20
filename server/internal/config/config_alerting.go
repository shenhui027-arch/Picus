package config

import (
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
	RouteTimeout time.Duration `yaml:"route_timeout"`
}

func defaultAlerting() Alerting {
	return Alerting{ResendInterval: time.Minute, RouteTimeout: 6 * time.Minute}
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
}
