package hostrules

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"picus/internal/catalog"
	"picus/internal/edgeproto"
)

// siteChecks decodes each document as one item of a site list file, host-checks/a.yaml[i+2].
func siteChecks(t *testing.T, docs ...string) []catalog.Item[Check] {
	t.Helper()
	var checks []catalog.Item[Check]
	for i, doc := range docs {
		files, err := catalog.Load[Check](fstest.MapFS{"entry.yaml": {Data: []byte(doc)}}, "entry.yaml")
		if err != nil {
			t.Fatal(err)
		}
		checks = append(checks, catalog.Item[Check]{File: "host-checks/a.yaml", Index: i + 2, Value: files[0].Value})
	}
	return checks
}

func siteEOL(entries ...EOLPlatform) []catalog.Item[EOLPlatform] {
	items := make([]catalog.Item[EOLPlatform], len(entries))
	for i, entry := range entries {
		items[i] = catalog.Item[EOLPlatform]{File: "os-eol/site.yaml", Index: i, Value: entry}
	}
	return items
}

// Every category is the site's to change: a security or malware check can be turned off, relaxed
// or lowered like any other, as long as the entry is well formed.
func TestSiteMayRelaxEveryCategory(t *testing.T) {
	for _, doc := range []string{
		"id: ssh_bruteforce\nparams: {failed_min: 8}",
		"id: ssh_bruteforce\nlevels: {steps: [{min: 200, level: high}, {min: 50, level: low}]}",
		"id: ssh_bruteforce\nlevels: {steps: [{min: 50, level: high}]}",
		"id: ssh_login_after_failures\nlevels: {steps: [{min: 20, level: high}]}",
		"id: ssh_empty_passwords\nenabled: false",
		"id: account_uid0\nlevel: low",
		"id: miner_process\nparams: {cpu_seconds_min: 900, cpu_share_min: 0.95}",
		"id: local_cert_expiring\nlevels: {steps: [{max: 3, level: medium}], otherwise: ''}",
	} {
		if _, err := Build(siteChecks(t, doc), nil); err != nil {
			t.Errorf("%q: %v", doc, err)
		}
	}
	c, err := Build(siteChecks(t, "id: ssh_empty_passwords\nenabled: false"), nil)
	if err != nil {
		t.Fatal(err)
	}
	if r := c.byID[SSHEmptyPasswords]; r.Enabled || !r.SiteDisabled {
		t.Fatalf("security check not turned off: %+v", r)
	}
	// A release date can move either way.
	if _, err := Build(nil, siteEOL(EOLPlatform{Platform: "centos", Releases: map[string]string{"7": "2030-01-01"}})); err != nil {
		t.Fatal(err)
	}
}

// An override that leaves out otherwise keeps the one in effect.
func TestSiteLevelsKeepOtherwise(t *testing.T) {
	c, err := Build(siteChecks(t, "id: local_cert_expiring\nlevels: {steps: [{max: 14, level: high}]}"), nil)
	if err != nil {
		t.Fatal(err)
	}
	if r := c.byID[LocalCertExpiring]; r.Levels.Otherwise != Medium {
		t.Fatalf("otherwise = %q", r.Levels.Otherwise)
	}
}

