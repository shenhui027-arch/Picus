package amconfig

import (
	"maps"
	"os"
	"slices"
	"strings"
	"testing"

	"picus/internal/alertmanager"
	"picus/internal/alertpolicy"
)

// sampleAlerts cover every branch of testdata/mixed.yml.
var sampleAlerts = []map[string]string{
	{"alertname": "DiskFull", "severity": "warning", "cluster": "a"},
	{"alertname": "DiskFull", "severity": "critical", "cluster": "a"},
	{"alertname": "SlowQuery", "severity": "critical", "team": "db"},
	{"alertname": "HighLatency", "service": "orders-api", "env": "prod"},
	{"alertname": "HighLatency", "service": "payments-api", "env": "staging"},
	{"alertname": "HighLatency", "service": "orders-api", "env": "staging", "severity": "critical"},
	{"alertname": "HostDown", "severity": "warning", "host": "web-01"},
	{"alertname": "HostDown", "severity": "critical", "host": "web-01"},
	{"alertname": "ssh_root_login", "source": "picus", "severity": "error"},
	{"alertname": "Other", "service": "inventory"},
}

// AM → Picus → AM: every sample alert reaches the same receivers, in the same groups and timers,
// under the same time intervals; the receivers Picus took over are now Picus channels, the others
// still reached through Alertmanager.
func TestRoundTripKeepsWhereAlertsGo(t *testing.T) {
	raw, err := os.ReadFile("testdata/mixed.yml")
	if err != nil {
		t.Fatal(err)
	}
	original, err := alertmanager.ParseRouting(string(raw))
	if err != nil {
		t.Fatal(err)
	}
	imported, err := Import(string(raw), nil)
	if err != nil {
		t.Fatal(err)
	}
	policies, err := alertpolicy.Build(imported.Policies, imported.Intervals)
	if err != nil {
		t.Fatal(err)
	}
	generated, err := Generate(GenerateInput{WebhookURL: "http://picus:8080/api/v1/incidents/alertmanager", TokenFile: "/tmp/picus_webhook_token",
		Policies: policies, Inhibits: imported.Inhibits, Intervals: imported.Intervals, Residual: imported.Residual})
	if err != nil {
		t.Fatal(err)
	}
	regenerated, err := alertmanager.ParseRouting(generated)
	if err != nil {
		t.Fatalf("generated configuration does not load: %v\n%s", err, generated)
	}
	for _, labels := range sampleAlerts {
		shadow := maps.Clone(labels)
		shadow["picus_shadow"] = "true"
		if got := regenerated.Receivers(shadow); !slices.Equal(got, []string{"picus"}) {
			t.Errorf("shadow alert %v reached %v, want only picus", shadow, got)
		}
	}
	receiverOf := map[string]string{}
	for _, ch := range imported.Channels {
		receiverOf[ch.Name] = ch.Receiver
	}

	for _, labels := range sampleAlerts {
		var want []string
		for _, hit := range original.Match(labels) {
			want = append(want, hit.Receiver)
		}
		var got []string
		picusHits := policies.Route(labels)
		for _, hit := range picusHits {
			seen := map[string]bool{}
			for _, ch := range hit.Channels {
				if ch == "*" {
					got = append(got, "picus")
					continue
				}
				if r := receiverOf[ch]; !seen[r] {
					seen[r] = true
					got = append(got, r)
				}
			}
		}
		for _, r := range regenerated.Receivers(labels) {
			if r != "picus" && r != "picus-null" {
				got = append(got, r)
			}
		}
		slices.Sort(want)
		slices.Sort(got)
		if !slices.Equal(want, got) {
			t.Errorf("%v: receivers %v, want %v", labels, got, want)
		}

		// Groups, timers and intervals of each route the alert takes, in the same order.
		hits := original.Match(labels)
		if len(hits) != len(picusHits) {
			t.Errorf("%v: %d policy hits, %d routes", labels, len(picusHits), len(hits))
			continue
		}
		for i, hit := range hits {
			p := picusHits[i]
			if hit.GroupWait != p.GroupWait || hit.GroupInterval != p.GroupInterval ||
				!slices.Equal(hit.MuteTimeIntervals, p.MuteTimeIntervals) || !slices.Equal(hit.ActiveTimeIntervals, p.ActiveTimeIntervals) {
				t.Errorf("%v: route %d timers/intervals differ: AM %+v, Picus %+v", labels, i, hit, p)
			}
		}
	}

	// Nothing is silently dropped, and no credential leaves through the preview or the policies.
	if len(imported.Report) == 0 {
		t.Fatal("empty import report")
	}
	for _, kind := range []string{"pagerduty", "slack"} {
		if !strings.Contains(imported.Residual, kind) {
			t.Errorf("residual lacks the %s receiver", kind)
		}
	}
	preview := imported.Redacted()
	for _, secret := range []string{"smtp-secret-pw", "ding-secret-token", "wecom-secret-key", "pd-secret-routing-key", "infra-secret-pw"} {
		if strings.Contains(strings.Join(slices.Collect(maps.Values(map[string]string{"p": jsonOf(t, preview), "pol": jsonOf(t, imported.Policies)})), ""), secret) {
			t.Errorf("%s leaks into the preview or the policies", secret)
		}
	}
	// Drift: what Alertmanager reports at /api/v2/status hides webhook URLs; that is not a change.
	masked := strings.ReplaceAll(generated, "http://picus:8080/api/v1/incidents/alertmanager", "<secret>")
	if same, diff, err := Equivalent(generated, masked); err != nil || !same {
		t.Fatalf("a masked copy counts as drift: %v %v", diff, err)
	}
	changed := strings.Replace(generated, "group_wait: 15s", "group_wait: 20s", 1)
	if changed == generated {
		t.Fatal("the generated configuration has no group_wait: 15s to change")
	}
	if same, diff, err := Equivalent(generated, changed); err != nil || same || len(diff) == 0 {
		t.Fatalf("a changed timer is not reported: %v %v %v", same, diff, err)
	}
}

