package catalog

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"testing/fstest"

	filecatalog "picus/internal/catalog"
)

func TestBuiltinCatalog(t *testing.T) {
	c, err := Builtin()
	if err != nil {
		t.Fatal(err)
	}
	families := c.Families()
	if len(families) == 0 {
		t.Fatal("empty built-in catalog")
	}
	if err := Validate(families); err != nil {
		t.Fatal(err)
	}
	for _, f := range families {
		if len(f.Samples) == 0 {
			t.Errorf("%s has no samples", f.Family)
		}
		for _, skill := range f.Skills {
			file := filepath.Join("..", "..", "..", "skills", skill, "SKILL.md")
			if info, err := os.Stat(file); err != nil || !info.Mode().IsRegular() {
				t.Errorf("%s skill %q: expected %s: %v", f.Family, skill, file, err)
			}
		}
	}
}

func TestComponentPackQueries(t *testing.T) {
	c, err := Builtin()
	if err != nil {
		t.Fatal(err)
	}
	fe := c.Metrics("starrocks_fe")
	if len(fe) == 0 || len(fe[0].Roles) == 0 {
		t.Fatalf("missing StarRocks FE metrics: %+v", fe)
	}
	for _, metric := range fe {
		if len(metric.Roles) > 0 && !slices.ContainsFunc(metric.Roles, func(role string) bool {
			return strings.EqualFold(role, "FE")
		}) {
			t.Errorf("StarRocks FE includes a metric for %v: %s", metric.Roles, metric.ID)
		}
	}
	for _, metric := range c.Metrics("starrocks") {
		if len(metric.Roles) > 0 {
			t.Errorf("StarRocks family includes a role-specific metric: %+v", metric)
		}
	}
	fe[0].Roles[0] = "changed"
	if got := c.Metrics("starrocks_fe"); len(got) != len(fe) || got[0].Roles[0] == "changed" {
		t.Fatalf("returned metrics changed the catalog: %+v", got)
	}
	skills := c.Skills("starrocks_fe")
	if !slices.Equal(skills, []string{"starrocks-troubleshooting"}) {
		t.Fatalf("StarRocks FE skills = %v", skills)
	}
	skills[0] = "changed"
	if got := c.Skills("starrocks"); !slices.Equal(got, []string{"starrocks-troubleshooting"}) {
		t.Fatalf("returned skills changed the catalog: %v", got)
	}
	type relationOwner struct{ family, peer string }
	want := map[string]relationOwner{
		"kafka_broker":   {"kafka", "kafka"},
		"mysql_replica":  {"mysql", "mysql"},
		"redis_replica":  {"redis", "redis"},
		"redis_sentinel": {"redis-sentinel", "redis"},
	}
	rules := c.Relations()
	if len(rules) != len(want) {
		t.Fatalf("relations = %+v", rules)
	}
	for _, rule := range rules {
		got, ok := c.RelationRule(rule.Name)
		if !ok || got != rule || (relationOwner{rule.Family, rule.Peer}) != want[rule.Name] {
			t.Errorf("rule %q = %+v, lookup = %+v", rule.Name, rule, got)
		}
	}
	name := rules[0].Name
	rules[0].Name = "changed"
	if c.Relations()[0].Name != name {
		t.Fatal("returned relations changed the catalog")
	}
}

func TestInvalidComponentPackFilesNameTheirPaths(t *testing.T) {
	const component = "components/example/component.yaml"
	const metrics = "components/example/metrics.yaml"
	const relations = "components/example/relations.yaml"
	for _, tc := range []struct{ file, body, want string }{
		{component, "family: different\n", component + ":$.family"},
		{component, "family: example\nmetrics: null\n", component + ":$.metrics 请写到同目录的 metrics.yaml"},
		{metrics, "metrics: [{id: size, title: Size, unit: invalid, query: '$sel'}]\n", metrics + ":$.metrics[0].unit"},
		{metrics, "metrics: [{id: size, title: Size, unit: bytes, query: up}]\n", metrics + ":$.metrics[0].query"},
		{metrics, "metrics: [{id: size, title: Size, unit: bytes, query: '$sel', roles: [BE]}]\n", metrics + ":$.metrics[0].roles[0]"},
		{metrics, "metrics: [{id: size, typo: true}]\n", metrics + ":$"},
		{relations, "relations: [{name: example, kind: invalid, query: up, host: address}]\n", relations + ":$.relations[0].kind"},
		{"components/orphan/skills.yaml", "skills: [example]\n", "components/orphan/skills.yaml:$ 所在目录缺少 component.yaml"},
	} {
		files := fstest.MapFS{component: {Data: []byte("family: example\nroles: [{role: FE}]\n")}}
		files[tc.file] = &fstest.MapFile{Data: []byte(tc.body)}
		if _, err := loadPacks(files); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s with %q: err = %v, want %q", tc.file, tc.body, err, tc.want)
		}
	}
}

