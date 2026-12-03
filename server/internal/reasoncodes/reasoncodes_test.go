package reasoncodes

import (
	"bytes"
	"encoding/json"
	"flag"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"picus/internal/actions"
	"picus/internal/agenttools"
	"picus/internal/alertrules"
	"picus/internal/changerun"
	"picus/internal/changes"
	"picus/internal/incidents"
	"picus/internal/investigate"
	"picus/internal/skills"
	"picus/internal/telemetry"

	// Modules that register lines of their own on the incident timeline.
	_ "picus/internal/hostsec"
	_ "picus/internal/inspections"
	_ "picus/internal/restarts"
)

var update = flag.Bool("update", false, "rewrite web/src/locales/reason-codes.json")

// snapshotPath is the generated file, from this package's directory.
var snapshotPath = filepath.Join("..", "..", "..", "web", "src", "locales", "reason-codes.json")

const generatedNote = "生成文件，勿手改：由 server/internal/reasoncodes 的测试生成，go test ./internal/reasoncodes -update 刷新。键是 locale 命名空间与键前缀，值是该前缀下要有文案的原因码。"

// codes is namespace -> key prefix -> codes: each code needs a text at "<prefix>.<code>" (or its
// plural forms) in web/src/locales/<language>/<namespace>.json.
func codes() map[string]map[string][]string {
	report := investigate.ReasonCodes()
	services, _, warnings := telemetry.ReasonCodes() // components' reasons are not shown on a page
	var capabilities []string
	for _, code := range telemetry.CapabilityCodes() {
		capabilities = append(capabilities, strings.TrimPrefix(code, "telemetry.")) // worded as telemetry's errors
	}
	return map[string]map[string][]string{
		"actions": {"failure": actions.ActionOpReasonCodes()},
		"errors": {
			"alertrules": alertrules.ErrorCodes(),
			"change":     changes.ErrorCodes(),
			"change_run": changerun.ErrorCodes(),
			"connection": telemetry.ConnectionCauses(),
		},
		"changeRuns": {"reasons": changerun.ReasonCodes()},
		"incidents": {
			"group.reason":         incidents.ReasonCodes(),
			"detail.timeline.code": incidents.TimelineCodes(),
		},
		"investigate": {
			"rca.reason":          agenttools.RCAReasonCodes(),
			"reason.skipped":      report[investigate.StatusSkipped],
			"reason.failed":       report[investigate.StatusFailed],
			"reason.inconclusive": report[investigate.StatusInconclusive],
			"systemGaps":          investigate.GapCodes(),
			"draftProblems":       investigate.DraftProblemCodes(),
			"related.reasonCode":  investigate.JudgmentReasonCodes(),
		},
		"telemetry": {
			"apm.warnings":      telemetry.APMWarningCodes(),
			"services.reasons":  services,
			"services.warnings": warnings,
			"errors":            capabilities,
			"meaning":           telemetry.MeaningKeys(),
		},
		"topology":  {"reason": {"traffic_unknown"}},
		"workflows": {"skillGap": skills.WorkflowGapCodes()},
	}
}

func render(all map[string]map[string][]string) []byte {
	sorted := map[string]any{"$comment": generatedNote}
	for namespace, prefixes := range all {
		byPrefix := map[string][]string{}
		for prefix, list := range prefixes {
			list = slices.Clone(list)
			slices.Sort(list)
			byPrefix[prefix] = slices.Compact(list)
		}
		sorted[namespace] = byPrefix
	}
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	_ = enc.Encode(sorted) // maps encode with sorted keys
	return b.Bytes()
}

func TestSnapshotMatchesServerCodes(t *testing.T) {
	want := render(codes())
	if *update {
		if err := os.WriteFile(snapshotPath, want, 0o644); err != nil {
			t.Fatal(err)
		}
		return
	}
	got, err := os.ReadFile(snapshotPath)
	if err != nil {
		t.Fatalf("read %s: %v (run go test ./internal/reasoncodes -update)", snapshotPath, err)
	}
	if !bytes.Equal(bytes.ReplaceAll(got, []byte("\r\n"), []byte("\n")), want) {
		t.Fatalf("%s is out of date with the server's reason codes: run go test ./internal/reasoncodes -update, then add the console texts", snapshotPath)
	}
}

func TestCodesAreUnique(t *testing.T) {
	for namespace, prefixes := range codes() {
		for prefix, list := range prefixes {
			seen := map[string]bool{}
			for _, code := range list {
				if code == "" || seen[code] {
					t.Errorf("%s %s: empty or repeated code %q", namespace, prefix, code)
				}
				seen[code] = true
			}
		}
	}
}

func TestTrafficUnknownHasTranslations(t *testing.T) {
	locales := filepath.Dir(snapshotPath)
	for _, tt := range []struct{ lang, want string }{
		{"zh-CN", "流量未知"}, {"en", "Traffic unknown"}, {"zh-TW", "流量未知"},
	} {
		t.Run(tt.lang, func(t *testing.T) {
			for _, translation := range []struct{ file, key string }{
				{"topology.json", "reason.traffic_unknown"}, {"home.json", "assets.health.trafficUnknown"},
			} {
				raw, err := os.ReadFile(filepath.Join(locales, tt.lang, translation.file))
				if err != nil {
					t.Fatal(err)
				}
				var catalog any
				if err := json.Unmarshal(raw, &catalog); err != nil {
					t.Fatal(err)
				}
				for _, part := range strings.Split(translation.key, ".") {
					parent, _ := catalog.(map[string]any)
					catalog = parent[part]
				}
				if catalog != tt.want {
					t.Errorf("%s %s = %q, want %q", translation.file, translation.key, catalog, tt.want)
				}
			}
		})
	}
}
