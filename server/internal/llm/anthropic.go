package llm

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"strings"

	"github.com/anthropics/anthropic-sdk-go"
	"github.com/anthropics/anthropic-sdk-go/option"

	"picus/internal/llm/catalog"
)

type anthropicClient struct {
	clientBase
	client anthropic.Client
}

// newAnthropic talks to the Anthropic Messages API, at baseURL when given (a proxy or a compatible gateway).
func newAnthropic(baseURL, model, key string, p catalog.Profile, log *slog.Logger) *anthropicClient {
	return &anthropicClient{
		clientBase: clientBase{model: model, key: key, profile: p, timeout: callTimeout, log: log},
		client:     anthropicSDK(baseURL, key),
	}
}

func anthropicSDK(baseURL, key string) anthropic.Client {
	opts := []option.RequestOption{
		// The environment (ANTHROPIC_API_KEY, ANTHROPIC_BASE_URL, ...) must not leak into a configured model.
		option.WithoutEnvironmentDefaults(),
		option.WithHTTPClient(newHTTPClient()),
		option.WithMaxRetries(providerRetries),
	}
	if baseURL != "" {
		opts = append(opts, option.WithBaseURL(baseURL))
	}
	if key != "" {
		opts = append(opts, option.WithAPIKey(key))
	}
	return anthropic.NewClient(opts...)
}

func (c *anthropicClient) Chat(ctx context.Context, req Request, onText func(string)) (Response, error) {
	return c.call(ctx, req, onText, c.chat)
}

func (c *anthropicClient) chat(ctx context.Context, req Request, onText func(string)) (Response, error) {
	effort, value := c.effort(req, catalog.FormatBudget, catalog.FormatAdaptive)
	limit := c.answerCap(req)
	budget := 0
	if effort != "" && c.profile.Thinking.Format == catalog.FormatBudget {
		if budget = thinkingBudget(limit, c.profile.Thinking.Budgets[effort]); budget == 0 {
			effort = ""
		}
	}

	params := c.buildParams(req, effort, value, limit, budget)
	return c.stream(ctx, params, req, onText)
}

func (c *anthropicClient) buildParams(req Request, effort catalog.Level, value string, limit, budget int) anthropic.MessageNewParams {
	params := anthropic.MessageNewParams{
		Model:     anthropic.Model(c.model),
		MaxTokens: int64(limit),
		Messages:  anthropicMessages(req.Messages, c.replayFrom(req)),
	}
	if req.System != "" {
		params.System = []anthropic.TextBlockParam{{Text: req.System}}
	}
	for _, t := range req.Tools {
		properties, required, extra := splitSchema(t.Schema)
		tool := anthropic.ToolParam{
			Name:        t.Name,
			InputSchema: anthropic.ToolInputSchemaParam{Properties: properties, Required: required, ExtraFields: extra},
		}
		if t.Description != "" {
			tool.Description = anthropic.String(t.Description)
		}
		params.Tools = append(params.Tools, anthropic.ToolUnionParam{OfTool: &tool})
	}
	applyAnthropicCacheControl(&params)
	if toolChoice(req) == ToolChoiceNone {
		params.ToolChoice = anthropic.ToolChoiceUnionParam{OfNone: &anthropic.ToolChoiceNoneParam{}}
	}
	switch {
	case effort == "":
	case c.profile.Thinking.Format == catalog.FormatBudget:
		params.Thinking = anthropic.ThinkingConfigParamOfEnabled(int64(budget))
	case c.profile.Thinking.Format == catalog.FormatAdaptive:
		// The model decides how long to think; the effort steers it. Sent as plain JSON so that the
		// request does not depend on how the SDK version names these two.
		params.SetExtraFields(map[string]any{
			"thinking":      map[string]any{"type": "adaptive"},
			"output_config": map[string]any{"effort": value},
		})
	}
	return params
}

