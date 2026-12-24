package postmortem

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"strings"
	"testing"

	"picus/internal/llm"
	"picus/internal/llm/llmtest"
)

type stubDraftModels struct {
	defaults map[string]struct {
		client llm.Client
		model  llm.Model
	}
	asked []string
}

func (s *stubDraftModels) Default(_ context.Context, purpose string) (llm.Client, llm.Model, error) {
	s.asked = append(s.asked, purpose)
	if entry, ok := s.defaults[purpose]; ok {
		return entry.client, entry.model, nil
	}
	return nil, llm.Model{}, llm.ErrNoModel
}

func (s *stubDraftModels) HasDefault(_ context.Context, _ llm.Querier, purpose string) (bool, error) {
	_, ok := s.defaults[purpose]
	return ok, nil
}

func TestDraftSystemPromptTriLingual(t *testing.T) {
	for _, tc := range []struct {
		lang      string
		wantSub   string
		forbidSub string
	}{
		{"", "简体中文", "繁體中文"},
		{"zh-CN", "简体中文", "Output language:"},
		{"zh-TW", "繁體中文", "简体中文"},
		{"zh-Hant", "繁體中文", "简体中文"},
		{"en", "in English", "简体中文"},
		{"en-US", "in English", "简体中文"},
		{"unknown", "简体中文", "Output language:"},
	} {
		got := draftSystemFor(tc.lang)
		if !strings.Contains(got, tc.wantSub) {
			t.Errorf("draftSystemFor(%q) missing %q: %s", tc.lang, tc.wantSub, got)
		}
		if strings.Contains(got, tc.forbidSub) {
			t.Errorf("draftSystemFor(%q) unexpectedly contains %q", tc.lang, tc.forbidSub)
		}
	}
}

func TestDraftAskResolvesFastTierAndLanguage(t *testing.T) {
	ctx := context.Background()
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	okDraft := func() llmtest.Step {
		return llmtest.Tools(llmtest.Call("1", draftTool, map[string]string{
			"summary": "Service recovered", "root_cause": "Pool exhausted", "lessons": "Raise pool limit",
		}))
	}

	t.Run("prefers fast tier and respects en language", func(t *testing.T) {
		fast := llmtest.NewScripted(okDraft())
		chat := llmtest.NewScripted(okDraft())
		models := &stubDraftModels{defaults: map[string]struct {
			client llm.Client
			model  llm.Model
		}{
			llm.PurposeFast: {fast, llm.Model{ID: 1, Name: "fast-m"}},
			llm.PurposeChat: {chat, llm.Model{ID: 2, Name: "chat-m"}},
		}}
		m := &Module{deps: Deps{Models: models}, log: log, language: "en"}
		res, model, err := m.ask(ctx, "<材料>test</材料>")
		if err != nil || model.Name != "fast-m" || res.Summary != "Service recovered" {
			t.Fatalf("ask = %+v, model=%+v, err=%v", res, model, err)
		}
		if len(fast.Requests()) != 1 || len(chat.Requests()) != 0 {
			t.Fatalf("expected fast client called once, got fast=%d chat=%d", len(fast.Requests()), len(chat.Requests()))
		}
		if sys := fast.Requests()[0].System; !strings.Contains(sys, "in English") || strings.Contains(sys, "简体中文") {
			t.Fatalf("unexpected system prompt for en: %s", sys)
		}
	})

	t.Run("falls back to chat then investigation", func(t *testing.T) {
		inv := llmtest.NewScripted(okDraft())
		models := &stubDraftModels{defaults: map[string]struct {
			client llm.Client
			model  llm.Model
		}{
			llm.PurposeInvestigation: {inv, llm.Model{ID: 3, Name: "inv-m"}},
		}}
		m := &Module{deps: Deps{Models: models}, log: log, language: "zh-TW"}
		_, model, err := m.ask(ctx, "<材料>test</材料>")
		if err != nil || model.Name != "inv-m" {
			t.Fatalf("fallback to investigation: model=%+v, err=%v", model, err)
		}
		if strings.Join(models.asked, ",") != "fast,chat,investigation" {
			t.Fatalf("resolution order = %v, want fast,chat,investigation", models.asked)
		}
		if sys := inv.Requests()[0].System; !strings.Contains(sys, "繁體中文") {
			t.Fatalf("unexpected system prompt for zh-TW: %s", sys)
		}
	})

	t.Run("no model configured returns errNoModel", func(t *testing.T) {
		models := &stubDraftModels{}
		m := &Module{deps: Deps{Models: models}, log: log}
		_, _, err := m.ask(ctx, "<材料>test</材料>")
		if !errors.Is(err, errNoModel) {
			t.Fatalf("err = %v, want errNoModel", err)
		}
	})
}
