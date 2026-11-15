package llm

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/anthropics/anthropic-sdk-go"
	"github.com/anthropics/anthropic-sdk-go/option"
)

type anthropicClient struct {
	client    anthropic.Client
	model     string
	key       string
	reasoning bool // the model takes a thinking effort
	maxOutput int  // the answer cap; 0: anthropicDefaultOutput
	timeout   time.Duration
}

// newAnthropic talks to the Anthropic Messages API, at baseURL when given (a proxy or a compatible gateway).
func newAnthropic(baseURL, model, key string, reasoning bool, maxOutput int) *anthropicClient {
	return &anthropicClient{client: anthropicSDK(baseURL, key), model: model, key: key, reasoning: reasoning, maxOutput: maxOutput, timeout: callTimeout}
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
	ctx, cancel := context.WithTimeout(ctx, c.timeout)
	defer cancel()

	params := anthropic.MessageNewParams{
		Model:     anthropic.Model(c.model),
		MaxTokens: int64(answerCap(req.MaxTokens, c.maxOutput)),
		Messages:  anthropicMessages(req.Messages),
	}
	if params.MaxTokens <= 0 {
		params.MaxTokens = anthropicDefaultOutput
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

	if len(req.Tools) > 0 && req.ToolChoice != "" {
		if req.ToolChoice == ToolChoiceNone {
			params.ToolChoice = anthropic.ToolChoiceUnionParam{OfNone: &anthropic.ToolChoiceNoneParam{}}
		} else {
			params.ToolChoice = anthropic.ToolChoiceParamOfTool(req.ToolChoice)
		}
	}
	c.think(&params, req)
	stream := c.client.Messages.NewStreaming(ctx, params)
	defer stream.Close()
	onReasoning := req.OnReasoning

	var (
		text          strings.Builder
		blocks        = map[int64]*pendingCall{}
		order         []int64
		resp          Response
		stopped       bool
		responseBytes int
	)
	for stream.Next() {
		event := stream.Current()
		switch event.Type {
		case "message_start":
			u := event.Message.Usage
			resp.Usage.InputTokens = int(u.InputTokens + u.CacheCreationInputTokens + u.CacheReadInputTokens)
			resp.Usage.OutputTokens = int(u.OutputTokens)
		case "content_block_start":
			if event.ContentBlock.Type == "tool_use" {
				if len(order) >= maxToolCallsPerResponse {
					return Response{}, errTooLarge
				}
				responseBytes += len(event.ContentBlock.Name)
				if responseBytes > maxResponseBytes {
					return Response{}, errTooLarge
				}
				blocks[event.Index] = &pendingCall{id: event.ContentBlock.ID, name: event.ContentBlock.Name}
				order = append(order, event.Index)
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
				if event.Delta.Thinking != "" && onReasoning != nil {
					onReasoning(event.Delta.Thinking)
				}
			case "input_json_delta":
				if b := blocks[event.Index]; b != nil {
					responseBytes += len(event.Delta.PartialJSON)
					b.args.WriteString(event.Delta.PartialJSON)
					if b.args.Len() > maxArgumentBytes || responseBytes > maxResponseBytes {
						return Response{}, errTooLarge
					}
				}
			}
		case "message_delta":
			resp.StopReason = anthropicStop(string(event.Delta.StopReason))
			stopped = true
			if event.Usage.OutputTokens > 0 {
				resp.Usage.OutputTokens = int(event.Usage.OutputTokens)
			}
			if event.Usage.InputTokens > 0 {
				resp.Usage.InputTokens = int(event.Usage.InputTokens + event.Usage.CacheCreationInputTokens + event.Usage.CacheReadInputTokens)
			}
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
	resp.Text = text.String()
	for _, idx := range order {
		resp.ToolCalls = append(resp.ToolCalls, blocks[idx].call())
	}
	return resp, nil
}

// Token budgets of the thinking efforts.
var thinkingBudgets = map[string]int64{ReasoningLow: 2000, ReasoningMedium: 8000, ReasoningHigh: 24000}

// think turns on extended thinking when the request asks for it and the API allows it. max_tokens
// has to cover the budget as well as the answer, so the budget is added to it. The API refuses
// thinking together with a forced tool, and it wants the thinking blocks of the turn handed back
// while tools are being used, which Message cannot carry; so thinking is left off then (the
// first call of a turn, which answers the user's message, still thinks). Thinking blocks in the
// stream are not part of the answer and are skipped.
func (c *anthropicClient) think(params *anthropic.MessageNewParams, req Request) {
	budget := thinkingBudgets[req.Reasoning]
	if !c.reasoning || budget == 0 {
		return
	}
	forced := len(req.Tools) > 0 && req.ToolChoice != "" && req.ToolChoice != ToolChoiceNone
	inToolLoop := len(req.Messages) > 0 && req.Messages[len(req.Messages)-1].Role == RoleTool
	if forced || inToolLoop {
		return
	}
	total := params.MaxTokens + budget
	if c.maxOutput > 0 && total > int64(c.maxOutput) {
		// The model refuses max_tokens past its own cap: the budget gives way, to at most half of
		// it, and the API wants the budget below max_tokens and at least 1024.
		total = int64(c.maxOutput)
		budget = min(budget, total/2)
	}
	if budget < minThinkingBudget || budget >= total {
		return
	}
	params.MaxTokens = total
	params.Thinking = anthropic.ThinkingConfigParamOfEnabled(budget)
}

// minThinkingBudget is the smallest thinking budget the Anthropic API takes.
const minThinkingBudget = 1024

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
		return apiError(apiErr.StatusCode, apiErr.RawJSON(), key, err)
	}
	return hideKey(err, key)
}

func anthropicStop(reason string) string {
	switch reason {
	case "end_turn", "stop_sequence":
		return StopEnd
	case "tool_use":
		return StopToolUse
	case "max_tokens":
		return StopMaxTokens
	}
	return StopOther
}

// anthropicMessages converts the conversation. Tool results travel in user messages, and consecutive
// ones share one message, as the API wants all results of a turn together.
func anthropicMessages(in []Message) []anthropic.MessageParam {
	var out []anthropic.MessageParam
	for _, m := range in {
		switch m.Role {
		case RoleAssistant:
			var blocks []anthropic.ContentBlockParamUnion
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
