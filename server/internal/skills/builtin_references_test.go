package skills

import (
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"picus/internal/agent"
	"picus/internal/agenttools"
	"picus/internal/auth"
)

func TestBuiltinSkillReferences(t *testing.T) {
	dir := Dir{Path: shippedDir, Source: SourceBuiltin}
	built, err := scan([]Dir{dir}, Checker{})
	if err != nil || len(built.problems) != 0 || len(built.skills) == 0 {
		t.Fatalf("scan built-in skills: %v; %v", err, built.problems)
	}
	skillDefs, _, err := built.Tools(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	tools := append(agenttools.Builtin(nil, nil, nil), skillDefs...)
	tools = append(tools, agenttools.DiskUsage(nil), agenttools.TCPInfo(nil))
	// Prefix also includes the tools contributed by the engine, such as read_result.
	_, specs := agent.NewMemory(nil).Prefix(&agent.Request{Tools: tools, User: auth.User{Role: "viewer"}})
	platform := make(map[string]bool, len(specs))
	for _, spec := range specs {
		platform[spec.Name] = true
	}

	opID := regexp.MustCompile(`^[a-z][a-z0-9-]*\.[a-z][a-z0-9_]+$`)
	toolName := regexp.MustCompile(`^(?:(?:get|query|search|list|log|load|read|run)_[a-z0-9_]+|[a-z][a-z0-9_]*_(?:sql|get|command|request|admin|four_letter|read))$`)
	// These inline identifiers resemble operation IDs or tool names.
	nonReferences := map[string]bool{
		"labels.container": true, "binding.container": true, "binding.process": true,
		"version.number": true, "version.distribution": true, "vm.overcommit_memory": true,
		"log_min_duration_statement": true, "read_ilm": true, "read_slm": true,
	}
	for name, skill := range built.skills {
		t.Run(name, func(t *testing.T) {
			operations, own := map[string]bool{}, map[string]bool{}
			for _, tool := range catalogTools(skill, true) {
				own[tool.nameForCall()] = true
				if tool.Op != nil {
					operations[tool.Component+"."+tool.Name] = true
				}
			}
			for _, tool := range skill.Meta.Tools() {
				if !platform[tool] {
					t.Errorf("metadata.picus-tools: unknown platform tool %q", tool)
				}
			}
			checkBody := func(file, body string) {
				for i, line := range strings.Split(body, "\n") {
					for _, span := range skillCodeSpans(line) {
						code := strings.TrimSpace(line[span[1]:span[2]])
						if nonReferences[code] {
							continue
						}
						if opID.MatchString(code) && !operations[code] {
							t.Errorf("%s body line %d: unknown operation %q for declared compatibility", file, i+1, code)
						}
						tool, _, _ := strings.Cut(code, "(")
						if toolName.MatchString(tool) && !platform[tool] && !own[tool] {
							t.Errorf("%s body line %d: unknown tool %q", file, i+1, tool)
						}
					}
				}
			}
			checkBody(skillFile, skill.Body)
			for _, file := range skill.Files {
				if filepath.Ext(file) != ".md" {
					continue
				}
				data, err := readAttachment(skill.path, file, maxReadBytes)
				if err != nil {
					t.Fatalf("read %s: %v", file, err)
				}
				checkBody(file, string(data))
			}
		})
	}
}