func TestMergeAddsRoleEvidenceWithoutChangingTheBuiltin(t *testing.T) {
	base, err := Builtin()
	if err != nil {
		t.Fatal(err)
	}
	site := []Family{{
		Family: "starrocks", Display: "Site StarRocks",
		Roles: []Role{{
			Role: "fe", Display: "Frontend",
			Match: Match{
				MainClass: []string{"com.starrocks.StarRocksFE"},
				Process:   []string{"site-sr-front"},
			},
			Ports: []Port{{Port: 8030, Use: "duplicate"}, {Port: 18030, Use: "http"}},
		}, {
			Role: "Gateway", Match: Match{Process: []string{"site-sr-gateway"}},
		}},
	}}
	merged, err := Merge(base, []filecatalog.Item[Family]{{File: "site.yaml", Index: 0, Value: site[0]}})
	if err != nil {
		t.Fatal(err)
	}
	site[0].Roles[0].Match.Process[0] = "mutated"
	if got := merged.Label("starrocks_fe"); got != "Site StarRocks Frontend" {
		t.Errorf("merged label = %q", got)
	}
	if got := base.Label("starrocks_fe"); got != "StarRocks FE" {
		t.Errorf("built-in label = %q", got)
	}
	ports := merged.DefaultPorts("starrocks_fe")
	if !slices.Equal(ports, []int{8030, 9030, 9020, 9010, 18030}) {
		t.Fatalf("merged ports = %v", ports)
	}
	ports[0] = 0
	if !merged.DefaultPort("starrocks_fe", 8030) || base.DefaultPort("starrocks_fe", 18030) {
		t.Fatal("returned or merged ports changed an existing catalog")
	}
	for process, expect := range map[string]string{"site-sr-front": "starrocks_fe", "site-sr-gateway": "starrocks_gateway"} {
		if _, got := merged.ProcessRole(process, nil); got != expect {
			t.Errorf("%q = %q, want %q", process, got, expect)
		}
	}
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

func TestSiteFilesBuildWithoutActivating(t *testing.T) {
	root := writeSite(t, map[string]string{
		"10-acme.yaml": `
family: acme-db
display: Acme DB
kind: middleware
icon: database
match: {process: [acmedb]}
ports: [{port: 3307, use: query}]
`,
		"20-sr.yaml": `
- family: starrocks
  roles:
    - role: FE
      match: {process: [acme-sr-fe], image: [registry.local/bigdata/sr-fe:3.3]}
`,
		"30-sr.yaml": "- family: starrocks\n  display: Site StarRocks\n",
		"notes.txt":  "not read",
	})
	before := Active()
	activate, err := build(root)
	if err != nil {
		t.Fatal(err)
	}
	if Active() != before {
		t.Fatal("build changed the active catalog")
	}
	activate()
	t.Cleanup(func() { Use(before) })
	c := Active()
	if family, strong := c.ProcessFamily("acmedb", nil); family != "acme-db" || !strong || !c.DefaultPort(family, 3307) {
		t.Errorf("new family = %q, strong = %t", family, strong)
	}
	if _, subtype := c.ProcessRole("acme-sr-fe", nil); subtype != "starrocks_fe" {
		t.Errorf("site process subtype = %q", subtype)
	}
	if _, subtype := c.Image("bigdata/sr-fe", "registry.local/bigdata/sr-fe", "sr-fe", "3.3"); subtype != "starrocks_fe" {
		t.Errorf("site image subtype = %q", subtype)
	}
	if got := c.Label("starrocks_fe"); got != "Site StarRocks FE" {
		t.Errorf("a later file's display = %q", got)
	}
	if activate, err := build(""); err != nil || activate == nil {
		t.Fatalf("no site root: %v", err)
	}
}

func TestInvalidSiteFilesNameTheirPaths(t *testing.T) {
	for _, tc := range []struct{ body, want string }{
		{"family: site-db\nkind: service\n", "site.yaml:$.kind 不是有效的组件类型"},
		{"- {family: starrocks, roles: [{role: FE, ports: [{port: 0}]}]}\n", "site.yaml:$[0].roles[0].ports[0].port 应在 1–65535 之间"},
		{"- {family: starrocks, roles: [{role: FE}, {role: fe}]}\n", "site.yaml:$[0].roles[1].role 重复"},
		{"- {family: starrocks, samples: [{expect: starrocks_unknown}]}\n", "site.yaml:$[0].samples[0].expect 指向不存在的子类型"},
		{"- {family: starrocks, roles: [{role: FE, match: {images: [sr-fe]}}]}\n", "images"},
		{"- {family: site-db, kind: middleware, match: {process: [MYSQLD]}}\n", "site.yaml:$[0].match.process[0] 的进程或主类"},
		{"- {family: mysql, kind: collector}\n", "site.yaml:$[0].kind 不能改动已有类型"},
		{"- {family: mysql, relations: []}\n", "site.yaml:$[0].relations 关系规则只在内置目录里"},
		{"family: mysql\nrelations: null\n", "site.yaml:$.relations 关系规则只在内置目录里"},
		{"- family: mysql\n  metrics: [{id: size, title: Size, unit: invalid, query: '$sel'}]\n", "site.yaml:$[0].metrics[0].unit"},
		{"- family: starrocks\n  metrics: [{id: size, title: Size, unit: bytes, query: '$sel', roles: [missing]}]\n", "site.yaml:$[0].metrics[0].roles[0]"},
	} {
		root := writeSite(t, map[string]string{"site.yaml": tc.body})
		if _, err := build(root); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%q: err = %v, want %q", tc.body, err, tc.want)
		}
	}
}

