// Package catalog says what each model is and how its service wants to be spoken to: the window,
// the answer cap, how thinking is switched and graded, whether thinking has to be sent back, which
// parameter names it uses. Every difference between vendors is data here; the client in package
// llm reads a Profile and nothing else about the vendor.
//
// The data (catalog.json) is built into the binary and changes with releases; it is never fetched.
// Its numbers come from each vendor's own documentation; where each was read, and when, is kept
// next to it under "_sources", which the parser ignores.
package catalog

import (
	_ "embed"
	"encoding/json"
	"fmt"
	"net/url"
	"strings"
)

// FallbackMaxOutput is the answer cap of a model whose own is not known: every request carries a
// cap, and this one fits every model the catalog has seen.
const FallbackMaxOutput = 16384

// Level is a thinking effort as the product names it; each model maps the ones it offers to its
// vendor's own value.
type Level string

const (
	LevelLow    Level = "low"
	LevelMedium Level = "medium"
	LevelHigh   Level = "high"
	LevelXHigh  Level = "xhigh"
	LevelMax    Level = "max"
)

// Levels are all the efforts, weakest first.
var Levels = []Level{LevelLow, LevelMedium, LevelHigh, LevelXHigh, LevelMax}

// Format is how a model's thinking is asked for.
type Format string

const (
	// FormatNone: the model has no thinking to ask for (or nothing is known of it).
	FormatNone Format = "none"
	// FormatEffort: one effort parameter (reasoning_effort).
	FormatEffort Format = "effort"
	// FormatSwitchEffort: an explicit on / off switch plus an effort (thinking.type and reasoning_effort).
	FormatSwitchEffort Format = "switch_effort"
	// FormatBudget: a token budget for thinking (thinking.type "enabled" with budget_tokens).
	FormatBudget Format = "budget"
	// FormatAdaptive: the model decides how long to think; an effort steers it (thinking.type
	// "adaptive" with output_config.effort).
	FormatAdaptive Format = "adaptive"
)

// Replay says whether the thinking of earlier answers goes back with later requests.
type Replay string

const (
	ReplayUnknown   Replay = "unknown"    // not known: what the service sent back goes back, as it came
	ReplayWithTools Replay = "with_tools" // required in requests that carry tools, ignored otherwise
	ReplayAlways    Replay = "always"     // sent back whenever there is any
	ReplayNever     Replay = "never"      // the service refuses it
	// ReplayTurn: sent back within the turn in progress only (the answers after the last user
	// message: the tool loop of one reply), never with the answers of earlier turns. For a service
	// that checks the thinking against everything before it (Anthropic signs it over the system
	// prompt, the tools and every earlier message): earlier turns do not go back as they were sent
	// (tool turns folded into text, the time in a user message, one answer per reply), so their
	// thinking would fail the check, and the service's advice for folded turns is to leave it out.
	ReplayTurn Replay = "turn"
)

// Replays lists every Replay value.
var Replays = []Replay{ReplayUnknown, ReplayWithTools, ReplayAlways, ReplayNever, ReplayTurn}

// Thinking is how a model thinks and how that is asked for.
type Thinking struct {
	Format Format `json:"format,omitempty"`
	// Levels maps each effort the model offers to the vendor's value; an effort missing here is
	// not offered (and is moved to the nearest offered one).
	Levels map[Level]string `json:"levels,omitempty"`
	// Budgets are the thinking budgets of FormatBudget, in tokens.
	Budgets map[Level]int `json:"budgets,omitempty"`
	// Default is the effort the model uses when none is sent; "" when the vendor does not say.
	Default Level `json:"default,omitempty"`
	// Off is the value that turns thinking off ("disabled", "none", ...); "" when it cannot be
	// turned off, or is off unless asked for.
	Off string `json:"off,omitempty"`
	// OnByDefault: the model thinks when nothing is sent. false when not known.
	OnByDefault bool `json:"on_by_default,omitempty"`
}

// Cache says where a service reports prompt caching and thinking in its usage: field paths in the
// usage object, dot separated ("prompt_tokens_details.cached_tokens"); "" when it does not.
// Automatic says the service caches the start of requests on its own, with nothing in the request
// asking for it (DeepSeek, OpenAI): a run then keeps its tools fixed so that every turn starts the
// same (llm.StableTools). A service that reports cache hits only when the request marks what to cache
// (Anthropic's cache_control, which Picus does not send) is not automatic.
type Cache struct {
	Automatic     bool   `json:"automatic,omitempty"`
	HitField      string `json:"hit_field,omitempty"`
	WriteField    string `json:"write_field,omitempty"`
	ThinkingField string `json:"thinking_field,omitempty"`
}

