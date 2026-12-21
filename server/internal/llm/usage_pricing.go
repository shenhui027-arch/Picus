package llm

import (
	"context"
	"fmt"
	"slices"
	"sort"
	"strconv"
	"strings"
)

// ModelPrice holds optional per-million-token rates for one model in a single currency.
type ModelPrice struct {
	InputPerM      *float64 `json:"input_price_per_m"`
	OutputPerM     *float64 `json:"output_price_per_m"`
	CacheReadPerM  *float64 `json:"cache_read_price_per_m"`
	CacheWritePerM *float64 `json:"cache_write_price_per_m"`
	Currency       string   `json:"price_currency"`
}

func (p *ModelPrice) hasAnyRate() bool {
	if p == nil || p.Currency == "" {
		return false
	}
	return p.InputPerM != nil || p.OutputPerM != nil || p.CacheReadPerM != nil || p.CacheWritePerM != nil
}

// ModelCostResult holds estimated billed cost and cache savings in a single currency.
// Fields remain nil when the corresponding unit price is not configured.
type ModelCostResult struct {
	Currency        string
	TotalCost       *float64
	InputCost       *float64
	CacheReadCost   *float64
	CacheWriteCost  *float64
	OutputCost      *float64
	ThinkingCost    *float64
	CacheSavings    *float64
	Priced          bool
	Partial         bool
	MissingBaseRate bool
}

func splitCostTokens(uncachedIn, cacheRead, cacheWrite, nonThinkOut, thinking int64, price *ModelPrice) (priced, unpriced int64) {
	if !price.hasAnyRate() {
		return 0, max(0, uncachedIn) + max(0, cacheRead) + max(0, cacheWrite) + max(0, nonThinkOut) + max(0, thinking)
	}
	add := func(tokens int64, rate *float64) {
		tokens = max(0, tokens)
		if rate != nil {
			priced += tokens
		} else {
			unpriced += tokens
		}
	}
	add(uncachedIn, price.InputPerM)
	add(cacheRead, price.CacheReadPerM)
	add(cacheWrite, price.CacheWritePerM)
	add(nonThinkOut, price.OutputPerM)
	add(thinking, price.OutputPerM)
	return priced, unpriced
}

// computeModelCost computes estimated token cost from disjoint token segments and a model's unit rates.
// Thinking tokens share OutputPerM when configured. Cache savings are only reported when both InputPerM
// and CacheReadPerM are configured and cacheRead > 0. Never fabricates 0 cost for unpriced models.
func computeModelCost(uncachedIn, cacheRead, cacheWrite, nonThinkOut, thinking int64, price *ModelPrice) ModelCostResult {
	if !price.hasAnyRate() {
		return ModelCostResult{}
	}
	res := ModelCostResult{Currency: price.Currency}
	var total float64
	add := func(dst **float64, tokens int64, rate *float64) {
		if tokens <= 0 {
			return
		}
		if rate == nil {
			res.Partial = true
			return
		}
		v := (float64(tokens) / 1_000_000.0) * (*rate)
		*dst = &v
		total += v
		res.Priced = true
	}
	add(&res.InputCost, uncachedIn, price.InputPerM)
	add(&res.CacheReadCost, cacheRead, price.CacheReadPerM)
	add(&res.CacheWriteCost, cacheWrite, price.CacheWritePerM)
	add(&res.OutputCost, nonThinkOut, price.OutputPerM)
	add(&res.ThinkingCost, thinking, price.OutputPerM)
	res.MissingBaseRate = (uncachedIn > 0 && price.InputPerM == nil) ||
		((nonThinkOut > 0 || thinking > 0) && price.OutputPerM == nil)
	if res.Priced {
		res.TotalCost = &total
	} else {
		res.Partial = false
	}
	if price.InputPerM != nil && price.CacheReadPerM != nil && cacheRead > 0 {
		savings := (float64(cacheRead) / 1_000_000.0) * (*price.InputPerM - *price.CacheReadPerM)
		res.CacheSavings = &savings
	}
	return res
}

type currencyCostBucket struct {
	Currency       string  `json:"currency"`
	TotalCost      float64 `json:"total_cost"`
	InputCost      float64 `json:"input_cost"`
	CacheReadCost  float64 `json:"cache_read_cost"`
	CacheWriteCost float64 `json:"cache_write_cost"`
	OutputCost     float64 `json:"output_cost"`
	ThinkingCost   float64 `json:"thinking_cost"`
	CacheSavings   float64 `json:"cache_savings"`
	hasSavings     bool
}

type CurrencyCost struct {
	Currency       string   `json:"currency"`
	TotalCost      float64  `json:"total_cost"`
	InputCost      float64  `json:"input_cost"`
	CacheReadCost  float64  `json:"cache_read_cost"`
	CacheWriteCost float64  `json:"cache_write_cost"`
	OutputCost     float64  `json:"output_cost"`
	ThinkingCost   float64  `json:"thinking_cost"`
	CacheSavings   *float64 `json:"cache_savings"`
}

