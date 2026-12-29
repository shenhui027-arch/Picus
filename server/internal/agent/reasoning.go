package agent

import (
	"encoding/json"

	"picus/internal/llm"
)

// MaxStoredReasoning is the most thinking (text and state together, in bytes) one model turn or
// reply keeps. A larger one is not kept at all, never cut: a cut state could not go back to the
// service, and a cut text is not what the model thought.
const MaxStoredReasoning = 64 << 10

// StorableReasoning is r as it may be stored: nil when there is none or it is too large to keep.
func StorableReasoning(r *llm.Reasoning) *llm.Reasoning {
	if r == nil || (r.Text == "" && len(r.State) == 0) || len(r.Text)+len(r.State) > MaxStoredReasoning {
		return nil
	}
	return r
}

// ReasoningParams are the values of the columns reasoning_text and reasoning_state for r: both NULL
// when it may not be stored. The state goes in as bytes, exactly as it came.
func ReasoningParams(r *llm.Reasoning) (text, state any) {
	r = StorableReasoning(r)
	if r == nil {
		return nil, nil
	}
	var raw []byte
	if len(r.State) > 0 {
		raw = []byte(r.State)
	}
	return clean(r.Text), raw
}

// ReasoningFrom reads the columns reasoning_text and reasoning_state back; nil when both are NULL.
func ReasoningFrom(text *string, state []byte) *llm.Reasoning {
	if text == nil && state == nil {
		return nil
	}
	r := &llm.Reasoning{}
	if text != nil {
		r.Text = *text
	}
	if len(state) > 0 {
		r.State = state
	}
	return r
}

// StepUsage records how one model turn ended and what it cost. Token counts sum all reported
// usage, including empty responses and failed attempts, which the service can bill as usual.
// A nil field means the value is unknown. The stop reasons come from the last response of a
// successful turn. Step.Retries counts retries after passing failures or empty answers.
type StepUsage struct {
	StopReason       *string `json:"stop_reason"`     // one of the llm.Stop… values
	StopReasonRaw    *string `json:"stop_reason_raw"` // as the service wrote it; StopReason was mapped from it
	InputTokens      *int    `json:"input_tokens"`
	OutputTokens     *int    `json:"output_tokens"`
	CacheReadTokens  *int    `json:"cache_read_tokens"`
	CacheWriteTokens *int    `json:"cache_write_tokens"`
	ThinkingTokens   *int    `json:"thinking_tokens"`
	ToolCalls        *int    `json:"tool_calls"` // calls requested by the model in its accepted response

	// ContextParts is what the last request of the turn was made of, as the engine measured it
	// before sending it. CacheReadTokens can be a subtotal if some attempts did not report it.
	ContextParts  *ContextParts    `json:"context_parts"`
	UsageCoverage *llm.UsageCounts `json:"usage_coverage,omitempty"`

	cacheReadComplete bool
}

type usageTotal struct {
	llm.Usage
	coverage            llm.UsageCounts
	cacheReadIncomplete bool
}

func (u usageTotal) budgetInput() int64 {
	return int64(u.InputTokens) + u.coverage.EstimatedInputTokens
}

func (u *usageTotal) merge(other usageTotal) {
	addUsage(u, other.Usage)
	u.coverage = u.coverage.Plus(other.coverage)
	u.cacheReadIncomplete = u.cacheReadIncomplete || other.cacheReadIncomplete
}

func attemptUsage(reported llm.Usage, estimate int) usageTotal {
	u := usageTotal{Usage: reported}
	if reported.HasTokenCounts() {
		u.coverage.ReportedCalls = 1
	} else {
		u.coverage.MissingCalls = 1
	}
	if reported.InputTokens == 0 {
		// Cache coverage applies only to reported input, never to budget estimates.
		u.coverage.EstimatedInputTokens = int64(estimate)
	}
	return u
}

func (u usageTotal) cacheReadComplete() bool {
	return u.InputTokens > 0 && u.CacheRead != nil && !u.cacheReadIncomplete
}

// addUsage preserves reported subtotals and tracks whether the cache subtotal covers all inputs.
func addUsage(dst *usageTotal, u llm.Usage) {
	if u.InputTokens > 0 || u.OutputTokens > 0 {
		dst.OutputMissing = u.OutputMissing && (dst.OutputMissing || (dst.InputTokens == 0 && dst.OutputTokens == 0))
	}
	dst.InputTokens += u.InputTokens
	dst.OutputTokens += u.OutputTokens
	dst.cacheReadIncomplete = dst.cacheReadIncomplete || (u.InputTokens > 0 && u.CacheRead == nil)
	add := func(total, n *int) *int {
		if n == nil {
			return total
		}
		sum := *n
		if total != nil {
			sum += *total
		}
		return &sum
	}
	dst.CacheRead = add(dst.CacheRead, u.CacheRead)
	dst.CacheWrite = add(dst.CacheWrite, u.CacheWrite)
	dst.Thinking = add(dst.Thinking, u.Thinking)
}

// modelUsage preserves each reported subtotal separately. No request has an empty input.
func modelUsage(resp llm.Response, spent llm.Usage, err error) *StepUsage {
	u := &StepUsage{CacheReadTokens: copied(spent.CacheRead), CacheWriteTokens: copied(spent.CacheWrite), ThinkingTokens: copied(spent.Thinking)}
	if err == nil {
		n := len(resp.ToolCalls)
		u.ToolCalls = &n
		if resp.StopReason != "" {
			u.StopReason = &resp.StopReason
			if resp.StopReasonRaw != "" {
				raw := resp.StopReasonRaw
				u.StopReasonRaw = &raw
			}
		}
	}
	if spent.InputTokens > 0 {
		u.InputTokens = &spent.InputTokens
	}
	if spent.OutputTokens > 0 || spent.HasTokenCounts() {
		u.OutputTokens = &spent.OutputTokens
	}
	return u
}

func copied(n *int) *int {
	if n == nil {
		return nil
	}
	v := *n
	return &v
}

// The persisted context JSON carries the coverage proof next to the usage counts. Older rows
// have no proof. ContextParts consumers still read just the request breakdown.
type storedUsageContext struct {
	ContextParts
	CacheReadComplete bool             `json:"cache_read_complete,omitempty"`
	UsageCoverage     *llm.UsageCounts `json:"usage_coverage,omitempty"`
}

// usageParams are the values of the usage columns of a step: all NULL when it has no usage.
func usageParams(u *StepUsage) []any {
	if u == nil {
		return []any{nil, nil, nil, nil, nil, nil, nil, nil, nil}
	}
	var contextParts any
	if u.ContextParts != nil {
		raw, _ := json.Marshal(storedUsageContext{*u.ContextParts, u.cacheReadComplete, u.UsageCoverage})
		contextParts = string(raw)
	}
	return []any{u.StopReason, u.StopReasonRaw, u.InputTokens, u.OutputTokens, u.CacheReadTokens, u.CacheWriteTokens, u.ThinkingTokens, contextParts, u.ToolCalls}
}
