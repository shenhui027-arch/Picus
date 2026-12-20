package investeval

import (
	"cmp"
	"encoding/json"
	"net/netip"
	"slices"
	"strings"
	"time"

	"picus/internal/agent"
	"picus/internal/edgeproto"
	"picus/internal/investigate"
)

// AnswerVerdict is the answer alone, before evidence requirements affect the score.
type InvestigationProcess struct {
	AnswerVerdict string          `json:"answer_verdict"`
	Checks        []EvidenceCheck `json:"checks"`
}

// Turns count coordinator requests. Zero is the opening prefetch, nil means never.
type EvidenceCheck struct {
	Tool         string `json:"tool"`
	FirstAttempt *int   `json:"first_attempt,omitempty"`
	FirstResult  *int   `json:"first_result,omitempty"`
	Unrecorded   int    `json:"unrecorded"`
	Observed     bool   `json:"observed"`
	NoData       bool   `json:"no_data"`
	Cited        bool   `json:"cited"`
	Satisfied    bool   `json:"satisfied"`
}

func diagnosticTool(want, got string) bool {
	return want == got || want == "get_tcp_info" && got == investigate.TransportCheckName
}

func diagnosticProcess(s Scenario, steps []agent.Step, evidence []investigate.Evidence, byRef map[string]agent.Step, verdict string) *InvestigationProcess {
	if s.Truth.Diagnostic == nil {
		return nil
	}
	var checks []EvidenceCheck
	switch {
	case s.Truth.Expect == ExpectInconclusive:
		checks = []EvidenceCheck{{Tool: "get_trace"}, {Tool: "get_tcp_info"}}
	case s.Truth.EvidenceTool != "":
		checks = []EvidenceCheck{{Tool: s.Truth.EvidenceTool}}
	default:
		return nil
	}
	cited := map[string]bool{}
	for _, e := range evidence {
		if st, ok := agent.EvidenceOrigin(byRef[e.Ref], byRef); ok && st.Citable() && e.Origin == "" {
			cited[st.Ref] = true
		}
	}
	turn := 0
	for _, st := range steps {
		if st.Kind == agent.StepModel && st.ParentStepID == nil {
			turn++
		}
		if st.Kind != agent.StepTool || st.Origin != "" {
			continue
		}
		if st.Name == investigate.TransportCheckName && (turn != 0 || !targetPrefetch(st, s.Truth.Diagnostic)) {
			continue
		}
		for i := range checks {
			c := &checks[i]
			if !diagnosticTool(c.Tool, st.Name) {
				continue
			}
			if c.FirstAttempt == nil {
				c.FirstAttempt = new(turn)
			}
			if !st.Citable() {
				if strings.HasPrefix(st.Error, MsgUnrecorded) {
					c.Unrecorded++
				}
				continue
			}
			observed, empty, decisive := diagnosticResult(s, st)
			if !observed && !empty {
				continue
			}
			if c.FirstResult == nil {
				c.FirstResult = new(turn)
			}
			c.Observed = c.Observed || observed
			c.NoData = c.NoData || empty
			c.Cited = c.Cited || cited[st.Ref]
			// A citation and the decisive observation must be the same call.
			// A checked empty result can establish a gap without being cited.
			c.Satisfied = c.Satisfied || decisive && (cited[st.Ref] || empty)
			if s.Truth.Expect == ExpectInconclusive && c.Tool == "get_tcp_info" && c.Observed {
				c.Satisfied = false // a later empty snapshot cannot erase a measurement
			}
		}
	}
	return &InvestigationProcess{AnswerVerdict: verdict, Checks: checks}
}

// A port aggregate, historical summary or peer hint cannot replace
// a timestamped snapshot for this exact client endpoint.
func targetPrefetch(st agent.Step, check *Diagnostic) bool {
	var a struct {
		Host, Direction, Gap string
		RemoteIP             string `json:"remote_ip"`
		Port                 uint16
		PeerUnverified       bool `json:"peer_unverified"`
	}
	endpoint, err := netip.ParseAddrPort(check.Remote)
	return err == nil && json.Unmarshal(st.Arguments, &a) == nil && a.Direction == "client" && !a.PeerUnverified &&
		a.Gap == "" && strings.EqualFold(a.Host, check.Host) && a.RemoteIP == endpoint.Addr().String() &&
		a.Port == endpoint.Port() && st.Observation != investigate.ObservationTransportCorroboration
}

