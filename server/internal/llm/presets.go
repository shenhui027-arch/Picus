package llm

import "strings"

// Preset is a starting point for a provider, offered by the console when one is added.
type Preset struct {
	Key     string `json:"key"`
	Name    string `json:"name"`
	Kind    string `json:"kind"`
	BaseURL string `json:"base_url"`
	// NeedsKey is false for services that usually run without one (a local Ollama).
	NeedsKey bool `json:"needs_key"`
}

// Presets are the services people reach for most; anything else is the last entry with its own address.
var Presets = []Preset{
	{Key: "anthropic", Name: "Anthropic", Kind: KindAnthropic, BaseURL: "", NeedsKey: true},
	{Key: "openai", Name: "OpenAI", Kind: KindOpenAI, BaseURL: "https://api.openai.com/v1", NeedsKey: true},
	{Key: "deepseek", Name: "DeepSeek", Kind: KindOpenAI, BaseURL: "https://api.deepseek.com/v1", NeedsKey: true},
	{Key: "zhipu", Name: "智谱", Kind: KindOpenAI, BaseURL: "https://open.bigmodel.cn/api/paas/v4", NeedsKey: true},
	{Key: "kimi", Name: "Kimi", Kind: KindOpenAI, BaseURL: "https://api.moonshot.cn/v1", NeedsKey: true},
	{Key: "ollama", Name: "本地 Ollama", Kind: KindOpenAI, BaseURL: "http://localhost:11434/v1", NeedsKey: false},
	{Key: "custom", Name: "其它 OpenAI 兼容", Kind: KindOpenAI, BaseURL: "", NeedsKey: false},
}

// capability is what is known about a model family. The list is short on purpose: a model that is
// not here is filled in by the administrator (0 and false mean "not known"). Anthropic models are
// not listed because their own model list reports both values.
type capability struct {
	prefix        string
	contextWindow int
	reasoning     bool // takes a reasoning effort
}

var knownModels = []capability{
	{"gpt-4o", 128000, false},
	{"gpt-4.1", 1047576, false},
	{"gpt-5", 400000, true},
	{"o3", 200000, true},
	{"o4-mini", 200000, true},
	{"deepseek-chat", 128000, false},
	{"deepseek-reasoner", 128000, false},
	{"moonshot-v1-8k", 8192, false},
	{"moonshot-v1-32k", 32768, false},
	{"moonshot-v1-128k", 131072, false},
}

// known returns what is known of a model by the longest matching name prefix.
func known(model string) capability {
	model = strings.ToLower(model)
	var best capability
	for _, c := range knownModels {
		if strings.HasPrefix(model, c.prefix) && len(c.prefix) > len(best.prefix) {
			best = c
		}
	}
	return best
}
