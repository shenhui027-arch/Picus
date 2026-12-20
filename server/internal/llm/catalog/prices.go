package catalog

import (
	_ "embed"
	"encoding/json"
	"net/url"
	"strings"
)

// Price is the public base tariff per million text tokens. Missing buckets
// stay nil, including when another bucket has a configured zero price.
type Price struct {
	Currency   string   `json:"currency"`
	Input      *float64 `json:"input"`
	Output     *float64 `json:"output"`
	CacheRead  *float64 `json:"cache_read,omitempty"`
	CacheWrite *float64 `json:"cache_write,omitempty"`
	Source     string   `json:"source"`
	AsOf       string   `json:"as_of"`
	Basis      string   `json:"basis,omitempty"`
}

//go:embed prices.json
var priceData []byte

var prices = func() (p struct {
	AsOf      string                      `json:"as_of"`
	Providers map[string]map[string]Price `json:"providers"`
}) {
	if err := json.Unmarshal(priceData, &p); err != nil {
		panic(err)
	}
	return p
}()

// LookupPrice matches billing identities more strictly than capability hints.
// A compatible proxy or a model with the same prefix may charge a different rate.
func LookupPrice(kind, baseURL, model string) (Price, bool) {
	if kind == "anthropic" && baseURL == "" {
		baseURL = "https://api.anthropic.com"
	}
	u, err := url.Parse(baseURL)
	if err != nil || u.Scheme != "https" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || (u.Port() != "" && u.Port() != "443") {
		return Price{}, false
	}
	host := strings.ToLower(u.Hostname())
	path := strings.TrimSuffix(u.EscapedPath(), "/")
	provider := ""
	switch {
	case kind == "anthropic" && host == "api.anthropic.com" && (path == "" || path == "/v1"):
		provider = "anthropic"
	case kind == "openai" && host == "open.bigmodel.cn" && path == "/api/paas/v4":
		provider = "zhipuai"
	case kind == "openai" && (path == "" || path == "/v1"):
		switch host {
		case "api.deepseek.com":
			provider = "deepseek"
		case "api.openai.com":
			provider = "openai"
		case "api.moonshot.cn":
			provider = "moonshotai-cn"
		case "api.moonshot.ai":
			provider = "moonshotai"
		}
	}
	p, ok := prices.Providers[provider][model]
	if !ok {
		return Price{}, false
	}
	p.AsOf, p.Source, p.Currency = prices.AsOf, "models.dev", "USD"
	if provider == "deepseek" {
		p.Basis = "off_peak"
	}
	return p, true
}
