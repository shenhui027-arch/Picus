package llm

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strings"

	"github.com/openai/openai-go/v3"
	"github.com/openai/openai-go/v3/option"
	"github.com/openai/openai-go/v3/packages/param"
	"github.com/openai/openai-go/v3/shared"

	"picus/internal/llm/catalog"
)

// openAIClient speaks chat completions, the one API every OpenAI-compatible service (DeepSeek,
// Zhipu, Kimi, Ollama, vLLM, ...) implements. The Responses API is not used on purpose.
type openAIClient struct {
	clientBase
	client openai.Client
}

// newOpenAI talks to baseURL, which must include the version path when the service has one
// (for example https://api.deepseek.com/v1 or http://localhost:11434/v1). The key may be empty (a local Ollama).
func newOpenAI(baseURL, model, key string, p catalog.Profile, log *slog.Logger) *openAIClient {
	opts := []option.RequestOption{
		option.WithHTTPClient(newHTTPClient()),
		option.WithMaxRetries(providerRetries),
		option.WithBaseURL(baseURL),
		// The environment must not leak into a configured model.
		option.WithAPIKey(key),
		option.WithHeaderDel("OpenAI-Organization"),
		option.WithHeaderDel("OpenAI-Project"),
	}
	if key == "" {
		opts = append(opts, option.WithHeaderDel("Authorization"))
	}
	return &openAIClient{
		clientBase: clientBase{model: model, key: key, profile: p, timeout: callTimeout, log: log},
		client:     openai.NewClient(opts...),
	}
}

func (c *openAIClient) Chat(ctx context.Context, req Request, onText func(string)) (Response, error) {
	return c.call(ctx, req, onText, c.chat)
}

func (c *openAIClient) chat(ctx context.Context, req Request, onText func(string)) (Response, error) {
	effort, value := c.effort(req, catalog.FormatEffort, catalog.FormatSwitchEffort)
	params := openai.ChatCompletionNewParams{
		Model:    shared.ChatModel(c.model),
		Messages: openAIMessages(req, c.replayFrom(req)),
	}
	// The cap, under the name the service takes. A model nothing is known of (no cap, no window)
	// is sent none: a small local model may refuse a fallback larger than its window, and its
	// service has its own default.
	if c.profile.MaxOutput > 0 || c.profile.ContextWindow > 0 || req.MaxTokens > 0 {
		if limit := int64(c.answerCap(req)); c.profile.MaxOutputField == "max_completion_tokens" {
			params.MaxCompletionTokens = param.NewOpt(limit)
		} else {
			params.MaxTokens = param.NewOpt(limit)
		}
	}
	for _, t := range req.Tools {
		def := shared.FunctionDefinitionParam{Name: t.Name, Parameters: shared.FunctionParameters(objectSchema(t.Schema))}
		if t.Description != "" {
			def.Description = param.NewOpt(t.Description)
		}
		params.Tools = append(params.Tools, openai.ChatCompletionFunctionTool(def))
	}

	if toolChoice(req) == ToolChoiceNone {
		params.ToolChoice = openai.ChatCompletionToolChoiceOptionUnionParam{OfAuto: param.NewOpt(string(openai.ChatCompletionToolChoiceOptionAutoNone))}
	}
	if effort != "" {
		params.ReasoningEffort = shared.ReasoningEffort(value)
		if c.profile.Thinking.Format == catalog.FormatSwitchEffort {
			// DeepSeek's switch; the SDK has no field for it.
			params.SetExtraFields(map[string]any{"thinking": thinkingOn()})
		}
	}
	// Some services do not recognize stream_options; OpenAI's reasoning models take
	// max_completion_tokens instead of max_tokens (a service the catalog does not know may be one).
	// Retry without each rejected option at most once.
	params.StreamOptions = openai.ChatCompletionStreamOptionsParam{IncludeUsage: param.NewOpt(true)}
	for {
		resp, err := c.stream(ctx, params, req, onText)
		var apiErr *Error
		if !errors.As(err, &apiErr) || (apiErr.Status != 400 && apiErr.Status != 422) {
			return resp, err
		}
		detail := strings.ToLower(apiErr.Detail)
		switch {
		case !param.IsOmitted(params.StreamOptions) && strings.Contains(detail, "stream_options"):
			params.StreamOptions = openai.ChatCompletionStreamOptionsParam{}
		case !param.IsOmitted(params.MaxTokens) && strings.Contains(detail, "max_completion_tokens"):
			params.MaxCompletionTokens, params.MaxTokens = params.MaxTokens, param.Opt[int64]{}
		default:
			return resp, err
		}
	}
}

