// Package llm holds the configured language models and talks to them: Anthropic through its own
// API, everything else (DeepSeek, Zhipu, Kimi, a local Ollama or vLLM, ...) through the
// OpenAI-compatible chat completions API. Callers see one Client whatever the provider.
package llm

import (
	"context"
	"encoding/json"
	"errors"
)

// Message roles. The system prompt is not a message; it travels in Request.System.
const (
	RoleUser      = "user"
	RoleAssistant = "assistant"
	RoleTool      = "tool"
)

// Message is one turn of a conversation.
type Message struct {
	Role string
	// Text is what the user or the model said; for RoleTool it is the output of the tool.
	Text string
	// ToolCalls are the calls the model asked for (RoleAssistant only).
	ToolCalls []ToolCall
	// ToolCallID says which call a RoleTool message answers; IsError marks a failed call.
	ToolCallID string
	IsError    bool
	// Reasoning is the thinking the service returned with this answer (Response.Reasoning;
	// RoleAssistant only), nil when there was none. Some services refuse a conversation with tools
	// whose earlier answers come back without it, so it is sent back as it came where the model's
	// profile says so.
	Reasoning *Reasoning
	// MidTurn marks a user message the agent loop adds in the middle of a run: what a person added
	// while it went (steering), or the platform's reminder after an answer that went all into
	// thinking. It does not start a new turn, so the thinking of the answers before it still goes back
	// where the profile replays within the turn only (currentTurn).
	MidTurn bool
}

// Reasoning is the thinking of one answer. Text is what a person may read; State is what the
// service needs back on later requests (Anthropic's signed and redacted thinking blocks), opaque:
// store both and hand them back unchanged, never edit or merge them.
type Reasoning struct {
	Text  string
	State json.RawMessage
}

// ToolCall is the model asking for one tool to be run. Arguments is the JSON the model wrote; it
// is passed on as received and may be malformed, so the caller validates it.
type ToolCall struct {
	ID        string
	Name      string
	Arguments json.RawMessage
}

// ToolSpec describes a tool to the model. Schema is the JSON Schema of its arguments (an object).
type ToolSpec struct {
	Name        string
	Description string
	Schema      json.RawMessage
}

type Request struct {
	System   string
	Messages []Message
	Tools    []ToolSpec
	// MaxTokens is an upper bound on the answer; 0 means OutputCap alone. The cap sent is the
	// smaller of this and OutputCap.
	MaxTokens int
	// InputTokens is the caller's estimate of the input of this request (the agent anchors it on
	// what the service counted for the previous turn); 0 has the client estimate it from the size.
	InputTokens int
	// ToolChoice says whether the model may or must not call a tool: "" lets the model decide;
	// ToolChoiceNone describes the tools (so the model knows what the earlier calls were) but it must
	// answer in text. A tool is never forced (many models refuse that while they think): any other
	// value is taken as "".
	ToolChoice string
	// Reasoning asks for a thinking effort: "" sends no thinking parameter (the model's default), or
	// one of the Reasoning* levels. A level the model does not offer is moved to the nearest one it
	// does (stronger first); a model without thinking gets none.
	Reasoning string
	// OnReasoning, when set, receives the model's thinking text as it streams, for a person to
	// follow; it never becomes part of the answer.
	OnReasoning func(delta string)
	// OnToolInput observes a single call's growing JSON prefix, never a tool
	// result. It is private to the caller; the prefix is untrusted and incomplete.
	OnToolInput func(index int, name, prefix string)
}

// Thinking efforts for Request.Reasoning.
const (
	ReasoningLow    = "low"
	ReasoningMedium = "medium"
	ReasoningHigh   = "high"
	ReasoningXHigh  = "xhigh"
	ReasoningMax    = "max"
)

// ToolChoiceNone in Request.ToolChoice: the tools are described, but the answer must be text.
const ToolChoiceNone = "none"

// Why the model stopped. A stop reason the service gives that is none of these is an error (see
// Classify), not a Response.
const (
	StopEnd     = "end"      // it finished its answer
	StopToolUse = "tool_use" // it wants the tool calls in the response run
	// StopMaxTokens: the answer was cut off at the token limit (OpenAI-compatible finish_reason
	// "length", Anthropic stop_reason "max_tokens"), or at the end of the context window. The
	// Response holds what came before the cut.
	StopMaxTokens = "max_tokens"
	// StopContentFilter: the service withheld or stopped the answer for its content
	// (OpenAI-compatible "content_filter", Anthropic "refusal"). The Response holds what came before.
	StopContentFilter = "content_filter"
	// StopOther is no longer returned by the clients; it stays for callers that name it.
	StopOther = "other"
)

type Usage struct {
	// InputTokens is the whole input, cached parts included.
	InputTokens  int
	OutputTokens int
	// OutputMissing distinguishes an input-only stream from an explicit zero output.
	// A response without either count has the zero Usage as before.
	OutputMissing bool `json:"-"`
	// CacheRead is the part of the input read from the service's prompt cache, CacheWrite the part
	// written to it, Thinking the part of the output spent thinking. nil: the service did not say,
	// which is not the same as 0.
	CacheRead  *int
	CacheWrite *int
	Thinking   *int
}

// HasTokenCounts requires a nonempty input and a reported output, including zero.
func (u Usage) HasTokenCounts() bool { return u.InputTokens > 0 && !u.OutputMissing }

// A failed stream discards the answer, but the provider can still bill counts
// received before it failed. Attach just those counts on every return path.
type streamUsage struct {
	Usage
	outputReported bool
}

func (u *streamUsage) finish(resp *Response) {
	resp.Usage = u.Usage
	resp.Usage.OutputMissing = u.InputTokens > 0 && !u.outputReported
}

// UsageCounts tracks reporting per attempt. Estimates cover only missing input
// and never contribute to provider token counts or prices.
type UsageCounts struct {
	ReportedCalls        int64 `json:"reported_calls"`
	MissingCalls         int64 `json:"missing_calls"`
	EstimatedInputTokens int64 `json:"estimated_input_tokens"`
}

func (c UsageCounts) Plus(other UsageCounts) UsageCounts {
	c.ReportedCalls += other.ReportedCalls
	c.MissingCalls += other.MissingCalls
	c.EstimatedInputTokens += other.EstimatedInputTokens
	return c
}

type Response struct {
	Text string
	// Reasoning is the thinking that came with the answer, apart from the text; nil when there was
	// none. It is not part of the answer; it goes back with it (Message.Reasoning).
	Reasoning  *Reasoning
	ToolCalls  []ToolCall
	StopReason string // one of the Stop… values
	// StopReasonRaw is the stop reason as the service wrote it (finish_reason, stop_reason): what
	// StopReason was mapped from, where several map to one ("end_turn" and "stop_sequence", say).
	StopReasonRaw string
	Usage         Usage
}

// Client is one configured model.
type Client interface {
	// Chat sends the conversation and returns the whole answer of the model. The answer is
	// streamed: onText, when not nil, receives each piece of text as it arrives. The call ends
	// early with the error of ctx when ctx is cancelled or its deadline passes.
	Chat(ctx context.Context, req Request, onText func(delta string)) (Response, error)
}

// ErrNoModel means no usable model is configured for what was asked: none at all, none marked as
// the default for that purpose, or the chosen one is disabled.
var ErrNoModel = errors.New("no model configured")

// What a default model is chosen for.
const (
	PurposeChat          = "chat"          // the assistant page
	PurposeInvestigation = "investigation" // automatic incident investigation
	PurposeFast          = "fast"          // optional lightweight model for compaction and drafting (falls back to chat)
)