// Profile is one model as the client needs it: the result of the catalog's provider and model
// entries and the administrator's overrides. Zero values mean "not known", and not known is
// treated as the conservative "no".
type Profile struct {
	// Known: the catalog has an entry for this model (or the administrator described it).
	Known bool `json:"known"`
	// Provider is the catalog provider the service was matched to; "" for an unknown service.
	Provider string `json:"provider"`

	ContextWindow int `json:"context_window"`
	// MaxOutput is the most the model may write in one answer, thinking included; 0 when nobody
	// says (requests then carry FallbackMaxOutput).
	MaxOutput int `json:"max_output"`

	Thinking Thinking `json:"thinking"`
	Replay   Replay   `json:"replay"`

	// MaxOutputField is the request parameter of the answer cap ("max_tokens" or
	// "max_completion_tokens").
	MaxOutputField string `json:"max_output_field"`
	Cache          Cache  `json:"cache"`

	// PrefixCheck: the model checks, from the signature of every thinking block sent back, that
	// nothing before it (system, tools, earlier messages) changed since it was written, and refuses
	// or misreads a request where something did. Its requests then keep the same tools from the
	// first turn of a run to the last, and never rewrite what they already sent.
	PrefixCheck bool `json:"prefix_check"`
}

// Offers reports whether the model takes the effort as it is.
func (p Profile) Offers(l Level) bool {
	_, ok := p.Thinking.Levels[l]
	return ok
}

// Effort is the effort the model gets for one asked for: the asked one when offered, else the
// nearest offered above it, else the nearest below; "" when the model offers none.
func (p Profile) Effort(asked Level) Level {
	if p.Offers(asked) {
		return asked
	}
	at := -1
	for i, l := range Levels {
		if l == asked {
			at = i
		}
	}
	if at < 0 {
		return ""
	}
	for i := at + 1; i < len(Levels); i++ {
		if p.Offers(Levels[i]) {
			return Levels[i]
		}
	}
	for i := at - 1; i >= 0; i-- {
		if p.Offers(Levels[i]) {
			return Levels[i]
		}
	}
	return ""
}

// OfferedLevels are the efforts the model takes, weakest first.
func (p Profile) OfferedLevels() []Level {
	var out []Level
	for _, l := range Levels {
		if p.Offers(l) {
			out = append(out, l)
		}
	}
	return out
}

// Thinks reports whether the model thinks with this effort ("" = whatever it does by default).
func (p Profile) Thinks(effort Level) bool {
	if p.Thinking.Format == FormatNone || p.Thinking.Format == "" {
		return false
	}
	if effort != "" {
		return true
	}
	return p.Thinking.OnByDefault
}

// Overrides are what the administrator set on a model; nil leaves the catalog's value.
type Overrides struct {
	ContextWindow *int
	MaxOutput     *int
	Reasoning     *bool // thinking on (the catalog's format) or off (none)
	PrefixCheck   *bool
}

// entry is a provider's defaults or a model's values as written in catalog.json: only what is
// set there applies. Keys the parser does not know ("_sources") are notes for people.
type entry struct {
	Match string `json:"match,omitempty"` // a model entry: the name, or the name followed by "-"

	ContextWindow *int `json:"context_window,omitempty"`
	MaxOutput     *int `json:"max_output,omitempty"`

	Thinking       *Thinking `json:"thinking,omitempty"`
	Replay         *Replay   `json:"replay,omitempty"`
	MaxOutputField *string   `json:"max_output_field,omitempty"`
	Cache          *Cache    `json:"cache,omitempty"`
	PrefixCheck    *bool     `json:"prefix_check,omitempty"`
}

type provider struct {
	ID string `json:"id"`
	// Kind is the API the service speaks ("openai" for OpenAI-compatible, "anthropic").
	Kind string `json:"kind"`
	// Hosts are the service's own addresses; a provider without hosts is the fallback of its kind
	// (any other address speaking that API).
	Hosts    []string `json:"hosts,omitempty"`
	Defaults entry    `json:"defaults"`
	Models   []entry  `json:"models"`
}

type file struct {
	Providers []provider `json:"providers"`
}

//go:embed catalog.json
var data []byte

var builtin = mustParse(data)

func mustParse(b []byte) file {
	var f file
	if err := json.Unmarshal(b, &f); err != nil {
		panic(fmt.Sprintf("catalog.json: %v", err))
	}
	return f
}