func TestSiteComponentPackMergesMetricsAndSkills(t *testing.T) {
	root := writeSite(t, map[string]string{
		"10-mysql.yaml": `
family: mysql
metrics:
  - {id: connections, title: First, unit: number, legend: first, query: 'first{$sel}'}
  - {id: queue_size, title: Queue, unit: bytes, query: 'queue{$sel}'}
skills: [db-connections, site-check, site-check]
`,
		"20-mysql.yaml": `
- family: mysql
  metrics:
    - {id: connections, title: Final, unit: percent, query: 'final{$sel}'}
  skills: [site-check, site-follow-up]
`,
		"30-starrocks.yaml": `
family: starrocks
metrics:
  - {id: gateway_load, title: Load, unit: number, query: 'load{$sel}', roles: [gateway]}
`,
		"40-starrocks.yaml": "family: starrocks\nroles: [{role: Gateway}]\n",
	})
	before := Active()
	activate, err := build(root)
	if err != nil {
		t.Fatal(err)
	}
	activate()
	t.Cleanup(func() { Use(before) })
	c := Active()
	builtin, got := before.Metrics("mysql"), c.Metrics("mysql")
	if len(got) != len(builtin)+1 || got[0].ID != "connections" || got[0].Title != "Final" ||
		got[0].Unit != "percent" || got[0].Legend != "" || got[0].Query != "final{$sel}" || got[len(builtin)].ID != "queue_size" {
		t.Fatalf("merged MySQL metrics = %+v, original = %+v", got, builtin)
	}
	if skills := c.Skills("mysql"); !slices.Equal(skills, append(before.Skills("mysql"), "site-check", "site-follow-up")) {
		t.Errorf("merged MySQL skills = %v", skills)
	}
	if metrics := c.Metrics("starrocks_gateway"); len(metrics) != 1 || metrics[0].ID != "gateway_load" {
		t.Errorf("Gateway metrics = %+v", metrics)
	}
}
