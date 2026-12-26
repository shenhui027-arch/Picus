package dslcopilot

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"picus/internal/auth"
	"picus/internal/llm"
)

func TestTestRedaction_PositiveAndNegativeSamples(t *testing.T) {
	svc := New(Deps{}, nil)

	res, err := svc.TestRedaction(context.Background(), TestRedactionRequest{
		Name:    "internal_api_key",
		Pattern: `mycorp_key_(?P<s>[A-Za-z0-9]{16,32})`,
		PositiveSamples: []string{
			"auth header mycorp_key_AbCdEf0123456789xyz sent",
			"token=mycorp_key_99887766554433221100",
		},
		NegativeSamples: []string{
			"trace_id=4bf92f3577b34da6a3ce929d0e0e4736",
			"request_id=550e8400-e29b-41d4-a716-446655440000",
			"version=v1.24.3 normal log",
		},
	})
	if err != nil {
		t.Fatalf("TestRedaction failed: %v", err)
	}
	if !res.Valid || !res.ReadyToSave {
		t.Fatalf("expected valid & ready_to_save, got %+v", res)
	}
	if res.PositivePassed != 2 || res.PositiveTotal != 2 {
		t.Fatalf("expected 2/2 positive passed, got %d/%d", res.PositivePassed, res.PositiveTotal)
	}
	if res.NegativePassed != 3 || res.NegativeTotal != 3 {
		t.Fatalf("expected 3/3 negative passed, got %d/%d", res.NegativePassed, res.NegativeTotal)
	}
	if !strings.Contains(res.PositiveResults[0].Output, "mycorp_key_[REDACTED]") {
		t.Fatalf("expected prefix preserved and secret redacted, got %q", res.PositiveResults[0].Output)
	}
	if len(res.PositiveResults[0].Spans) != 1 || res.PositiveResults[0].Spans[0].Text != "AbCdEf0123456789xyz" {
		t.Fatalf("unexpected span: %+v", res.PositiveResults[0].Spans)
	}
}

func TestTestRedaction_CatchesMissesAndTraceIDFalsePositive(t *testing.T) {
	svc := New(Deps{}, nil)

	// Overly generic 32-hex regex catches trace_id as a false positive AND misses a prefixed secret
	res, err := svc.TestRedaction(context.Background(), TestRedactionRequest{
		Pattern: `[0-9a-f]{32}`,
		PositiveSamples: []string{
			"secret=4bf92f3577b34da6a3ce929d0e0e4736",
			"secret=not-hex-token-XYZ",
		},
		NegativeSamples: []string{
			"trace_id=4bf92f3577b34da6a3ce929d0e0e4736",
		},
	})
	if err != nil {
		t.Fatalf("TestRedaction failed: %v", err)
	}
	if !res.Valid {
		t.Fatalf("expected compilable pattern, got error=%q", res.Error)
	}
	if res.ReadyToSave {
		t.Fatalf("expected ready_to_save=false when positive misses and negative false-positives")
	}
	if res.PositivePassed != 1 || res.PositiveResults[1].Matched {
		t.Fatalf("expected 2nd positive sample to miss, got %+v", res.PositiveResults)
	}
	if res.NegativePassed != 0 || !res.NegativeResults[0].FalsePositive {
		t.Fatalf("expected trace_id negative sample to be flagged as false_positive, got %+v", res.NegativeResults)
	}
	if len(res.Warnings) == 0 {
		t.Fatalf("expected built-in safety probe warning for trace_id match")
	}
}

