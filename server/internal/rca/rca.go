// Package rca works out, without a model, who went wrong first, how the trouble travelled along
// the calls, and which objects are the likeliest root cause (docs/设计/排障算法.md).
// It is pure: no I/O, no clock. The telemetry module reads the stores within its
// budgets and hands the data in; the agent tools put the answers in front of the model.
//
// Three parts, each usable on its own:
//
//   - onset.go: for one metric series, whether it turned abnormal against its own history, when
//     (an interval, not an instant), how strongly, in what shape. Missing data stays missing.
//   - traces.go: for a bounded sample of traces, where the failures end (the terminal error) and
//     where the time goes, compared with traces sampled before the fault.
//   - rank.go: candidates (an object, and the change of state seen on it when there is one),
//     ordered by signals that are each ranked on their own and then combined by rank, with the
//     evidence for and against every candidate.
//
// Scores order things. None of them is a probability, and nothing here says so to the reader.
package rca

import "time"

// MinBaselineHistory needs half an hour to distinguish new symptoms from background activity,
// leaving margin beyond the fifteen-minute backtrack and two-minute sustained detection.
const MinBaselineHistory = 30 * time.Minute

// DefaultAlertLead places an unspecified alert time two minutes after the fault window starts.
const DefaultAlertLead = 2 * time.Minute

// VerdictAmbiguousScope withholds candidates when aggregation by name mixes services from different scopes.
const VerdictAmbiguousScope = "ambiguous_scope"

// Kinds of object a candidate can be.
const (
	KindService   = "service"
	KindDatastore = "datastore" // a database or messaging dependency identified by telemetry attributes
	KindHost      = "host"
	KindEdge      = "edge" // "a→b": what lies between two objects (network, connection)
)

// EdgeName writes the name of the edge from client to server.
func EdgeName(client, server string) string { return client + "→" + server }

// Window is a half-open stretch of time.
type Window struct{ Start, End time.Time }

// Series is one metric on a regular grid. Values[i] is the value at Start + i*Step; a point the
// store had no sample for is NaN and is never read as 0.
type Series struct {
	Start      time.Time
	Step       time.Duration
	RateWindow time.Duration // rate smoothing delays the observed start of a propagated failure
	Values     []float64
}

// At returns the time of point i.
func (s Series) At(i int) time.Time { return s.Start.Add(time.Duration(i) * s.Step) }
