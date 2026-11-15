// Command fakellm is a rule-based stand-in for an OpenAI-compatible chat completions endpoint.
// It is NOT a model: it decides tool calls and answers by fixed rules so the Picus
// conversation -> streaming -> tool call -> grounded conclusion chain can be exercised without a real model.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"log"
	"net/http"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"
)

const defaultModel = "picus-fake"

// Scenario model names, used to demonstrate degraded paths.
const (
	modelNoReport = "picus-fake-noreport"
	modelBadRef   = "picus-fake-badref"
	modelLoop     = "picus-fake-loop"
	modelError    = "picus-fake-error"
	modelSlow     = "picus-fake-slow"
	modelReject   = "picus-fake-reject"
	modelTruncate = "picus-fake-truncate"
	modelGather   = "picus-fake-gather"
	modelCutoff   = "picus-fake-cutoff"
)

var modelNames = []string{defaultModel, modelNoReport, modelBadRef, modelLoop, modelError, modelSlow, modelReject, modelTruncate, modelGather, modelCutoff}

// server holds the few knobs tests need to override.
type server struct {
	chunkDelay time.Duration // pause between text pieces; 0 in tests
	slowDelay  time.Duration
	seq        atomic.Int64

	mu  sync.Mutex
	cut map[string]bool // requests picus-fake-cutoff has already broken off once
}

func newServer() *server {
	return &server{chunkDelay: 40 * time.Millisecond, slowDelay: 400 * time.Millisecond}
}

func main() {
	addr := flag.String("listen", envOr("FAKELLM_LISTEN", ":8089"), "listen address")
	flag.Parse()
	log.Printf("fakellm (rule-based, not a model) listening on %s", *addr)
	srv := &http.Server{Addr: *addr, Handler: newServer().handler(), ReadHeaderTimeout: 10 * time.Second}
	if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
		log.Fatal(err)
	}
}

func envOr(key, def string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return def
}

func (s *server) handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/v1/models", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			writeError(w, http.StatusMethodNotAllowed, "method not allowed")
			return
		}
		data := make([]map[string]any, 0, len(modelNames))
		for _, n := range modelNames {
			data = append(data, map[string]any{"id": n, "object": "model"})
		}
		writeJSON(w, http.StatusOK, map[string]any{"object": "list", "data": data})
	})
	mux.HandleFunc("/v1/chat/completions", s.chat)
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		writeError(w, http.StatusNotFound, "unknown path "+r.URL.Path)
	})
	return mux
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func writeError(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, map[string]any{"error": map[string]any{"message": msg, "type": "invalid_request_error"}})
}

// ---- request parsing ----

type reqToolCall struct {
	ID       string `json:"id"`
	Function struct {
		Name      string `json:"name"`
		Arguments string `json:"arguments"`
	} `json:"function"`
}

type reqMessage struct {
	Role       string          `json:"role"`
	Content    json.RawMessage `json:"content"`
	ToolCalls  []reqToolCall   `json:"tool_calls"`
	ToolCallID string          `json:"tool_call_id"`
}

// text flattens content, which may be a string or an array of {type:"text",text:...} parts.
func (m reqMessage) text() string {
	var s string
	if json.Unmarshal(m.Content, &s) == nil {
		return s
	}
	var parts []struct {
		Type string `json:"type"`
		Text string `json:"text"`
	}
	if json.Unmarshal(m.Content, &parts) == nil {
		var b strings.Builder
		for _, p := range parts {
			b.WriteString(p.Text)
		}
		return b.String()
	}
	return ""
}

type chatRequest struct {
	Model    string       `json:"model"`
	Messages []reqMessage `json:"messages"`
	Tools    []struct {
		Function struct {
			Name        string `json:"name"`
			Description string `json:"description"`
		} `json:"function"`
	} `json:"tools"`
	ToolChoice    json.RawMessage `json:"tool_choice"`
	Stream        bool            `json:"stream"`
	StreamOptions *struct {
		IncludeUsage bool `json:"include_usage"`
	} `json:"stream_options"`
}

// ---- replies ----

type call struct {
	Name string
	Args map[string]any
}

type reply struct {
	Text      string
	Calls     []call
	Truncated bool // send incomplete arguments and finish_reason=length in both response modes
}

func (s *server) chat(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	var req chatRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16<<20)).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON body: "+err.Error())
		return
	}
	if len(req.Messages) == 0 {
		writeError(w, http.StatusBadRequest, "messages is required")
		return
	}
	if req.Model == modelError {
		writeError(w, http.StatusInternalServerError, "fake upstream failure")
		return
	}
	rep := decide(&req)
	delay := s.chunkDelay
	if req.Model == modelSlow {
		delay = s.slowDelay
	}
	id := fmt.Sprintf("chatcmpl-fake-%d", s.seq.Add(1))
	if req.Model == modelCutoff && s.cutFirst(&req) {
		s.breakOff(w, &req, rep, id)
		return
	}
	if req.Stream {
		s.stream(r.Context(), w, &req, rep, id, delay)
		return
	}
	s.plain(w, &req, rep, id)
}

// cutFirst reports whether this request is seen for the first time, and remembers it: the cutoff
// scenario breaks every request off once and answers it whole when it comes again, as a retry does.
func (s *server) cutFirst(req *chatRequest) bool {
	key, _ := json.Marshal(req.Messages)
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.cut == nil {
		s.cut = map[string]bool{}
	}
	if s.cut[string(key)] {
		return false
	}
	s.cut[string(key)] = true
	return true
}

