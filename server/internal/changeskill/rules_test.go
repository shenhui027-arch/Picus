package changeskill

import (
	"slices"
	"strings"
	"testing"

	"picus/internal/actioncatalog"
	"picus/internal/skillops"
)

// The first batch covers nginx, redis and kafka: version checks, action mappings and plans.
func TestBuiltinCatalog(t *testing.T) {
	t.Skip("TODO(codex)")
	rules, entries, err := loadBuiltin()
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 4 || len(rules.Common.Commands) == 0 || len(rules.Common.Wrappers) == 0 {
		t.Fatalf("entries %d, common %+v", len(entries), rules.Common)
	}
	for _, name := range []string{"nginx", "redis", "kafka"} {
		e, ok := rules.Component(name)
		if !ok {
			t.Fatalf("no %s entry", name)
		}
		if len(e.Versions) == 0 || len(e.Actions) == 0 || len(e.Plans) == 0 || len(e.Units) == 0 {
			t.Errorf("%s: versions %d actions %d plans %d units %d", name, len(e.Versions), len(e.Actions), len(e.Plans), len(e.Units))
		}
		kinds := []string{}
		for _, p := range e.Plans {
			kinds = append(kinds, p.Kind)
		}
		if !slices.Contains(kinds, "upgrade") {
			t.Errorf("%s has no upgrade plan", name)
		}
		// Restarting is the one write the action catalog already has.
		restart := false
		for _, a := range e.Actions {
			if a.Action == "service.restart" {
				_, restart = actioncatalog.Lookup(a.Action)
			}
		}
		if !restart {
			t.Errorf("%s: restart does not map to the registered service.restart", name)
		}
		// skill_op probes name real read-only operations of the component.
		for _, p := range append(slices.Clone(e.Versions), e.Checks...) {
			if !strings.HasPrefix(p.ID, name+".") {
				t.Errorf("%s: probe id %q", name, p.ID)
			}
			if p.Kind == ProbeSkillOp {
				found := false
				for _, op := range skillops.Ops(name) {
					found = found || op.ID == p.Op
				}
				if !found {
					t.Errorf("%s: probe %s names unknown skill op %q", name, p.ID, p.Op)
				}
			}
		}
	}
}

// checkRules refuses the mistakes a site file could make.
func TestCheckRulesRefuses(t *testing.T) {
	t.Skip("TODO(codex)")
	for name, edit := range map[string]func(*Entry){
		"unknown class": func(e *Entry) {
			e.Commands = append(e.Commands, CommandRule{Programs: []string{"x"}, Class: "harmless"})
		},
		"program with a path": func(e *Entry) {
			e.Commands = append(e.Commands, CommandRule{Programs: []string{"/bin/x"}, Class: ClassWrite})
		},
		"relative binary probe": func(e *Entry) {
			e.Versions = append(e.Versions, Probe{ID: "nginx.rel", Kind: ProbeBinary, Path: "nginx", Args: []string{"-v"}})
		},
		"shell in probe args": func(e *Entry) {
			e.Versions = append(e.Versions, Probe{ID: "nginx.sh", Kind: ProbeBinary, Path: "/bin/sh", Args: []string{"-c", "id; whoami"}})
		},
		"unknown skill op": func(e *Entry) {
			e.Checks = append(e.Checks, Probe{ID: "nginx.op", Kind: ProbeSkillOp, Op: "nginx.drop_all"})
		},
		"probe of another prefix": func(e *Entry) {
			e.Checks = append(e.Checks, Probe{ID: "redis.x", Kind: ProbeUnitActive, UnitParam: "unit"})
		},
		"duplicate probe":       func(e *Entry) { e.Checks = append(e.Checks, e.Checks[0]) },
		"bad action id":         func(e *Entry) { e.Actions[0].Action = "Run Shell" },
		"rollback both":         func(e *Entry) { e.Actions[0].Rollback = Rollback{Action: "config.restore", Manual: "x"} },
		"rollback none":         func(e *Entry) { e.Actions[0].Rollback = Rollback{} },
		"mapping unknown probe": func(e *Entry) { e.Actions[0].Verify = []string{"nginx.nope"} },
		"plan without a role":   func(e *Entry) { e.Plans[0].Roles = nil },
		"plan unknown kind":     func(e *Entry) { e.Plans[0].Kind = "migrate" },
	} {
		t.Run(name, func(t *testing.T) {
			rules, _, err := loadBuiltin()
			if err != nil {
				t.Fatal(err)
			}
			e := rules.Components["nginx"]
			e.Commands, e.Versions, e.Checks = slices.Clone(e.Commands), slices.Clone(e.Versions), slices.Clone(e.Checks)
			e.Actions, e.Plans = slices.Clone(e.Actions), slices.Clone(e.Plans)
			edit(&e)
			rules.Components["nginx"] = e
			if err := checkRules(rules); err == nil {
				t.Fatal("accepted")
			}
		})
	}
}

// A site entry appends to the built-in lists and replaces elements by key.
func TestMergeEntries(t *testing.T) {
	t.Skip("TODO(codex)")
	_, base, err := loadBuiltin()
	if err != nil {
		t.Fatal(err)
	}
	site := []Entry{{Name: "nginx", Units: []string{"openresty.service"},
		Versions: []Probe{{ID: "nginx.binary", Kind: ProbeBinary, Path: "/opt/nginx/sbin/nginx", Args: []string{"-v"}, Pattern: `nginx/(\d+\.\d+\.\d+)`}}}}
	rules, err := mergeEntries(base, site)
	if err != nil {
		t.Fatal(err)
	}
	e := rules.Components["nginx"]
	if !slices.Contains(e.Units, "openresty.service") || !slices.Contains(e.Units, "nginx.service") {
		t.Errorf("units %v", e.Units)
	}
	for _, p := range e.Versions {
		if p.ID == "nginx.binary" && p.Path != "/opt/nginx/sbin/nginx" {
			t.Errorf("probe not replaced: %+v", p)
		}
	}
	if _, err := mergeEntries(base, []Entry{{Name: CommonEntry, Units: []string{"x.service"}}}); err == nil {
		t.Error("common entry accepted units")
	}
}
