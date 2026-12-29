package telemetry

import (
	"sort"
	"strings"
	"time"

	"picus/internal/rca"
)

type rcaTraceSample struct {
	trace rca.Trace
	class rca.SpanStatus
}

func rcaTraceTopology(samples map[string]rcaTraceSample) ([]RCATraceCall, []string) {
	calls := make(map[[2]string]RCATraceCall)
	services := make(map[string]bool)
	add := func(client, server, connectionType string) {
		if client == "" || server == "" || client == server {
			return
		}
		key := [2]string{client, server}
		if previous, ok := calls[key]; ok && previous.ConnectionType != "" {
			return
		}
		calls[key] = RCATraceCall{Client: client, Server: server, ConnectionType: connectionType}
	}
	for _, sample := range samples {
		parents := make(map[string]rca.Span, len(sample.trace.Spans))
		for _, span := range sample.trace.Spans {
			parents[span.ID] = span
			if span.Service != "" {
				services[span.Service] = true
			}
		}
		for _, span := range sample.trace.Spans {
			if strings.EqualFold(span.Kind, "client") || strings.EqualFold(span.Kind, "producer") {
				connectionType := ""
				if span.DBSystem != "" {
					connectionType = "database"
				} else if span.MessagingSystem != "" {
					connectionType = "messaging_system"
				}
				add(span.Service, span.Peer, connectionType)
			}
			if strings.EqualFold(span.Kind, "server") || strings.EqualFold(span.Kind, "consumer") {
				if parent, ok := parents[span.Parent]; span.Parent != "" && ok {
					add(parent.Service, span.Service, "")
				}
			}
		}
	}
	result := make([]RCATraceCall, 0, len(calls))
	for _, call := range calls {
		result = append(result, call)
	}
	sort.Slice(result, func(i, j int) bool {
		if result[i].Client != result[j].Client {
			return result[i].Client < result[j].Client
		}
		return result[i].Server < result[j].Server
	})
	names := make([]string, 0, len(services))
	for name := range services {
		names = append(names, name)
	}
	sort.Strings(names)
	return result, names
}

// All accepted samples describe dependencies. Only failed and slow requests
// identify fault objects, while unknown reads still count against fault coverage.
func (body *RCATracesResponse) summarize(
	failed, slow, normal []rca.Trace, alertAt time.Time,
	samples map[string]rcaTraceSample, faultReads map[string]rca.SpanStatus,
) {
	for _, class := range faultReads {
		if class == rca.SpanUnknown {
			body.FaultUnknown++
		} else {
			body.FaultKnown++
		}
	}
	summary := rca.SummarizeTraces(failed, slow, normal, alertAt)
	body.Calls, body.Services = rcaTraceTopology(samples)
	faultSamples := make(map[string]rcaTraceSample, len(failed)+len(slow))
	for _, traces := range [][]rca.Trace{failed, slow} {
		for _, trace := range traces {
			if _, seen := faultSamples[trace.ID]; seen {
				continue
			}
			faultSamples[trace.ID] = rcaTraceSample{trace: trace}
			if !trace.Partial {
				body.FaultSamples++
			}
		}
	}
	faultCalls, faultServices := rcaTraceTopology(faultSamples)
	faultObjects := make(map[string]bool, len(faultServices)+len(faultCalls))
	for _, name := range faultServices {
		faultObjects[name] = true
	}
	for _, call := range faultCalls {
		faultObjects[call.Client] = true
		faultObjects[call.Server] = true
		faultObjects[rca.EdgeName(call.Client, call.Server)] = true
	}
	body.FaultObjects = rcaNames(faultObjects)
	body.Failed, body.Slow, body.Normal = summary.Failed, summary.Slow, summary.Normal
	if summary.Errors != nil {
		body.Errors = summary.Errors
	}
	if summary.Sides != nil {
		body.Sides = summary.Sides
	}
	if summary.Slows != nil {
		body.Slows = summary.Slows
	}
}
