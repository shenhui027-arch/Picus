package catalog

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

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
	} {
		root := writeSite(t, map[string]string{"site.yaml": tc.body})
		if _, err := build(root); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%q: err = %v, want %q", tc.body, err, tc.want)
		}
	}
}
