package investigate

import (
	"strings"
	"testing"
	"time"

	"picus/internal/agent"
	"picus/internal/incidents"
)

// A follow-up for a member that joined later starts from the report it follows: it is told that
// report's evidence and window, and the opening looks up only the concurrent alerts.
func TestLightFollowupStartsFromThePreviousReport(t *testing.T) {
	start, end := time.Date(2026, 11, 13, 9, 0, 0, 0, time.UTC), time.Date(2026, 11, 13, 9, 30, 0, 0, time.UTC)
	previous := Report{ID: 7, Status: StatusPending, RootCause: "主库磁盘满", WindowStart: &start, WindowEnd: &end,
		Evidence: []Evidence{{Ref: "E3", Tool: "query_promql", Finding: "磁盘使用率 09:05 起到 100%"}}}
	base := &followupBase{Previous: previous}
	text := groupMessage(incidentDetail{}, &previous, "joined_after", time.UTC, base)
	if !strings.Contains(text, "- query_promql：磁盘使用率 09:05 起到 100%") || !strings.Contains(text, "2026-11-13T09:00:00Z") || !strings.Contains(text, promptLightFollowup) {
		t.Fatalf("message:\n%s", text)
	}
	var tools []agent.Tool
	for _, name := range []string{overviewTool, candidatesTool, concurrentTool} {
		tools = append(tools, agent.Tool{Name: name})
	}
	req := NewRequest(Setup{Incident: incidents.Incident{ID: 9, Service: "db"}, Tools: tools, Started: end, Followup: base})
	if len(req.Prefetch) != 1 || req.Prefetch[0].Name != concurrentTool {
		t.Fatalf("prefetch %+v", req.Prefetch)
	}
	if lightFollowup("primary_changed") {
		t.Fatal("a changed primary is investigated afresh")
	}
}
