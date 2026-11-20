package skills

import (
	"path/filepath"
	"slices"
	"testing"
)

func TestCheckCountsEffectiveSkillsByDirectory(t *testing.T) {
	builtin := t.TempDir() + string(filepath.Separator)
	user := t.TempDir()
	missing := filepath.Join(t.TempDir(), "missing")
	dirs := []Dir{
		{Path: builtin, Source: SourceBuiltin},
		{Path: user, Source: SourceUser},
		{Path: missing, Source: SourceUser},
	}
	put(t, builtin, "alpha/SKILL.md", skillMD("alpha"))
	put(t, user, "beta/SKILL.md", skillMD("beta"))

	check := func(builtinCount, userCount int) {
		t.Helper()
		report, err := Check(dirs)
		if err != nil {
			t.Fatal(err)
		}
		want := []DirReport{
			{Path: builtin, Source: SourceBuiltin, Loaded: builtinCount},
			{Path: user, Source: SourceUser, Loaded: userCount},
			{Path: missing, Source: SourceUser, Loaded: 0},
		}
		if !slices.Equal(report.Dirs, want) || len(report.Problems) != 0 {
			t.Fatalf("Check() = %+v, want dirs %+v and no problems", report, want)
		}
	}
	check(1, 1)
	put(t, user, "alpha/SKILL.md", skillMD("alpha"))
	check(0, 2)
}
