package llm

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"strings"
	"time"

	"picus/internal/llm/catalog"
)

const (
	// minThinkingBudget is the smallest thinking budget the Anthropic API takes; a budget-style
	// request whose cap leaves less goes without thinking.
	minThinkingBudget = 1024
	// bytesPerToken turns the bytes of a request into an estimate of its tokens, as the agent
	// estimates them: Chinese text runs about 3 bytes a token, English about 4.
	bytesPerToken = 3
)

// clientBase is what both clients share: the model, how its service wants to be spoken to (the
// profile), the call timeout, and where a failed call is logged.
type clientBase struct {
	model   string
	key     string
	profile catalog.Profile
	timeout time.Duration
	// log receives one line for every failed call; nil logs nothing.
	log *slog.Logger
}

// call runs one chat under the client's timeout, tells its own timeout from the caller's, and logs
// a failure.
func (b *clientBase) call(ctx context.Context, req Request, onText func(string),
	chat func(ctx context.Context, req Request, onText func(string)) (Response, error)) (Response, error) {
	outer := ctx
	ctx, cancel := context.WithTimeout(ctx, b.timeout)
	defer cancel()
	resp, err := chat(ctx, req, onText)
	err = timedOut(outer, ctx, err)
	b.logFailure(err, requestBytes(req))
	return resp, err
}

// logFailure writes one line for a failed call: who was called, the HTTP status (0 when the
// service did not answer), what the failure means and how big the request was. Never the key or
// any text of the conversation; a call the caller gave up is not a failure.
func (b *clientBase) logFailure(err error, size int) {
	if err == nil || b.log == nil {
		return
	}
	failure := Classify(err)
	if failure.Kind == FailureCanceled {
		return
	}
	status := 0
	var apiErr *Error
	if errors.As(err, &apiErr) {
		status = apiErr.Status
	}
	b.log.Warn("model call failed", "provider", b.profile.Provider, "model", b.model, "status", status,
		"kind", string(failure.Kind), "request_bytes", size)
}

// effort is the thinking effort a request is sent with, and the vendor's value of it: the asked
// level when the model offers it, else the nearest it offers (stronger first). formats are the
// ways of asking for thinking this client's API knows; a model whose format is none of them (or
// none at all) gets no thinking parameter. "" asked or offered sends none, which leaves the model
// at its default.
func (b *clientBase) effort(req Request, formats ...catalog.Format) (catalog.Level, string) {
	asked := catalog.Level(req.Reasoning)
	if asked == "" {
		return "", ""
	}
	speaks := false
	for _, f := range formats {
		if b.profile.Thinking.Format == f {
			speaks = true
		}
	}
	if !speaks {
		return "", ""
	}
	got := b.profile.Effort(asked)
	if got == "" {
		return "", ""
	}
	value := b.profile.Thinking.Levels[got]
	if value == "" {
		value = string(got)
	}
	return got, value
}

// OutputCap is the answer cap of a request of inputTokens to a model: its own cap, kept inside
// what the context window leaves after the input and margin. When that room is below
// minShrunkCap the cap is not shrunk at all: a request that does not fit is the service's to
// refuse, with an overflow the caller recovers from, rather than an answer cut off after a few
// tokens.
func OutputCap(p catalog.Profile, inputTokens, margin int) int {
	limit := p.MaxOutput
	if limit <= 0 {
		limit = catalog.FallbackMaxOutput
	}
	if p.ContextWindow > 0 {
		if room := p.ContextWindow - max(inputTokens, 0) - margin; room < limit && room >= minShrunkCap {
			limit = room
		}
	}
	return limit
}

const (
	// minShrunkCap is the least a cap is shrunk to for the window.
	minShrunkCap = 4096
	// anchoredMargin is the room kept for an input estimate the caller anchored on the service's
	// own count; an estimate from the size alone keeps max(anchoredMargin, 15% of it).
	anchoredMargin = 4096
)

