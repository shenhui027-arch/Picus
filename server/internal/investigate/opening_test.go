package investigate

import (
	"encoding/json"
	"testing"
	"time"

	"picus/internal/agent"
	"picus/internal/incidents"
)

func TestOpeningOverviewIsAnchoredToTheIncident(t *testing.T) {
	loc := time.FixedZone("CST", 8*3600)
	at := func(h, m int) time.Time { return time.Date(2026, 11, 13, h, m, 0, 0, loc) }
	resolved := at(10, 15)
	tools := []agent.Tool{{Name: "log_overview"}, {Name: "get_rca_candidates"}}
	cases := []struct {
		name       string
		inc        incidents.Incident
		now        time.Time
		start, end string
	}{
		{"still firing: up to now", incidents.Incident{Service: "order-api", StartedAt: at(10, 0)}, at(10, 3),
			"2026-11-13T09:55:00+08:00", "2026-11-13T10:03:00+08:00"},
		{"looked into three hours after it recovered: the incident's own time, not the last hour",
			incidents.Incident{Service: "order-api", StartedAt: at(10, 0), ResolvedAt: &resolved}, at(13, 0),
			"2026-11-13T09:55:00+08:00", "2026-11-13T10:15:00+08:00"},
		{"open for hours: the first hour, where it began", incidents.Incident{Service: "order-api", StartedAt: at(10, 0)}, at(15, 0),
			"2026-11-13T09:55:00+08:00", "2026-11-13T11:00:00+08:00"},
	}
	for _, c := range cases {
		got := opening(c.inc, c.inc.StartedAt, 0, tools, c.now, loc)
		if len(got) != 2 || got[0].Name != "log_overview" || got[1].Name != "get_rca_candidates" {
			t.Fatalf("%s: prefetch %+v", c.name, got)
		}
		var args map[string]string
		_ = json.Unmarshal(got[0].Arguments, &args)
		if args["start"] != c.start || args["end"] != c.end || args["service"] != "order-api" {
			t.Errorf("%s: %v", c.name, args)
		}
	}
	// Without the tool in the run nothing is prefetched; without a service every service is in scope.
	if got := opening(cases[0].inc, cases[0].inc.StartedAt, 0, nil, cases[0].now, loc); got != nil {
		t.Errorf("prefetch without the tool: %+v", got)
	}
	var args map[string]string
	_ = json.Unmarshal(opening(incidents.Incident{StartedAt: at(10, 0)}, at(10, 0), 0, tools, at(10, 3), loc)[0].Arguments, &args)
	if args["selector"] != `{service_name=~".+"}` || args["service"] != "" {
		t.Errorf("no service: %v", args)
	}
	// A machine's alert names its scrape job, not a service that logs: every service is in scope.
	host := incidents.Incident{Service: "node", ObjectKind: incidents.ObjectHost, Object: "hadoop101", StartedAt: at(10, 0)}
	args = nil
	_ = json.Unmarshal(opening(host, at(10, 0), 0, tools, at(10, 3), loc)[0].Arguments, &args)
	if args["selector"] != `{service_name=~".+"}` || args["service"] != "" {
		t.Errorf("host: %v", args)
	}
}

func TestOpeningUsesServiceScope(t *testing.T) {
	loc := time.FixedZone("CST", 8*3600)
	began := time.Date(2026, 11, 13, 10, 0, 0, 0, loc)
	tools := []agent.Tool{{Name: "log_overview"}, {Name: "get_rca_candidates"}}
	inc := incidents.Incident{Service: "order-api", StartedAt: began}
	plain := opening(inc, began, 0, tools, began.Add(3*time.Minute), loc)
	const original = `{"alert_at":"2026-11-13T10:00:00+08:00","end":"2026-11-13T10:03:00+08:00","service":"order-api","start":"2026-11-13T09:55:00+08:00"}`
	if len(plain) != 2 || plain[1].Name != "get_rca_candidates" || string(plain[1].Arguments) != original {
		t.Fatalf("unscoped prefetch = %+v, want original arguments %s", plain, original)
	}
	const originalLogs = `{"end":"2026-11-13T10:03:00+08:00","service":"order-api","start":"2026-11-13T09:55:00+08:00"}`
	if plain[0].Name != "log_overview" || string(plain[0].Arguments) != originalLogs {
		t.Fatalf("unscoped logs = %+v, want original arguments %s", plain[0], originalLogs)
	}
	inc.Labels = map[string]string{"service_namespace": " shop ", "deployment_environment": "prod", "namespace": "k8s"}
	scoped := opening(inc, began, 0, tools, began.Add(3*time.Minute), loc)
	const want = `{"alert_at":"2026-11-13T10:00:00+08:00","end":"2026-11-13T10:03:00+08:00","environment":"prod","namespace":"shop","service":"order-api","start":"2026-11-13T09:55:00+08:00"}`
	if len(scoped) != 2 || scoped[1].Name != "get_rca_candidates" || string(scoped[1].Arguments) != want {
		t.Fatalf("scoped prefetch = %+v, want arguments %s", scoped, want)
	}
	const wantLogs = `{"end":"2026-11-13T10:03:00+08:00","environment":"prod","service":"order-api","start":"2026-11-13T09:55:00+08:00"}`
	if scoped[0].Name != "log_overview" || string(scoped[0].Arguments) != wantLogs {
		t.Errorf("scoped logs = %+v, want arguments %s", scoped[0], wantLogs)
	}
	inc.ObjectKind = incidents.ObjectHost
	host := opening(inc, began, 0, tools, began.Add(3*time.Minute), loc)
	const hostLogs = `{"end":"2026-11-13T10:03:00+08:00","selector":"{service_name=~\".+\"}","start":"2026-11-13T09:55:00+08:00"}`
	if len(host) == 0 || host[0].Name != "log_overview" || string(host[0].Arguments) != hostLogs {
		t.Errorf("host logs = %+v, want original selector arguments %s", host, hostLogs)
	}
}