// applyAnthropicCacheControl attaches ephemeral prompt-cache breakpoints to the static prefix
// (last system block and last tool definition) and to the last content block of the penultimate
// user/tool-result message so multi-turn conversations reuse Anthropic's prompt cache.
func applyAnthropicCacheControl(params *anthropic.MessageNewParams) {
	ephemeral := anthropic.NewCacheControlEphemeralParam()
	if n := len(params.System); n > 0 {
		params.System[n-1].CacheControl = ephemeral
	}
	if n := len(params.Tools); n > 0 && params.Tools[n-1].OfTool != nil {
		params.Tools[n-1].OfTool.CacheControl = ephemeral
	}
	lastUser, prevUser := -1, -1
	for i := range params.Messages {
		if params.Messages[i].Role == anthropic.MessageParamRoleUser && len(params.Messages[i].Content) > 0 {
			prevUser = lastUser
			lastUser = i
		}
	}
	if prevUser >= 0 {
		blocks := params.Messages[prevUser].Content
		if cc := blocks[len(blocks)-1].GetCacheControl(); cc != nil {
			*cc = ephemeral
		}
	}
}

// thinkingBudget is the budget a budget-style request thinks with under a cap of maxTokens. The API
// wants the budget below max_tokens and at least minThinkingBudget, and max_tokens is the cap the
// request was given, so the budget shrinks to fit, leaving minAnswer for the answer; 0 (no
// thinking) when it cannot.
func thinkingBudget(maxTokens, budget int) int {
	budget = min(budget, maxTokens-minAnswer)
	if budget < minThinkingBudget {
		return 0
	}
	return budget
}

func (c *anthropicClient) stream(ctx context.Context, params anthropic.MessageNewParams, req Request, onText func(string)) (resp Response, err error) {
	onReasoning := req.OnReasoning
	stream := c.client.Messages.NewStreaming(ctx, params)
	defer stream.Close()

	var (
		text          strings.Builder
		reasoning     strings.Builder
		blocks        = map[int64]*pendingCall{}
		order         []int64
		thoughts      = map[int64]*thought{}
		thoughtOrder  []int64
		spent         streamUsage
		stopReason    string
		stopped       bool
		responseBytes int
	)
	defer spent.finish(&resp)
	for stream.Next() {
		event := stream.Current()
		switch event.Type {
		case "message_start":
			u := event.Message.Usage
			spent.InputTokens = int(u.InputTokens + u.CacheCreationInputTokens + u.CacheReadInputTokens)
			spent.OutputTokens = int(u.OutputTokens)
			obj := usageObject(event.RawJSON(), "message", "usage")
			spent.outputReported = intAt(obj, "output_tokens") != nil
			anthropicUsage(&spent.Usage, obj)
		case "content_block_start":
			switch event.ContentBlock.Type {
			case "tool_use":
				if len(order) >= maxToolCallsPerResponse {
					return Response{}, errTooLarge
				}
				responseBytes += len(event.ContentBlock.Name)
				if responseBytes > maxResponseBytes {
					return Response{}, errTooLarge
				}
				blocks[event.Index] = &pendingCall{id: event.ContentBlock.ID, name: event.ContentBlock.Name}
				order = append(order, event.Index)
			case "thinking", "redacted_thinking":
				// Read from the event itself: the redacted block comes whole, with no deltas after it.
				var start struct {
					Block thought `json:"content_block"`
				}
				_ = json.Unmarshal([]byte(event.RawJSON()), &start)
				t := &thought{Type: string(event.ContentBlock.Type), Thinking: start.Block.Thinking, Signature: start.Block.Signature, Data: start.Block.Data}
				responseBytes += len(t.Thinking) + len(t.Signature) + len(t.Data)
				if responseBytes > maxResponseBytes {
					return Response{}, errTooLarge
				}
				if t.Thinking != "" {
					reasoning.WriteString(t.Thinking)
					if onReasoning != nil {
						onReasoning(t.Thinking)
					}
				}
				thoughts[event.Index] = t
				thoughtOrder = append(thoughtOrder, event.Index)
			}
		case "content_block_delta":
			switch event.Delta.Type {
			case "text_delta":
				if event.Delta.Text != "" {
					responseBytes += len(event.Delta.Text)
					text.WriteString(event.Delta.Text)
					if text.Len() > maxAnswerBytes || responseBytes > maxResponseBytes {
						return Response{}, errTooLarge
					}
					if onText != nil {
						onText(event.Delta.Text)
					}
				}
			case "thinking_delta":
				// Shown to whoever follows the run; never part of the answer.
				if d := event.Delta.Thinking; d != "" {
					responseBytes += len(d)
					reasoning.WriteString(d)
					if reasoning.Len() > maxAnswerBytes || responseBytes > maxResponseBytes {
						return Response{}, errTooLarge
					}
					if t := thoughts[event.Index]; t != nil {
						t.Thinking += d
					}
					if onReasoning != nil {
						onReasoning(d)
					}
				}
			case "signature_delta":
				// The signature that lets the block go back unchanged; it comes just before the
				// block ends.
				var delta struct {
					Delta struct {
						Signature string `json:"signature"`
					} `json:"delta"`
				}
				_ = json.Unmarshal([]byte(event.RawJSON()), &delta)
				responseBytes += len(delta.Delta.Signature)
				if responseBytes > maxResponseBytes {
					return Response{}, errTooLarge
				}
				if t := thoughts[event.Index]; t != nil {
					t.Signature += delta.Delta.Signature
				}
			case "input_json_delta":
				if b := blocks[event.Index]; b != nil {
					responseBytes += len(event.Delta.PartialJSON)
					b.args.WriteString(event.Delta.PartialJSON)
					if b.args.Len() > maxArgumentBytes || responseBytes > maxResponseBytes {
						return Response{}, errTooLarge
					}
					if req.OnToolInput != nil && event.Delta.PartialJSON != "" {
						req.OnToolInput(int(event.Index), b.name, b.args.String())
					}
				}
			}
		case "message_delta":
			stopReason = string(event.Delta.StopReason)
			stopped = true
			if event.Usage.OutputTokens > 0 {
				spent.OutputTokens = int(event.Usage.OutputTokens)
			}
			if event.Usage.InputTokens > 0 {
				spent.InputTokens = int(event.Usage.InputTokens + event.Usage.CacheCreationInputTokens + event.Usage.CacheReadInputTokens)
			}
			obj := usageObject(event.RawJSON(), "usage")
			spent.outputReported = spent.outputReported || intAt(obj, "output_tokens") != nil
			anthropicUsage(&spent.Usage, obj)
		}
	}
	if err := stream.Err(); err != nil {
		return Response{}, anthropicFailure(ctx, err, c.key)
	}
	if err := ctx.Err(); err != nil {
		return Response{}, err
	}
	if !stopped {
		return Response{}, errTruncated
	}
	stop, err := stopOf(stopReason, anthropicStops, anthropicInterrupted)
	if err != nil {
		return Response{}, err
	}
	resp.StopReason, resp.StopReasonRaw = stop, stopReason
	resp.Text = text.String()
	if len(thoughtOrder) > 0 {
		state := make([]thought, 0, len(thoughtOrder))
		for _, idx := range thoughtOrder {
			state = append(state, *thoughts[idx])
		}
		resp.Reasoning = &Reasoning{Text: reasoning.String()}
		resp.Reasoning.State, _ = json.Marshal(state)
	}
	for _, idx := range order {
		resp.ToolCalls = append(resp.ToolCalls, blocks[idx].call())
	}
	return resp, nil
}

