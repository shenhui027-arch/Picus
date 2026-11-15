package llm

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync/atomic"
	"time"

	"github.com/openai/openai-go/v3"
	"github.com/openai/openai-go/v3/option"
	"github.com/openai/openai-go/v3/packages/param"
	"github.com/openai/openai-go/v3/shared"
)

// openAIClient speaks chat completions, the one API every OpenAI-compatible service (DeepSeek,
// Zhipu, Kimi, Ollama, vLLM, ...) implements. The Responses API is not used on purpose.
type openAIClient struct {
	client    openai.Client
	model     string
	key       string
	reasoning bool // the model takes a thinking effort
	maxOutput int  // the answer cap; 0 leaves it to the service
	timeout   time.Duration
	// noToolChoice is set once the service refused tool_choice; later requests of this client leave it out.
	noToolChoice atomic.Bool
}

// newOpenAI talks to baseURL, which must include the version path when the service has one
// (for example https://api.deepseek.com/v1 or http://localhost:11434/v1). The key may be empty (a local Ollama).
func newOpenAI(baseURL, model, key string, reasoning bool, maxOutput int) *openAIClient {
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
	return &openAIClient{client: openai.NewClient(opts...), model: model, key: key, reasoning: reasoning, maxOutput: maxOutput, timeout: callTimeout}
}

func (c *openAIClient) Chat(ctx context.Context, req Request, onText func(string)) (Response, error) {
	ctx, cancel := context.WithTimeout(ctx, c.timeout)
	defer cancel()

	params := openai.ChatCompletionNewParams{
		Model:    shared.ChatModel(c.model),
		Messages: openAIMessages(req),
	}
	// Without a known cap the service's own default applies (DeepSeek 64k when thinking, Kimi 128k):
	// a guess of ours could cut answers short or exceed what the model takes.
	if limit := answerCap(req.MaxTokens, c.maxOutput); limit > 0 {
		params.MaxTokens = param.NewOpt(int64(limit))
	}
	for _, t := range req.Tools {
		def := shared.FunctionDefinitionParam{Name: t.Name, Parameters: shared.FunctionParameters(objectSchema(t.Schema))}
		if t.Description != "" {
			def.Description = param.NewOpt(t.Description)
		}
		params.Tools = append(params.Tools, openai.ChatCompletionFunctionTool(def))
	}

	if len(req.Tools) > 0 && req.ToolChoice != "" && !c.noToolChoice.Load() {
		if req.ToolChoice == ToolChoiceNone {
			params.ToolChoice = openai.ChatCompletionToolChoiceOptionUnionParam{OfAuto: param.NewOpt(string(openai.ChatCompletionToolChoiceOptionAutoNone))}
		} else {
			params.ToolChoice = openai.ToolChoiceOptionFunctionToolChoice(openai.ChatCompletionNamedToolChoiceFunctionParam{Name: req.ToolChoice})
		}
	}
	if c.reasoning && req.Reasoning != "" {
		params.ReasoningEffort = shared.ReasoningEffort(req.Reasoning)
	}
	// Some services do not recognize stream_options; others (such as DeepSeek's thinking mode)
	// do not support tool_choice; OpenAI's reasoning models take max_completion_tokens instead of
	// max_tokens. Retry without each rejected option at most once, and remember a tool_choice
	// rejection so later requests of this client leave it out.
	params.StreamOptions = openai.ChatCompletionStreamOptionsParam{IncludeUsage: param.NewOpt(true)}
	for {
		resp, err := c.stream(ctx, params, onText, req.OnReasoning)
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
		case !param.IsOmitted(params.ToolChoice) && strings.Contains(detail, "tool_choice"):
			c.noToolChoice.Store(true)
			params.ToolChoice = openai.ChatCompletionToolChoiceOptionUnionParam{}
		default:
			return resp, err
		}
	}
}

func (c *openAIClient) stream(ctx context.Context, params openai.ChatCompletionNewParams, onText, onReasoning func(string)) (Response, error) {
	stream := c.client.Chat.Completions.NewStreaming(ctx, params)
	defer stream.Close()

	var (
		text          strings.Builder
		reasoning     strings.Builder
		calls         []*pendingCall
		position      = map[int64]int{} // the index the service gave a call -> its place in calls
		finish        string
		resp          Response
		responseBytes int
	)
	for stream.Next() {
		chunk := stream.Current()
		if chunk.Usage.PromptTokens > 0 || chunk.Usage.CompletionTokens > 0 {
			resp.Usage = Usage{InputTokens: int(chunk.Usage.PromptTokens), OutputTokens: int(chunk.Usage.CompletionTokens)}
		}
		if len(chunk.Choices) == 0 {
			continue
		}
		choice := chunk.Choices[0]
		if d := reasoningDelta(choice.Delta); d != "" {
			responseBytes += len(d)
			reasoning.WriteString(d)
			if reasoning.Len() > maxAnswerBytes || responseBytes > maxResponseBytes {
				return Response{}, errTooLarge
			}
			if onReasoning != nil {
				onReasoning(d)
			}
		}
		if d := choice.Delta.Content; d != "" {
			responseBytes += len(d)
			text.WriteString(d)
			if text.Len() > maxAnswerBytes || responseBytes > maxResponseBytes {
				return Response{}, errTooLarge
			}
			if onText != nil {
				onText(d)
			}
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
	resp.Text = text.String()
	resp.Reasoning = reasoning.String()
	for i, p := range calls {
		if p.name == "" {
			continue
		}
		if p.id == "" {
			p.id = fmt.Sprintf("call_%d", i+1) // some services send no id; the position keeps it stable
		}
		resp.ToolCalls = append(resp.ToolCalls, p.call())
	}
	resp.StopReason = openAIStop(finish)
	if len(resp.ToolCalls) > 0 && resp.StopReason == StopEnd {
		resp.StopReason = StopToolUse // some services say "stop" even when they ask for tools
	}
	return resp, nil
}

// answerCap is the answer cap of a request: what the caller asks for, never past the model's own.
func answerCap(asked, model int) int {
	if asked > 0 && (model <= 0 || asked < model) {
		return asked
	}
	return model
}

// reasoningDelta is the piece of thinking text in a streamed chunk: reasoning_content, which
// DeepSeek, Kimi and others send next to content and the SDK does not know.
func reasoningDelta(delta openai.ChatCompletionChunkChoiceDelta) string {
	field, ok := delta.JSON.ExtraFields["reasoning_content"]
	if !ok {
		return ""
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
		return apiError(apiErr.StatusCode, apiErr.RawJSON(), key, err)
	}
	return hideKey(err, key)
}

func openAIStop(reason string) string {
	switch reason {
	case "stop":
		return StopEnd
	case "tool_calls", "function_call":
		return StopToolUse
	case "length", "model_context_window_exceeded": // the latter is Zhipu's
		return StopMaxTokens
	}
	return StopOther
}

func openAIMessages(req Request) []openai.ChatCompletionMessageParamUnion {
	var out []openai.ChatCompletionMessageParamUnion
	if req.System != "" {
		out = append(out, openai.SystemMessage(req.System))
	}
	for _, m := range req.Messages {
		switch m.Role {
		case RoleAssistant:
			msg := openai.ChatCompletionAssistantMessageParam{}
			if m.Text != "" {
				msg.Content.OfString = param.NewOpt(m.Text)
			}
			if m.Reasoning != "" {
				msg.SetExtraFields(map[string]any{"reasoning_content": m.Reasoning})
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