// Resolve gives the profile of model modelID on a service of kind at baseURL: the provider's
// defaults (matched by address), then the model's entry, then the administrator's overrides. A
// model the provider does not list but another provider does (the same open model served by
// vLLM, say) takes that model's own values, not that provider's interface defaults.
func Resolve(kind, baseURL, modelID string, o Overrides) Profile {
	return builtin.resolve(kind, baseURL, modelID, o)
}

func (f file) resolve(kind, baseURL, modelID string, o Overrides) Profile {
	p := Profile{Replay: ReplayUnknown, MaxOutputField: "max_tokens", Thinking: Thinking{Format: FormatNone}}
	prov := f.provider(kind, baseURL)
	if prov != nil {
		p.Provider = prov.ID
		apply(&p, prov.Defaults)
	}
	name := strings.ToLower(strings.TrimSpace(modelID))
	if m := best(prov, name); m != nil {
		apply(&p, *m)
		p.Known = true
	} else {
		for i := range f.Providers {
			other := &f.Providers[i]
			if other == prov || other.Kind != kind {
				continue
			}
			if m := best(other, name); m != nil {
				applyModel(&p, *m)
				p.Known = true
				break
			}
		}
	}
	override(&p, o)
	// A cap nobody stated stays 0: the client sends FallbackMaxOutput, and nothing stores it as
	// though it were the model's own.
	return p
}

// provider is the catalog provider of a service: the one of its kind listing its host, else the
// one of its kind with no hosts (the fallback).
func (f file) provider(kind, baseURL string) *provider {
	host := ""
	if u, err := url.Parse(strings.TrimSpace(baseURL)); err == nil {
		host = strings.ToLower(u.Hostname())
	}
	var fallback *provider
	for i := range f.Providers {
		p := &f.Providers[i]
		if p.Kind != kind {
			continue
		}
		if len(p.Hosts) == 0 {
			if fallback == nil {
				fallback = p
			}
			continue
		}
		for _, h := range p.Hosts {
			if host != "" && host == strings.ToLower(h) {
				return p
			}
		}
	}
	return fallback
}

// best is the provider's longest model entry that names the model: the same name, or the name
// followed by "-" (a dated snapshot, a smaller size). Any prefix would give gpt-5 the values of
// gpt-5.6-sol.
func best(p *provider, name string) *entry {
	if p == nil || name == "" {
		return nil
	}
	var found *entry
	for i := range p.Models {
		m := &p.Models[i]
		match := strings.ToLower(m.Match)
		if (name == match || strings.HasPrefix(name, match+"-")) && (found == nil || len(match) > len(found.Match)) {
			found = m
		}
	}
	return found
}

// apply lays an entry over a profile: what it sets wins.
func apply(p *Profile, e entry) {
	applyModel(p, e)
	if e.MaxOutputField != nil {
		p.MaxOutputField = *e.MaxOutputField
	}
	if e.Cache != nil {
		p.Cache = *e.Cache
	}
}

// applyModel lays the model's own facts over a profile: capacity, thinking and whether its
// thinking has to go back, which hold wherever the model is served.
func applyModel(p *Profile, e entry) {
	if e.Replay != nil {
		p.Replay = *e.Replay
	}
	if e.ContextWindow != nil {
		p.ContextWindow = *e.ContextWindow
	}
	if e.MaxOutput != nil {
		p.MaxOutput = *e.MaxOutput
	}
	if e.Thinking != nil {
		p.Thinking = *e.Thinking
	}
	if e.PrefixCheck != nil {
		p.PrefixCheck = *e.PrefixCheck
	}
}

func override(p *Profile, o Overrides) {
	if o.PrefixCheck != nil {
		p.PrefixCheck = *o.PrefixCheck
	}
	if o.ContextWindow != nil && *o.ContextWindow > 0 {
		p.ContextWindow = *o.ContextWindow
		p.Known = true
	}
	if o.MaxOutput != nil && *o.MaxOutput > 0 {
		p.MaxOutput = *o.MaxOutput
		p.Known = true
	}
	if o.Reasoning != nil {
		switch {
		case !*o.Reasoning:
			p.Thinking = Thinking{Format: FormatNone}
		case p.Thinking.Format == FormatNone || p.Thinking.Format == "":
			// Turned on for a model the catalog does not describe: the one parameter most
			// OpenAI-compatible services take.
			p.Thinking = Thinking{Format: FormatEffort, Levels: map[Level]string{LevelLow: "low", LevelMedium: "medium", LevelHigh: "high"}}
		}
	}
}
