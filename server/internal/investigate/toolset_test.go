package investigate

import (
	"slices"
	"strings"
	"testing"

	"picus/internal/agent"
	"picus/internal/incidents"
)

func TestToolRecommendationsFollowTheAlert(t *testing.T) {
	var tools []agent.Tool
	for _, name := range []string{"query_promql", "read_code", "query_kube", "get_host_security", "mcp_tickets__list"} {
		tools = append(tools, agent.Tool{Name: name, Source: "builtin"})
	}
	tools[4].Source = "mcp:tickets"
	for _, c := range []struct {
		name string
		inc  incidents.Incident
		want string
	}{
		{"host", incidents.Incident{ObjectKind: incidents.ObjectHost, Labels: map[string]string{"host": "node-1"}}, ""},
		{"pod", incidents.Incident{ObjectKind: incidents.ObjectPod}, "query_kube"},
		{"namespace label", incidents.Incident{Labels: map[string]string{"namespace": "shop"}}, "query_kube"},
		{"host security", incidents.Incident{Labels: map[string]string{"source": "host_security"}}, "get_host_security"},
	} {
		req := NewRequest(Setup{Incident: c.inc, Tools: tools})
		if want := []string{"query_promql"}; !slices.Equal(req.Resident, want) {
			t.Errorf("%s: resident %v, want %v", c.name, req.Resident, want)
		}
		_, note, present := strings.Cut(req.History[0].Text, "本次告警可能用到的工具：")
		got, _, _ := strings.Cut(note, "。")
		if got != c.want || present != (c.want != "") {
			t.Errorf("%s: recommended %q, want %q", c.name, got, c.want)
		}
	}
}
