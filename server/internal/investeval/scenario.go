// Package investeval evaluates investigations end to end: the model, the investigation prompt, the
// prefetch, the real tools and the submit_report check, run on a question whose answer is known,
// and the report scored by fixed rules. It is how a change of prompt, model or conclusion
// threshold is checked against what it does to the investigations.
//
// A question (a Scenario) comes from one of two places:
//   - a simulation (package rcaeval): a fault with a known root cause in a generated service
//     topology, whose metrics, traces and logs are served by stand-ins for Prometheus, Tempo and
//     Loki; the tools run for real against them;
//   - a recording: an investigation the product finished, exported with every tool call it made
//     (Export). Its tools answer from the recording, by tool name and arguments; a call that was
//     not recorded fails as such, and is counted: a new prompt or model that takes another road is
//     what that count shows. The truth comes from what a person said of the report.
//
// Scores are deterministic (score.go); a model judging the wording of the report may be added, and
// is off unless asked for.
package investeval

import (
	"bytes"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strings"
	"time"

	"picus/internal/agent"
	"picus/internal/incidents"
	"picus/internal/investigate"
)

// Where a scenario comes from.
const (
	SourceSim      = "sim"
	SourceRecorded = "recorded"
	SourceDrill    = "drill"
)

// What a scenario expects of the conclusion.
const (
	ExpectRootCause    = "root_cause"   // a root cause is there to be found
	ExpectNone         = "none"         // nothing changed (a false alarm): a root cause is a false positive
	ExpectInconclusive = "inconclusive" // a fault is observed, but the available evidence cannot identify its cause
	ExpectUnknown      = "unknown"      // only what is wrong is known (a rejected report without a correction)
)

// Scenario is one question.
type Scenario struct {
	Name     string                    `json:"name"`
	Source   string                    `json:"source"`
	Kind     string                    `json:"kind"` // what it exercises, one sentence
	Incident incidents.Incident        `json:"incident"`
	Timeline []incidents.TimelineEntry `json:"timeline"`
	// Alerts are the incident's alerts (summary, description, runbook) used to build the
	// investigation message. Older recordings omit them.
	Alerts []incidents.Alert `json:"alerts,omitempty"`
	// Now is when the investigation runs: the clock of the tools and of the prompt.
	Now       time.Time `json:"now"`
	Timezone  string    `json:"timezone"`
	Language  string    `json:"language"`
	Truth     Truth     `json:"truth"`
	SiteNotes string    `json:"site_notes,omitempty"`
	// Incomplete 是回放无法还原的输入，每条一句话。
	Incomplete []string `json:"incomplete,omitempty"`
	// PendingRecording explains which missing observation blocks this question from being run.
	PendingRecording string `json:"pending_recording,omitempty"`
	// History is what the knowledge base of a simulated question holds of earlier incidents (WithHistory).
	History    []HistoryCase              `json:"history,omitempty"`
	Group      []incidents.Incident       `json:"group_members,omitempty"`
	Topology   *incidents.HistoryTopology `json:"-"`
	Library    *HistoryLibrary            `json:"-"`
	useLibrary bool
	// Sim says how a simulated scenario is generated again; nil for a recording.
	Sim *SimSpec `json:"sim,omitempty"`

	// Calls are the tool calls of a recording (calls.jsonl), in the order they were made.
	Calls []Call `json:"-"`
	// Original is the report the recorded investigation made (report.json); nil for a simulation.
	Original *investigate.Report `json:"-"`
}

// Truth is what the report is scored against.
type Truth struct {
	Expect string `json:"expect"`
	// Objects are the root cause: naming one of them is a hit.
	Objects []string `json:"objects"`
	// Partial are objects directly on the causal chain of the root cause (its direct callers, the
	// ends of a faulty edge, the services on a faulty host): naming one is a partial hit. The
	// service the alert fired on is not among them, unless it is the root cause itself.
	Partial []string `json:"partial,omitempty"`
	// Rejected are objects a person said are not the root cause: naming one again is a miss.
	Rejected []string `json:"rejected,omitempty"`
	// Change is what changed on the root (deploy, disk, cpu, ...), when known.
	Change string `json:"change,omitempty"`
	// EvidenceTool requires a verified diagnostic observation for any root-cause points.
	EvidenceTool string      `json:"evidence_tool,omitempty"`
	Diagnostic   *Diagnostic `json:"diagnostic,omitempty"`
	// Stop is how the root-cause object stopped: manual or abnormal. Empty is not scored.
	Stop string `json:"stop,omitempty"`
	// Down and Up bound the fault on the root-cause object. Zero times are not scored.
	Down time.Time `json:"down,omitzero"`
	Up   time.Time `json:"up,omitzero"`
	// Outside lists the incidents shown outside the group. Empty is not scored.
	Outside []int64 `json:"outside,omitempty"`
	// Note is what the person wrote when reviewing the report, or how the simulation drew the fault.
	Note string `json:"note,omitempty"`
	// From says where the truth comes from: "simulation", "confirmed" or "rejected".
	From string `json:"from"`
}