func diagnosticResult(s Scenario, st agent.Step) (observed, empty, decisive bool) {
	check := s.Truth.Diagnostic
	start := cmp.Or(s.Truth.Down, s.Incident.StartedAt)
	end := s.Now
	if up := s.Truth.Up; !up.IsZero() && up.Before(end) {
		end = up
	}
	inWindow := func(at time.Time) bool {
		return !start.IsZero() && !at.Before(start) && !at.After(end) &&
			(st.Span == nil || (st.Span.Start.IsZero() || !at.Before(st.Span.Start)) &&
				(st.Span.End.IsZero() || !at.After(st.Span.End)))
	}
	body := []byte(st.ResultContent())
	gap := s.Truth.Expect == ExpectInconclusive
	switch st.Name {
	case "get_tcp_info", investigate.TransportCheckName:
		var obs struct {
			Host    string `json:"host"`
			Matched *int   `json:"matched"` // distinguish explicit zero from a missing count
			edgeproto.TCPInfoSnapshot
		}
		if json.Unmarshal(body, &obs) != nil || check.Host == "" || check.Remote == "" ||
			obs.Matched == nil || obs.Remote != check.Remote || !inWindow(obs.ObservedAt) || obs.ScanLimited || obs.RTTUnavailable != "" {
			return
		}
		if st.Name == investigate.TransportCheckName {
			obs.Host = cmp.Or(obs.Host, check.Host) // container snapshot, host verified in prefetch arguments
		}
		if !strings.EqualFold(obs.Host, check.Host) {
			return
		}
		if st.Observation == agent.ObservationNoData {
			empty = *obs.Matched == 0 && obs.Connections != nil && len(obs.Connections) == 0
			return false, empty, gap && empty
		}
		if *obs.Matched < 1 || st.Observation != "" && st.Observation != investigate.ObservationTransportSnapshot {
			return
		}
		for _, c := range obs.Connections {
			if c.Remote != "" && c.Remote != check.Remote || c.RTTUS == 0 {
				continue
			}
			observed = true
			control := max(c.MinRTTUS, obs.OtherRTT.MaxRTTUS)
			if !gap && check.MinDelayMS > 0 && c.MinRTTUS > 0 && obs.OtherRTT.Count > 0 && obs.OtherRTT.MaxRTTUS > 0 &&
				float64(c.RTTUS)-float64(control) >= check.MinDelayMS*1000 {
				return true, false, true
			}
		}
	case "get_trace":
		type span struct {
			Parent   string   `json:"parent_id"`
			Service  string   `json:"service"`
			Kind     string   `json:"kind"`
			Op       string   `json:"operation"`
			Offset   *float64 `json:"offset_ms"`
			Duration *float64 `json:"duration_ms"`
		}
		var trace struct {
			ID    string    `json:"trace_id"`
			Start time.Time `json:"start"`
			Count int       `json:"span_count"`
			Spans []span    `json:"spans"`
		}
		if st.Observation != "" || json.Unmarshal(body, &trace) != nil || !inWindow(trace.Start) || check.Caller == "" {
			return
		}
		observed = slices.ContainsFunc(trace.Spans, func(p span) bool {
			return p.Service == check.Caller && p.Duration != nil && *p.Duration > 0
		})
		if gap {
			if !observed || check.TraceID == "" || trace.ID != check.TraceID {
				return false, false, false
			}
			root := trace.Spans[0]
			return true, false, trace.Count == 1 && len(trace.Spans) == 1 && root.Parent == "" && root.Kind == "internal" &&
				check.MinDelayMS > 0 && *root.Duration >= check.MinDelayMS
		}
		if check.Remote == "" || check.MinDelayMS <= 0 {
			return
		}
		// The wait and outbound call must belong to the same caller operation, with the
		// explicitly instrumented connection wait ending before the send.
		for _, wait := range trace.Spans {
			if wait.Service != check.Caller || wait.Kind != "internal" || wait.Op != "connection_pool.acquire.wait" ||
				wait.Parent == "" || wait.Offset == nil || *wait.Offset < 0 || wait.Duration == nil || *wait.Duration < check.MinDelayMS ||
				!inWindow(trace.Start.Add(time.Duration(*wait.Offset*float64(time.Millisecond)))) {
				continue
			}
			if slices.ContainsFunc(trace.Spans, func(send span) bool {
				return send.Parent == wait.Parent && send.Service == wait.Service && send.Kind == "client" &&
					mentions(send.Op, check.Remote) && send.Offset != nil && *send.Offset >= *wait.Offset+*wait.Duration &&
					inWindow(trace.Start.Add(time.Duration(*send.Offset*float64(time.Millisecond))))
			}) {
				return true, false, true
			}
		}
	}
	return
}