// answerCap is the cap a request is sent with: OutputCap of the caller's input estimate (or one
// from its size), or the caller's cap when smaller.
func (b *clientBase) answerCap(req Request) int {
	input, margin := req.InputTokens, anchoredMargin
	if input <= 0 {
		input = requestBytes(req) / bytesPerToken
		margin = max(anchoredMargin, input*15/100)
	}
	limit := OutputCap(b.profile, input, margin)
	if req.MaxTokens > 0 && req.MaxTokens < limit {
		limit = req.MaxTokens
	}
	return limit
}

// requestBytes is the size of what a request sends: the system prompt, the conversation with its
// tool calls and thinking, and the tools.
func requestBytes(req Request) int {
	n := len(req.System)
	for _, m := range req.Messages {
		n += len(m.Text) + len(m.ToolCallID)
		for _, c := range m.ToolCalls {
			n += len(c.ID) + len(c.Name) + len(c.Arguments)
		}
		if m.Reasoning != nil {
			n += len(m.Reasoning.Text) + len(m.Reasoning.State)
		}
	}
	for _, t := range req.Tools {
		n += len(t.Name) + len(t.Description) + len(t.Schema)
	}
	return n
}

// toolChoice is the tool choice a request is sent with: ToolChoiceNone where the request carries
// tools, otherwise none. A tool is never forced: many models refuse it while they think.
func toolChoice(req Request) string {
	if len(req.Tools) > 0 && req.ToolChoice == ToolChoiceNone {
		return ToolChoiceNone
	}
	return ""
}

// FixedPrefix reports whether the model checks the prefix of the thinking it is sent back
// (catalog.Profile.PrefixCheck): a caller then keeps the tools of a conversation of requests the
// same throughout and does not rewrite what it already sent.
func (b *clientBase) FixedPrefix() bool { return b.profile.PrefixCheck }

// PrefixFixer is a Client that can say whether it needs FixedPrefix.
type PrefixFixer interface{ FixedPrefix() bool }

// FixedPrefix reports it for c; false for a client that does not say.
func FixedPrefix(c Client) bool {
	f, ok := c.(PrefixFixer)
	return ok && f.FixedPrefix()
}

// CachesPrefix reports whether the service caches the start of requests on its own
// (catalog.Cache.Automatic), as DeepSeek and OpenAI do: a request whose start changes (a tool added in
// the middle of a run) is read afresh, at the full price, from that point. Reporting cache hits
// (HitField) is not enough: a service that caches only what the request marks is not one.
func (b *clientBase) CachesPrefix() bool { return b.profile.Cache.Automatic }

// PrefixCacher is a Client that can say whether its service caches prefixes.
type PrefixCacher interface{ CachesPrefix() bool }

// StableTools reports whether the tools of a run of c are best fixed on its first turn and never
// changed: the model checks the prefix (FixedPrefix), or its service caches it (CachesPrefix).
func StableTools(c Client) bool {
	if FixedPrefix(c) {
		return true
	}
	p, ok := c.(PrefixCacher)
	return ok && p.CachesPrefix()
}

// replayFrom is where the thinking of earlier answers starts going back with this request, as the
// model's profile says: an assistant message at index i of req.Messages goes back with its thinking
// when i >= replayFrom; len(req.Messages) when none does.
func (b *clientBase) replayFrom(req Request) int {
	switch b.profile.Replay {
	case catalog.ReplayAlways, catalog.ReplayUnknown:
		// Unknown: thinking a service sent is sent back as it came (a gateway in front of DeepSeek
		// refuses a tool turn without it); a service that sent none gets none.
		return 0
	case catalog.ReplayWithTools:
		if len(req.Tools) > 0 {
			return 0
		}
	case catalog.ReplayTurn:
		return currentTurn(req.Messages)
	}
	return len(req.Messages)
}

