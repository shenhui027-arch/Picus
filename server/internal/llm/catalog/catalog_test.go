package catalog

import (
	"slices"
	"strings"
	"testing"
)

// The provider's interface rules come from its address, the model's own facts from its name.
func TestResolveLayersProviderModelAndOverrides(t *testing.T) {
	p := Resolve("openai", "https://api.deepseek.com/v1", "deepseek-flash", Overrides{})
	if !p.Known || p.Provider != "deepseek" || p.ContextWindow != 1048576 || p.MaxOutput != 393216 || p.DefaultOutput != 65536 {
		t.Fatalf("deepseek-flash: %+v", p)
	}
	if p.Replay != ReplayWithTools || p.Thinking.Format != FormatSwitchEffort || p.Thinking.Off != "disabled" || p.CanForceTools("") {
		t.Fatalf("deepseek interface: %+v", p)
	}
	if p.Cache.HitField != "prompt_cache_hit_tokens" || p.MaxOutputField != "max_tokens" {
		t.Fatalf("deepseek cache and cap: %+v", p.Cache)
	}

	// The same open model behind another address keeps its own facts, not DeepSeek's interface.
	v := Resolve("openai", "http://vllm.internal:8000/v1", "deepseek-v4-pro", Overrides{})
	if !v.Known || v.Provider != "openai-compatible" || v.ContextWindow != 1048576 || v.Replay != ReplayUnknown || v.ForcedWhileThinking != Unknown {
		t.Fatalf("deepseek-v4-pro on vLLM: %+v", v)
	}

	// Nothing known: the safe side.
	u := Resolve("openai", "http://ollama:11434/v1", "qwen3:8b", Overrides{})
	if u.Known || u.ContextWindow != 0 || u.Thinking.Format != FormatNone || u.Replay != ReplayUnknown || u.CanForceTools("") {
		t.Fatalf("unknown model: %+v", u)
	}

	// What the administrator set wins.
	window, off, replay, forced := 200000, false, ReplayWithTools, Yes
	o := Resolve("openai", "https://api.deepseek.com/v1", "deepseek-flash", Overrides{ContextWindow: &window, Reasoning: &off})
	if o.ContextWindow != 200000 || o.Thinking.Format != FormatNone {
		t.Fatalf("overrides: %+v", o)
	}
	on := true
	c := Resolve("openai", "http://vllm.internal:8000/v1", "my-model", Overrides{Reasoning: &on, Replay: &replay, ForcedWhileThinking: &forced})
	if c.Thinking.Format != FormatEffort || c.Replay != ReplayWithTools || c.ForcedWhileThinking != Yes {
		t.Fatalf("a self-hosted model described by hand: %+v", c)
	}
}

// A family name does not lend its values to a different model, and a dated snapshot takes its family's.
func TestModelNamesMatchAtABoundary(t *testing.T) {
	for model, want := range map[string]int{
		"gpt-5":                    400000,
		"gpt-5-mini":               400000,
		"gpt-5.6-sol":              1050000,
		"GPT-4o-2024-08-06":        128000,
		"gpt-5.1":                  0,
		"claude-opus-4-5-20251101": 200000,
	} {
		kind, base := "openai", "https://api.openai.com/v1"
		if strings.HasPrefix(model, "claude") {
			kind, base = "anthropic", ""
		}
		if got := Resolve(kind, base, model, Overrides{}).ContextWindow; got != want {
			t.Errorf("%s: %d, want %d", model, got, want)
		}
	}
	if p := Resolve("anthropic", "", "claude-opus-5-5", Overrides{}); p.Thinking.Default != LevelMedium || p.ForcedTools.Is() {
		t.Errorf("claude-opus-5-5 took claude-opus-5's entry: %+v", p)
	}
}

// An effort the model does not offer moves to the nearest one above, else below.
func TestEffortMovesToTheNearestOffered(t *testing.T) {
	ds := Resolve("openai", "https://api.deepseek.com/v1", "deepseek-flash", Overrides{})
	for asked, want := range map[Level]Level{LevelLow: LevelLow, LevelMedium: LevelHigh, LevelXHigh: LevelMax, LevelMax: LevelMax} {
		if got := ds.Effort(asked); got != want {
			t.Errorf("deepseek %s: %s, want %s", asked, got, want)
		}
	}
	if got := ds.OfferedLevels(); !slices.Equal(got, []Level{LevelLow, LevelHigh, LevelMax}) {
		t.Errorf("deepseek offers %v", got)
	}
	o3 := Resolve("openai", "https://api.openai.com/v1", "o3", Overrides{})
	if got := o3.Effort(LevelMax); got != LevelHigh {
		t.Errorf("o3 max: %s", got)
	}
	if got := Resolve("openai", "", "nothing", Overrides{}).Effort(LevelHigh); got != "" {
		t.Errorf("a model without thinking: %q", got)
	}
}

// Whether a forced tool choice may be sent, as the agent asks before relying on one.
func TestCanForceTools(t *testing.T) {
	sonnet5 := Resolve("anthropic", "", "claude-sonnet-5", Overrides{})
	if !sonnet5.CanForceTools("") || !sonnet5.CanForceTools(LevelHigh) {
		t.Errorf("claude-sonnet-5 forces while thinking: %+v", sonnet5)
	}
	if Resolve("anthropic", "", "claude-sonnet-5-5", Overrides{}).CanForceTools("") {
		t.Error("claude-sonnet-5-5 refuses forced tools")
	}
	gpt := Resolve("openai", "https://api.openai.com/v1", "gpt-4o", Overrides{})
	if !gpt.CanForceTools("") {
		t.Error("gpt-4o forces tools")
	}
}

// The data parses, every model names a known format, and every effort map uses known levels.
func TestCatalogDataIsWellFormed(t *testing.T) {
	ids := map[string]bool{}
	for _, p := range builtin.Providers {
		if ids[p.ID] {
			t.Errorf("provider %s twice", p.ID)
		}
		ids[p.ID] = true
		if p.Kind != "openai" && p.Kind != "anthropic" {
			t.Errorf("%s: kind %q", p.ID, p.Kind)
		}
		matches := map[string]bool{}
		for _, m := range append([]entry{p.Defaults}, p.Models...) {
			if m.Match != "" {
				if matches[m.Match] {
					t.Errorf("%s: %s twice", p.ID, m.Match)
				}
				matches[m.Match] = true
			}
			if th := m.Thinking; th != nil {
				switch th.Format {
				case FormatNone, FormatEffort, FormatSwitchEffort, FormatBudget, FormatAdaptive:
				default:
					t.Errorf("%s %s: format %q", p.ID, m.Match, th.Format)
				}
				for l := range th.Levels {
					if !slices.Contains(Levels, l) {
						t.Errorf("%s %s: level %q", p.ID, m.Match, l)
					}
				}
				if th.Default != "" && th.Levels[th.Default] == "" && th.Format != FormatBudget {
					t.Errorf("%s %s: default %q not offered", p.ID, m.Match, th.Default)
				}
				if th.Format == FormatBudget {
					for l := range th.Levels {
						if th.Budgets[l] < 1024 {
							t.Errorf("%s %s: budget of %s below 1024", p.ID, m.Match, l)
						}
					}
				}
			}
		}
	}
	for _, kind := range []string{"openai", "anthropic"} {
		if builtin.provider(kind, "http://somewhere.internal") == nil {
			t.Errorf("no fallback provider for %s", kind)
		}
	}
}
