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

// capability is what is known about a model. The list is short on purpose: a model that is not
// here is filled in by the administrator (described is false: its values are not known, which is not
// the same as "no reasoning"). Anthropic models are not listed because their own model list reports
// both values, and neither are models a service describes in its own list (see listOpenAI).
type capability struct {
	model         string
	contextWindow int
	reasoning     bool // takes a reasoning effort (reasoning_effort)
	// levels are the efforts the vendor documents for the model, of ours (low, medium, high, max);
	// nil means the usual three. defaultLevel is what the model uses when none is sent, if stated.
	levels       []string
	defaultLevel string
	// maxOutput is the answer cap to send, thinking included: the vendor's default where it has one
	// below the model's maximum (a cap near the whole window leaves no room for the question).
	maxOutput int
	described bool
}

var (
	usualLevels = []string{ReasoningLow, ReasoningMedium, ReasoningHigh}
	// DeepSeek, Kimi and the newest OpenAI models take max; DeepSeek and Kimi have no medium.
	lowHighMax = []string{ReasoningLow, ReasoningHigh, ReasoningMax}
	lowToMax   = []string{ReasoningLow, ReasoningMedium, ReasoningHigh, ReasoningMax}
)

// ReasoningLevels are the thinking efforts offered for a model and the one it uses by default
// ("" when not stated): what its vendor documents, or low / medium / high for a model the table
// does not know (Anthropic models among them: their client maps these three to a budget).
func ReasoningLevels(modelID string) ([]string, string) {
	k := known(modelID)
	if k.levels == nil {
		return usualLevels, k.defaultLevel
	}
	return k.levels, k.defaultLevel
}

// knownModels is taken from each vendor's model documentation (checked 2026-11-15): the context
// window as the vendor states it in tokens, and whether the model takes reasoning_effort. Models
// the vendors list as shut down are left out; a model whose numbers were not stated exactly is not
// listed rather than guessed.
var knownModels = []capability{
	// OpenAI (developers.openai.com/api/docs/models).
	{model: "gpt-4o", contextWindow: 128000, maxOutput: 16384},
	{model: "gpt-4.1", contextWindow: 1047576, maxOutput: 32768},
	{model: "gpt-5", contextWindow: 400000, reasoning: true, maxOutput: 128000},
	{model: "gpt-5.6-sol", contextWindow: 1050000, reasoning: true, levels: lowToMax, defaultLevel: ReasoningMedium, maxOutput: 128000},
	{model: "gpt-6-astra", contextWindow: 1050000, reasoning: true, levels: lowToMax, maxOutput: 128000},
	{model: "gpt-6-luna", contextWindow: 1050000, reasoning: true, levels: lowToMax, maxOutput: 128000},
	{model: "gpt-6.1-sol", contextWindow: 1050000, reasoning: true, levels: lowToMax, maxOutput: 128000},
	{model: "gpt-6.1-terra", contextWindow: 1050000, reasoning: true, levels: lowToMax, maxOutput: 128000},
	{model: "o3", contextWindow: 200000, reasoning: true, maxOutput: 100000},
	// DeepSeek (api-docs.deepseek.com, GET /models). Thinking is on by default; reasoning_effort
	// takes low / high / max (default high) and maps medium to high. max_tokens goes up to 393216;
	// 65536 is its own default in thinking mode. deepseek-v4-flash is the old name of
	// deepseek-flash and still accepted; deepseek-chat and deepseek-reasoner were retired on 2026-07-24.
	{model: "deepseek-flash", contextWindow: 1048576, reasoning: true, levels: lowHighMax, defaultLevel: ReasoningHigh, maxOutput: 65536},
	{model: "deepseek-v4-flash", contextWindow: 1048576, reasoning: true, levels: lowHighMax, defaultLevel: ReasoningHigh, maxOutput: 65536},
	{model: "deepseek-v4-pro", contextWindow: 1048576, reasoning: true, levels: lowHighMax, defaultLevel: ReasoningHigh, maxOutput: 65536},
	// Kimi (platform.kimi.com/docs). K3 always thinks; reasoning_effort takes low / high / max (default max);
	// 131072 is its default answer cap.
	// The moonshot-v1 models are offline.
	{model: "kimi-k3", contextWindow: 1048576, reasoning: true, levels: lowHighMax, defaultLevel: ReasoningMax, maxOutput: 131072},
	{model: "kimi-k3.1-pro", contextWindow: 1048576, reasoning: true, levels: lowHighMax, defaultLevel: ReasoningMax, maxOutput: 131072},
}

// known returns what is known of a model: the entry with its exact name, or the longest whose name
// is followed by "-" (a dated snapshot or a smaller size: gpt-4o-2024-08-06, o3-mini). Matching
// any prefix would give gpt-5 the window of gpt-5.6-sol.
func known(model string) capability {
	model = strings.ToLower(strings.TrimSpace(model))
	var best capability
	for _, c := range knownModels {
		if (model == c.model || strings.HasPrefix(model, c.model+"-")) && len(c.model) > len(best.model) {
			best = c
			best.described = true
		}
	}
	return best
}
