package catalog

import (
	"slices"
	"strings"
	"testing"
)

// The provider's interface rules come from its address, the model's own facts from its name.
func TestResolveLayersProviderModelAndOverrides(t *testing.T) {
	p := Resolve("openai", "https://api.deepseek.com/v1", "deepseek-flash", Overrides{})
	if !p.Known || p.Provider != "deepseek" || p.ContextWindow != 1048576 || p.MaxOutput != 393216 {
		t.Fatalf("deepseek-flash: %+v", p)
	}
	if p.Replay != ReplayWithTools || p.Thinking.Format != FormatSwitchEffort || p.Thinking.Off != "disabled" || !p.Thinking.OnByDefault || !p.Thinks("") {
		t.Fatalf("deepseek interface: %+v", p)
	}
	if p.Cache.HitField != "prompt_cache_hit_tokens" || p.MaxOutputField != "max_tokens" {
		t.Fatalf("deepseek cache and cap: %+v", p.Cache)
	}

	// The same open model behind another address keeps its own facts, not DeepSeek's interface.
	v := Resolve("openai", "http://vllm.internal:8000/v1", "deepseek-v4-pro", Overrides{})
	if !v.Known || v.Provider != "openai-compatible" || v.ContextWindow != 1048576 || v.Replay != ReplayWithTools || v.Cache != (Cache{}) {
		t.Fatalf("deepseek-v4-pro on vLLM: %+v", v)
	}

	// Nothing known: the safe side, and no cap (requests carry the fallback, which is not knowledge).
	u := Resolve("openai", "http://ollama:11434/v1", "qwen3:8b", Overrides{})
	if u.Known || u.ContextWindow != 0 || u.Thinking.Format != FormatNone || u.Replay != ReplayUnknown || u.Thinks(LevelHigh) || u.MaxOutput != 0 {
		t.Fatalf("unknown model: %+v", u)
	}
	// The cap the vendor states.
	if c := Resolve("anthropic", "", "claude-opus-5-5", Overrides{}); !c.Known || c.MaxOutput != 128000 {
		t.Fatalf("claude-opus-5-5 cap: %+v", c)
	}
	// Anthropic replays thinking within a turn only, behind any address, for every model it lists.
	for _, model := range []string{"claude-opus-5-5", "claude-haiku-4-5", "claude-none-yet"} {
		if c := Resolve("anthropic", "https://gateway.internal", model, Overrides{}); c.Replay != ReplayTurn {
			t.Fatalf("%s replay %q", model, c.Replay)
		}
	}

	// What the administrator set wins.
	window, limit, off := 200000, 50000, false
	o := Resolve("openai", "https://api.deepseek.com/v1", "deepseek-flash", Overrides{ContextWindow: &window, MaxOutput: &limit, Reasoning: &off})
	if o.ContextWindow != 200000 || o.MaxOutput != 50000 || o.Thinking.Format != FormatNone {
		t.Fatalf("overrides: %+v", o)
	}
	on := true
	c := Resolve("openai", "http://vllm.internal:8000/v1", "my-model", Overrides{Reasoning: &on})
	if c.Thinking.Format != FormatEffort || c.Replay != ReplayUnknown || c.Thinks("") || !c.Thinks(LevelLow) {
		t.Fatalf("a self-hosted model described by hand: %+v", c)
	}
}

// A family name does not lend its values to a different model, and a dated snapshot takes its family's.
func TestModelNamesMatchAtABoundary(t *testing.T) {
	for model, want := range map[string]int{
		"gpt-5":                    400000,
		"gpt-5-mini":               400000,
		"gpt-5-pro":                400000,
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
	if p := Resolve("anthropic", "", "claude-opus-5-5", Overrides{}); p.Thinking.Default != LevelMedium || p.Thinking.Off != "" {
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
			if m.Replay != nil && !slices.Contains(Replays, *m.Replay) {
				t.Errorf("%s %s: replay %q", p.ID, m.Match, *m.Replay)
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

// A model listed on its own does not borrow its family's levels: gpt-5-pro thinks at high only.
func TestOwnEntryKeepsItsOwnLevels(t *testing.T) {
	if got := Resolve("openai", "https://api.openai.com/v1", "gpt-5-pro", Overrides{}).OfferedLevels(); len(got) != 1 || got[0] != LevelHigh {
		t.Fatalf("gpt-5-pro levels: %v", got)
	}
}

// The models that check the prefix of the thinking sent back say so; the rest, other providers'
// included, do not; the administrator can set it either way.
func TestPrefixCheck(t *testing.T) {
	for model, want := range map[string]bool{
		"claude-fable-5-2": true, "claude-fable-5-1": true, "claude-mythos-5-2": true, "claude-mythos-5-1": true,
		"claude-opus-5-5": true, "claude-sonnet-5-5": true, "claude-haiku-5-5": true,
		"claude-opus-5": false, "claude-sonnet-5": false, "claude-opus-4-8": false, "claude-haiku-4-5": false,
	} {
		if got := Resolve("anthropic", "", model, Overrides{}).PrefixCheck; got != want {
			t.Errorf("%s: prefix check %v, want %v", model, got, want)
		}
	}
	if Resolve("openai", "https://api.deepseek.com/v1", "deepseek-flash", Overrides{}).PrefixCheck {
		t.Error("deepseek-flash checks no prefix")
	}
	off, on := false, true
	if Resolve("anthropic", "", "claude-opus-5-5", Overrides{PrefixCheck: &off}).PrefixCheck ||
		!Resolve("openai", "http://vllm.internal:8000/v1", "my-model", Overrides{PrefixCheck: &on}).PrefixCheck {
		t.Error("the administrator's setting does not win")
	}
}
