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
			"2026-11-13T09:58:00+08:00", "2026-11-13T10:03:00+08:00"},
		{"looked into three hours after it recovered: the incident's own time, not the last hour",
			incidents.Incident{Service: "order-api", StartedAt: at(10, 0), ResolvedAt: &resolved}, at(13, 0),
			"2026-11-13T09:58:00+08:00", "2026-11-13T10:15:00+08:00"},
		{"open for hours: the first hour, where it began", incidents.Incident{Service: "order-api", StartedAt: at(10, 0)}, at(15, 0),
			"2026-11-13T09:58:00+08:00", "2026-11-13T11:00:00+08:00"},
	}
	for _, c := range cases {
		got := opening(c.inc, tools, c.now, loc)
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
	if got := opening(cases[0].inc, nil, cases[0].now, loc); got != nil {
		t.Errorf("prefetch without the tool: %+v", got)
	}
	var args map[string]string
	_ = json.Unmarshal(opening(incidents.Incident{StartedAt: at(10, 0)}, tools, at(10, 3), loc)[0].Arguments, &args)
	if args["selector"] != `{service_name=~".+"}` || args["service"] != "" {
		t.Errorf("no service: %v", args)
	}
}
