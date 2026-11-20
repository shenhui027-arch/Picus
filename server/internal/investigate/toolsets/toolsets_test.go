package toolsets

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"picus/internal/agent"
	"picus/internal/catalog/catalogtest"
	"picus/internal/incidents"
)

func TestBuiltinSamples(t *testing.T) {
	files, err := BuiltinFiles()
	if err != nil {
		t.Fatal(err)
	}
	set, err := Builtin()
	if err != nil {
		t.Fatal(err)
	}
	catalogtest.RunSamples(t, files, func(r Rule) []Sample { return r.Samples }, set.Check)
}

// The tools a test investigation offers: builtin ones and the tools of two MCP servers.
func testTools() []agent.Tool {
	var tools []agent.Tool
	for _, name := range []string{"query_promql", "read_code", "query_kube", "get_host_security"} {
		tools = append(tools, agent.Tool{Name: name, Source: "builtin"})
	}
	return append(tools, agent.Tool{Name: "mcp_tickets__list", Source: "mcp:tickets"}, agent.Tool{Name: "mcp_cmdb__find", Source: "mcp:cmdb"})
}

func writeSite(t *testing.T, files map[string]string) string {
	t.Helper()
	root := t.TempDir()
	dir := filepath.Join(root, SiteDir)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	for name, body := range files {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return root
}

func TestResidentKeepsToolOrderAndUnion(t *testing.T) {
	set, err := Builtin()
	if err != nil {
		t.Fatal(err)
	}
	inc := incidents.Incident{ObjectKind: incidents.ObjectPod, Labels: map[string]string{"source": "host_security"}}
	got := set.Resident(inc, testTools())
	if want := []string{"query_promql", "query_kube", "get_host_security"}; !slices.Equal(got, want) {
		t.Fatalf("resident %v, want %v", got, want)
	}
	if got := set.Resident(inc, nil); got == nil || len(got) != 0 {
		t.Fatalf("no tools: %#v", got)
	}
}

func TestSiteAdditions(t *testing.T) {
	root := writeSite(t, map[string]string{
		// Adds to the built-in kubernetes rule: one more label tells a Kubernetes alert.
		"10-kube.yaml": "id: kubernetes\nmatch:\n  has_labels: [kubernetes_pod_name]\n",
		// Two new rules in one file: the ticket server is resident on database alerts.
		"20-more.yaml": `
- id: tickets_on_db
  match:
    labels: {category: database}
  resident: ["mcp:tickets"]
  samples:
    - labels: {category: database}
      resident: ["mcp:tickets"]
      on_demand: ["mcp:cmdb", read_code]
- id: promql_on_demand
  on_demand: [query_promql]
`,
	})
	activate, err := build(root)
	if err != nil {
		t.Fatal(err)
	}
	before := Active()
	activate()
	t.Cleanup(func() { Use(before) })
	for _, c := range []struct {
		labels map[string]string
		want   []string
	}{
		{map[string]string{"kubernetes_pod_name": "web-1"}, []string{"query_kube"}},
		{map[string]string{"category": "database"}, []string{"mcp_tickets__list"}},
		{map[string]string{"category": "network"}, []string{}},
	} {
		got := Active().Resident(incidents.Incident{ObjectKind: incidents.ObjectService, Labels: c.labels}, testTools())
		// query_promql is on demand by the second new rule, so only what the rules make resident is left.
		if !slices.Equal(got, c.want) {
			t.Errorf("%v: resident %v, want %v", c.labels, got, c.want)
		}
	}
}

func TestSiteLabelLaterFileWins(t *testing.T) {
	root := writeSite(t, map[string]string{
		"10-a.yaml": "id: by_team\nmatch:\n  labels: {team: a}\nresident: [read_code]\non_demand: [read_code]\n",
		"20-b.yaml": "id: by_team\nmatch:\n  labels: {team: b}\n",
	})
	activate, err := build(root)
	if err != nil {
		t.Fatal(err)
	}
	before := Active()
	activate()
	t.Cleanup(func() { Use(before) })
	for team, want := range map[string]bool{"a": false, "b": true} {
		got := slices.Contains(Active().Resident(incidents.Incident{Labels: map[string]string{"team": team}}, testTools()), "read_code")
		if got != want {
			t.Errorf("team %s: read_code resident %v, want %v", team, got, want)
		}
	}
}

func TestEmptyRootIsBuiltin(t *testing.T) {
	activate, err := build("")
	if err != nil || activate == nil {
		t.Fatalf("build: %v", err)
	}
	if _, err := build(filepath.Join(t.TempDir(), "missing")); err != nil {
		t.Fatalf("missing directory: %v", err)
	}
}

func TestSiteProblemsNameFileAndField(t *testing.T) {
	root := writeSite(t, map[string]string{"30-bad.yaml": `
- id: Bad Id
  resident: [query_kube]
- id: kinds
  match:
    object_kinds: [pods]
  resident: ["Query Kube", "mcp:"]
- id: failing_sample
  match:
    labels: {team: a}
  resident: [read_code]
  samples:
    - labels: {team: b}
      resident: [read_code]
`})
	before := Active()
	_, err := build(root)
	if err == nil {
		t.Fatal("bad site file accepted")
	}
	msg := err.Error()
	for _, want := range []string{"30-bad.yaml", "$[0].id", "$[0].match", "$[1].match.object_kinds[0]", "$[1].resident[0]", "$[1].resident[1]", "$[2].samples[0]", "read_code"} {
		if !strings.Contains(msg, want) {
			t.Errorf("error does not mention %q:\n%s", want, msg)
		}
	}
	if Active() != before {
		t.Fatal("a failed build changed the active catalog")
	}
}
