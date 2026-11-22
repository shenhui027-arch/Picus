package main

import (
	"errors"
	"flag"
	"fmt"
	"strings"
	"testing"

	"picus/internal/edge"
)

func TestExitCode(t *testing.T) {
	for _, tt := range []struct {
		name string
		err  error
		want int
	}{
		{"success", nil, 0},
		{"revoked", edge.ErrRevoked, 3},
		{"wrapped revoked", fmt.Errorf("x: %w", edge.ErrRevoked), 3},
		{"other error", errors.New("x"), 1},
	} {
		t.Run(tt.name, func(t *testing.T) {
			if got := exitCode(tt.err); got != tt.want {
				t.Errorf("exitCode(%v) = %d, want %d", tt.err, got, tt.want)
			}
		})
	}
}

// Skill tools are on without a flag; --no-skill-tools turns them off; scripts need their own flag and
// cannot come without skill tools.
func TestSkillToolFlags(t *testing.T) {
	t.Setenv("PICUS_EDGE_NO_SKILL_TOOLS", "")
	for _, tt := range []struct {
		args       []string
		scriptsEnv string
		enabled    bool
		scripts    bool
		fails      bool
	}{
		{nil, "", true, false, false},
		{nil, "false", true, false, false},
		{nil, "true", true, true, false},
		{[]string{"--no-skill-tools"}, "", false, false, false},
		{[]string{"--allow-skill-scripts"}, "", true, true, false},
		{[]string{"--no-skill-tools", "--allow-skill-scripts"}, "", false, false, true},
	} {
		t.Setenv("PICUS_EDGE_ALLOW_SKILL_SCRIPTS", tt.scriptsEnv)
		fs := flag.NewFlagSet("run", flag.ContinueOnError)
		flags := addSkillToolFlags(fs)
		if err := fs.Parse(tt.args); err != nil {
			t.Fatal(err)
		}
		cfg, err := flags.config()
		if (err != nil) != tt.fails || cfg.Enabled != tt.enabled || cfg.Scripts != tt.scripts {
			t.Errorf("%v with PICUS_EDGE_ALLOW_SKILL_SCRIPTS=%q: %+v %v", tt.args, tt.scriptsEnv, cfg, err)
		}
	}

	for _, args := range [][]string{{"--allow-skill-tools"}, {"--server", "x", "-allow-skill-tools=true"}} {
		if got := removedFlag(args); !strings.Contains(got, "--no-skill-tools") {
			t.Errorf("%v: %q", args, got)
		}
	}
	if got := removedFlag([]string{"--no-skill-tools", "--", "--allow-skill-tools"}); got != "" {
		t.Errorf("after --: %q", got)
	}
}