// anthropicUsage takes the cache and thinking counts from a usage object of the stream, where
// present (message_delta counts are running totals, so a later one replaces an earlier one).
func anthropicUsage(u *Usage, obj map[string]any) {
	if obj == nil {
		return
	}
	if v := intAt(obj, "cache_read_input_tokens"); v != nil {
		u.CacheRead = v
	}
	if v := intAt(obj, "cache_creation_input_tokens"); v != nil {
		u.CacheWrite = v
	}
	if v := intAt(obj, "output_tokens_details.thinking_tokens"); v != nil {
		u.Thinking = v
	}
}

// thought is one thinking block of an answer as it goes into Reasoning.State and comes back in
// it: a thinking block with its signature, or a redacted one.
type thought struct {
	Type      string `json:"type"`
	Thinking  string `json:"thinking,omitempty"`
	Signature string `json:"signature,omitempty"`
	Data      string `json:"data,omitempty"`
}

// thoughtBlocks are the blocks of a Reasoning.State as the API takes them back, in their order;
// nil when the state is not one of ours.
func thoughtBlocks(state json.RawMessage) []anthropic.ContentBlockParamUnion {
	var thoughts []thought
	if len(state) == 0 || json.Unmarshal(state, &thoughts) != nil {
		return nil
	}
	var out []anthropic.ContentBlockParamUnion
	for _, t := range thoughts {
		switch t.Type {
		case "thinking":
			out = append(out, anthropic.ContentBlockParamUnion{OfThinking: &anthropic.ThinkingBlockParam{Signature: t.Signature, Thinking: t.Thinking}})
		case "redacted_thinking":
			out = append(out, anthropic.ContentBlockParamUnion{OfRedactedThinking: &anthropic.RedactedThinkingBlockParam{Data: t.Data}})
		}
	}
	return out
}

