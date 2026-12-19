package llm

import (
	"math"
	"strings"
	"testing"
	"time"
)

func f64(v float64) *float64 { return &v }
func str(v string) *string   { return &v }
func i64(v int64) *int64     { return &v }

func TestComputeModelCost(t *testing.T) {
	// Unpriced model returns Priced=false and nil totals (never fabricates 0).
	if res := computeModelCost(1_000_000, 500_000, 0, 200_000, 100_000, nil); res.Priced || res.TotalCost != nil || res.CacheSavings != nil {
		t.Fatalf("expected unpriced nil result, got %+v", res)
	}
	if res := computeModelCost(1000, 0, 0, 500, 0, &ModelPrice{Currency: "USD"}); res.Priced || res.TotalCost != nil {
		t.Fatalf("expected empty rates to be unpriced, got %+v", res)
	}

	// Full priced model including cache read, cache write, and thinking (billed at output rate).
	price := &ModelPrice{
		InputPerM:      f64(2.0),
		OutputPerM:     f64(8.0),
		CacheReadPerM:  f64(0.5),
		CacheWritePerM: f64(2.5),
		Currency:       "CNY",
	}
	res := computeModelCost(1_000_000, 2_000_000, 500_000, 1_000_000, 500_000, price)
	if !res.Priced || res.Currency != "CNY" || res.TotalCost == nil || res.CacheSavings == nil {
		t.Fatalf("expected priced result, got %+v", res)
	}
	// 1*2.0 + 2*0.5 + 0.5*2.5 + 1*8.0 + 0.5*8.0 = 2 + 1 + 1.25 + 8 + 4 = 16.25
	if math.Abs(*res.TotalCost-16.25) > 1e-9 {
		t.Fatalf("total cost = %.9f, want 16.25", *res.TotalCost)
	}
	// Savings = 2.0 * (2.0 - 0.5) = 3.0
	if math.Abs(*res.CacheSavings-3.0) > 1e-9 {
		t.Fatalf("cache savings = %.9f, want 3.0", *res.CacheSavings)
	}

	// Partial rates: no cache read rate means no fabricated cache savings.
	partial := &ModelPrice{InputPerM: f64(1.0), OutputPerM: f64(2.0), Currency: "USD"}
	pRes := computeModelCost(500_000, 1_000_000, 0, 500_000, 0, partial)
	if !pRes.Priced || pRes.TotalCost == nil || math.Abs(*pRes.TotalCost-1.5) > 1e-9 || pRes.CacheReadCost != nil || pRes.CacheSavings != nil {
		t.Fatalf("unexpected partial cost result: %+v", pRes)
	}
}

func TestModelPriceIndexAndMultiCurrency(t *testing.T) {
	idx := buildModelPriceIndex([]Model{
		{ID: 1, Name: "DeepSeek Chat", ModelID: "deepseek-chat", InputPricePerM: f64(1), OutputPricePerM: f64(2), PriceCurrency: str("CNY")},
		{ID: 2, Name: "Claude A", ModelID: "claude-sonnet", InputPricePerM: f64(3), OutputPricePerM: f64(15), PriceCurrency: str("USD")},
		{ID: 3, Name: "Claude B", ModelID: "claude-sonnet"},
		{ID: 4, Name: "Local Qwen", ModelID: "qwen2.5"},
	})

	if st, m := idx.match(i64(2), "anything"); st != "priced" || m == nil || m.id != 2 {
		t.Fatalf("model_id match failed: %s %+v", st, m)
	}
	if st, m := idx.match(i64(4), "qwen2.5"); st != "unpriced" || m == nil || m.id != 4 {
		t.Fatalf("unpriced model_id match failed: %s %+v", st, m)
	}
	if st, _ := idx.match(i64(999), "DeepSeek Chat"); st != "unmatched" {
		t.Fatalf("deleted model_id should be unmatched, got %s", st)
	}
	if st, m := idx.match(nil, "deepseek-chat"); st != "priced" || m == nil || m.id != 1 {
		t.Fatalf("unique alias fallback failed: %s %+v", st, m)
	}
	if st, _ := idx.match(nil, "claude-sonnet"); st != "ambiguous" {
		t.Fatalf("duplicate alias should be ambiguous, got %s", st)
	}
	if st, _ := idx.match(nil, "missing-model"); st != "unmatched" {
		t.Fatalf("unknown alias should be unmatched, got %s", st)
	}

	// Currencies must never mix.
	acc := map[string]*currencyCostBucket{}
	addCurrencyCost(acc, computeModelCost(1_000_000, 0, 0, 0, 0, &ModelPrice{InputPerM: f64(1), Currency: "CNY"}))
	addCurrencyCost(acc, computeModelCost(1_000_000, 0, 0, 0, 0, &ModelPrice{InputPerM: f64(3), Currency: "USD"}))
	got := sortedCurrencyCosts(acc)
	if len(got) != 2 || got[0].Currency != "CNY" || got[0].TotalCost != 1 || got[1].Currency != "USD" || got[1].TotalCost != 3 {
		t.Fatalf("unexpected currency buckets: %+v", got)
	}
}