func TestBuildSite(t *testing.T) {
	for _, tc := range []struct {
		name    string
		docs    []string
		id      string
		value   map[string]float64
		level   string
		enabled bool
	}{
		{"ssh threshold", []string{"id: ssh_bruteforce\nparams: {failed_min: 3}"}, SSHBruteForce, map[string]float64{"failed_min": 3}, Medium, true},
		{"ssh levels", []string{`id: ssh_bruteforce
levels:
  steps: [{min: 50, level: high}, {min: 10, level: medium}]
samples: [{attrs: {failed: "50"}, expect: high}, {attrs: {failed: "10"}, expect: medium}, {attrs: {failed: "9"}, expect: none}]
`}, SSHBruteForce, nil, Medium, true},
		{"zombie params and level", []string{"id: zombie_processes\nparams: {per_parent_min: 20, total_min: {value: 100}}\nlevel: low"}, ZombieProcesses, map[string]float64{"per_parent_min": 20, "total_min": 100}, Low, true},
		{"disable", []string{"id: log_dir_large\nenabled: false"}, LogDirLarge, nil, Medium, false},
		{"enable default-off", []string{"id: account_password_never_expires\nenabled: true"}, AccountPasswordNeverExpires, nil, Low, true},
		{"miner threshold", []string{"id: miner_process\nparams: {cpu_share_min: 0.5}"}, MinerProcess, map[string]float64{"cpu_share_min": 0.5, "cpu_seconds_min": 480, "age_seconds_min": 600}, Critical, true},
		{"cert levels", []string{`id: local_cert_expiring
levels:
  attr: days
  steps: [{max: 14, level: high}]
  otherwise: medium
samples: [{attrs: {days: "14"}, expect: high}, {attrs: {days: "15"}, expect: medium}]
`}, LocalCertExpiring, nil, Medium, true},
		{"merge fields and params", []string{
			"id: zombie_processes\nenabled: false\nparams: {per_parent_min: 25, total_min: 100}\nsamples: [{expect: low}]",
			"id: zombie_processes\nparams: {per_parent_min: 20}\nlevel: low\nenabled: true",
		}, ZombieProcesses, map[string]float64{"per_parent_min": 20, "total_min": 100}, Low, true},
		{"compare to built-in", []string{
			"id: ssh_bruteforce\nparams: {failed_min: 2}",
			"id: ssh_bruteforce\nparams: {failed_min: 4}",
		}, SSHBruteForce, map[string]float64{"failed_min": 4}, Medium, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, err := Build(siteChecks(t, tc.docs...), nil)
			if err != nil {
				t.Fatal(err)
			}
			r := c.byID[tc.id]
			if r.Enabled != tc.enabled || r.SiteDisabled == tc.enabled || r.Level != tc.level {
				t.Fatalf("enabled %v site_disabled %v level %s, want %v/%v/%s", r.Enabled, r.SiteDisabled, r.Level, tc.enabled, !tc.enabled, tc.level)
			}
			if tc.value != nil {
				got := r.CheckParams()
				if len(got) != len(tc.value) || !r.Tuned() {
					t.Fatalf("params %v, tuned %v", got, r.Tuned())
				}
				for name, want := range tc.value {
					if got[name] != want {
						t.Errorf("%s = %g, want %g", name, got[name], want)
					}
				}
			}
		})
	}
	for _, tc := range []struct {
		name, doc, path, message string
	}{
		{"code judge", "id: miner_process\nlevel: medium", "level", "由代码定级"},
		{"ladder level", "id: ssh_bruteforce\nlevel: high", "level", "请调整 levels"},
		{"missing id", "enabled: false", "id", "检查 ID"},
		{"unknown id", "id: not_a_check", "id", "内置目录没有检查"},
		{"unknown param", "id: ssh_bruteforce\nparams: {count: 1}", "params.count", "未声明参数"},
		{"out of range", "id: zombie_processes\nparams: {per_parent_min: 100001}", "params.per_parent_min", "实际为 100001"},
		{"category", "id: ssh_bruteforce\ncategory: fault", "category", "现场不能修改"},
		{"explicit zero cost", "id: ssh_bruteforce\ncost_ms: 0", "cost_ms", "现场不能修改"},
		{"explicit empty covered-by", "id: ssh_bruteforce\ncovered_by: ''", "covered_by", "现场不能修改"},
		{"param range", "id: ssh_bruteforce\nparams: {failed_min: {value: 3, range: []}}", "params.failed_min.range", "不能修改参数范围"},
		{"param attr", "id: ssh_bruteforce\nparams: {failed_min: {value: 3, attr: failed}}", "params.failed_min.attr", "不能修改参数对应的属性"},
		{"explicit empty param attr", "id: ssh_bruteforce\nparams: {failed_min: {value: 3, attr: ''}}", "params.failed_min.attr", "不能修改参数对应的属性"},
		{"covered", "id: disk_space_low\nenabled: true", "id", "由告警规则 HostDiskSpaceLow 覆盖"},
		{"attr", "id: ssh_bruteforce\nlevels: {attr: ratio, steps: [{min: 100, level: high}, {min: 20, level: medium}]}", "levels.attr", `内置 "failed"`},
		{"explicit empty steps", "id: local_cert_expiring\nlevels: {steps: [], otherwise: ''}", "levels.steps", "至少需要一档"},
		{"mixed directions", "id: load_exceeds_cores\nlevels: {steps: [{min: 3, level: high}, {max: 2, level: medium}]}", "levels.steps[1]", "统一使用"},
		{"one bound only", "id: load_exceeds_cores\nlevels: {steps: [{min: 3, max: 4, level: high}]}", "levels.steps[0]", "必须且只能填写"},
		{"strict order", "id: load_exceeds_cores\nlevels: {steps: [{min: 3, level: high}, {min: 3, level: medium}]}", "levels.steps[1].min", "严格递减"},
		{"sample mismatch", "id: zombie_processes\nsamples: [{expect: high}]", "samples[0]", "期望 high，实际为 medium"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			items := siteChecks(t, tc.doc)
			_, err := Build(items, nil)
			requireItemError(t, err, items[0], tc.path, tc.message)
		})
	}

	t.Run("EOL additions", func(t *testing.T) {
		c, err := Build(nil, siteEOL(
			EOLPlatform{
				Platform: "Kylin", Aliases: []string{"KYLIN-V"}, Releases: map[string]string{"V10": "2025-01-01"},
				Samples: []EOLSample{{Version: "V10", Today: "2026-11-19", Expect: "2025-01-01"}},
			},
			EOLPlatform{Platform: "RHEL", Releases: map[string]string{"8": "2029-05-31", "7.9": "2024-06-01"}},
		))
		if err != nil {
			t.Fatal(err)
		}
		if c.eol.releases["kylin-v"]["V10"] != "2025-01-01" || c.eol.releases["ol"]["8"] != "2029-05-31" {
			t.Fatalf("EOL dates and aliases: %v", c.eol.releases)
		}
		previous := Use(c)
		t.Cleanup(func() { Use(previous) })
		r, _ := Lookup(OSEndOfLife)
		if err := checkEOLSample("OL", EOLSample{Version: "7.9.1", Today: "2026-11-19", Expect: "2024-06-01"}, r.Facts); err != nil {
			t.Fatal(err)
		}
	})
	for _, tc := range []struct {
		name          string
		entry         EOLPlatform
		path, message string
	}{
		{"alias conflict", EOLPlatform{Platform: "kylin", Aliases: []string{"Oracle"}}, "aliases[0]", `已由 "rhel" 使用`},
		{"platform conflicts with alias", EOLPlatform{Platform: "Oracle"}, "platform", `已由 "rhel" 使用`},
		{"sample mismatch", EOLPlatform{Platform: "centos", Samples: []EOLSample{{Version: "7", Today: "2026-11-19"}}}, "samples[0]", "2024-06-30"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			items := siteEOL(tc.entry)
			_, err := Build(nil, items)
			requireItemError(t, err, items[0], tc.path, tc.message)
		})
	}
	t.Run("aggregate errors", func(t *testing.T) {
		files := siteChecks(t, "id: ssh_bruteforce\ncategory: fault\nparams: {failed_min: 10001}", "id: missing")
		eol := siteEOL(EOLPlatform{Platform: "kylin", Aliases: []string{"ol"}})
		_, err := Build(files, eol)
		requireItemError(t, err, files[0], "category", "现场不能修改")
		requireItemError(t, err, files[0], "params.failed_min", "实际为 10001")
		requireItemError(t, err, files[1], "id", "missing")
		requireItemError(t, err, eol[0], "aliases[0]", "已由")
	})
}

