package dslcopilot

import (
	"context"
	"strings"
	"testing"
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
