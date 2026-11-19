package investigate

import (
	"slices"
	"testing"

	"picus/internal/agent"
	"picus/internal/incidents"
)

func TestResidentToolsFollowTheAlert(t *testing.T) {
	var tools []agent.Tool
	for _, name := range []string{"query_promql", "read_code", "query_kube", "get_host_security", "mcp_tickets__list"} {
		tools = append(tools, agent.Tool{Name: name, Source: "builtin"})
	}
	tools[4].Source = "mcp:tickets"
	for _, c := range []struct {
		name string
		inc  incidents.Incident
		want []string
	}{
		{"host", incidents.Incident{ObjectKind: incidents.ObjectHost, Labels: map[string]string{"host": "node-1"}}, []string{"query_promql"}},
		{"pod", incidents.Incident{ObjectKind: incidents.ObjectPod}, []string{"query_promql", "query_kube"}},
		{"namespace label", incidents.Incident{Labels: map[string]string{"namespace": "shop"}}, []string{"query_promql", "query_kube"}},
		{"host security", incidents.Incident{Labels: map[string]string{"source": "host_security"}}, []string{"query_promql", "get_host_security"}},
	} {
		if got := residentTools(c.inc, tools); !slices.Equal(got, c.want) {
			t.Errorf("%s: resident %v, want %v", c.name, got, c.want)
		}
	}
}