// minAnswer is what a thinking budget leaves of max_tokens for the answer itself.
const minAnswer = 1024

// anthropicFailure prefers the error of the context (cancelled, timed out) over the transport error it caused.
func anthropicFailure(ctx context.Context, err error, key string) error {
	if ctxErr := ctx.Err(); ctxErr != nil {
		return ctxErr
	}
	var own *Error
	if errors.As(err, &own) {
		return own
	}
	var apiErr *anthropic.Error
	if errors.As(err, &apiErr) {
		var header http.Header
		if apiErr.Response != nil {
			header = apiErr.Response.Header
		}
		return apiError(apiErr.StatusCode, apiErr.RawJSON(), key, header, err)
	}
	return hideKey(err, key)
}

var (
	// anthropicStops are the stop reasons that end an answer.
	anthropicStops = map[string]string{
		"end_turn": StopEnd, "stop_sequence": StopEnd, "tool_use": StopToolUse,
		"max_tokens": StopMaxTokens, "model_context_window_exceeded": StopMaxTokens, "refusal": StopContentFilter,
	}
	// anthropicInterrupted: pause_turn ends a turn that server-side tools have not finished. No
	// server tools are sent, so it can only mean the turn was broken off; the request may be retried.
	anthropicInterrupted = map[string]bool{"pause_turn": true}
)

// anthropicMessages converts the conversation. Tool results travel in user messages, and consecutive
// ones share one message, as the API wants all results of a turn together. The thinking blocks of an
// answer at or after replayFrom go back in front of it, unchanged and in their order, as the API
// wants them (required within a tool-use turn).
func anthropicMessages(in []Message, replayFrom int) []anthropic.MessageParam {
	var out []anthropic.MessageParam
	for i, m := range in {
		switch m.Role {
		case RoleAssistant:
			if m.Text == "" && len(m.ToolCalls) == 0 {
				// An answer that went all into thinking says nothing and calls nothing: it goes without its
				// thinking too, which the API takes only beside content, and the user message after it
				// (MidTurn) joins the tool results before it.
				continue
			}
			var blocks []anthropic.ContentBlockParamUnion
			if i >= replayFrom && m.Reasoning != nil {
				blocks = append(blocks, thoughtBlocks(m.Reasoning.State)...)
			}
			if m.Text != "" {
				blocks = append(blocks, anthropic.NewTextBlock(m.Text))
			}
			for _, tc := range m.ToolCalls {
				// The API rejects an input that is not a JSON object; a malformed one is sent as empty.
				input := tc.Arguments
				if !validObject(input) {
					input = json.RawMessage(`{}`)
				}
				blocks = append(blocks, anthropic.NewToolUseBlock(tc.ID, input, tc.Name))
			}
			if len(blocks) > 0 {
				out = append(out, anthropic.NewAssistantMessage(blocks...))
			}
		case RoleTool:
			content := m.Text
			if content == "" {
				content = "(no output)"
			}
			out = appendUser(out, anthropic.NewToolResultBlock(m.ToolCallID, content, m.IsError))
		default:
			if m.Text != "" {
				out = appendUser(out, anthropic.NewTextBlock(m.Text))
			}
		}
	}
	return out
}

func appendUser(out []anthropic.MessageParam, block anthropic.ContentBlockParamUnion) []anthropic.MessageParam {
	if n := len(out); n > 0 && out[n-1].Role == anthropic.MessageParamRoleUser {
		out[n-1].Content = append(out[n-1].Content, block)
		return out
	}
	return append(out, anthropic.NewUserMessage(block))
}

func validObject(raw json.RawMessage) bool {
	var v map[string]json.RawMessage
	return json.Unmarshal(raw, &v) == nil
}

// pendingCall is a tool call whose arguments arrive in pieces.
type pendingCall struct {
	id, name string
	args     strings.Builder
}

func (p *pendingCall) call() ToolCall {
	return ToolCall{ID: p.id, Name: p.name, Arguments: arguments(p.args.String())}
}
