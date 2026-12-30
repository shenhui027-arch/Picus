package rca

import (
	"sort"
	"strings"
	"time"

	"picus/internal/logpattern"
)

const (
	// Two nearby examples keep each location inspectable within the tool's byte budget.
	traceExampleLimit = 2
	// P95 separates the tail of this sample without assuming a latency unit or service SLO.
	traceTailQuantile = 0.95
	// A doubling with at least 5 ms added self time avoids promoting ordinary timer jitter.
	traceSlowRatio       = 2
	traceSlowMinIncrease = 5 * time.Millisecond
)

// SpanStatus describes the outcome established by a span.
type SpanStatus uint8

const (
	SpanUnknown SpanStatus = iota
	SpanFailed
	SpanSucceeded
)

// Span is what the summary needs of a span.
type Span struct {
	ID, Parent string
	Service    string
	Instance   string `json:"-"`
	Name       string
	Kind       string // "server", "client", "internal", "consumer", "producer"
	Start      time.Time
	Duration   time.Duration
	// ClockSkew is the estimated offset against the parent's corrected clock. Start is already
	// corrected by it. Non-zero marks the interval position (not the duration) as estimated.
	ClockSkew       time.Duration `json:"-"`
	Status          SpanStatus
	Message         string // status message of a failed span
	Peer            string // who a client span called: peer.service, else db.name, else server.address; "" when unknown
	DBSystem        string // database semantic convention, when the peer is a datastore
	MessagingSystem string // messaging semantic convention, when the peer is a message system
}

// Trace is one sampled trace.
type Trace struct {
	ID      string
	Spans   []Span
	Partial bool // the store could only assemble part of it
}

// Location is where something happened: a service, the operation, and who it was calling.
type Location struct {
	Service        string
	Operation      string
	Peer           string
	ConnectionType string // "database" or "messaging_system" only when span attributes establish it
	Gap            bool   `json:"Gap,omitempty"` // client wait not covered by the matched server span
}

// Object is the remote peer for a call location, otherwise the service.
func (l Location) Object() string {
	if l.Peer != "" {
		return l.Peer
	}
	return l.Service
}

// TerminalError is where one failed trace ends: a failed span with no propagated child failure.
type TerminalError struct {
	Location
	Message string
	// Side marks a handled child failure or a sibling call that failed before the final failure.
	// It is reported, not counted as the failure that killed the request.
	Side bool
}

// TerminalErrors finds the terminal errors of a trace. Nested failures of the same operation
// collapse into the innermost; a client span and the server span it called count as one call.
// A trace whose parent links are broken (Partial, or spans dropped by the store) still answers
// from what is there. A child error handled by a successful request cannot explain its caller's failure.
func TerminalErrors(t Trace) []TerminalError {
	g := traceLinks(t)
	hasFailedChild := make([]bool, len(t.Spans))
	for i, span := range t.Spans {
		if span.Status == SpanFailed {
			for parent, hops := g.parent[i], 0; parent >= 0 && hops < len(t.Spans); parent, hops = g.parent[parent], hops+1 {
				if traceHandledError(t.Spans[parent]) {
					break
				}
				hasFailedChild[parent] = true
			}
		}
	}
	type terminal struct {
		index, anchor int
		value         TerminalError
	}
	var leaves []terminal
	latestChild := make(map[string]time.Time)
	latestCall := make(map[string]time.Time)
	for i, span := range t.Spans {
		if span.Status != SpanFailed || hasFailedChild[i] {
			continue
		}
		anchor := g.anchor(t, i)
		value := TerminalError{Location: g.location(t, i), Message: span.Message}
		for parent, hops := g.parent[i], 0; parent >= 0 && hops < len(t.Spans); parent, hops = g.parent[parent], hops+1 {
			if traceHandledError(t.Spans[parent]) {
				value.Side = true
				break
			}
		}
		leaves = append(leaves, terminal{i, anchor, value})
		if value.Side {
			continue
		}
		if span.Parent != "" && span.Start.Add(span.Duration).After(latestChild[span.Parent]) {
			latestChild[span.Parent] = span.Start.Add(span.Duration)
		}
		call := t.Spans[anchor]
		if call.Parent != "" && call.Start.Add(call.Duration).After(latestCall[call.Parent]) {
			latestCall[call.Parent] = call.Start.Add(call.Duration)
		}
	}
	for i := range leaves {
		span, call := t.Spans[leaves[i].index], t.Spans[leaves[i].anchor]
		// Compare only observed siblings; disconnected fragments do not establish causality.
		leaves[i].value.Side = leaves[i].value.Side ||
			span.Parent != "" && span.Start.Add(span.Duration).Before(latestChild[span.Parent]) ||
			call.Parent != "" && call.Start.Add(call.Duration).Before(latestCall[call.Parent])
	}
	sort.Slice(leaves, func(i, j int) bool {
		a, b := leaves[i], leaves[j]
		if a.value.Side != b.value.Side {
			return !a.value.Side
		}
		endA, endB := t.Spans[a.index].Start.Add(t.Spans[a.index].Duration), t.Spans[b.index].Start.Add(t.Spans[b.index].Duration)
		if !endA.Equal(endB) {
			return endA.After(endB)
		}
		if a.value.Location != b.value.Location {
			return traceLocationLess(a.value.Location, b.value.Location)
		}
		return t.Spans[a.index].ID < t.Spans[b.index].ID
	})
	result := make([]TerminalError, 0, len(leaves))
	for _, leaf := range leaves {
		result = append(result, leaf.value)
	}
	return result
}

