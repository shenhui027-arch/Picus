package redact

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"unicode/utf16"

	"picus/internal/catalog"
)

func TestTryRedactionExplainsCandidateRules(t *testing.T) {
	before := Default()
	root := writeSite(t, map[string]string{"x.yaml": `
- name: employee
  pattern: 'emp-([0-9]+)'
- name: overlapping
  pattern: 'password=(?P<s>abc)'
`})
	value, err := tryRedaction(root, []byte(`{"text":"中😀 password=abc emp-1234"}`))
	if err != nil {
		t.Fatal(err)
	}
	got := value.(tryResult)
	if got.Output != "中😀 password=[REDACTED] emp-[REDACTED]" || got.Count != 2 ||
		!slices.Equal(got.Hits, []tryHit{{RuleKeyValue, 1}, {"employee", 1}, {"overlapping", 1}}) ||
		!slices.Equal(got.Spans, []trySpan{{13, 16, RuleKeyValue}, {13, 16, "overlapping"}, {21, 25, "employee"}}) {
		t.Fatalf("unexpected redaction preview: %+v", got)
	}

	text := `{"credentials":{"note":"中😀"},"password":"abc"}`
	input, err := json.Marshal(map[string]string{"text": text})
	if err != nil {
		t.Fatal(err)
	}
	value, err = tryRedaction(root, input)
	if err != nil {
		t.Fatal(err)
	}
	got = value.(tryResult)
	units := utf16.Encode([]rune(text))
	if got.Output != `{"credentials":"[REDACTED]","password":"[REDACTED]"}` || got.Count != 2 ||
		!slices.Equal(got.Hits, []tryHit{{RuleKeyValue, 2}}) || len(got.Spans) != 2 {
		t.Fatalf("unexpected container preview: %+v", got)
	}
	for i, want := range []string{`{"note":"中😀"}`, "abc"} {
		sp := got.Spans[i]
		if marked := string(utf16.Decode(units[sp.Start:sp.End])); marked != want || sp.Rule != RuleKeyValue {
			t.Errorf("span %d marked %q, want %q (%+v)", i, marked, want, sp)
		}
	}
	disabled := writeSite(t, map[string]string{"x.yaml": "disable: [key_value]\n"})
	value, err = tryRedaction(disabled, input)
	if err != nil {
		t.Fatal(err)
	}
	got = value.(tryResult)
	if got.Output != text || got.Count != 0 || len(got.Hits) != 0 || len(got.Spans) != 0 {
		t.Fatalf("key_value is disabled: %+v", got)
	}
	if Default() != before {
		t.Fatal("try changed the default redactor")
	}
}

func TestTryRedactionInputLimit(t *testing.T) {
	root := t.TempDir()
	value, err := tryRedaction(root, []byte(`{"text":""}`))
	if err != nil {
		t.Fatal(err)
	}
	got := value.(tryResult)
	if got.Output != "" || got.Count != 0 || got.Hits == nil || got.Spans == nil || len(got.Hits)+len(got.Spans) != 0 {
		t.Fatalf("empty input: %+v", got)
	}
	input, err := json.Marshal(map[string]string{"text": strings.Repeat("中", (64<<10)/3+1)})
	if err != nil {
		t.Fatal(err)
	}
	_, err = tryRedaction(root, input)
	var invalid *catalog.TryInputError
	if !errors.As(err, &invalid) {
		t.Fatalf("over-limit input: %v", err)
	}
}

