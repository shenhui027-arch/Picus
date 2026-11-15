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
	// Reasoning is the thinking text an OpenAI-compatible service returned with this answer
	// (reasoning_content; RoleAssistant only). DeepSeek and Kimi refuse a conversation with tools
	// whose earlier answers come back without it, so it is sent back as it came.
	Reasoning string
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
	System    string
	Messages  []Message
	Tools     []ToolSpec
	MaxTokens int // upper bound on the answer; 0 means the default of the client
	// ToolChoice says whether the model may, must or must not call a tool: "" lets the model decide;
	// ToolChoiceNone describes the tools (so the model knows what the earlier calls were) but it must
	// answer in text; any other value is the name of the tool it must call.
	ToolChoice string
	// Reasoning asks for a thinking effort: "" (not specified) or one of the Reasoning* levels the
	// model offers (ReasoningLevels). It is only sent to models configured as supporting it.
	Reasoning string
	// OnReasoning, when set, receives the model's thinking text as it streams, for a person to
	// follow; it never becomes part of the answer.
	OnReasoning func(delta string)
}

// Thinking efforts for Request.Reasoning.
const (
	ReasoningLow    = "low"
	ReasoningMedium = "medium"
	ReasoningHigh   = "high"
	ReasoningMax    = "max"
)

// ToolChoiceNone in Request.ToolChoice: the tools are described, but the answer must be text.
const ToolChoiceNone = "none"

// Why the model stopped.
const (
	StopEnd     = "end"      // it finished its answer
	StopToolUse = "tool_use" // it wants the tool calls in the response run
	// StopMaxTokens: the answer was cut off at the token limit (OpenAI-compatible finish_reason
	// "length", Anthropic stop_reason "max_tokens"). The Response holds what came before the cut.
	StopMaxTokens = "max_tokens"
	StopOther     = "other"
)

type Usage struct {
	InputTokens  int
	OutputTokens int
}

type Response struct {
	Text string
	// Reasoning is the thinking text that came with the answer, if the service sends it apart from
	// the text (reasoning_content). It is not shown; it goes back with the answer (Message.Reasoning).
	Reasoning  string
	ToolCalls  []ToolCall
	StopReason string
	Usage      Usage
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
)