// A successful serving or client call boundary shows that its child error was handled locally.
func traceHandledError(span Span) bool {
	return span.Status == SpanSucceeded && (strings.EqualFold(span.Kind, "server") || strings.EqualFold(span.Kind, "consumer") || strings.EqualFold(span.Kind, "client"))
}

// SelfTime is the time a span spent that none of its children accounts for.
type SelfTime struct {
	Location
	Self      time.Duration
	estimated bool
}

// SelfTimes splits a trace's duration over its spans. A client span whose server span is in the
// trace keeps only the gap between the two (the network and the queue in front of the callee); a
// client span with no server span in the trace keeps all of its time, and that time belongs to
// the peer. Duplicate client wrappers share that time rather than counting it twice.
// Wait not covered by an observed server span belongs between caller and callee, not to either service's own work.
func SelfTimes(t Trace) []SelfTime {
	g := traceLinks(t)
	duplicates := make([][]int, len(t.Spans))
	for i, span := range t.Spans {
		if !strings.EqualFold(span.Kind, "client") || len(g.servers[i]) != 0 {
			continue
		}
		for parent, hops := g.parent[i], 0; parent >= 0 && hops < len(t.Spans); parent, hops = g.parent[parent], hops+1 {
			outer := t.Spans[parent]
			if strings.EqualFold(outer.Kind, "server") || strings.EqualFold(outer.Kind, "consumer") {
				break
			}
			if strings.EqualFold(outer.Kind, "client") {
				if len(g.servers[parent]) == 0 && outer.Service == span.Service && outer.Name == span.Name && outer.Peer == span.Peer {
					duplicates[parent] = append(duplicates[parent], i)
				}
				break
			}
		}
	}
	result := make([]SelfTime, 0, len(t.Spans))
	for i, span := range t.Spans {
		children := g.children[i]
		if strings.EqualFold(span.Kind, "client") {
			// Only the remote server's inclusive duration comes out of a client call.
			// Without it, the entire wait belongs to the uninstrumented peer.
			children = g.servers[i]
			if len(children) == 0 {
				// Keep wrapper overhead here; the matching inner client owns the covered wait.
				children = duplicates[i]
			}
		}
		covered, estimated := traceCovered(t, span, children)
		self := max(0, span.Duration) - covered
		location := g.location(t, i)
		if len(g.servers[i]) > 0 {
			location = Location{Service: span.Service, Operation: span.Name, Peer: t.Spans[g.servers[i][0]].Service, Gap: true}
		}
		result = append(result, SelfTime{Location: location, Self: max(0, self), estimated: estimated})
	}
	return result
}

