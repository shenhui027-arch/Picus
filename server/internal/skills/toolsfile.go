package skills

import (
	"bytes"
	"fmt"
	"io"
	"maps"
	"os"
	"slices"
	"strings"
	"unicode/utf8"

	"gopkg.in/yaml.v3"

	"picus/internal/skilltool"
)

const maxToolsFileBytes = 64 << 10

// declaredTool is one tool of a skill in effect.
type declaredTool struct {
	skilltool.Tool
	hash            string // skilltool.Tool.Hash over the declaration and the script's bytes
	script          []byte // the script of a script tool, nil otherwise
	lint            []skilltool.LintFinding
	versions        string
	retryDiagnostic string
	callName        string
	builtin         bool // the tool resolved for this run came from the shipped skill
}

func (t declaredTool) nameForCall() string {
	if t.callName != "" {
		return t.callName
	}
	return t.Name
}

// toolsOf reads and checks tools.yaml using the skill's sorted list of attachments and its
// reader. It returns the tools in declaration order and the findings, if any.
func toolsOf(files []string, read func(file string) ([]byte, error)) ([]declaredTool, []Finding) {
	if read == nil {
		read = func(string) ([]byte, error) { return nil, os.ErrNotExist }
	}

	var findings []Finding
	var manifest skilltool.Manifest
	invalidTools := make(map[string]bool)
	if _, exists := slices.BinarySearch(files, skilltool.File); exists {
		data, err := read(skilltool.File)
		var reason string
		switch {
		case err != nil:
			reason = "could not read the file"
		case len(data) > maxToolsFileBytes:
			reason = fmt.Sprintf("file exceeds %d KB", maxToolsFileBytes>>10)
		case !utf8.Valid(data):
			reason = "file must be UTF-8 text"
		default:
			decoder := yaml.NewDecoder(bytes.NewReader(data))
			decoder.KnownFields(true)
			if err := decoder.Decode(&manifest); err != nil {
				reason = "could not decode the YAML declaration"
			} else if err := decoder.Decode(new(yaml.Node)); err != io.EOF {
				reason = "expected exactly one YAML document"
			}
		}
		if reason != "" {
			findings = append(findings, finding("tools-invalid", skilltool.File, "", 0, reason))
			manifest = skilltool.Manifest{}
		} else {
			for _, problem := range skilltool.Check(manifest) {
				rule := "tools-invalid"
				if strings.HasPrefix(problem.Field, "params.") || strings.Contains(problem.Field, "args") {
					rule = "tool-param"
				}
				field := problem.Field
				if problem.Tool != "" {
					field = problem.Tool + "." + field
				}
				message := field + ": " + problem.Reason
				if problem.Tool != "" {
					field = "tools." + field
				}
				invalidTools[problem.Tool] = true
				findings = append(findings, finding(rule, skilltool.File, field, 0, message))
			}
		}
	}

	var tools []declaredTool
	referenced := make(map[string]bool)
	for i, spec := range manifest.Tools {
		t := declaredTool{Tool: spec}
		name := spec.Name
		if index := fmt.Sprintf("#%d", i); invalidTools[index] {
			name = index
		}
		if spec.Script != nil {
			file := spec.Script.File
			referenced[file] = true
			_, exists := slices.BinarySearch(files, file)
			var err error
			if exists {
				t.script, err = read(file)
			}
			if !exists || err != nil || len(t.script) > skilltool.MaxScriptBytes ||
				!utf8.Valid(t.script) || bytes.IndexByte(t.script, 0) >= 0 {
				findings = append(findings, finding("tool-script-missing", skilltool.File, "tools."+name+".script.file", 0, file))
				continue
			}
		}
		if !invalidTools[""] && !invalidTools[name] {
			if spec.Script != nil {
				t.lint = skilltool.LintScript(t.script)
				if len(t.lint) > 0 {
					first := t.lint[0]
					findings = append(findings, finding("tool-script-unsafe", spec.Script.File, "", first.Line, name, first.Rule))
				}
			} else if violation := skilltool.CheckReadOnly(spec); violation != nil {
				findings = append(findings, finding("tool-not-readonly", skilltool.File,
					"tools."+name+"."+violation.Field, 0, name+": "+violation.Reason))
			}
		}
		t.hash = spec.Hash(t.script)
		tools = append(tools, t)
	}
	for _, file := range files {
		if strings.HasPrefix(file, "scripts/") && file != "scripts/" && !referenced[file] {
			findings = append(findings, finding("scripts-unreferenced", file, "", 0, file))
			break
		}
	}
	if hasErrors(findings) {
		return nil, findings
	}
	return tools, findings
}

// toolContent renders the declaration and script exactly as a reviewer sees them.
func toolContent(t declaredTool) string {
	switch t.Kind() {
	case skilltool.KindCommand:
		lines := []string{strings.Join(t.Command.Programs, " | ")}
		return strings.Join(append(lines, t.Command.Args...), "\n")
	case skilltool.KindScript:
		lines := []string{t.Script.Interpreter + " " + t.Script.File}
		return strings.Join(append(lines, t.Script.Args...), "\n") + "\n\n" + string(t.script)
	case skilltool.KindBuiltin:
		lines := []string{t.Builtin.Name}
		for _, key := range slices.Sorted(maps.Keys(t.Builtin.Args)) {
			lines = append(lines, key+"="+t.Builtin.Args[key])
		}
		return strings.Join(lines, "\n")
	}
	return ""
}