func TestSiteThresholdWarnings(t *testing.T) {
	const load = "id: load_exceeds_cores\nparams: {ratio_min: 1}"
	const cert = "id: local_cert_expiring\nparams: {days_max: 40}"
	for _, tc := range []struct {
		name      string
		docs      []string
		warnPath  string
		warnIndex int
		ratioMin  float64
	}{
		{
			name: "below minimum", docs: []string{load},
			warnPath: "params.ratio_min", ratioMin: 1,
		},
		{
			name: "equal to minimum", docs: []string{load + "\nlevels: {steps: [{min: 4, level: high}, {min: 1, level: medium}]}"},
		},
		{
			name: "levels only", docs: []string{"id: ssh_bruteforce\nlevels: {steps: [{min: 100, level: high}, {min: 50, level: medium}]}"},
			warnPath: "levels.steps",
		},
		{
			name: "otherwise covers maximum", docs: []string{cert},
		},
		{
			name: "above maximum after clearing otherwise", docs: []string{cert + "\nlevels: {steps: [{max: 7, level: high}], otherwise: ''}"},
			warnPath: "params.days_max",
		},
		{
			name: "disable only", docs: []string{"id: ssh_bruteforce\nenabled: false"},
		},
		{
			name: "last threshold or levels entry", docs: []string{
				load,
				"id: load_exceeds_cores\nlevels: {steps: [{min: 3, level: high}]}",
				"id: load_exceeds_cores\nenabled: true",
			},
			warnPath: "levels.steps", warnIndex: 1, ratioMin: 1,
		},
		{
			name: "later entry closes the gap", docs: []string{load, "id: load_exceeds_cores\nparams: {ratio_min: 2}"},
			ratioMin: 2,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			items := siteChecks(t, tc.docs...)
			c, err := Build(items, nil)
			if err != nil {
				t.Fatal(err)
			}
			if tc.ratioMin != 0 {
				if got := c.byID[LoadExceedsCores].CheckParams()["ratio_min"]; got != tc.ratioMin {
					t.Errorf("ratio_min 实际为 %g，期望 %g", got, tc.ratioMin)
				}
			}
			warnings := c.Warnings()
			if tc.warnPath == "" {
				if len(warnings) != 0 {
					t.Fatalf("期望无警告，实际为 %v", warnings)
				}
				return
			}
			if len(warnings) != 1 {
				t.Fatalf("期望一条警告，实际为 %v", warnings)
			}
			requireItemError(t, catalog.Errors(warnings), items[tc.warnIndex], tc.warnPath, "会被平台丢弃")
		})
	}
}

