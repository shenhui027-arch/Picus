// Package logeval holds the labelled fault scenarios the log overview is judged against, and a
// stand-in for Loki that serves them, so the evaluation runs as a plain Go test: no environment,
// no model. Nothing in the product imports it.
//
// Every scenario is generated from a fixed seed, so a run is repeatable; each line carries the
// template it was written from (Truth), which is what template quality is scored against. The
// same scenarios can be pushed into a real Loki (Push) to check that the stand-in answers the way
// Loki does.
package logeval

import (
	"time"
)

// Line is one log line of a scenario.
type Line struct {
	NS      int64
	Service string
	Level   string // "" when no level label is supplied, even if the text carries a level
	Text    string
	// Truth names the template the generator wrote this line from, e.g. "order-svc/deadlock".
	// A continuation line of a multi-line entry has the Truth of its first line.
	Truth string
	// Continued marks a physical line that continues the entry before it (a stack frame).
	Continued bool
	Labels    map[string]string // extra stream labels, shared and immutable after generation
}

// Scenario is one labelled fault.
type Scenario struct {
	Name string // "s1" … "s20"
	Kind string // what it exercises, in Chinese, for the report
	Note string

	Start   time.Time // first line
	FaultAt time.Time // when the fault begins
	End     time.Time // last line

	// Zero defaults let ongoing faults reuse End without inventing a recovery time.
	ResolvedAt time.Time // zero when the fault is still on at End
	Now        time.Time // zero means the investigation runs at End

	AlertService string // the service the alert names
	RootService  string // where the root cause is logged
	RootPattern  string // text only the root cause lines hold
	RootTruth    string // the Truth of the root cause lines
	RootOnce     bool   // the root cause line occurs exactly once, inside a stream that cannot be merged: it must reach the model as a single, not as a template

	// Busy are earlier stretches known to be abnormal (earlier rounds of the same fault), which a
	// baseline has to skip.
	Busy [][2]time.Time
	// Unmergeable lists services whose lines all differ: the overview has to count them instead of
	// producing a template per line.
	Unmergeable []string
	// StormTruth, when set, is the Truth of the template that floods the fault window.
	StormTruth string

	Lines []Line // ordered by NS
}

// Names lists the scenarios in order.
func Names() []string {
	return []string{"s1", "s2", "s3", "s4", "s5", "s6", "s7", "s8", "s9", "s10", "s11", "s12", "s13", "s14", "s15", "s16", "s17", "s18", "s19", "s20"}
}

// Build anchors a scenario to end; s16 keeps older logs for a delayed investigation.
// The same name and end give the same lines.
func Build(name string, end time.Time) Scenario { return build(name, end) }