func TestParseDashboardParamsAndHelpers(t *testing.T) {
	if _, _, ok := parseUsageLocation("Local"); ok {
		t.Fatal("expected Local timezone to be rejected")
	}
	if _, _, ok := parseUsageLocation("local"); ok {
		t.Fatal("expected lowercase local timezone to be rejected")
	}
	if loc, tz, ok := parseUsageLocation("Asia/Shanghai"); !ok || loc == nil || tz != "Asia/Shanghai" {
		t.Fatalf("expected Asia/Shanghai to load, got %v %q %v", loc, tz, ok)
	}
	if _, ok := parseDashboardDays("90"); !ok {
		t.Fatal("expected 90 days to be accepted")
	}
	if _, ok := parseDashboardDays("365"); ok {
		t.Fatal("expected 365 days to be rejected")
	}

	// cache_read_complete preferred over incomplete reported ratio.
	if r := cacheHitRatioPreferred(80, 100, 20, 100); r == nil || *r != 0.8 {
		t.Fatalf("expected complete ratio 0.8, got %v", r)
	}
	if r := cacheHitRatioPreferred(0, 0, 25, 100); r == nil || *r != 0.25 {
		t.Fatalf("expected fallback reported ratio 0.25, got %v", r)
	}
	if r := cacheHitRatioPreferred(0, 0, 0, 0); r != nil {
		t.Fatalf("expected nil ratio when no denominator, got %v", *r)
	}

	// Hour buckets span days * 24 contiguous slots.
	loc, _ := time.LoadLocation("Asia/Shanghai")
	now := time.Date(2026, 12, 19, 15, 0, 0, 0, loc)
	dows, hours, starts, ends := buildHourBuckets(now, loc, 7)
	if len(dows) != 168 || len(hours) != 168 || len(starts) != 168 || len(ends) != 168 {
		t.Fatalf("unexpected hour bucket count: %d", len(dows))
	}
	if dows[len(dows)-1] != 5 { // 2026-12-19 is Saturday => Mon=0..Sat=5
		t.Fatalf("unexpected dow for 2026-12-19: %d", dows[len(dows)-1])
	}

	// Sankey prefixes keep graph strictly acyclic even if names collide.
	sankey := buildDashboardSankey(
		map[string]int64{"chat\x00chat": 100},
		map[string]int64{"chat\x00output": 40, "chat\x00uncached_input": 60},
	)
	for _, n := range sankey.Nodes {
		if !strings.HasPrefix(n.Key, "kind:") && !strings.HasPrefix(n.Key, "model:") && !strings.HasPrefix(n.Key, "tok:") {
			t.Fatalf("unprefixed sankey node key: %+v", n)
		}
	}
	if len(sankey.Links) != 3 {
		t.Fatalf("expected 3 sankey links, got %d", len(sankey.Links))
	}
}