// currentTurn is the index of the first message of the turn in progress: the one after the last
// user message (tool results are not user messages, nor are those added mid-run: MidTurn), 0 when
// there is none.
func currentTurn(messages []Message) int {
	for i := len(messages) - 1; i >= 0; i-- {
		if messages[i].Role == RoleUser && !messages[i].MidTurn {
			return i + 1
		}
	}
	return 0
}

// ReplaysAcrossTurns reports whether the thinking of the answers of earlier turns goes back with a
// request of a model with this replay (one that carries tools, as an agent's do), so that a history
// counts it in its size. An empty replay is not known, which sends back what there is.
func ReplaysAcrossTurns(r catalog.Replay) bool {
	switch r {
	case catalog.ReplayNever, catalog.ReplayTurn:
		return false
	}
	return true
}

// ownTimeout is the call timeout of a client running out while the caller's context is still
// live: worth another try, unlike a caller that gave up. It still counts as a deadline
// (errors.Is(err, context.DeadlineExceeded)) for everything that words failures.
type ownTimeout struct{}

func (ownTimeout) Error() string        { return "model call timed out" }
func (ownTimeout) Timeout() bool        { return true }
func (ownTimeout) Is(target error) bool { return target == context.DeadlineExceeded }

var errCallTimeout error = ownTimeout{}

// timedOut tells the client's own timeout (inner ran out, outer did not) from the caller's.
func timedOut(outer, inner context.Context, err error) error {
	if err != nil && outer.Err() == nil && inner.Err() == context.DeadlineExceeded {
		return errCallTimeout
	}
	return err
}

// thinkingOn is DeepSeek's switch (FormatSwitchEffort), sent beside reasoning_effort.
func thinkingOn() map[string]any { return map[string]any{"type": "enabled"} }

// stopError is a stop reason that is not an answer: the service interrupted the generation
// (retryable), or named a reason this client does not know (the raw value is in the text).
type stopError struct {
	reason    string
	retryable bool
}

func (e *stopError) Error() string {
	if e.retryable {
		return "model service interrupted the answer: " + e.reason
	}
	return "model service stopped for an unknown reason: " + e.reason
}

// stopOf maps a service's stop reason with the client's tables.
func stopOf(reason string, known map[string]string, interrupted map[string]bool) (string, error) {
	if stop, ok := known[reason]; ok {
		return stop, nil
	}
	shown := reason
	if shown == "" {
		shown = "(empty)"
	}
	return "", &stopError{reason: shown, retryable: interrupted[reason]}
}

// intAt reads a whole number at a dot-separated path ("completion_tokens_details.reasoning_tokens")
// of a decoded JSON object; nil when the path is empty, any step is missing, or the value is not a
// number (null included).
func intAt(obj any, path string) *int {
	if path == "" {
		return nil
	}
	cur := obj
	for _, key := range strings.Split(path, ".") {
		m, ok := cur.(map[string]any)
		if !ok {
			return nil
		}
		if cur, ok = m[key]; !ok {
			return nil
		}
	}
	number, ok := cur.(float64)
	if !ok {
		return nil
	}
	n := int(number)
	return &n
}

// usageObject decodes the object at path of a raw JSON object; nil when there is none.
func usageObject(raw string, path ...string) map[string]any {
	var obj any
	if raw == "" || json.Unmarshal([]byte(raw), &obj) != nil {
		return nil
	}
	for _, key := range path {
		m, ok := obj.(map[string]any)
		if !ok {
			return nil
		}
		obj = m[key]
	}
	m, _ := obj.(map[string]any)
	return m
}

// hasThinking reports whether the model has thinking that can be asked for: what the console
// shows as "reasoning" and stores in llm_models.reasoning.
func hasThinking(p catalog.Profile) bool {
	return p.Thinking.Format != catalog.FormatNone && p.Thinking.Format != ""
}

// offeredLevels are the efforts the console offers for a model, weakest first; never nil, so the
// JSON is a list.
func offeredLevels(p catalog.Profile) []string {
	out := []string{}
	for _, l := range p.OfferedLevels() {
		out = append(out, string(l))
	}
	return out
}