// ErrorStat is one row of the failure summary.
type ErrorStat struct {
	Location
	Message     string   // the commonest message at this location, variables masked
	Traces      int      // failed traces that end here
	Share       float64  // of the failed traces sampled
	NormalShare float64  // share of baseline traces in which this location failed too
	NormalKnown bool     // whether baseline traces were read; zero share alone does not prove absence
	TraceIDs    []string // up to two, the ones closest to the alert first
}

// SlowStat is one row of the latency summary: a location whose self time in the slow traces is
// well above what it is in the baseline ones, or whose baseline is unknown.
type SlowStat struct {
	Location
	SlowMedian    time.Duration // median self time over the slow traces
	NormalMedian  time.Duration // over the baseline traces at this location
	NormalKnown   bool          // whether this location has a baseline self-time sample
	Share         float64       // of the slow traces in which this location holds the largest self time
	TraceIDs      []string
	TimeEstimated bool `json:",omitempty"` // a slow or baseline call used duration-based coverage
}

// TraceSummary is what a bounded sample of traces says.
type TraceSummary struct {
	Failed, Slow, Normal int // fault-window failed/slow traces and pre-fault baseline traces read
	Errors               []ErrorStat
	Sides                []ErrorStat // side branches, for the record
	Slows                []SlowStat
}

// HasFaultEvidence also recognizes positive observations from older summaries that
// predate fault_known. A baseline or an attempted read cannot establish coverage.
func HasFaultEvidence(known, failed, slow int) bool {
	return known > 0 || failed > 0 || slow > 0
}

// FaultCoverageComplete is the coverage required to rule out an anomaly.
// Positive evidence remains usable even when this returns false.
func FaultCoverageComplete(known, unknown int, thresholdKnown, incomplete, scopeUnverified bool) bool {
	return known > 0 && unknown == 0 && thresholdKnown && !incomplete && !scopeUnverified
}