func writeSite(t *testing.T, files map[string]string) string {
	t.Helper()
	root := t.TempDir()
	dir := filepath.Join(root, siteDir)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	for name, body := range files {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return root
}

func activateSite(t *testing.T, root string) error {
	t.Helper()
	activate, err := buildSite(root)
	if err != nil {
		return err
	}
	activate()
	t.Cleanup(func() { SetDefault(nil) })
	return nil
}

// Without a site directory the built-in rules are all on.
func TestSiteMissingKeepsBuiltinRules(t *testing.T) {
	if err := activateSite(t, t.TempDir()); err != nil {
		t.Fatal(err)
	}
	if got, _ := String("password=x https://u:p@h/"); got != "password=[REDACTED] https://u:[REDACTED]@h/" {
		t.Fatalf("%q", got)
	}
}

// Patterns are added in file order, a later one of the same name taking the earlier's place; the
// samples are checked with the redactor built; built-in rules can be turned off one by one or all.
func TestSitePatternsAndSettings(t *testing.T) {
	files := map[string]string{
		"10-ids.yaml": `
name: employee-id
pattern: 'emp-(\d{4})'
`,
		"20-override.yaml": `
- name: ticket
  pattern: 'TCK-[A-Z]{3}'
  samples:
    - {input: "TCK-ABC", expect: "[REDACTED]"}
- name: employee-id
  pattern: 'emp-(\d{6})'
  samples:
    - {input: "emp-123456 emp-1234", expect: "emp-[REDACTED] emp-1234"}
`,
	}
	if err := activateSite(t, writeSite(t, files)); err != nil {
		t.Fatal(err)
	}
	if got, want := Default().Rules(), append(BuiltinRules(), "employee-id", "ticket"); !slices.Equal(got, want) {
		t.Fatalf("rules: got %q, want %q", got, want)
	}

	files["30-off.yaml"] = `
- disable: [url_password]
- disable: [url_password, jwt]
`
	root := writeSite(t, files)
	if err := activateSite(t, root); err != nil {
		t.Fatal(err)
	}
	got, n := String("emp-123456 TCK-XYZ https://u:p@h/ password=x")
	if got != "emp-[REDACTED] [REDACTED] https://u:p@h/ password=[REDACTED]" || n != 3 {
		t.Fatalf("%q %d", got, n)
	}
	if got, want := Default().Rules(), []string{RuleKeyValue, RuleBearer, RulePrivateKey, RuleCloudKey, "employee-id", "ticket"}; !slices.Equal(got, want) {
		t.Fatalf("rules with some off: got %q, want %q", got, want)
	}

	root = writeSite(t, map[string]string{
		"10-off.yaml": "builtin: false\n",
		"20-own.yaml": "name: emp\npattern: 'emp-(\\d{6})'\nsamples:\n  - {input: 'emp-123456 password=x', expect: 'emp-[REDACTED] password=x'}\n",
	})
	if err := activateSite(t, root); err != nil {
		t.Fatal(err)
	}
	if got, want := Default().Rules(), []string{"emp"}; !slices.Equal(got, want) {
		t.Fatalf("builtin off rules: got %q, want %q", got, want)
	}
	if got, _ := String("password=x emp-123456"); got != "password=x emp-[REDACTED]" {
		t.Fatalf("builtin off: %q", got)
	}
	// The last file that sets builtin decides.
	root = writeSite(t, map[string]string{"10-off.yaml": "builtin: false\n", "20-on.yaml": "builtin: true\n"})
	if err := activateSite(t, root); err != nil {
		t.Fatal(err)
	}
	if got, _ := String("password=x"); got != "password=[REDACTED]" {
		t.Fatalf("builtin back on: %q", got)
	}
}

// Every problem is reported with its file and field path, and nothing is activated.
func TestSiteErrorsNameFileAndField(t *testing.T) {
	root := writeSite(t, map[string]string{
		"a.yaml": `
- name: bad
  pattern: '('
- disable: [nope]
- name: jwt
  pattern: 'x'
- name: both
  pattern: 'y'
  builtin: false
- {}
- name: blank
  pattern: ' '
`,
		"b.yaml": `
name: wrong-sample
pattern: 'emp-(\d{6})'
samples:
  - {input: "emp-123456", expect: "emp-123456"}
  - {expect: "x"}
`,
	})
	_, err := buildSite(root)
	if err == nil {
		t.Fatal("accepted")
	}
	for _, want := range []string{
		"a.yaml:$[0].pattern", "a.yaml:$[1].disable[0]", `"nope"`, "a.yaml:$[2].name", "a.yaml:$[3] ", "a.yaml:$[4] ", "a.yaml:$[5].pattern",
	} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("missing %q in %v", want, err)
		}
	}
	// An unknown field stops the file from loading, naming it.
	root = writeSite(t, map[string]string{"c.yaml": "name: typo\npatern: x\n"})
	if _, err := buildSite(root); err == nil || !strings.Contains(err.Error(), "c.yaml:$ ") || !strings.Contains(err.Error(), "patern") {
		t.Fatalf("unknown field: %v", err)
	}
	// Once the files parse and the entries are valid, a sample that does not hold is named.
	root = writeSite(t, map[string]string{"b.yaml": "name: wrong-sample\npattern: 'emp-(\\d{6})'\nsamples:\n  - {input: emp-123456, expect: emp-123456}\n"})
	if _, err := buildSite(root); err == nil || !strings.Contains(err.Error(), "b.yaml:$.samples[0].expect") || !strings.Contains(err.Error(), "emp-[REDACTED]") {
		t.Fatalf("sample: %v", err)
	}
	root = writeSite(t, map[string]string{"b.yaml": "name: s\npattern: 'x'\nsamples:\n  - {expect: x}\n"})
	if _, err := buildSite(root); err == nil || !strings.Contains(err.Error(), "b.yaml:$.samples[0].input") {
		t.Fatalf("empty input: %v", err)
	}
	if Default() != builtinOnly {
		t.Fatal("a failed build changed the default")
	}
}
