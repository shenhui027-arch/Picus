package investigate

import (
	"fmt"
	"net/http"
	"strings"
	"testing"

	"picus/internal/llm"
	"picus/internal/llm/llmtest"
)

// A clue an operator adds while an investigation runs reaches its model on the next turn, signed;
// once the investigation is over there is nothing to add to.
func TestClueReachesARunningInvestigation(t *testing.T) {
	started, proceed := make(chan struct{}), make(chan struct{})
	var second llm.Request
	model := llmtest.NewFunc(func(call int, req llm.Request) llmtest.Step {
		switch call {
		case 0:
			close(started)
			<-proceed
			return call0()
		default:
			second = req
			return submit(conclusionInconclusive, "")
		}
	})
	setup(t, model)
	incidentID := fire(t, "critical")
	<-started
	r := latest(t, incidentID).Report
	status, body := api(t, "operator", "POST", fmt.Sprintf("/api/v1/investigations/%d/steer", r.ID), map[string]string{"content": "先看 ledger 的连接池"})
	close(proceed)
	if status != http.StatusAccepted {
		t.Fatalf("steer: %d %s", status, body)
	}
	if status, _ := api(t, "viewer", "POST", fmt.Sprintf("/api/v1/investigations/%d/steer", r.ID), map[string]string{"content": "x"}); status != http.StatusForbidden {
		t.Fatalf("a viewer steered: %d", status)
	}
	settled(t, incidentID)
	last := second.Messages[len(second.Messages)-1]
	if last.Role != llm.RoleUser || !strings.Contains(last.Text, "先看 ledger 的连接池") || !strings.Contains(last.Text, "operator") {
		t.Fatalf("the clue did not reach the model: %+v", last)
	}
	if status, _ := api(t, "operator", "POST", fmt.Sprintf("/api/v1/investigations/%d/steer", r.ID), map[string]string{"content": "晚了"}); status != http.StatusConflict {
		t.Fatalf("steered a finished investigation: %d", status)
	}
}

func call0() llmtest.Step { return call("query_promql", nil) }