// Diagnostic is the target and minimum observable delay for a controlled fixture.
// For ExpectInconclusive the specified slow trace must have no timing breakdown
// and the caller's TCP snapshot must confirm there are no matching connections.
type Diagnostic struct {
	TraceID    string  `json:"trace_id,omitempty"`
	Host       string  `json:"host,omitempty"`
	Caller     string  `json:"caller,omitempty"`
	Remote     string  `json:"remote"` // endpoint for TCP_INFO, downstream service for a trace
	MinDelayMS float64 `json:"min_delay_ms"`
}

// SimSpec generates a simulated scenario again.
type SimSpec struct {
	Class string    `json:"class"` // rcaeval class, "c01" ...
	Seed  int64     `json:"seed"`
	End   time.Time `json:"end"`
}

// Call is one recorded tool call.
type Call struct {
	Tool string `json:"tool"`
	// Args are the arguments in their canonical form (keys sorted, no spacing): what a replayed call
	// is matched by.
	Args json.RawMessage `json:"args"`
	// Content is the result as the tool gave it (the detail, when Conclusion is set); for a failed
	// call, what the tool said of the failure.
	Content    string `json:"content"`
	Summary    string `json:"summary,omitempty"`
	Conclusion string `json:"conclusion,omitempty"`
	// Observation is agent.Step.Observation as recorded.
	Observation string `json:"observation,omitempty"`
	// Span is agent.Step.Span as recorded.
	Span *agent.Span `json:"span,omitempty"`
	// Targets is agent.Step.Targets as recorded.
	Targets []agent.Target `json:"targets,omitempty"`
	Failed  bool           `json:"failed,omitempty"`
	// Prefetch marks a call the system made itself before the model's first turn. Its arguments
	// carry the time the investigation ran, to the second, so a replay serves it by tool name.
	Prefetch bool `json:"prefetch,omitempty"`
	// Approval is what the step recorded of the approval request the call filed (agent.Step.Approval);
	// "" for a tool that files none. A replayed tool that filed one is marked so again.
	Approval string `json:"approval,omitempty"`
}

const (
	scenarioFile = "scenario.json"
	callsFile    = "calls.jsonl"
	reportFile   = "report.json"
)

// Location is the time zone the scenario's times are written in for the model.
func (s Scenario) Location() *time.Location {
	return zone(s.Timezone)
}

// zone reads a time zone name, or a fixed offset written "UTC+08:00" (which needs no zone database).
func zone(name string) *time.Location {
	if rest, ok := strings.CutPrefix(name, "UTC"); ok && len(rest) == 6 && (rest[0] == '+' || rest[0] == '-') {
		if t, err := time.Parse("-07:00", rest); err == nil {
			_, offset := t.Zone()
			return time.FixedZone(name, offset)
		}
	}
	if name != "" {
		if loc, err := time.LoadLocation(name); err == nil {
			return loc
		}
	}
	return time.Local
}

// Save writes the scenario as a directory: scenario.json, and for a recording calls.jsonl and
// report.json.
func Save(dir string, s Scenario) error {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	if err := writeJSON(filepath.Join(dir, scenarioFile), s); err != nil {
		return err
	}
	if s.Topology != nil {
		if err := writeJSON(filepath.Join(dir, "topology.json"), s.Topology); err != nil {
			return err
		}
	}
	if s.Library != nil {
		if err := writeJSON(filepath.Join(dir, "library.json"), s.Library); err != nil {
			return err
		}
	}
	if s.Source != SourceRecorded && s.Source != SourceDrill {
		return nil
	}
	f, err := os.Create(filepath.Join(dir, callsFile))
	if err != nil {
		return err
	}
	enc := json.NewEncoder(f)
	enc.SetEscapeHTML(false)
	for _, c := range s.Calls {
		if err := enc.Encode(c); err != nil {
			f.Close()
			return err
		}
	}
	if err := f.Close(); err != nil {
		return err
	}
	if s.Original != nil {
		return writeJSON(filepath.Join(dir, reportFile), s.Original)
	}
	return nil
}