func addCurrencyCost(acc map[string]*currencyCostBucket, res ModelCostResult) {
	if !res.Priced || res.TotalCost == nil || res.Currency == "" {
		return
	}
	b := acc[res.Currency]
	if b == nil {
		b = &currencyCostBucket{Currency: res.Currency}
		acc[res.Currency] = b
	}
	b.TotalCost += *res.TotalCost
	if res.InputCost != nil {
		b.InputCost += *res.InputCost
	}
	if res.CacheReadCost != nil {
		b.CacheReadCost += *res.CacheReadCost
	}
	if res.CacheWriteCost != nil {
		b.CacheWriteCost += *res.CacheWriteCost
	}
	if res.OutputCost != nil {
		b.OutputCost += *res.OutputCost
	}
	if res.ThinkingCost != nil {
		b.ThinkingCost += *res.ThinkingCost
	}
	if res.CacheSavings != nil {
		b.CacheSavings += *res.CacheSavings
		b.hasSavings = true
	}
}

func sortedCurrencyCosts(acc map[string]*currencyCostBucket) []CurrencyCost {
	if len(acc) == 0 {
		return []CurrencyCost{}
	}
	keys := make([]string, 0, len(acc))
	for k := range acc {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	out := make([]CurrencyCost, 0, len(keys))
	for _, k := range keys {
		b := acc[k]
		var savings *float64
		if b.hasSavings {
			v := b.CacheSavings
			savings = &v
		}
		out = append(out, CurrencyCost{
			Currency:       b.Currency,
			TotalCost:      b.TotalCost,
			InputCost:      b.InputCost,
			CacheReadCost:  b.CacheReadCost,
			CacheWriteCost: b.CacheWriteCost,
			OutputCost:     b.OutputCost,
			ThinkingCost:   b.ThinkingCost,
			CacheSavings:   savings,
		})
	}
	return out
}

type indexedModel struct {
	id    int64
	name  string
	model string
	price *ModelPrice
}

type modelPriceIndex struct {
	byID    map[int64]*indexedModel
	byAlias map[string][]int64
}

func buildModelPriceIndex(models []Model) *modelPriceIndex {
	idx := &modelPriceIndex{
		byID:    make(map[int64]*indexedModel, len(models)),
		byAlias: make(map[string][]int64, len(models)*2),
	}
	addAlias := func(alias string, id int64) {
		key := strings.TrimSpace(alias)
		if key == "" {
			return
		}
		if !slices.Contains(idx.byAlias[key], id) {
			idx.byAlias[key] = append(idx.byAlias[key], id)
		}
	}
	for _, m := range models {
		var price *ModelPrice
		if m.PriceCurrency != nil && validCurrency(*m.PriceCurrency) {
			p := &ModelPrice{
				InputPerM:      m.InputPricePerM,
				OutputPerM:     m.OutputPricePerM,
				CacheReadPerM:  m.CacheReadPricePerM,
				CacheWritePerM: m.CacheWritePricePerM,
				Currency:       *m.PriceCurrency,
			}
			if p.hasAnyRate() {
				price = p
			}
		} else if p := m.ReferencePrice; p != nil && m.PriceCurrency == nil && m.InputPricePerM == nil &&
			m.OutputPricePerM == nil && m.CacheReadPricePerM == nil && m.CacheWritePricePerM == nil {
			// An explicit zero, even a partial override, opts out of the entire reference tariff.
			price = &ModelPrice{InputPerM: p.Input, OutputPerM: p.Output, CacheReadPerM: p.CacheRead,
				CacheWritePerM: p.CacheWrite, Currency: p.Currency}
		}
		entry := &indexedModel{id: m.ID, name: m.Name, model: m.ModelID, price: price}
		idx.byID[m.ID] = entry
		addAlias(m.Name, m.ID)
		addAlias(m.ModelID, m.ID)
	}
	return idx
}

func (idx *modelPriceIndex) match(modelID *int64, modelName string) (status string, matched *indexedModel) {
	if modelID != nil && *modelID > 0 {
		m, ok := idx.byID[*modelID]
		if !ok {
			return "unmatched", nil
		}
		if m.price == nil {
			return "unpriced", m
		}
		return "priced", m
	}
	key := strings.TrimSpace(modelName)
	if key == "" || key == "unknown" {
		return "unmatched", nil
	}
	ids := idx.byAlias[key]
	switch len(ids) {
	case 0:
		return "unmatched", nil
	case 1:
		m := idx.byID[ids[0]]
		if m.price == nil {
			return "unpriced", m
		}
		return "priced", m
	default:
		return "ambiguous", nil
	}
}

func (s *Service) loadModelPriceIndex(ctx context.Context) (*modelPriceIndex, error) {
	models, err := s.Models(ctx)
	if err != nil {
		return nil, fmt.Errorf("load llm model prices: %w", err)
	}
	return buildModelPriceIndex(models), nil
}

type usageRate struct {
	Key    string `json:"lookup_key"`
	Status string `json:"match_status"`
	*ModelPrice
}

// Ship only configured model rates to Postgres. All aliases and overrides are
// resolved here, so sorting before pagination uses the same index as the dashboard.
func (idx *modelPriceIndex) usageRates() []usageRate {
	rates := make([]usageRate, 0, len(idx.byID)+len(idx.byAlias))
	add := func(key string, id *int64, alias string) {
		status, model := idx.match(id, alias)
		rate := usageRate{Key: key, Status: status}
		if model != nil {
			rate.ModelPrice = model.price
		}
		rates = append(rates, rate)
	}
	for id := range idx.byID {
		add("id:"+strconv.FormatInt(id, 10), &id, "")
	}
	for alias := range idx.byAlias {
		add("name:"+alias, nil, alias)
	}
	return rates
}
