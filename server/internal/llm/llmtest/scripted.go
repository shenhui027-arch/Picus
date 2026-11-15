// Package llmtest holds a fake model for tests of the packages that call llm.Client.
package llmtest

import (
	"context"
	"encoding/json"
	"fmt"
	"sync"

	"picus/internal/llm"
)

// Step is one scripted answer of the model.
type Step struct {
	// Response is returned as is, except that Text is filled from Chunks when it is empty.
	Response llm.Response
	// Chunks are passed to the onText callback one by one before the call returns. When Response.Text
	// is empty it becomes the chunks joined.
	Chunks []string
	// Err, when not nil, is returned instead of the response, after the chunks were delivered.
	Err error
	// Hang makes the call block until its context ends, then return the error of the context.
	// Use it to test cancellation and timeouts.
	Hang bool
}

// Text is a step that answers with text, delivered as the given chunks, and ends the turn.
func Text(chunks ...string) Step {
	return Step{Chunks: chunks, Response: llm.Response{StopReason: llm.StopEnd}}
}

// Tools is a step that asks for the given tool calls. A call without an ID gets "call_<n>".
func Tools(calls ...llm.ToolCall) Step {
	out := make([]llm.ToolCall, len(calls))
	for i, c := range calls {
		if c.ID == "" {
			c.ID = fmt.Sprintf("call_%d", i+1)
		}
		if len(c.Arguments) == 0 {
			c.Arguments = json.RawMessage(`{}`)
		}
		out[i] = c
	}
	return Step{Response: llm.Response{ToolCalls: out, StopReason: llm.StopToolUse}}
}

// Call builds a tool call; args is marshalled to JSON (a string or []byte is used as the raw JSON).
func Call(id, name string, args any) llm.ToolCall {
	var raw json.RawMessage
	switch v := args.(type) {
	case nil:
		raw = json.RawMessage(`{}`)
	case string:
		raw = json.RawMessage(v)
	case []byte:
		raw = json.RawMessage(v)
	default:
		b, err := json.Marshal(v)
		if err != nil {
			panic(err)
		}
		raw = b
	}
	return llm.ToolCall{ID: id, Name: name, Arguments: raw}
}

// Fail is a step that fails with err.
func Fail(err error) Step { return Step{Err: err} }

// Hang is a step that blocks until the context of the call ends.
func Hang() Step { return Step{Hang: true} }

// Scripted is an llm.Client that answers from a script and records what it was asked. It is safe
// for concurrent use; concurrent calls take the next steps in the order they arrive.
type Scripted struct {
	mu       sync.Mutex
	steps    []Step
	fn       func(call int, req llm.Request) Step
	requests []llm.Request
}

var _ llm.Client = (*Scripted)(nil)

// NewScripted answers the first call with steps[0], the second with steps[1], and so on. A call
// beyond the end of the script fails with an error, so a test notices a loop that runs too long.
func NewScripted(steps ...Step) *Scripted { return &Scripted{steps: steps} }

// NewFunc decides every answer from the request. call counts from 0.
func NewFunc(fn func(call int, req llm.Request) Step) *Scripted { return &Scripted{fn: fn} }

// Chat records req and plays the next step.
func (s *Scripted) Chat(ctx context.Context, req llm.Request, onText func(delta string)) (llm.Response, error) {
	s.mu.Lock()
	call := len(s.requests)
	// The messages slice is copied: the caller keeps appending to its own.
	req.Messages = append([]llm.Message(nil), req.Messages...)
	s.requests = append(s.requests, req)
	var step Step
	switch {
	case s.fn != nil:
		fn := s.fn
		s.mu.Unlock()
		step = fn(call, req)
	case call < len(s.steps):
		step = s.steps[call]
		s.mu.Unlock()
	default:
		s.mu.Unlock()
		return llm.Response{}, fmt.Errorf("llmtest: script exhausted at call %d", call)
	}
	if err := ctx.Err(); err != nil {
		return llm.Response{}, err
	}
	resp := step.Response
	// The thinking streams first, as a real service sends it.
	if resp.Reasoning != nil && resp.Reasoning.Text != "" && req.OnReasoning != nil {
		req.OnReasoning(resp.Reasoning.Text)
	}
	for _, c := range step.Chunks {
		if onText != nil {
			onText(c)
		}
	}
	if resp.Text == "" {
		for _, c := range step.Chunks {
			resp.Text += c
		}
	}
	if step.Hang {
		<-ctx.Done()
		return llm.Response{}, ctx.Err()
	}
	if step.Err != nil {
		return llm.Response{}, step.Err
	}
	if resp.StopReason == "" {
		resp.StopReason = llm.StopEnd
		if len(resp.ToolCalls) > 0 {
			resp.StopReason = llm.StopToolUse
		}
	}
	return resp, nil
}

// Requests returns every request received so far, in order.
func (s *Scripted) Requests() []llm.Request {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]llm.Request(nil), s.requests...)
}

// Calls is the number of requests received so far.
func (s *Scripted) Calls() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.requests)
}
