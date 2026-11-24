package investeval

import (
	"cmp"
	"encoding/json"
	"slices"
	"strings"
	"time"

	"picus/internal/agent"
	"picus/internal/edgeproto"
)

func diagnosticVerified(s Scenario, st agent.Step) bool {
	check := s.Truth.Diagnostic
	if check == nil || check.MinDelayMS <= 0 {
		return false
	}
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
	body := []byte(cmp.Or(st.FullResult, st.Result))
	switch st.Name {
	case "get_tcp_info":
		var obs struct {
			Host string `json:"host"`
			edgeproto.TCPInfoSnapshot
		}
		if json.Unmarshal(body, &obs) != nil || check.Host == "" || check.Remote == "" ||
			!strings.EqualFold(obs.Host, check.Host) || obs.Remote != check.Remote || !inWindow(obs.ObservedAt) ||
			obs.Matched < 1 || obs.OtherRTT.Count < 1 || obs.OtherRTT.MaxRTTUS == 0 {
			return false
		}
		return slices.ContainsFunc(obs.Connections, func(c edgeproto.TCPInfoSample) bool {
			control := max(c.MinRTTUS, obs.OtherRTT.MaxRTTUS)
			return float64(c.RTTUS)-float64(control) >= check.MinDelayMS*1000
		})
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
			Start time.Time `json:"start"`
			Spans []span    `json:"spans"`
		}
		if json.Unmarshal(body, &trace) != nil || trace.Start.IsZero() || check.Caller == "" || check.Remote == "" {
			return false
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
				return true
			}
		}
	}
	return false
}