// SummarizeTraces merges the terminal errors of the failed traces and the self times of the slow
// ones, each set against traces sampled before the fault. alertAt orders the example trace IDs.
// The baseline includes failed requests so that background errors remain visible.
func SummarizeTraces(failed, slow, baseline []Trace, alertAt time.Time) TraceSummary {
	result := TraceSummary{
		Failed: len(failed), Slow: len(slow), Normal: len(baseline),
		Errors: []ErrorStat{}, Sides: []ErrorStat{}, Slows: []SlowStat{},
	}
	normalErrors := make(map[Location]int)
	normalTimes := make(map[Location][]time.Duration)
	estimatedTimes := make(map[Location]bool)
	for _, t := range baseline {
		seen := make(map[Location]bool)
		for _, terminal := range TerminalErrors(t) {
			if !seen[terminal.Location] {
				normalErrors[terminal.Location]++
				seen[terminal.Location] = true
			}
		}
		for location, item := range traceSelfByLocation(t) {
			normalTimes[location] = append(normalTimes[location], item.Self)
			if item.estimated {
				estimatedTimes[location] = true
			}
		}
	}
	groups := [2]map[Location]*traceErrorGroup{make(map[Location]*traceErrorGroup), make(map[Location]*traceErrorGroup)}
	for _, t := range failed {
		ref := traceReference(t)
		seen := [2]map[Location]bool{make(map[Location]bool), make(map[Location]bool)}
		type messageKey struct {
			Location
			side    bool
			message string
		}
		messages := make(map[messageKey]bool)
		for _, terminal := range TerminalErrors(t) {
			which := 0
			if terminal.Side {
				which = 1
			}
			group := groups[which][terminal.Location]
			if group == nil {
				group = &traceErrorGroup{ErrorStat: ErrorStat{Location: terminal.Location}, messages: make(map[string]int)}
				groups[which][terminal.Location] = group
			}
			if !seen[which][terminal.Location] {
				group.Traces++
				group.refs = append(group.refs, ref)
				seen[which][terminal.Location] = true
			}
			if terminal.Message != "" {
				message := logpattern.Display(logpattern.Parse(terminal.Message))
				key := messageKey{terminal.Location, terminal.Side, message}
				if !messages[key] {
					group.messages[message]++
					messages[key] = true
				}
			}
		}
	}
	result.Errors = traceErrorRows(groups[0], normalErrors, len(failed), len(baseline), alertAt)
	result.Sides = traceErrorRows(groups[1], normalErrors, len(failed), len(baseline), alertAt)
	type slowGroup struct {
		times []time.Duration
		refs  []TraceRef
		wins  int
	}
	slowGroups := make(map[Location]*slowGroup)
	for _, t := range slow {
		ref := traceReference(t)
		selfTimes, largest := traceSelfByLocation(t), time.Duration(0)
		for _, item := range selfTimes {
			largest = max(largest, item.Self)
		}
		for location, item := range selfTimes {
			group := slowGroups[location]
			if group == nil {
				group = &slowGroup{}
				slowGroups[location] = group
			}
			group.times = append(group.times, item.Self)
			group.refs = append(group.refs, ref)
			if item.estimated {
				estimatedTimes[location] = true
			}
			if item.Self > 0 && item.Self == largest {
				group.wins++
			}
		}
	}
	for location, group := range slowGroups {
		slowMedian := traceQuantile(group.times, 0.5)
		normalMedian := traceQuantile(normalTimes[location], 0.5)
		normalKnown := len(normalTimes[location]) > 0
		if normalKnown && (slowMedian < normalMedian*traceSlowRatio || slowMedian-normalMedian < traceSlowMinIncrease) {
			continue
		}
		result.Slows = append(result.Slows, SlowStat{
			Location: location, SlowMedian: slowMedian, NormalMedian: normalMedian, NormalKnown: normalKnown,
			Share: float64(group.wins) / float64(len(slow)), TraceIDs: traceExamples(group.refs, alertAt),
			TimeEstimated: estimatedTimes[location],
		})
	}
	sort.Slice(result.Slows, func(i, j int) bool {
		a, b := result.Slows[i], result.Slows[j]
		if a.Share != b.Share {
			return a.Share > b.Share
		}
		if a.NormalKnown != b.NormalKnown {
			return a.NormalKnown
		}
		if a.NormalKnown && a.SlowMedian-a.NormalMedian != b.SlowMedian-b.NormalMedian {
			return a.SlowMedian-a.NormalMedian > b.SlowMedian-b.NormalMedian
		}
		return traceLocationLess(a.Location, b.Location)
	})
	return result
}

// TraceRef is a sampled trace summary used to prioritize full trace reads.
type TraceRef struct {
	ID       string
	Start    time.Time
	Duration time.Duration
	Errors   int
}

// OrderTraces puts traces with failed spans first, then sorts by duration above the batch's P95, distance to the alert, and ID.
func OrderTraces(refs []TraceRef, alertAt time.Time) []TraceRef {
	result := append([]TraceRef(nil), refs...)
	durations := make([]time.Duration, len(refs))
	for i, ref := range refs {
		durations[i] = ref.Duration
	}
	p95 := traceQuantile(durations, traceTailQuantile)
	sort.SliceStable(result, func(i, j int) bool {
		a, b := result[i], result[j]
		if (a.Errors > 0) != (b.Errors > 0) {
			return a.Errors > 0
		}
		excessA, excessB := max(0, a.Duration-p95), max(0, b.Duration-p95)
		if excessA != excessB {
			return excessA > excessB
		}
		distanceA, distanceB := traceDistance(a, alertAt), traceDistance(b, alertAt)
		if distanceA != distanceB {
			return distanceA < distanceB
		}
		return a.ID < b.ID
	})
	return result
}

type traceGraph struct {
	parent   []int
	children [][]int
	servers  [][]int
}