func (c *openAIClient) stream(ctx context.Context, params openai.ChatCompletionNewParams, req Request, onText func(string)) (resp Response, err error) {
	stream := c.client.Chat.Completions.NewStreaming(ctx, params)
	defer stream.Close()

	var (
		text, reasoning           dsmlText
		textBytes, reasoningBytes int
		calls                     []*pendingCall
		position                  = map[int64]int{} // the index the service gave a call -> its place in calls
		finish                    string
		spent                     streamUsage
		responseBytes             int
	)
	defer spent.finish(&resp)
	for stream.Next() {
		chunk := stream.Current()
		if chunk.JSON.Usage.Valid() {
			c.readUsage(&spent, chunk)
		}
		if len(chunk.Choices) == 0 {
			continue
		}
		choice := chunk.Choices[0]
		if d := reasoningDelta(choice.Delta); d != "" {
			responseBytes += len(d)
			reasoningBytes += len(d)
			if reasoningBytes > maxAnswerBytes || responseBytes > maxResponseBytes {
				return Response{}, errTooLarge
			}
			reasoning.write(d, req.OnReasoning)
		}
		if d := choice.Delta.Content; d != "" {
			responseBytes += len(d)
			textBytes += len(d)
			if textBytes > maxAnswerBytes || responseBytes > maxResponseBytes {
				return Response{}, errTooLarge
			}
			text.write(d, onText)
		}
		for _, tc := range choice.Delta.ToolCalls {
			at, known := position[tc.Index]
			// Some services reuse one index for several calls; a different id then means a new call.
			if known && tc.ID != "" && calls[at].id != "" && calls[at].id != tc.ID {
				known = false
			}
			if !known {
				if len(calls) >= maxToolCallsPerResponse {
					return Response{}, errTooLarge
				}
				calls = append(calls, &pendingCall{})
				at = len(calls) - 1
				position[tc.Index] = at
			}
			p := calls[at]
			if tc.ID != "" {
				p.id = tc.ID
			}
			if p.name == "" {
				p.name = tc.Function.Name
				responseBytes += len(p.name)
			}
			responseBytes += len(tc.Function.Arguments)
			if responseBytes > maxResponseBytes {
				return Response{}, errTooLarge
			}
			p.args.WriteString(tc.Function.Arguments)
			if p.args.Len() > maxArgumentBytes {
				return Response{}, errTooLarge
			}
			if req.OnToolInput != nil && tc.Function.Arguments != "" {
				req.OnToolInput(at, p.name, p.args.String())
			}
		}
		if choice.FinishReason != "" {
			finish = choice.FinishReason
		}
	}
	if err := stream.Err(); err != nil {
		return Response{}, openAIFailure(ctx, err, c.key)
	}
	if err := ctx.Err(); err != nil {
		return Response{}, err
	}
	if finish == "" {
		return Response{}, errTruncated
	}
	stop, err := stopOf(finish, openAIStops, openAIInterrupted)
	if err != nil {
		return Response{}, err
	}
	resp.Text = text.finish(onText)
	if thought := reasoning.finish(req.OnReasoning); thought != "" {
		resp.Reasoning = &Reasoning{Text: thought}
	}
	for i, p := range calls {
		if p.name == "" {
			continue
		}
		if p.id == "" {
			p.id = fmt.Sprintf("call_%d", i+1) // some services send no id; the position keeps it stable
		}
		resp.ToolCalls = append(resp.ToolCalls, p.call())
	}
	if len(calls) == 0 && text.protocol.Len() > 0 && len(req.Tools) > 0 &&
		toolChoice(req) != ToolChoiceNone && (stop == StopEnd || stop == StopToolUse) &&
		(c.profile.Provider == "deepseek" || strings.Contains(strings.ToLower(c.model), "deepseek")) {
		resp.ToolCalls = recoverDSML(text.protocol.String(), req.Tools)
		if len(resp.ToolCalls) == 0 {
			return Response{}, &stopError{reason: "model returned malformed tool calls in text", retryable: true}
		}
		if resp.Reasoning == nil && c.profile.Replay == catalog.ReplayWithTools {
			// DeepSeek expects the field when replaying a tool turn in thinking mode.
			resp.Reasoning = &Reasoning{}
		}
	}
	resp.StopReason, resp.StopReasonRaw = stop, finish
	if len(resp.ToolCalls) > 0 && resp.StopReason == StopEnd {
		resp.StopReason = StopToolUse // some services say "stop" even when they ask for tools
	}
	return resp, nil
}

