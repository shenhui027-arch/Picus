package agenttools

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"time"

	"picus/internal/agent"
	"picus/internal/auth"
	"picus/internal/rca"
	"picus/internal/telemetry"
)

type rcaErrorOutput struct {
	Service     string   `json:"service"`
	Operation   string   `json:"operation"`
	Peer        string   `json:"peer"`
	Message     string   `json:"message"`
	Share       any      `json:"share"`
	NormalShare any      `json:"normal_share"`
	NormalKnown bool     `json:"normal_known"`
	Traces      int      `json:"traces"`
	TraceIDs    []string `json:"trace_ids"`
}

type rcaSlowOutput struct {
	Service        string   `json:"service"`
	Operation      string   `json:"operation"`
	Peer           string   `json:"peer"`
	Gap            bool     `json:"gap,omitempty"`
	SlowMedianMS   any      `json:"slow_median_ms"`
	NormalMedianMS any      `json:"normal_median_ms"`
	NormalKnown    bool     `json:"normal_known"`
	Share          any      `json:"share"`
	TraceIDs       []string `json:"trace_ids"`
}

type rcaTracesOutput struct {
	rcaEvidenceScope
	Baseline     windowOut        `json:"baseline"`
	AlertAt      string           `json:"alert_at"`
	Sampling     map[string]any   `json:"sampling"`
	Locations    []rcaErrorOutput `json:"locations"`
	Slow         []rcaSlowOutput  `json:"slow"`
	SideBranches []rcaErrorOutput `json:"side_branches"`
	Incomplete   []string         `json:"incomplete"`
	Missing      []string         `json:"missing"`
	Note         string           `json:"note"`

	AmbiguousScope []telemetry.RCAScopeConflict `json:"ambiguous_scope,omitempty"`
}

func rcaExampleIDs(ids []string) []string {
	return append([]string{}, ids[:min(rcaTraceExamples, len(ids))]...)
}

func rcaErrorRows(rows []rca.ErrorStat) []rcaErrorOutput {
	out := make([]rcaErrorOutput, 0, len(rows))
	for _, row := range rows {
		var normalShare any
		if row.NormalKnown {
			normalShare = number(row.NormalShare)
		}
		out = append(out, rcaErrorOutput{row.Service, row.Operation, row.Peer, row.Message, number(row.Share), normalShare, row.NormalKnown, row.Traces, rcaExampleIDs(row.TraceIDs)})
	}
	return out
}

// Client/server wait gaps must remain visible in the brief, since waiting between services is not either service's own work.
func (t *toolset) runTraceErrorSummary(ctx context.Context, user auth.User, raw json.RawMessage) (agent.ToolResult, error) {
	a, fault, q, err := t.rcaRequest(raw)
	if err != nil {
		return agent.ToolResult{}, err
	}
	var resp telemetry.RCATracesResponse
	if err := t.get(ctx, user, "/api/v1/telemetry/rca/traces", q, &resp); err != nil {
		return agent.ToolResult{}, err
	}
	s := resp.Sampling
	out := rcaTracesOutput{
		rcaEvidenceScope: a.scopeOutput(resp.Scoped, resp.ScopeUnverified),
		Baseline:         windowOut{t.formatTime(resp.Baseline.Start), t.formatTime(resp.Baseline.End)},
		AlertAt:          t.formatTime(a.alertAt),
		Sampling: map[string]any{"rule": s.Rule, "slow_rule": s.SlowRule, "slow_threshold_ms": numberPtr(s.SlowThresholdMS),
			"slices": s.Slices, "searches": s.Searches, "fetched": s.Fetched, "bytes_read": s.BytesRead, "limits": s.Limits,
			"failed": resp.Failed, "slow": resp.Slow, "normal": resp.Normal,
			"fault_known": resp.FaultKnown, "fault_unknown": resp.FaultUnknown},
		Slow:       []rcaSlowOutput{},
		Incomplete: append([]string{}, resp.Incomplete...), Missing: append([]string{}, resp.Missing...), Note: rcaNote,
	}
	if conflicts := rcaAmbiguity(a.Service, nil, resp.Ambiguous); len(conflicts) > 0 {
		out.AmbiguousScope = conflicts
		out.Locations, out.SideBranches = []rcaErrorOutput{}, []rcaErrorOutput{}
		out.Note = rcaScopeNote(conflicts) + " " + rcaNote
		res, err := result(out, rcaAmbiguousSummary)
		res.Observation = agent.ObservationAmbiguousScope
		return fault.withSpan(res, err)
	}
	out.Locations, out.SideBranches = rcaErrorRows(resp.Errors), rcaErrorRows(resp.Sides)
	var targets []agent.Target
	for _, row := range out.Locations {
		targets = appendTarget(targets, out.serviceLabels(row.Service, a.Service))
	}
	for _, row := range resp.Slows {
		targets = appendTarget(targets, out.serviceLabels(row.Service, a.Service))
		var normal any
		if row.NormalKnown {
			normal = number(float64(row.NormalMedian) / float64(time.Millisecond))
		}
		out.Slow = append(out.Slow, rcaSlowOutput{row.Service, row.Operation, row.Peer, row.Gap, number(float64(row.SlowMedian) / float64(time.Millisecond)), normal, row.NormalKnown, number(row.Share), rcaExampleIDs(row.TraceIDs)})
	}
	complete := rca.FaultCoverageComplete(resp.FaultKnown, resp.FaultUnknown, s.SlowThresholdMS != nil,
		len(resp.Incomplete) > 0 || len(resp.Missing) > 0, out.ScopeUnverified)
	// A normal sample has no error or slow location. Bind it to the service
	// selected by TraceQL. resp.Services also includes baseline-only spans.
	if len(targets) == 0 && a.Service != "" && complete {
		targets = appendTarget(targets, out.serviceLabels(a.Service, a.Service))
	}
	verdict := t.traceSummaryVerdict(a, fault, resp, complete)
	if err := out.fit(); err != nil {
		return agent.ToolResult{}, err
	}
	summary := fmt.Sprintf("故障窗 %d 条出错、%d 条慢调用链，%d 条故障前基线对照", resp.Failed, resp.Slow, resp.Normal)
	if !rca.HasFaultEvidence(resp.FaultKnown, resp.Failed, resp.Slow) {
		summary = summaryNoTraces
	} else if resp.FaultKnown > 0 {
		slow := fmt.Sprintf("慢调用 %d 条", resp.Slow)
		if s.SlowThresholdMS == nil && resp.Slow == 0 {
			slow = "慢调用无法判定"
		}
		summary = fmt.Sprintf("故障窗根请求可判定 %d 条，出错 %d 条、%s，未知 %d 条，故障前基线 %d 条", resp.FaultKnown, resp.Failed, slow, resp.FaultUnknown, resp.Normal)
	}
	finish := fault.withTargets(targets)
	if verdict != "" {
		return finish(concluded(out, summary, verdict))
	}
	res, err := result(out, summary)
	if resp.FaultKnown > 0 && resp.Failed == 0 && resp.Slow == 0 && !complete {
		res.Observation = agent.ObservationPartialScan
	}
	return finish(res, err)
}

