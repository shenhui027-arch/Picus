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

// StepUsage is how one model turn ended and what it cost, as the service reported it. A nil field
// is not known (the service did not say, the call failed, or the step is older than this record),
// which is not the same as 0.
type StepUsage struct {
	StopReason       *string `json:"stop_reason"`     // one of the llm.Stop… values
	StopReasonRaw    *string `json:"stop_reason_raw"` // as the service wrote it; StopReason was mapped from it
	InputTokens      *int    `json:"input_tokens"`
	OutputTokens     *int    `json:"output_tokens"`
	CacheReadTokens  *int    `json:"cache_read_tokens"`
	CacheWriteTokens *int    `json:"cache_write_tokens"`
	ThinkingTokens   *int    `json:"thinking_tokens"`

	// ContextParts is what the request of the turn was made of, as the engine measured it before
	// sending it; InputTokens less CacheReadTokens is the part of it the service read afresh.
	ContextParts *ContextParts `json:"context_parts"`
}

// modelUsage is the record of a model turn that answered resp, or failed with err. Input and output
// are known when the service counted either: no request has an empty input, so two zeros mean it
// said nothing.
func modelUsage(resp llm.Response, err error) *StepUsage {
	u := &StepUsage{CacheReadTokens: copied(resp.Usage.CacheRead), CacheWriteTokens: copied(resp.Usage.CacheWrite), ThinkingTokens: copied(resp.Usage.Thinking)}
	if err == nil && resp.StopReason != "" {
		u.StopReason = &resp.StopReason
		if resp.StopReasonRaw != "" {
			raw := resp.StopReasonRaw
			u.StopReasonRaw = &raw
		}
	}
	if resp.Usage.InputTokens > 0 || resp.Usage.OutputTokens > 0 {
		in, out := resp.Usage.InputTokens, resp.Usage.OutputTokens
		u.InputTokens, u.OutputTokens = &in, &out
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

// usageParams are the values of the usage columns of a step: all NULL when it has no usage.
func usageParams(u *StepUsage) []any {
	if u == nil {
		return []any{nil, nil, nil, nil, nil, nil, nil, nil}
	}
	var contextParts any
	if u.ContextParts != nil {
		raw, _ := json.Marshal(*u.ContextParts)
		contextParts = string(raw)
	}
	return []any{u.StopReason, u.StopReasonRaw, u.InputTokens, u.OutputTokens, u.CacheReadTokens, u.CacheWriteTokens, u.ThinkingTokens, contextParts}
}
