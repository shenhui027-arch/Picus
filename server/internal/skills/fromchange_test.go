package skills

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"picus/internal/auth"
)

func TestMetaChangeRevision(t *testing.T) {
	t.Skip("TODO(codex)")
	for value, want := range map[string]int64{"": 0, "42": 42, "0": 0, "-3": 0, "x": 0, "4.2": 0, " 42": 0} {
		meta := Meta{Metadata: map[string]string{metaChangeRevision: value}}
		if value == "" {
			meta.Metadata = nil
		}
		if got := meta.ChangeRevision(); got != want {
			t.Errorf("%q = %d, want %d", value, got, want)
		}
	}
}

// changePackage is a minimal package as changeskill.Render produces it.
func changePackage(name, revision string) map[string][]byte {
	return map[string][]byte{
		"SKILL.md": []byte("---\nname: " + name + "\ndescription: 按金丝雀顺序重启服务并验证；改完配置需要生效时使用。\nmetadata:\n  category: 变更\n  " +
			metaChangeRevision + ": \"" + revision + "\"\n---\n\n## 步骤\n\n见 [change.yaml](change.yaml)。\n"),
		"change.yaml": []byte("version: 1\n"),
	}
}

func TestCheckPackage(t *testing.T) {
	t.Skip("TODO(codex)")
	if findings := (&Module{}).CheckPackage("svc-restart", changePackage("svc-restart", "1")); hasErrors(findings) {
		t.Errorf("valid package: %+v", findings)
	}
	if findings := (&Module{}).CheckPackage("svc-restart", changePackage("other-name", "1")); !hasErrors(findings) {
		t.Error("name unlike the directory accepted")
	}
	if findings := (&Module{}).CheckPackage("svc-restart", map[string][]byte{"change.yaml": nil}); !hasErrors(findings) {
		t.Error("missing SKILL.md accepted")
	}
}

func TestInstallFromChange(t *testing.T) {
	t.Skip("TODO(codex)")
	setup(t)
	ctx := context.Background()
	admin := auth.User{Username: "admin", Role: "admin"}
	if err := testModule.InstallFromChange(ctx, admin, "svc-restart", changePackage("svc-restart", "1")); err != nil {
		t.Fatal(err)
	}
	if got := listed(t)["svc-restart"]; got.ChangeRevision != 1 || got.Source != SourceUser {
		t.Fatalf("installed: %+v", got)
	}
	// A later revision of the same change skill replaces it.
	if err := testModule.InstallFromChange(ctx, admin, "svc-restart", changePackage("svc-restart", "2")); err != nil {
		t.Fatal(err)
	}
	if got := listed(t)["svc-restart"]; got.ChangeRevision != 2 {
		t.Fatalf("replaced: %+v", got)
	}
	if audit := audited(t); !strings.Contains(audit, "skills.install_from_change skill:svc-restart") {
		t.Errorf("audit %q", audit)
	}
	// A skill of that name not from a change is never replaced.
	do[Skill](t, 201, "admin", "POST", "/api/v1/skills", sample("hand-made"))
	if err := testModule.InstallFromChange(ctx, admin, "hand-made", changePackage("hand-made", "3")); !errors.Is(err, ErrNotFromChange) {
		t.Errorf("hand-made skill: %v", err)
	}
	// Nor a built-in one.
	if err := os.MkdirAll(filepath.Join(testBuiltin, "built-in-one"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(testBuiltin, "built-in-one", "SKILL.md"), changePackage("built-in-one", "")["SKILL.md"], 0o644); err != nil {
		t.Fatal(err)
	}
	reload(t)
	if err := testModule.InstallFromChange(ctx, admin, "built-in-one", changePackage("built-in-one", "4")); !errors.Is(err, ErrNotFromChange) {
		t.Errorf("built-in skill: %v", err)
	}
	// A change skill carries no tools and no scripts.
	for file, content := range map[string]string{"tools.yaml": "tools: []\n", "scripts/check.sh": "#!/bin/sh\nid\n"} {
		pkg := changePackage("with-extra", "5")
		pkg[file] = []byte(content)
		if err := testModule.InstallFromChange(ctx, admin, "with-extra", pkg); err == nil {
			t.Errorf("%s accepted", file)
		}
	}
	if _, ok := listed(t)["with-extra"]; ok {
		t.Error("a refused package was installed")
	}
}