func traceLinks(t Trace) traceGraph {
	g := traceGraph{parent: make([]int, len(t.Spans)), children: make([][]int, len(t.Spans)), servers: make([][]int, len(t.Spans))}
	ids := make(map[string]int, len(t.Spans))
	for i, span := range t.Spans {
		if span.ID != "" {
			ids[span.ID] = i
		}
	}
	for i, span := range t.Spans {
		g.parent[i] = -1
		if parent, ok := ids[span.Parent]; ok && parent != i {
			g.parent[i] = parent
			g.children[parent] = append(g.children[parent], i)
		}
	}
	for i, span := range t.Spans {
		if !strings.EqualFold(span.Kind, "server") {
			continue
		}
		for parent, hops := g.parent[i], 0; parent >= 0 && hops < len(t.Spans); parent, hops = g.parent[parent], hops+1 {
			if strings.EqualFold(t.Spans[parent].Kind, "client") {
				g.servers[parent] = append(g.servers[parent], i)
				break
			}
		}
	}
	return g
}

// A failed client call with no failed server counterpart belongs to the peer, independent of error wording.
func (g traceGraph) location(t Trace, i int) Location {
	span := t.Spans[i]
	location := Location{Service: span.Service, Operation: span.Name}
	callFailed := span.Status == SpanFailed
	for _, server := range g.servers[i] {
		if t.Spans[server].Status == SpanFailed {
			callFailed = false
			break
		}
	}
	if strings.EqualFold(span.Kind, "client") && (callFailed || len(g.servers[i]) == 0) {
		location.Peer = span.Peer
		if location.Peer == "" && len(g.servers[i]) > 0 {
			location.Peer = t.Spans[g.servers[i][0]].Service
		}
		if span.DBSystem != "" {
			location.ConnectionType = "database"
		} else if span.MessagingSystem != "" {
			location.ConnectionType = "messaging_system"
		}
	}
	return location
}

func (g traceGraph) anchor(t Trace, i int) int {
	anchor := i
	for current, hops := i, 0; current >= 0 && hops < len(t.Spans); current, hops = g.parent[current], hops+1 {
		if strings.EqualFold(t.Spans[current].Kind, "client") {
			anchor = current
			break
		}
	}
	// Instrumentation may nest duplicate operations around the same dependency call.
	for parent, hops := g.parent[anchor], 0; parent >= 0 && hops < len(t.Spans); parent, hops = g.parent[parent], hops+1 {
		outer, inner := t.Spans[parent], t.Spans[anchor]
		if outer.Service != inner.Service || outer.Name != inner.Name || outer.Peer != inner.Peer {
			break
		}
		anchor = parent
	}
	return anchor
}

func traceCovered(t Trace, span Span, children []int) (time.Duration, bool) {
	type interval struct{ start, end time.Time }
	var intervals []interval
	var estimatedCovered time.Duration
	estimated := false
	end := span.Start.Add(max(0, span.Duration))
	for _, child := range children {
		item := t.Spans[child]
		if (span.ClockSkew != 0 || item.ClockSkew != 0) && (span.Service != item.Service || span.Instance != item.Instance) &&
			strings.EqualFold(span.Kind, "client") && strings.EqualFold(item.Kind, "server") {
			estimatedCovered = max(estimatedCovered, min(item.Duration, span.Duration))
			estimated = true
			continue
		}
		start, stop := item.Start, item.Start.Add(item.Duration)
		if start.Before(span.Start) {
			start = span.Start
		}
		if stop.After(end) {
			stop = end
		}
		if stop.After(start) {
			intervals = append(intervals, interval{start, stop})
		}
	}
	sort.Slice(intervals, func(i, j int) bool { return intervals[i].start.Before(intervals[j].start) })
	var covered time.Duration
	var until time.Time
	for i, item := range intervals {
		start := item.start
		if i > 0 && until.After(start) {
			start = until
		}
		if item.end.After(start) {
			covered += item.end.Sub(start)
			until = item.end
		}
	}
	// The overlap between estimated and observed intervals is unknown. Use the larger coverage.
	return max(covered, estimatedCovered), estimated
}

