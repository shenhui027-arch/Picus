package changeskill

import (
	"maps"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"picus/internal/skills"
)

func provenance() Provenance {
	return Provenance{RevisionID: 42, Revision: 1, SourceChangeID: 7, SourceOutcome: "success",
		SourceClosedAt: time.Date(2026, 11, 20, 11, 0, 0, 0, time.UTC), Model: "test-model",
		Steps: map[string][]int64{"s1": {4}, "s2": {3}, "s3": {10}, "s4": {11}}, Gaps: map[string]int{"hook_unavailable": 1}}
}

func TestDigest(t *testing.T) {
	t.Skip("TODO(codex)")
	a := map[string][]byte{"SKILL.md": []byte("a"), "change.yaml": []byte("b")}
	b := map[string][]byte{"change.yaml": []byte("b"), "SKILL.md": []byte("a")}
	if Digest(a) != Digest(b) || !regexp.MustCompile(`^sha256:[0-9a-f]{64}$`).MatchString(Digest(a)) {
		t.Fatalf("digest %q vs %q", Digest(a), Digest(b))
	}
	for name, other := range map[string]map[string][]byte{
		"one byte":       {"SKILL.md": []byte("A"), "change.yaml": []byte("b")},
		"file added":     {"SKILL.md": []byte("a"), "change.yaml": []byte("b"), "params.yaml": nil},
		"file removed":   {"SKILL.md": []byte("a")},
		"file renamed":   {"SKILL.md": []byte("a"), "change.yml": []byte("b")},
		"bytes moved":    {"SKILL.md": []byte("ab"), "change.yaml": []byte("")},
		"path into body": {"SKILL.md": []byte("a\x00change.yaml\x001\x00b")},
	} {
		if Digest(other) == Digest(a) {
			t.Errorf("%s: same digest", name)
		}
	}
}

func TestRender(t *testing.T) {
	t.Skip("TODO(codex)")
	plan := ValidatePlan(validateInput(t, restartPlan())).Plan
	files, err := Render(plan, provenance())
	if err != nil {
		t.Fatal(err)
	}
	if got := slices.Sorted(maps.Keys(files)); !slices.Equal(got, []string{FileSkill, FileChange, FileParams, FileProvenance}) {
		t.Fatalf("files %v", got)
	}
	// Deterministic: rendering again gives the same digest.
	again, _ := Render(plan, provenance())
	if Digest(files) != Digest(again) {
		t.Error("render is not deterministic")
	}
	// The package passes the shared skill checker.
	others := []string{FileChange, FileParams, FileProvenance}
	pkg, findings := skills.Checker{}.Check(plan.Name, files[FileSkill], others, func(name string) ([]byte, error) { return files[name], nil })
	for _, f := range findings {
		if f.Level == skills.LevelError {
			t.Errorf("checker: %+v", f)
		}
	}
	if pkg.Meta.Name != plan.Name || pkg.Meta.Metadata[MetaChangeRevision] != "42" || pkg.Meta.Metadata[MetaChangeSource] != "change:7" ||
		pkg.Meta.Metadata["category"] != MetaCategory {
		t.Errorf("meta %+v", pkg.Meta)
	}
	if len(pkg.Tools) != 0 {
		t.Errorf("a change skill has no tools: %+v", pkg.Tools)
	}
	// The plan's actions are in change.yaml; no command, script or device name anywhere.
	if !strings.Contains(string(files[FileChange]), "service.restart") {
		t.Error("change.yaml misses the action")
	}
	for name, data := range files {
		for _, leak := range []string{"systemctl", "#!/", "web-alpha"} {
			if strings.Contains(string(data), leak) {
				t.Errorf("%s contains %q", name, leak)
			}
		}
	}
}

// Any change of the plan changes the digest; the digest is what the reviewer approves.
func TestRenderDigestFollowsPlan(t *testing.T) {
	t.Skip("TODO(codex)")
	base := ValidatePlan(validateInput(t, restartPlan())).Plan
	files, _ := Render(base, provenance())
	for name, edit := range map[string]func(*Plan){
		"param value": func(p *Plan) { p.Params[0].Values = []string{"nginx-a.service"} },
		"step order":  func(p *Plan) { p.Steps[0], p.Steps[1] = p.Steps[1], p.Steps[0] },
		"rollback":    func(p *Plan) { p.Rollback[0].Manual = "另一种处置" },
		"description": func(p *Plan) { p.Description += "。" },
	} {
		plan := ValidatePlan(validateInput(t, restartPlan())).Plan
		edit(&plan)
		other, _ := Render(plan, provenance())
		if Digest(other) == Digest(files) {
			t.Errorf("%s: digest unchanged", name)
		}
	}
	prov := provenance()
	prov.RevisionID = 43
	other, _ := Render(base, prov)
	if Digest(other) == Digest(files) {
		t.Error("revision id is not part of the content")
	}
}

func TestRenderRefusesBadName(t *testing.T) {
	t.Skip("TODO(codex)")
	plan := restartPlan()
	plan.Name = "../etc"
	if _, err := Render(plan, provenance()); err == nil {
		t.Fatal("rendered a path-like name")
	}
}
