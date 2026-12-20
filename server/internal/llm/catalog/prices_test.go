package catalog

import (
	"testing"
	"time"
)

func TestReferencePricesRequireAnExactBillingIdentity(t *testing.T) {
	if _, err := time.Parse(time.DateOnly, prices.AsOf); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		kind, endpoint, model string
		want                  bool
	}{
		{"openai", "https://api.deepseek.com/v1/", "deepseek-flash", true},
		{"openai", "https://api.deepseek.com", "deepseek-v4-flash", true},
		{"openai", "https://api.openai.com/v1", "gpt-4o", true},
		{"anthropic", "", "claude-sonnet-4-6", true},
		{"anthropic", "https://proxy.example", "claude-sonnet-4-6", false},
		{"openai", "https://api.deepseek.com.example", "deepseek-flash", false},
		{"openai", "https://api.deepseek.com/v1", "deepseek-flash-custom", false},
		{"openai", "https://api.deepseek.com/other", "deepseek-flash", false},
		{"openai", "http://api.deepseek.com", "deepseek-flash", false},
		{"openai", "https://api.deepseek.com:8000", "deepseek-flash", false},
		{"openai", "https://api.openai.com/v1", "deepseek-flash", false},
	} {
		p, ok := LookupPrice(c.kind, c.endpoint, c.model)
		if ok != c.want || ok && (p.Input == nil || p.Output == nil || p.Currency != "USD" || p.Source == "" || p.AsOf == "") {
			t.Errorf("%s %s %s: %+v, %v", c.kind, c.endpoint, c.model, p, ok)
		}
	}
}