// Counts are cumulative. Compatible services may split them across chunks.
func (c *openAIClient) readUsage(u *streamUsage, chunk openai.ChatCompletionChunk) {
	if chunk.Usage.PromptTokens > 0 {
		u.InputTokens = int(chunk.Usage.PromptTokens)
	}
	if chunk.Usage.JSON.CompletionTokens.Valid() {
		u.OutputTokens, u.outputReported = int(chunk.Usage.CompletionTokens), true
	}
	obj := usageObject(chunk.RawJSON(), "usage")
	if v := intAt(obj, c.profile.Cache.HitField); v != nil {
		u.CacheRead = v
	}
	if v := intAt(obj, c.profile.Cache.WriteField); v != nil {
		u.CacheWrite = v
	}
	if v := intAt(obj, c.profile.Cache.ThinkingField); v != nil {
		u.Thinking = v
	}
}

var (
	// openAIStops are the finish reasons that end an answer. model_context_window_exceeded is
	// Zhipu's: the answer ran into the end of the window.
	openAIStops = map[string]string{
		"stop": StopEnd, "tool_calls": StopToolUse, "function_call": StopToolUse,
		"length": StopMaxTokens, "model_context_window_exceeded": StopMaxTokens, "content_filter": StopContentFilter,
	}
	// openAIInterrupted are finish reasons of an answer the service broke off (DeepSeek: not enough
	// inference capacity, or the generation was aborted); the same request may succeed later.
	openAIInterrupted = map[string]bool{"insufficient_system_resource": true, "aborted": true}
)

// reasoningDelta is the piece of thinking text in a streamed chunk, which the SDK does not know:
// reasoning_content (DeepSeek, Kimi and most others), or reasoning where a service names it so. A
// service sending both means the same text, so reasoning counts only without reasoning_content.
func reasoningDelta(delta openai.ChatCompletionChunkChoiceDelta) string {
	field, ok := delta.JSON.ExtraFields["reasoning_content"]
	if !ok {
		if field, ok = delta.JSON.ExtraFields["reasoning"]; !ok {
			return ""
		}
	}
	var text string
	if json.Unmarshal([]byte(field.Raw()), &text) != nil {
		return ""
	}
	return text
}

func openAIFailure(ctx context.Context, err error, key string) error {
	if ctxErr := ctx.Err(); ctxErr != nil {
		return ctxErr
	}
	var own *Error
	if errors.As(err, &own) {
		return own
	}
	var apiErr *openai.Error
	if errors.As(err, &apiErr) {
		var header http.Header
		if apiErr.Response != nil {
			header = apiErr.Response.Header
		}
		return apiError(apiErr.StatusCode, apiErr.RawJSON(), key, header, err)
	}
	return hideKey(err, key)
}

// openAIMessages converts the conversation. The thinking of an earlier answer at or after replayFrom
// goes back with it (reasoning_content), as services that require it want.
func openAIMessages(req Request, replayFrom int) []openai.ChatCompletionMessageParamUnion {
	var out []openai.ChatCompletionMessageParamUnion
	if req.System != "" {
		out = append(out, openai.SystemMessage(req.System))
	}
	for i, m := range req.Messages {
		switch m.Role {
		case RoleAssistant:
			msg := openai.ChatCompletionAssistantMessageParam{}
			if m.Text != "" || len(m.ToolCalls) == 0 {
				// Content may be left out only beside tool calls: an answer that was all thinking
				// (cut off at the output limit) goes back with an empty one.
				msg.Content.OfString = param.NewOpt(m.Text)
			}
			if i >= replayFrom && m.Reasoning != nil && (m.Reasoning.Text != "" || len(m.ToolCalls) > 0) {
				msg.SetExtraFields(map[string]any{"reasoning_content": m.Reasoning.Text})
			}
			for _, tc := range m.ToolCalls {
				msg.ToolCalls = append(msg.ToolCalls, openai.ChatCompletionMessageToolCallUnionParam{
					OfFunction: &openai.ChatCompletionMessageFunctionToolCallParam{
						ID:       tc.ID,
						Function: openai.ChatCompletionMessageFunctionToolCallFunctionParam{Name: tc.Name, Arguments: string(arguments(string(tc.Arguments)))},
					},
				})
			}
			out = append(out, openai.ChatCompletionMessageParamUnion{OfAssistant: &msg})
		case RoleTool:
			out = append(out, openai.ToolMessage(m.Text, m.ToolCallID))
		default:
			out = append(out, openai.UserMessage(m.Text))
		}
	}
	return out
}
