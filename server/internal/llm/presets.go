package llm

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
// What is known of each model comes from the model catalog (package catalog), not from here.
var Presets = []Preset{
	{Key: "anthropic", Name: "Anthropic", Kind: KindAnthropic, BaseURL: "", NeedsKey: true},
	{Key: "openai", Name: "OpenAI", Kind: KindOpenAI, BaseURL: "https://api.openai.com/v1", NeedsKey: true},
	{Key: "deepseek", Name: "DeepSeek", Kind: KindOpenAI, BaseURL: "https://api.deepseek.com/v1", NeedsKey: true},
	{Key: "zhipu", Name: "智谱", Kind: KindOpenAI, BaseURL: "https://open.bigmodel.cn/api/paas/v4", NeedsKey: true},
	{Key: "kimi", Name: "Kimi", Kind: KindOpenAI, BaseURL: "https://api.moonshot.cn/v1", NeedsKey: true},
	{Key: "ollama", Name: "本地 Ollama", Kind: KindOpenAI, BaseURL: "http://localhost:11434/v1", NeedsKey: false},
	{Key: "custom", Name: "其它 OpenAI 兼容", Kind: KindOpenAI, BaseURL: "", NeedsKey: false},
}