// breakOff starts the answer and drops the connection in the middle, as a crashing service or a
// proxy that gives up does: a stream ends after its first pieces without finishing, a plain
// response before any of it.
func (s *server) breakOff(w http.ResponseWriter, req *chatRequest, rep reply, id string) {
	if req.Stream {
		fl, _ := w.(http.Flusher)
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		pieces := splitRunes(rep.Text, 4)
		if len(pieces) == 0 {
			pieces = []string{"……"}
		}
		b, _ := json.Marshal(map[string]any{"id": id, "object": "chat.completion.chunk", "created": time.Now().Unix(), "model": req.Model,
			"choices": []map[string]any{{"index": 0, "delta": map[string]any{"role": "assistant", "content": pieces[0]}, "finish_reason": nil}}})
		_, _ = fmt.Fprintf(w, "data: %s\n\n", b)
		if fl != nil {
			fl.Flush()
		}
	}
	if hj, ok := w.(http.Hijacker); ok {
		if conn, _, err := hj.Hijack(); err == nil {
			conn.Close()
		}
	}
}

func argsJSON(c call, truncated bool) string {
	if c.Args == nil {
		return "{}"
	}
	b, _ := json.Marshal(c.Args)
	if truncated {
		runes := []rune(string(b))
		return string(runes[:len(runes)/2])
	}
	return string(b)
}

func usageOf(req *chatRequest, rep reply) map[string]any {
	in := 0
	for _, m := range req.Messages {
		in += utf8.RuneCountInString(m.text()) / 2
	}
	out := utf8.RuneCountInString(rep.Text) / 2
	for _, c := range rep.Calls {
		out += len(argsJSON(c, rep.Truncated)) / 4
	}
	return map[string]any{"prompt_tokens": in, "completion_tokens": out, "total_tokens": in + out}
}

func finishReason(rep reply) string {
	if rep.Truncated {
		return "length"
	}
	if len(rep.Calls) > 0 {
		return "tool_calls"
	}
	return "stop"
}

func (s *server) callID(i int) string {
	return fmt.Sprintf("call_fake_%d_%d", s.seq.Add(1), i)
}

func (s *server) plain(w http.ResponseWriter, req *chatRequest, rep reply, id string) {
	msg := map[string]any{"role": "assistant", "content": rep.Text}
	if rep.Text == "" && len(rep.Calls) > 0 {
		msg["content"] = nil
	}
	if len(rep.Calls) > 0 {
		calls := make([]map[string]any, 0, len(rep.Calls))
		for i, c := range rep.Calls {
			calls = append(calls, map[string]any{"id": s.callID(i), "type": "function",
				"function": map[string]any{"name": c.Name, "arguments": argsJSON(c, rep.Truncated)}})
		}
		msg["tool_calls"] = calls
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"id": id, "object": "chat.completion", "created": time.Now().Unix(), "model": req.Model,
		"choices": []map[string]any{{"index": 0, "message": msg, "finish_reason": finishReason(rep)}},
		"usage":   usageOf(req, rep),
	})
}

func (s *server) stream(ctx context.Context, w http.ResponseWriter, req *chatRequest, rep reply, id string, delay time.Duration) {
	fl, _ := w.(http.Flusher)
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.WriteHeader(http.StatusOK)
	created := time.Now().Unix()
	send := func(delta map[string]any, finish any, extra map[string]any) bool {
		chunk := map[string]any{"id": id, "object": "chat.completion.chunk", "created": created, "model": req.Model}
		if delta != nil {
			chunk["choices"] = []map[string]any{{"index": 0, "delta": delta, "finish_reason": finish}}
		} else {
			chunk["choices"] = []map[string]any{}
		}
		for k, v := range extra {
			chunk[k] = v
		}
		b, _ := json.Marshal(chunk)
		if _, err := fmt.Fprintf(w, "data: %s\n\n", b); err != nil {
			return false
		}
		if fl != nil {
			fl.Flush()
		}
		return true
	}
	pause := func() bool {
		if delay <= 0 {
			return ctx.Err() == nil
		}
		select {
		case <-ctx.Done():
			return false
		case <-time.After(delay):
			return true
		}
	}
	if !send(map[string]any{"role": "assistant", "content": ""}, nil, nil) {
		return
	}
	for _, piece := range splitRunes(rep.Text, 4) {
		if !pause() || !send(map[string]any{"content": piece}, nil, nil) {
			return
		}
	}
	for i, c := range rep.Calls {
		args := argsJSON(c, rep.Truncated)
		first := map[string]any{"tool_calls": []map[string]any{{"index": i, "id": s.callID(i), "type": "function",
			"function": map[string]any{"name": c.Name, "arguments": ""}}}}
		if !send(first, nil, nil) {
			return
		}
		for _, piece := range splitRunes(args, max(1, (utf8.RuneCountInString(args)+2)/3)) {
			d := map[string]any{"tool_calls": []map[string]any{{"index": i, "function": map[string]any{"arguments": piece}}}}
			if !pause() || !send(d, nil, nil) {
				return
			}
		}
	}
	if !send(map[string]any{}, finishReason(rep), nil) {
		return
	}
	if req.StreamOptions != nil && req.StreamOptions.IncludeUsage {
		if !send(nil, nil, map[string]any{"usage": usageOf(req, rep)}) {
			return
		}
	}
	_, _ = fmt.Fprint(w, "data: [DONE]\n\n")
	if fl != nil {
		fl.Flush()
	}
}

func splitRunes(s string, n int) []string {
	var out []string
	rs := []rune(s)
	for len(rs) > 0 {
		k := min(n, len(rs))
		out = append(out, string(rs[:k]))
		rs = rs[k:]
	}
	return out
}