func TestTestRedaction_RejectsDegenerateAndPCRE(t *testing.T) {
	svc := New(Deps{}, nil)

	for _, pat := range []string{".*", ".+", `\S+`} {
		res, err := svc.TestRedaction(context.Background(), TestRedactionRequest{
			Pattern:         pat,
			PositiveSamples: []string{"secret=abc123456"},
		})
		if err != nil {
			t.Fatalf("pattern %q unexpected error: %v", pat, err)
		}
		if res.Valid || res.ReadyToSave || res.Error == "" {
			t.Fatalf("expected degenerate pattern %q to be rejected, got %+v", pat, res)
		}
	}

	// PCRE lookbehind must be rejected with clear Go RE2 message
	pcreRes, err := svc.TestRedaction(context.Background(), TestRedactionRequest{
		Pattern:         `(?<=secret=)[A-Za-z0-9]+`,
		PositiveSamples: []string{"secret=abc123456"},
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if pcreRes.Valid || !strings.Contains(pcreRes.Error, "RE2") {
		t.Fatalf("expected RE2 lookbehind rejection, got %+v", pcreRes)
	}
}

func TestTestRedaction_IncludeBuiltinAndInputCap(t *testing.T) {
	svc := New(Deps{}, nil)

	res, err := svc.TestRedaction(context.Background(), TestRedactionRequest{
		Pattern: `custom_tok_[0-9]{8}`,
		PositiveSamples: []string{
			"Authorization: Bearer eyJhbGciOiJIUzI1NiJ9.eyJzdWIiOiIxMjM0NTY3ODkwIn0.abcdefgh123456",
			"custom_tok_12345678 password=sample",
		},
		IncludeBuiltin: true,
	})
	if err != nil {
		t.Fatalf("TestRedaction failed: %v", err)
	}
	if !res.Valid || res.ReadyToSave || res.PositivePassed != 1 || len(res.PositiveResults) != 2 {
		t.Fatalf("builtins must not make a missing candidate match pass: %+v", res)
	}
	if got := res.PositiveResults[0]; got.Matched || got.Hits != 0 || len(got.Spans) != 0 || !strings.Contains(got.Output, "[REDACTED]") {
		t.Fatalf("builtin-only match incorrectly credited to candidate: %+v", got)
	}
	if got := res.PositiveResults[1]; !got.Matched || got.Hits != 1 || len(got.Spans) != 1 || got.Output != "[REDACTED] password=[REDACTED]" {
		t.Fatalf("mixed sample lost candidate hit or combined output: %+v", got)
	}

	// Oversized input (> 64 KiB) returns bad input error
	huge := strings.Repeat("a", 70*1024)
	if _, err := svc.TestRedaction(context.Background(), TestRedactionRequest{
		Pattern:         `tok_[a-z]+`,
		PositiveSamples: []string{huge},
	}); err == nil {
		t.Fatalf("expected error for input > 64 KiB")
	}
}

func TestDraftRedaction_ProtectsBothModelRequests(t *testing.T) {
	const positive = "badge=NorthGlass83 园区东门"
	const negative = "note=HarborLine49 PrivateTail91"
	requests := make(chan string, 3)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		if err != nil {
			t.Error(err)
			return
		}
		requests <- string(body)
		// The first pattern misses the positive and partially masks the negative.
		reply := `{"name":"badge","pattern":"badge=(?P<s>[A-Za-z0-9]+)"}`
		if len(requests) == 1 {
			reply = `{"name":"note","pattern":"note=(?P<s>[A-Za-z0-9]+)","explanation":"ProviderEcho71"}`
		}
		content, _ := json.Marshal(reply)
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprintf(w, "data: {\"choices\":[{\"index\":0,\"delta\":{\"content\":%s},\"finish_reason\":\"stop\"}]}\n\ndata: [DONE]\n\n", content)
	}))
	defer server.Close()
	client, _, err := llm.NewDirect("custom", server.URL+"/v1", "offline", "", nil)
	if err != nil {
		t.Fatal(err)
	}
	svc := New(Deps{Models: &fakeModels{client: client}}, nil)
	res, err := svc.DraftRedaction(context.Background(), DraftRedactionRequest{
		Prompt:          "脱敏 badge 字段，例如 " + positive + "，排除 HarborLine49。password=PromptOnly57",
		PositiveSamples: []string{positive},
		NegativeSamples: []string{negative},
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(requests) != 2 {
		t.Fatalf("expected draft and repair, got %d requests", len(requests))
	}
	for i := 1; i <= 2; i++ {
		body := <-requests
		for _, private := range []string{"NorthGlass83", "园区东门", "HarborLine49", "PrivateTail91", "PromptOnly57", "ProviderEcho71"} {
			if strings.Contains(body, private) {
				t.Errorf("private text in model request %d", i)
			}
		}
	}
	got := res.TestResult
	if got == nil || !got.ReadyToSave || len(got.PositiveResults) != 1 || len(got.NegativeResults) != 1 {
		t.Fatal("repaired rule did not pass the local regression")
	}
	p := got.PositiveResults[0]
	if p.Input != positive || p.Output != "badge=[REDACTED] 园区东门" || len(p.Spans) != 1 || p.Spans[0].Text != "NorthGlass83" ||
		got.NegativeResults[0].Input != negative || got.NegativeResults[0].Output != negative {
		t.Fatal("local regression lost the original samples or match evidence")
	}
}

func TestRedactionTool_ProtectsSamplesAndErrors(t *testing.T) {
	tool := New(Deps{}, nil).testRedactionPatternTool()
	for _, pattern := range []string{`badge=(?P<s>[A-Za-z0-9]+)`, `[NorthGlass83`} {
		args, _ := json.Marshal(TestRedactionRequest{
			Pattern:         pattern,
			PositiveSamples: []string{"badge=NorthGlass83"},
			NegativeSamples: []string{"note=HarborLine49"},
		})
		res, err := tool.Run(context.Background(), auth.User{Role: "viewer"}, args)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(res.Content+res.Summary, "NorthGlass83") || strings.Contains(res.Content+res.Summary, "HarborLine49") {
			t.Error("tool output exposed a sample or a raw compiler diagnostic")
		}
	}
}

func TestDraftRedaction_RejectsOversizeBeforeModel(t *testing.T) {
	client := &fakeLLMClient{replies: []string{`{"pattern":"badge"}`}}
	svc := New(Deps{Models: &fakeModels{client: client}}, nil)
	_, err := svc.DraftRedaction(context.Background(), DraftRedactionRequest{
		Prompt:          "mask badges",
		PositiveSamples: []string{strings.Repeat("x", maxRedactionInputBytes+1)},
	})
	if err == nil || len(client.reqs) != 0 {
		t.Fatal("oversized samples must be rejected before contacting a model")
	}
}

func TestDraftRedaction_AutoRepairOnLookbehindAndFalsePositive(t *testing.T) {
	fakeClient := &fakeLLMClient{
		replies: []string{
			// Pass 1: invalid PCRE lookbehind
			`{"name":"corp_token","pattern":"(?<=corp_tok_)[A-Za-z0-9]{12,}","explanation":"match corp token"}`,
			// Pass 2: repaired Go RE2 named capture group
			`{"name":"corp_token","pattern":"corp_tok_(?P<s>[A-Za-z0-9]{12,})","explanation":"使用 Go RE2 命名捕获组仅脱敏令牌值"}`,
		},
	}
	svc := New(Deps{Models: &fakeModels{client: fakeClient}}, nil)

	res, err := svc.DraftRedaction(context.Background(), DraftRedactionRequest{
		Prompt: "脱敏内部 corp_tok_ 开头的访问令牌",
		PositiveSamples: []string{
			"headers: X-Corp=corp_tok_AbCdEf1234567890",
		},
		NegativeSamples: []string{
			"trace_id=4bf92f3577b34da6a3ce929d0e0e4736",
		},
	})
	if err != nil {
		t.Fatalf("DraftRedaction failed: %v", err)
	}
	if len(fakeClient.reqs) != 2 {
		t.Fatalf("expected 2 LLM calls (initial + 1 repair), got %d", len(fakeClient.reqs))
	}
	if res.TestResult == nil || !res.TestResult.ReadyToSave {
		t.Fatalf("expected repaired pattern ready_to_save=true, got res=%+v test=%+v", res, res.TestResult)
	}
	if len(res.Issues) != 0 {
		t.Fatalf("expected zero issues after repair, got %v", res.Issues)
	}
}