type traceErrorGroup struct {
	ErrorStat
	messages map[string]int
	refs     []TraceRef
}

func traceErrorRows(groups map[Location]*traceErrorGroup, normal map[Location]int, failedCount, normalCount int, alertAt time.Time) []ErrorStat {
	rows := make([]ErrorStat, 0, len(groups))
	for location, group := range groups {
		row, common := group.ErrorStat, 0
		for message, count := range group.messages {
			if count > common || count == common && message < row.Message {
				row.Message, common = message, count
			}
		}
		row.Share = float64(row.Traces) / float64(failedCount)
		if normalCount > 0 {
			row.NormalShare = float64(normal[location]) / float64(normalCount)
			row.NormalKnown = true
		}
		row.TraceIDs = traceExamples(group.refs, alertAt)
		rows = append(rows, row)
	}
	sort.Slice(rows, func(i, j int) bool {
		a, b := rows[i], rows[j]
		if a.NormalKnown && b.NormalKnown && a.Share-a.NormalShare != b.Share-b.NormalShare {
			return a.Share-a.NormalShare > b.Share-b.NormalShare
		}
		if a.Share != b.Share {
			return a.Share > b.Share
		}
		return traceLocationLess(a.Location, b.Location)
	})
	return rows
}

func traceSelfByLocation(t Trace) map[Location]SelfTime {
	result := make(map[Location]SelfTime)
	for _, item := range SelfTimes(t) {
		total := result[item.Location]
		total.Self += item.Self
		total.estimated = total.estimated || item.estimated
		result[item.Location] = total
	}
	return result
}

func traceReference(t Trace) TraceRef {
	ref := TraceRef{ID: t.ID}
	var end time.Time
	for i, span := range t.Spans {
		if i == 0 || span.Start.Before(ref.Start) {
			ref.Start = span.Start
		}
		if i == 0 || span.Start.Add(span.Duration).After(end) {
			end = span.Start.Add(span.Duration)
		}
		if span.Status == SpanFailed {
			ref.Errors++
		}
	}
	ref.Duration = max(0, end.Sub(ref.Start))
	return ref
}

func traceExamples(refs []TraceRef, alertAt time.Time) []string {
	sort.Slice(refs, func(i, j int) bool {
		a, b := traceDistance(refs[i], alertAt), traceDistance(refs[j], alertAt)
		if a != b {
			return a < b
		}
		return refs[i].ID < refs[j].ID
	})
	result := make([]string, 0, traceExampleLimit)
	seen := make(map[string]bool)
	for _, ref := range refs {
		if ref.ID == "" || seen[ref.ID] {
			continue
		}
		result = append(result, ref.ID)
		seen[ref.ID] = true
		if len(result) == traceExampleLimit {
			break
		}
	}
	return result
}

func traceDistance(ref TraceRef, alertAt time.Time) time.Duration {
	if alertAt.Before(ref.Start) {
		return ref.Start.Sub(alertAt)
	}
	if end := ref.Start.Add(ref.Duration); alertAt.After(end) {
		return alertAt.Sub(end)
	}
	return 0
}

func traceQuantile(values []time.Duration, q float64) time.Duration {
	if len(values) == 0 {
		return 0
	}
	sort.Slice(values, func(i, j int) bool { return values[i] < values[j] })
	position := float64(len(values)-1) * q
	lower := int(position)
	if lower == len(values)-1 {
		return values[lower]
	}
	return values[lower] + time.Duration(float64(values[lower+1]-values[lower])*(position-float64(lower)))
}

func traceLocationLess(a, b Location) bool {
	if a.Service != b.Service {
		return a.Service < b.Service
	}
	if a.Operation != b.Operation {
		return a.Operation < b.Operation
	}
	if a.Peer != b.Peer {
		return a.Peer < b.Peer
	}
	if a.Gap != b.Gap {
		return !a.Gap
	}
	return a.ConnectionType < b.ConnectionType
}