func loadScenario(fsys fs.FS, dir, name string) (Scenario, error) {
	var s Scenario
	raw, err := fs.ReadFile(fsys, path.Join(dir, scenarioFile))
	if err != nil {
		return s, err
	}
	if err := json.Unmarshal(raw, &s); err != nil {
		return s, fmt.Errorf("%s: %w", path.Join(dir, scenarioFile), err)
	}
	if s.Name == "" {
		s.Name = name
	}
	for _, sidecar := range []struct {
		name   string
		target any
	}{{"topology.json", &s.Topology}, {"library.json", &s.Library}} {
		file := path.Join(dir, sidecar.name)
		if raw, err := fs.ReadFile(fsys, file); !errors.Is(err, fs.ErrNotExist) {
			if err != nil {
				return s, err
			}
			if err := json.Unmarshal(raw, sidecar.target); err != nil {
				return s, fmt.Errorf("%s: %w", file, err)
			}
		}
	}
	switch s.Source {
	case SourceSim:
		if s.Sim == nil {
			return s, fmt.Errorf("%s: a simulated scenario needs sim", dir)
		}
	case SourceRecorded, SourceDrill:
		f, err := fsys.Open(path.Join(dir, callsFile))
		if s.PendingRecording != "" && errors.Is(err, fs.ErrNotExist) {
			return s, nil
		}
		if err != nil {
			return s, err
		}
		defer f.Close()
		dec := json.NewDecoder(f)
		for dec.More() {
			var c Call
			if err := dec.Decode(&c); err != nil {
				return s, fmt.Errorf("%s: %w", path.Join(dir, callsFile), err)
			}
			c.Args = json.RawMessage(canonical(c.Args))
			s.Calls = append(s.Calls, c)
		}
		if raw, err := fs.ReadFile(fsys, path.Join(dir, reportFile)); err == nil {
			var r investigate.Report
			if err := json.Unmarshal(raw, &r); err == nil {
				s.Original = &r
			}
		}
	default:
		return s, fmt.Errorf("%s: unknown source %q", dir, s.Source)
	}
	return s, nil
}

// LoadAll reads a scenario directory, or a directory of them (each subdirectory with a
// scenario.json), in name order.
func LoadAll(dir string) ([]Scenario, error) {
	scenarios, err := loadScenarios(os.DirFS(filepath.Clean(dir)), ".", filepath.Base(dir))
	if err != nil {
		return scenarios, fmt.Errorf("%s: %w", dir, err)
	}
	return scenarios, nil
}

//go:embed drills
var drillFiles embed.FS

// Drills reads the built-in recordings in directory order.
func Drills() ([]Scenario, error) {
	return loadScenarios(drillFiles, "drills", "drills")
}

func loadScenarios(fsys fs.FS, dir, name string) ([]Scenario, error) {
	if _, err := fs.Stat(fsys, path.Join(dir, scenarioFile)); err == nil {
		s, err := loadScenario(fsys, dir, name)
		return []Scenario{s}, err
	}
	entries, err := fs.ReadDir(fsys, dir)
	if err != nil {
		return nil, err
	}
	var out []Scenario
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		sub := path.Join(dir, e.Name())
		if _, err := fs.Stat(fsys, path.Join(sub, scenarioFile)); err != nil {
			continue
		}
		s, err := loadScenario(fsys, sub, e.Name())
		if err != nil {
			return nil, err
		}
		out = append(out, s)
	}
	if len(out) == 0 {
		return nil, errors.New(dir + ": no scenario found (a directory with scenario.json, or one holding such directories)")
	}
	return out, nil
}

func writeJSON(path string, v any) error {
	raw, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(path, append(raw, '\n'), 0o644)
}

// canonical is a JSON value written out the same way whatever the order of its keys or its spacing;
// what cannot be read is kept as it came, trimmed.
func canonical(raw json.RawMessage) string {
	var value any
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	if err := dec.Decode(&value); err != nil {
		return string(bytes.TrimSpace(raw))
	}
	if value == nil {
		return "{}"
	}
	out, err := json.Marshal(value)
	if err != nil {
		return string(bytes.TrimSpace(raw))
	}
	return string(out)
}
