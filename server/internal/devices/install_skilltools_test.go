package devices

import (
	"bytes"
	"errors"
	"os/exec"
	"strings"
	"testing"
)

// planSkillTools runs install.sh's skill_tools block on its own with these switches and returns the
// variables it sets, one "NAME=value" per line.
func planSkillTools(t *testing.T, noTools, scripts, terminal string) map[string]string {
	t.Helper()
	sh, err := exec.LookPath("sh")
	if err != nil {
		t.Skip("no sh")
	}
	script := string(installScript)
	begin, end := strings.Index(script, "# BEGIN skill_tools"), strings.Index(script, "# END skill_tools")
	if begin < 0 || end < begin {
		t.Fatal("install.sh has no skill_tools block")
	}
	program := "set -eu\n" + script[begin:end] + `
NO_SKILL_TOOLS=$1
ALLOW_SKILL_SCRIPTS=$2
ALLOW_TERMINAL=$3
EXEC_ARGS=""
CAPS="CAP_SYS_PTRACE CAP_DAC_READ_SEARCH"
CAPS_COMMENT=""
plan_skill_tools
printf 'EXEC_ARGS=%s\nCAPS=%s\nNOTE=%s\nCAPS_COMMENT=%s\n' "$EXEC_ARGS" "$CAPS" "$SKILL_TOOLS_NOTE" "$CAPS_COMMENT"
`
	out, err := exec.Command(sh, "-c", program, "plan", noTools, scripts, terminal).CombinedOutput()
	if err != nil {
		t.Fatalf("plan_skill_tools: %v\n%s", err, out)
	}
	vars := map[string]string{}
	for _, line := range strings.Split(strings.TrimSuffix(string(out), "\n"), "\n") {
		if name, value, ok := strings.Cut(line, "="); ok {
			vars[name] = value
		}
	}
	return vars
}

const skillScriptCaps = "CAP_SYS_PTRACE CAP_DAC_READ_SEARCH CAP_SETUID CAP_SETGID CAP_KILL"
const skillScriptComment = "# Skill script tools: CAP_SETUID and CAP_SETGID start scripts as nobody, CAP_KILL ends the process group at timeout."

// Builtin scripts can run by default, with the same isolation as explicitly enabled custom scripts.
func TestInstallSkillToolsByDefault(t *testing.T) {
	const base = "CAP_SYS_PTRACE CAP_DAC_READ_SEARCH"
	for _, tt := range []struct {
		name, noTools, scripts, terminal string
		args, caps, comment, note        string
	}{
		{"default", "", "", "", "", skillScriptCaps, skillScriptComment, "内置脚本默认放行，自定义脚本未授权"},
		{"turned off", "1", "", "", " --no-skill-tools", base, "", "已关闭"},
		{"scripts allowed", "", "1", "", " --allow-skill-scripts", skillScriptCaps, skillScriptComment, "自定义脚本已授权"},
		{"default beside the terminal", "", "", "1", "", base, "", "内置脚本默认放行，自定义脚本未授权"},
		{"scripts beside the terminal", "", "1", "1", " --allow-skill-scripts", base, "", "自定义脚本已授权"},
	} {
		got := planSkillTools(t, tt.noTools, tt.scripts, tt.terminal)
		if got["EXEC_ARGS"] != tt.args || got["CAPS"] != tt.caps || got["CAPS_COMMENT"] != tt.comment || !strings.Contains(got["NOTE"], tt.note) {
			t.Errorf("%s: %q", tt.name, got)
		}
		if tt.noTools == "" && !strings.Contains(got["NOTE"], "--no-skill-tools") {
			t.Errorf("%s: the note does not say how to turn them off: %s", tt.name, got["NOTE"])
		}
	}
}

// The removed switch, and scripts without skill tools, stop the installer before it changes anything.
func TestInstallRefusesRemovedSkillToolsFlag(t *testing.T) {
	sh, err := exec.LookPath("sh")
	if err != nil {
		t.Skip("no sh")
	}
	for _, tt := range []struct {
		args []string
		want string
	}{
		{[]string{"--allow-skill-tools"}, "已默认开启，如需关闭用 --no-skill-tools"},
		{[]string{"--allow-skill-tools", "--allow-skill-scripts"}, "已默认开启，如需关闭用 --no-skill-tools"},
		{[]string{"--no-skill-tools", "--allow-skill-scripts"}, "不能与 --no-skill-tools 一起使用"},
	} {
		cmd := exec.Command(sh, append([]string{"-s", "--", "--server", "https://picus.example.com"}, tt.args...)...)
		cmd.Stdin = bytes.NewReader(installScript)
		var stderr bytes.Buffer
		cmd.Stderr = &stderr
		err := cmd.Run()
		var exit *exec.ExitError
		if !errors.As(err, &exit) || exit.ExitCode() != 2 || !strings.Contains(stderr.String(), tt.want) {
			t.Errorf("%v: %v %q", tt.args, err, stderr.String())
		}
	}
}
