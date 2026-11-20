package main

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestSkillsCommandChecksConfiguredDirectories(t *testing.T) {
	root := t.TempDir()
	configRoot := root
	if volume := filepath.VolumeName(root); volume != "" {
		// Config requires slash-rooted paths. Resolve them on the temp directory's drive.
		t.Chdir(root)
		configRoot = root[len(volume):]
	}
	builtin := filepath.ToSlash(filepath.Join(configRoot, "builtin"))
	user := filepath.ToSlash(filepath.Join(configRoot, "user"))
	configPath := filepath.Join(root, "application.yaml")
	configYAML := fmt.Sprintf("skills:\n  builtin_dir: %q\n  user_dirs: [%q]\n", builtin, user)
	if err := os.WriteFile(configPath, []byte(configYAML), 0o644); err != nil {
		t.Fatal(err)
	}

	dir := filepath.Join(root, "user", "alpha")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(dir, "SKILL.md")
	const skill = "---\nname: alpha\ndescription: 服务错误率升高时，确定受影响的接口和起止时间。\n---\n## 步骤\n1. 检查接口错误率\n"
	if err := os.WriteFile(file, []byte(skill), 0o644); err != nil {
		t.Fatal(err)
	}

	args := []string{"check", "--config", configPath}
	var out, errOut bytes.Buffer
	code := skillsCommand(args, &out, &errOut)
	want := fmt.Sprintf("%s（内置）：可用 0 个\n%s（用户）：可用 1 个\n", builtin, user)
	if code != 0 || out.String() != want || errOut.Len() != 0 {
		t.Fatalf("code = %d, stdout = %q, stderr = %q", code, out.String(), errOut.String())
	}

	mismatched := strings.Replace(skill, "name: alpha", "name: beta", 1)
	if err := os.WriteFile(file, []byte(mismatched), 0o644); err != nil {
		t.Fatal(err)
	}
	out.Reset()
	errOut.Reset()
	code = skillsCommand(args, &out, &errOut)
	if code != 1 || !strings.Contains(errOut.String(), "不合规") {
		t.Fatalf("code = %d, stdout = %q, stderr = %q", code, out.String(), errOut.String())
	}
}

func TestSkillsCommandRejectsInvalidArgs(t *testing.T) {
	for _, args := range [][]string{nil, {"lint"}, {"check", "extra"}} {
		var out, errOut bytes.Buffer
		code := skillsCommand(args, &out, &errOut)
		if code != 2 || out.Len() != 0 || errOut.String() != "用法：picus skills check [--config 文件]\n" {
			t.Errorf("args = %v, code = %d, stdout = %q, stderr = %q", args, code, out.String(), errOut.String())
		}
	}
}