func TestGenerateInstallsShadowRouteWithoutPassthrough(t *testing.T) {
	generated, err := Generate(GenerateInput{WebhookURL: "http://picus:8080/api/v1/incidents/alertmanager", TokenFile: "/tmp/t"})
	if err != nil {
		t.Fatal(err)
	}
	cfg, err := loadConfig(generated)
	if err != nil {
		t.Fatal(err)
	}
	routes := cfg.Route.Routes
	if len(routes) != 1 || routes[0].Receiver != "picus" || routes[0].Continue ||
		len(routes[0].Matchers) != 1 || routes[0].Matchers[0].String() != `picus_shadow="true"` {
		t.Fatalf("unexpected shadow route:\n%s", generated)
	}
}

func TestGeneratedInhibitionsExcludeShadowSources(t *testing.T) {
	generated, err := Generate(GenerateInput{WebhookURL: "http://picus:8080" + alertmanager.PicusWebhookPath,
		Inhibits: []alertpolicy.InhibitEntry{
			{Enabled: true, Source: []alertpolicy.Matcher{{Label: "severity", Op: "=", Value: "critical"}}},
			{Enabled: true, Source: []alertpolicy.Matcher{{Label: "severity", Op: "=~", Value: "critical|error"}}},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	cfg, err := loadConfig(generated)
	if err != nil {
		t.Fatal(err)
	}
	if len(cfg.InhibitRules) != 2 {
		t.Fatalf("inhibit rules = %d, want 2", len(cfg.InhibitRules))
	}
	for _, rule := range cfg.InhibitRules {
		matches := func(labels map[string]string) bool {
			for _, m := range rule.SourceMatchers {
				if !m.Matches(labels[m.Name]) {
					return false
				}
			}
			return true
		}
		if !matches(map[string]string{"severity": "critical"}) ||
			matches(map[string]string{"severity": "critical", "picus_shadow": "true"}) ||
			matches(map[string]string{"severity": "warning"}) {
			t.Errorf("unexpected inhibition source selection: %v", rule.SourceMatchers)
		}
	}
}