// A reopened incident is looked at from its latest reopening: the window, and the alert time the
// candidates are ranked against (whose baseline is the hour before it). One never reopened keeps its start.
func TestOpeningFollowsTheLatestReopening(t *testing.T) {
	loc := time.FixedZone("CST", 8*3600)
	at := func(h, m int) time.Time { return time.Date(2026, 11, 13, h, m, 0, 0, loc) }
	inc := incidents.Incident{Service: "order-api", StartedAt: at(10, 0)}
	timeline := []incidents.TimelineEntry{
		{Kind: "alert", At: at(10, 0), Code: incidents.TimelineAlertCreated, Params: map[string]any{"alert": "ServiceHighErrorRate"}},
		{Kind: "system", At: at(10, 5), Code: incidents.TimelineAutoResolved},
		{Kind: "system", At: at(11, 0), Code: incidents.TimelineReopened},
		{Kind: "system", At: at(11, 10), Code: incidents.TimelineAutoResolved},
		{Kind: "system", At: at(12, 0), Code: incidents.TimelineReopened},
		{Kind: "human", At: at(12, 30), Text: "告警再次触发，事件重开"}, // a person's note, not the platform's line
	}
	if got := anchor(inc, timeline); !got.Equal(at(12, 0)) {
		t.Fatalf("anchor = %v", got)
	}
	if got := anchor(inc, timeline[:2]); !got.Equal(at(10, 0)) {
		t.Fatalf("never reopened: anchor = %v", got)
	}
	tools := []agent.Tool{{Name: "log_overview"}, {Name: "get_rca_candidates"}}
	got := opening(inc, anchor(inc, timeline), 0, tools, at(12, 4), loc)
	var args map[string]string
	_ = json.Unmarshal(got[1].Arguments, &args)
	if args["start"] != "2026-11-13T11:55:00+08:00" || args["end"] != "2026-11-13T12:04:00+08:00" || args["alert_at"] != "2026-11-13T12:00:00+08:00" {
		t.Errorf("reopened: %v", args)
	}
}

// The window starts before the incident by as long as its rule waits before firing, on top of the
// lead: the fault began that much earlier (drill F-02: the flag file was written two minutes before
// the incident began, under a rule that waits a minute; F-04's rule waits ten). At most half an hour.
func TestOpeningLeadCoversTheRuleWait(t *testing.T) {
	loc := time.FixedZone("CST", 8*3600)
	began := time.Date(2026, 11, 20, 2, 39, 37, 0, loc)
	tools := []agent.Tool{{Name: "log_overview"}}
	for wait, start := range map[time.Duration]string{
		time.Minute:      "2026-11-20T02:33:37+08:00",
		10 * time.Minute: "2026-11-20T02:24:37+08:00",
		time.Hour:        "2026-11-20T02:09:37+08:00",
	} {
		var args map[string]string
		_ = json.Unmarshal(opening(incidents.Incident{Service: "frontend-proxy", StartedAt: began}, began, wait, tools, began.Add(5*time.Minute), loc)[0].Arguments, &args)
		if args["start"] != start {
			t.Errorf("rule waits %s: window starts %s, want %s", wait, args["start"], start)
		}
	}
}