// rcaSubject names what an RCA tool looked at, for a conclusion.
func rcaSubject(service string) string {
	if service == "" {
		return "全部服务"
	}
	return "服务 " + service + " 及其上下游"
}

// A partial sample may establish a failure but cannot rule one out.
func (t *toolset) traceSummaryVerdict(a rcaArgs, fault window, resp telemetry.RCATracesResponse, complete bool) string {
	if t.verdicts.Off || resp.Failed > t.verdicts.TraceErrors || resp.Slow > 0 || len(resp.Errors) > 0 || len(resp.Slows) > 0 {
		return ""
	}
	source := fmt.Sprintf("Tempo，故障窗分片抽样 %d 片", resp.Sampling.Slices)
	if !rca.HasFaultEvidence(resp.FaultKnown, resp.Failed, resp.Slow) {
		blind := append(slices.Clone(resp.Incomplete), resp.Missing...)
		return noDataConclusion("trace_error_summary", rcaSubject(a.Service), t.span(fault), source,
			"故障窗内没有可判定的调用链", "可能没有请求、采样失败或根请求结果未知。", blind...)
	}
	if !complete {
		return ""
	}
	slow := fmt.Sprintf("慢调用阈值 %v ms", number(*resp.Sampling.SlowThresholdMS))
	found := fmt.Sprintf("抽样到的 %d 条调用链里没有出错的、也没有慢调用（%s）", resp.FaultKnown, slow)
	if resp.Failed > 0 {
		found = fmt.Sprintf("抽样到的 %d 条调用链里出错的只有 %d 条，未超过阈值 %d 条，没有慢调用（%s）", resp.FaultKnown, resp.Failed, t.verdicts.TraceErrors, slow)
	}
	return normalConclusion("trace_error_summary", rcaSubject(a.Service), t.span(fault), source, found)
}

func (out *rcaTracesOutput) fit() error {
	const notice = "输出大小受限，已按旁支、过长操作与错误文字、靠后汇总和诊断明细的顺序缩减；可缩小 service 或时间范围补查。"
	shrunk := false
	for stage := 0; ; {
		size, err := logJSONSize(out)
		if err != nil || size <= rcaTracesLimit {
			return err
		}
		if !shrunk {
			out.Incomplete = append(out.Incomplete, notice)
			shrunk = true
		}
		switch stage {
		case 0:
			if len(out.SideBranches) > 0 {
				out.SideBranches = out.SideBranches[:len(out.SideBranches)-1]
			} else {
				stage++
			}
		case 1:
			for i := range out.Locations {
				out.Locations[i].Message = clip(out.Locations[i].Message, rcaBriefRunes)
				out.Locations[i].Operation = clip(out.Locations[i].Operation, rcaBriefRunes)
			}
			for i := range out.Slow {
				out.Slow[i].Operation = clip(out.Slow[i].Operation, rcaBriefRunes)
			}
			stage++
		case 2:
			if len(out.Slow) > 1 {
				out.Slow = out.Slow[:len(out.Slow)-1]
			} else if len(out.Locations) > 1 {
				out.Locations = out.Locations[:len(out.Locations)-1]
			} else {
				stage++
			}
		case 3:
			if len(out.Incomplete) > 1 {
				out.Incomplete = append(out.Incomplete[:len(out.Incomplete)-2], notice)
			} else if len(out.Missing) > 1 {
				out.Missing = out.Missing[:len(out.Missing)-1]
			} else {
				stage++
			}
		case 4:
			for i := range out.Missing {
				out.Missing[i] = clip(out.Missing[i], rcaBriefRunes)
			}
			stage++
		case 5:
			if len(out.Slow) > 0 {
				out.Slow = out.Slow[:0]
			} else if len(out.Locations) > 0 {
				out.Locations = out.Locations[:0]
			} else {
				stage++
			}
		default:
			return userError("调用链汇总超过 6144 字节，请缩小范围后重试")
		}
	}
}
