package llm

import (
	"context"
	"errors"
	"testing"
)

func TestFastOverrideCopyAndClear(t *testing.T) {
	var svc Service
	if got := svc.fastOverride(); got != nil {
		t.Fatalf("initial fastOverride = %v, want nil", got)
	}
	id := int64(42)
	svc.SetFastDefault(&id)
	id = 99 // mutating caller variable must not mutate stored id
	got := svc.fastOverride()
	if got == nil || *got != 42 {
		t.Fatalf("fastOverride = %v, want 42", got)
	}
	svc.SetFastDefault(nil)
	if got := svc.fastOverride(); got != nil {
		t.Fatalf("cleared fastOverride = %v, want nil", got)
	}
}

func TestPurposeFastFallbackAndOverride(t *testing.T) {
	setup(t)
	ctx := context.Background()
	provider := newFakeProvider(t)
	p := newProvider(t, provider, nil)
	chatModel := newModel(t, p, map[string]any{"model": "chat-main"})
	fastModel := newModel(t, p, map[string]any{"model": "chat-fast"})
	t.Cleanup(func() { testService.SetFastDefault(nil) })

	// No models configured yet: PurposeFast returns ErrNoModel.
	if _, _, err := testService.Default(ctx, PurposeFast); !errors.Is(err, ErrNoModel) {
		t.Fatalf("no defaults: Default(fast) = %v, want ErrNoModel", err)
	}
	if ok, err := testService.HasDefault(ctx, testPool, PurposeFast); err != nil || ok {
		t.Fatalf("no defaults: HasDefault(fast) = %v, %v", ok, err)
	}

	// Only chat default configured: PurposeFast seamlessly falls back to PurposeChat.
	status, raw := setDefaults(t, chatModel.ID, nil)
	mustStatus(t, 200, status, raw)
	_, got, err := testService.Default(ctx, PurposeFast)
	if err != nil || got.ID != chatModel.ID {
		t.Fatalf("fallback to chat: got %+v, err %v", got, err)
	}
	if ok, err := testService.HasDefault(ctx, testPool, PurposeFast); err != nil || !ok {
		t.Fatalf("fallback HasDefault(fast) = %v, %v", ok, err)
	}

	// Configure dedicated fast model via optional API key: PurposeFast returns fastModel.
	status, raw = api(t, "admin", "PUT", "/api/v1/llm/defaults", map[string]any{
		"chat": chatModel.ID, "investigation": nil, "fast": fastModel.ID,
	})
	mustStatus(t, 200, status, raw)
	if defaults := list(t).Defaults; defaults[PurposeFast] == nil || *defaults[PurposeFast] != fastModel.ID {
		t.Fatalf("defaults[fast] = %v, want %d", defaults[PurposeFast], fastModel.ID)
	}
	_, got, err = testService.Default(ctx, PurposeFast)
	if err != nil || got.ID != fastModel.ID {
		t.Fatalf("override fast: got %+v, err %v", got, err)
	}

	// Clear fast model: falls back to PurposeChat again.
	status, raw = api(t, "admin", "PUT", "/api/v1/llm/defaults", map[string]any{
		"chat": chatModel.ID, "investigation": nil, "fast": nil,
	})
	mustStatus(t, 200, status, raw)
	_, got, err = testService.Default(ctx, PurposeFast)
	if err != nil || got.ID != chatModel.ID {
		t.Fatalf("after clearing fast: got %+v, err %v", got, err)
	}

	// Unknown purpose key is still rejected.
	if status, _ := api(t, "admin", "PUT", "/api/v1/llm/defaults", map[string]any{
		"chat": chatModel.ID, "investigation": nil, "bogus": fastModel.ID,
	}); status != 400 {
		t.Fatalf("unknown default key status = %d, want 400", status)
	}
}
