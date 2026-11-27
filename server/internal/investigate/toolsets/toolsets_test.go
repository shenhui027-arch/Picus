package toolsets

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"picus/internal/agent"
	"picus/internal/catalog/catalogtest"
	"picus/internal/incidents"
)

func TestTryToolsetsUsesCandidateMatches(t *testing.T) {
	root := writeSite(t, map[string]string{"x.yaml": `
- id: disk
  match: {rules: ["Disk*"]}
  resident: [query_kube]
  samples:
    - rule: DiskFull
      labels: {alertname: Other}
      resident: [query_kube]
    - rule: Other
      labels: {alertname: DiskFull}
      on_demand: [query_kube]
- id: database
  match: {families: [mysql]}
  resident: [query_kube, "mcp:tickets"]
  samples:
    - labels: {component: unknown, job: MySQL, service: redis}
      resident: [query_kube, "mcp:tickets"]
    - labels: {component: redis, job: mysql}
      on_demand: [query_kube, "mcp:tickets"]
`})
	previousSource := toolSource.Load()
	t.Cleanup(func() { toolSource.Store(previousSource) })
	UseTools(func(ctx context.Context) []agent.Tool {
		if _, ok := ctx.Deadline(); !ok {
			t.Error("tool source has no deadline")
		}
		return testTools()
	})
	before := Active()
	input := []byte(`{"object_kind":"host","labels":{"alertname":"DiskFull","component":"unknown","job":"MySQL","service":"redis"}}`)
	value, err := tryToolsets(root, input)
	if err != nil {
		t.Fatal(err)
	}
	got := value.(tryResult)
	if !got.ToolsKnown || got.Family != "mysql" || len(got.Matched) != 2 ||
		got.Matched[0].ID != "disk" || !slices.Equal(got.Matched[0].Because, []tryCondition{{Kind: "rule", Value: "Disk*"}}) ||
		got.Matched[1].ID != "database" || !slices.Equal(got.Matched[1].Because, []tryCondition{{Kind: "family", Value: "mysql"}}) {
		t.Fatalf("unexpected matches: %+v", got)
	}
	checkTool := func(items []tryTool, name string, by []string) {
		t.Helper()
		for _, tool := range items {
			if tool.Name == name {
				if tool.By == nil || !slices.Equal(tool.By, by) {
					t.Errorf("%s: by = %v, want %v", name, tool.By, by)
				}
				return
			}
		}
		t.Errorf("missing %s in %v", name, items)
	}
	checkTool(got.Resident, "query_promql", nil)
	checkTool(got.Recommended, "query_kube", []string{"disk", "database"})
	checkTool(got.Recommended, "mcp_tickets__list", []string{"database"})
	checkTool(got.OnDemand, "query_kube", []string{"kubernetes"})
	checkTool(got.OnDemand, "mcp_tickets__list", []string{"default"})
	checkTool(got.OnDemand, "read_code", []string{"default"})
	checkTool(got.OnDemand, "mcp_cmdb__find", []string{"default"})

	UseTools(nil)
	value, err = tryToolsets(root, input)
	if err != nil {
		t.Fatal(err)
	}
	got = value.(tryResult)
	if got.ToolsKnown || slices.ContainsFunc(slices.Concat(got.Resident, got.OnDemand), func(tool tryTool) bool {
		return strings.HasPrefix(tool.Name, "mcp")
	}) {
		t.Fatalf("unexpected fallback tools: %+v", got)
	}
	checkTool(got.Recommended, "query_kube", []string{"disk", "database"})
	checkTool(got.OnDemand, "read_code", []string{"default"})
	if Active() != before {
		t.Fatal("try changed the active toolsets")
	}
}

func TestToolsetRuleAndFamilyValidation(t *testing.T) {
	root := writeSite(t, map[string]string{"x.yaml": `
id: invalid
match:
  rules: ["", "["]
  families: ["", MySQL, "a/b"]
resident: [query_kube]
`})
	_, err := buildSet(root)
	if err == nil {
		t.Fatal("accepted invalid rules and families")
	}
	for _, field := range []string{
		"match.rules[0]", "match.rules[1]", "match.families[0]", "match.families[1]", "match.families[2]",
	} {
		if !strings.Contains(err.Error(), field) {
			t.Errorf("missing error for %s: %v", field, err)
		}
	}
}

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

func TestOpeningKeepsToolOrderAndUnion(t *testing.T) {
	set, err := Builtin()
	if err != nil {
		t.Fatal(err)
	}
	inc := incidents.Incident{ObjectKind: incidents.ObjectPod, Labels: map[string]string{"source": "host_security"}}
	resident, recommended := set.Opening(inc, testTools())
	if want := []string{"query_promql"}; !slices.Equal(resident, want) {
		t.Fatalf("resident %v, want %v", resident, want)
	}
	if want := []string{"query_kube", "get_host_security"}; !slices.Equal(recommended, want) {
		t.Fatalf("recommended %v, want %v", recommended, want)
	}
	if got, _ := set.Opening(inc, nil); got == nil || len(got) != 0 {
		t.Fatalf("no resident tools: %#v", got)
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
		resident, got := Active().Opening(incidents.Incident{ObjectKind: incidents.ObjectService, Labels: c.labels}, testTools())
		if len(resident) != 0 || !slices.Equal(got, c.want) {
			t.Errorf("%v: resident %v, recommended %v, want %v", c.labels, resident, got, c.want)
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
		_, recommended := Active().Opening(incidents.Incident{Labels: map[string]string{"team": team}}, testTools())
		got := slices.Contains(recommended, "read_code")
		if got != want {
			t.Errorf("team %s: read_code recommended %v, want %v", team, got, want)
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