// requireItemError wants a FieldError at path inside the item: its file and "$[i].path".
func requireItemError[T any](t *testing.T, err error, item catalog.Item[T], path, message string) {
	t.Helper()
	at := item.Error(path, "")
	requireFieldError(t, err, at.File, at.Path, message)
}

func requireFieldError(t *testing.T, err error, file, path, message string) {
	t.Helper()
	var issues catalog.Errors
	if errors.As(err, &issues) {
		for _, issue := range issues {
			var field catalog.FieldError
			if errors.As(issue, &field) && field.File == file && field.Path == path && strings.Contains(field.Message, message) {
				return
			}
		}
	}
	t.Fatalf("want FieldError %s:%s containing %q, got %v", file, path, message, err)
}

func TestSiteParamRejectsUnknownYAMLField(t *testing.T) {
	for _, field := range []string{"typo", "stricter"} {
		doc := "id: ssh_bruteforce\nparams: {failed_min: {value: 3, " + field + ": 4}}"
		_, err := catalog.Load[Check](fstest.MapFS{"entry.yaml": {Data: []byte(doc)}}, "entry.yaml")
		requireFieldError(t, err, "entry.yaml", "$", field)
	}
}

func TestUseCatalog(t *testing.T) {
	c, err := Build(siteChecks(t, "id: zombie_processes\nparams: {per_parent_min: 20}"), nil)
	if err != nil {
		t.Fatal(err)
	}
	old := Use(c)
	t.Cleanup(func() { Use(old) })
	r, ok := Lookup(ZombieProcesses)
	i := slices.IndexFunc(All(), func(r Rule) bool { return r.ID == ZombieProcesses })
	if !ok || i < 0 || r.CheckParams()["per_parent_min"] != 20 || All()[i].CheckParams()["per_parent_min"] != 20 || Builtin()[i].CheckParams()["per_parent_min"] != 10 {
		t.Fatal("active and built-in catalogs did not stay separate")
	}
	if previous := Use(nil); previous != c {
		t.Fatal("Use did not return the previous catalog")
	}
	r, _ = Lookup(ZombieProcesses)
	if r.Tuned() || r.CheckParams()["per_parent_min"] != 10 {
		t.Fatalf("built-in directory not restored: %+v", r.Params)
	}
}

// The two domains read catalog.d/host-checks and catalog.d/os-eol, report problems by file and
// field path, and activate only what was asked for.
func TestSiteDomains(t *testing.T) {
	root := t.TempDir()
	write := func(name, text string) {
		t.Helper()
		path := filepath.Join(root, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("host-checks/00-example.yaml", "# - id: ssh_bruteforce\n#   params: {failed_min: 3}\n")
	write("host-checks/10-ssh.yaml", "- id: ssh_bruteforce\n  params: {failed_min: 3}\n- id: log_dir_large\n  enabled: false\n")
	write("os-eol/10-kylin.yaml", "platform: kylin\nreleases: {\"V10\": \"2025-01-01\"}\n")
	t.Cleanup(func() { Use(nil) })
	if err := catalog.Activate(root); err != nil {
		t.Fatal(err)
	}
	r, _ := Lookup(SSHBruteForce)
	if r.CheckParams()["failed_min"] != 3 {
		t.Fatalf("site threshold not active: %+v", r.Params)
	}
	if r, _ := Lookup(LogDirLarge); !r.SiteDisabled {
		t.Fatal("site switch not active")
	}
	eol, _ := Lookup(OSEndOfLife)
	if items, _ := eol.Facts(edgeproto.HostFacts{OS: "linux", Platform: "kylin", PlatformVersion: "V10"}, time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)); len(items) != 1 {
		t.Fatalf("site release date not active: %+v", items)
	}

	write("host-checks/30-warn.yaml", "- id: load_exceeds_cores\n  params: {ratio_min: 1}\n")
	warnings, err := catalog.CheckWithWarnings(root)
	warnFile := filepath.Join(root, "host-checks", "30-warn.yaml")
	if err != nil {
		t.Fatal(err)
	}
	requireFieldError(t, warnings, warnFile, "$[0].params.ratio_min", "会被平台丢弃")
	if err := catalog.Check(root); err != nil {
		t.Fatal(err)
	}

	write("host-checks/20-bad.yaml", "- id: zombie_processes\n- id: zombie_processes\n  params: {per_parent_min: 0}\n")
	err = catalog.Check(root)
	file := filepath.Join(root, "host-checks", "20-bad.yaml")
	if err == nil || !strings.Contains(err.Error(), file+":$[1].params.per_parent_min") {
		t.Fatalf("want the file and field of the bad entry, got %v", err)
	}
}
