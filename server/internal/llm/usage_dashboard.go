package llm

import (
	"context"
	"fmt"
	"net/http"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"golang.org/x/sync/errgroup"

	"picus/internal/auth"
	"picus/internal/httpapi"
	"picus/internal/timeutil"
)

const (
	maxDashboardRunsLim = 100
	defaultRunsLim      = 20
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

func parseDashboardDays(raw string) (int, bool) {
	if raw == "" {
		return defaultUsageDays, true
	}
	n, err := strconv.Atoi(raw)
	if err != nil {
		return 0, false
	}
	switch n {
	case 7, 14, 30, 90:
		return n, true
	default:
		return 0, false
	}
}

// parseUsageLocation validates an IANA timezone name, rejecting "Local" so Postgres never sees it.
func parseUsageLocation(raw string) (*time.Location, string, bool) {
	tz := strings.TrimSpace(raw)
	if tz == "" {
		return time.UTC, "UTC", true
	}
	if strings.EqualFold(tz, "local") {
		return nil, "", false
	}
	loc, err := time.LoadLocation(tz)
	if err != nil {
		return nil, "", false
	}
	return loc, loc.String(), true
}

func cacheHitRatioPreferred(completeRead, completeIn, reportedRead, reportedIn int64) *float64 {
	if completeIn > 0 {
		return cacheHitRatio(completeRead, completeIn)
	}
	return cacheHitRatio(reportedRead, reportedIn)
}

func ratioPtr(num, den int64) *float64 {
	if den <= 0 {
		return nil
	}
	v := float64(num) / float64(den)
	return &v
}

func avgPtr(total, count int64) *float64 {
	if count <= 0 {
		return nil
	}
	v := float64(total) / float64(count)
	return &v
}

type usageFilter struct {
	days          int
	loc           *time.Location
	tz            string
	scope         string // "all" | "self"
	selfUserID    int64
	kind          string // "" | chat | investigation | workflow | compaction
	model         string
	user          string // username or actor_type (admin only)
	includeSystem bool
	date          string // YYYY-MM-DD (runs endpoint only)
}

func parseUsageFilter(r *http.Request, user auth.User, allowDate bool) (usageFilter, string, string) {
	q := r.URL.Query()
	days, ok := parseDashboardDays(q.Get("days"))
	if !ok {
		return usageFilter{}, "llm.invalid_days", "days 参数必须是 7、14、30 或 90"
	}
	loc, tz, ok := parseUsageLocation(q.Get("tz"))
	if !ok {
		return usageFilter{}, "llm.invalid_tz", "tz 参数必须是合法的 IANA 时区名称，不能为 Local"
	}
	kind := strings.TrimSpace(q.Get("kind"))
	switch kind {
	case "", "chat", "investigation", "workflow", "compaction":
	default:
		return usageFilter{}, "llm.invalid_kind", "kind 参数必须是 chat、investigation、workflow 或 compaction"
	}
	f := usageFilter{
		days:  days,
		loc:   loc,
		tz:    tz,
		kind:  kind,
		model: strings.TrimSpace(q.Get("model")),
	}
	if user.Can("admin") {
		f.scope = "all"
		f.user = strings.TrimSpace(q.Get("user"))
		rawSys := strings.TrimSpace(q.Get("include_system"))
		f.includeSystem = rawSys == "" || rawSys == "1" || strings.EqualFold(rawSys, "true")
	} else {
		f.scope = "self"
		f.selfUserID = user.ID
		f.includeSystem = false
	}
	if allowDate {
		if rawDate := strings.TrimSpace(q.Get("date")); rawDate != "" {
			if _, err := time.ParseInLocation("2006-01-02", rawDate, loc); err != nil {
				return usageFilter{}, "llm.invalid_date", "date 参数格式必须为 YYYY-MM-DD"
			}
			f.date = rawDate
		}
	}
	return f, "", ""
}

// sqlFilter builds the parameterized WHERE conditions for agent_steps+agent_runs and assistant_compactions.
// Args 1..2 are reserved for windowStart and windowEnd; subsequent args are appended to args.
func (f usageFilter) buildRunWhere(args *[]any) string {
	var conds []string
	if f.scope == "self" {
		*args = append(*args, f.selfUserID)
		conds = append(conds, fmt.Sprintf("ar.user_id = $%d", len(*args)))
	} else {
		if !f.includeSystem {
			conds = append(conds, "ar.user_id IS NOT NULL")
		}
		if f.user != "" {
			*args = append(*args, f.user)
			p := len(*args)
			conds = append(conds, fmt.Sprintf(`(ar.username = $%d OR CASE
				WHEN ar.user_id IS NOT NULL THEN 'human'
				WHEN ar.kind = 'investigation' THEN 'system_investigation'
				WHEN ar.kind = 'workflow' THEN 'system_workflow'
				ELSE 'system'
			END = $%d)`, p, p))
		}
	}
	if f.kind != "" {
		if f.kind == "compaction" {
			conds = append(conds, "FALSE")
		} else {
			*args = append(*args, f.kind)
			conds = append(conds, fmt.Sprintf("ar.kind = $%d", len(*args)))
		}
	}
	if f.model != "" {
		*args = append(*args, f.model)
		conds = append(conds, fmt.Sprintf("COALESCE(NULLIF(ar.model_name, ''), 'unknown') = $%d", len(*args)))
	}
	if len(conds) == 0 {
		return "TRUE"
	}
	return strings.Join(conds, " AND ")
}

func (f usageFilter) buildCompactionWhere(args *[]any) string {
	if f.kind != "" && f.kind != "compaction" {
		return "FALSE"
	}
	var conds []string
	if f.scope == "self" {
		*args = append(*args, f.selfUserID)
		conds = append(conds, fmt.Sprintf("ac.user_id = $%d", len(*args)))
	} else {
		if !f.includeSystem {
			conds = append(conds, "ac.user_id IS NOT NULL")
		}
		if f.user != "" {
			*args = append(*args, f.user)
			p := len(*args)
			conds = append(conds, fmt.Sprintf(`(CASE WHEN ac.user_id IS NOT NULL THEN COALESCE(NULLIF(u.username, ''), 'user:' || ac.user_id::text) ELSE 'system' END = $%d OR CASE WHEN ac.user_id IS NOT NULL THEN 'human' ELSE 'system' END = $%d)`, p, p))
		}
	}
	if f.model != "" {
		*args = append(*args, f.model)
		conds = append(conds, fmt.Sprintf("COALESCE(NULLIF(c.model_name, ''), 'unknown') = $%d", len(*args)))
	}
	if len(conds) == 0 {
		return "TRUE"
	}
	return strings.Join(conds, " AND ")
}

type dashboardTotals struct {
	Runs               int64    `json:"runs"`
	ModelRuns          int64    `json:"model_runs"`
	Calls              int64    `json:"calls"`
	Errors             int64    `json:"errors"`
	Retries            int64    `json:"retries"`
	LimitHits          int64    `json:"limit_hits"`
	Compactions        int64    `json:"compactions"`
	RateLimited        int64    `json:"rate_limited"`
	ErrorCodeReported  int64    `json:"error_code_reported"`
	Input              int64    `json:"input"`
	CacheRead          int64    `json:"cache_read"`
	CacheWrite         int64    `json:"cache_write"`
	Output             int64    `json:"output"`
	Thinking           int64    `json:"thinking"`
	TotalInput         int64    `json:"total_input"`
	TotalOutput        int64    `json:"total_output"`
	TotalTokens        int64    `json:"total_tokens"`
	CacheHitRatio      *float64 `json:"cache_hit_ratio"`
	CacheReportedRatio *float64 `json:"cache_reported_ratio"`
	P50MS              *float64 `json:"p50_ms"`
	P95MS              *float64 `json:"p95_ms"`
	AvgTokensPerRun    *float64 `json:"avg_tokens_per_run"`
	AvgTokensPerChat   *float64 `json:"avg_tokens_per_chat"`
	AvgTokensPerInvest *float64 `json:"avg_tokens_per_investigation"`
}

type dashboardPricingCoverage struct {
	TotalTokens     int64    `json:"total_tokens"`
	PricedTokens    int64    `json:"priced_tokens"`
	UnpricedTokens  int64    `json:"unpriced_tokens"`
	UnmatchedTokens int64    `json:"unmatched_tokens"`
	AmbiguousTokens int64    `json:"ambiguous_tokens"`
	PricedRatio     *float64 `json:"priced_ratio"`
	UnpricedModels  []string `json:"unpriced_models"`
	UnmatchedModels []string `json:"unmatched_models"`
	AmbiguousModels []string `json:"ambiguous_models"`
}

type dashboardDailyPoint struct {
	Date               string         `json:"date"`
	Input              int64          `json:"input"`
	CacheRead          int64          `json:"cache_read"`
	CacheWrite         int64          `json:"cache_write"`
	Output             int64          `json:"output"`
	Thinking           int64          `json:"thinking"`
	TotalInput         int64          `json:"total_input"`
	TotalOutput        int64          `json:"total_output"`
	TotalTokens        int64          `json:"total_tokens"`
	CacheHitRatio      *float64       `json:"cache_hit_ratio"`
	CacheReportedRatio *float64       `json:"cache_reported_ratio"`
	Calls              int64          `json:"calls"`
	Errors             int64          `json:"errors"`
	Retries            int64          `json:"retries"`
	LimitHits          int64          `json:"limit_hits"`
	RateLimited        int64          `json:"rate_limited"`
	P50MS              *float64       `json:"p50_ms"`
	P95MS              *float64       `json:"p95_ms"`
	CostsByCurrency    []CurrencyCost `json:"costs_by_currency"`
}

type dashboardByKind struct {
	Kind            string         `json:"kind"`
	Runs            int64          `json:"runs"`
	Calls           int64          `json:"calls"`
	Errors          int64          `json:"errors"`
	LimitHits       int64          `json:"limit_hits"`
	Input           int64          `json:"input"`
	CacheRead       int64          `json:"cache_read"`
	CacheWrite      int64          `json:"cache_write"`
	Output          int64          `json:"output"`
	Thinking        int64          `json:"thinking"`
	TotalTokens     int64          `json:"total_tokens"`
	CacheHitRatio   *float64       `json:"cache_hit_ratio"`
	CostsByCurrency []CurrencyCost `json:"costs_by_currency"`
}

type dashboardModelCost struct {
	Currency     string   `json:"currency"`
	TotalCost    *float64 `json:"total_cost"`
	CacheSavings *float64 `json:"cache_savings"`
}

type dashboardByModel struct {
	Model              string              `json:"model"`
	ModelID            *int64              `json:"model_id"`
	PricingStatus      string              `json:"pricing_status"` // priced | partial | unpriced | unmatched | ambiguous
	Currency           *string             `json:"currency"`
	InputPricePerM     *float64            `json:"input_price_per_m"`
	OutputPricePerM    *float64            `json:"output_price_per_m"`
	Runs               int64               `json:"runs"`
	Calls              int64               `json:"calls"`
	Errors             int64               `json:"errors"`
	Retries            int64               `json:"retries"`
	RateLimited        int64               `json:"rate_limited"`
	Input              int64               `json:"input"`
	CacheRead          int64               `json:"cache_read"`
	CacheWrite         int64               `json:"cache_write"`
	Output             int64               `json:"output"`
	Thinking           int64               `json:"thinking"`
	TotalTokens        int64               `json:"total_tokens"`
	AvgTokensPerRun    *float64            `json:"avg_tokens_per_run"`
	CacheHitRatio      *float64            `json:"cache_hit_ratio"`
	CacheReportedRatio *float64            `json:"cache_reported_ratio"`
	P50MS              *float64            `json:"p50_ms"`
	P95MS              *float64            `json:"p95_ms"`
	Cost               *dashboardModelCost `json:"cost"`
	CostsByCurrency    []CurrencyCost      `json:"costs_by_currency,omitempty"`
}

type dashboardByUser struct {
	Key             string         `json:"key"`
	Username        string         `json:"username"`
	ActorType       string         `json:"actor_type"`
	Runs            int64          `json:"runs"`
	Calls           int64          `json:"calls"`
	Errors          int64          `json:"errors"`
	Input           int64          `json:"input"`
	CacheRead       int64          `json:"cache_read"`
	CacheWrite      int64          `json:"cache_write"`
	Output          int64          `json:"output"`
	Thinking        int64          `json:"thinking"`
	TotalTokens     int64          `json:"total_tokens"`
	AvgTokensPerRun *float64       `json:"avg_tokens_per_run"`
	CacheHitRatio   *float64       `json:"cache_hit_ratio"`
	CostsByCurrency []CurrencyCost `json:"costs_by_currency"`
}

type dashboardScatterModel struct {
	Key             string   `json:"key"`
	Label           string   `json:"label"`
	AvgTokensPerRun float64  `json:"avg_tokens_per_run"`
	CacheHitRatio   *float64 `json:"cache_hit_ratio"`
	TotalTokens     int64    `json:"total_tokens"`
	Calls           int64    `json:"calls"`
	Errors          int64    `json:"errors"`
	P95MS           *float64 `json:"p95_ms"`
}

type dashboardScatterUser struct {
	Key             string   `json:"key"`
	Label           string   `json:"label"`
	ActorType       string   `json:"actor_type"`
	AvgTokensPerRun float64  `json:"avg_tokens_per_run"`
	CacheHitRatio   *float64 `json:"cache_hit_ratio"`
	TotalTokens     int64    `json:"total_tokens"`
	Runs            int64    `json:"runs"`
	Calls           int64    `json:"calls"`
}

type dashboardSankeyNode struct {
	Key      string `json:"key"`
	Name     string `json:"name"`
	Category string `json:"category"` // kind | model | token
}

type dashboardSankeyLink struct {
	Source string `json:"source"`
	Target string `json:"target"`
	Value  int64  `json:"value"`
}

type dashboardSankey struct {
	Nodes []dashboardSankeyNode `json:"nodes"`
	Links []dashboardSankeyLink `json:"links"`
}

type dashboardReport struct {
	Days            int                      `json:"days"`
	TZ              string                   `json:"tz"`
	Scope           string                   `json:"scope"`
	IncludeSystem   bool                     `json:"include_system"`
	Totals          dashboardTotals          `json:"totals"`
	PrevTotals      dashboardTotals          `json:"prev_totals"`
	CostsByCurrency []CurrencyCost           `json:"costs_by_currency"`
	PricingCoverage dashboardPricingCoverage `json:"pricing_coverage"`
	Daily           []dashboardDailyPoint    `json:"daily"`
	ByKind          []dashboardByKind        `json:"by_kind"`
	ByModel         []dashboardByModel       `json:"by_model"`
	ByUser          []dashboardByUser        `json:"by_user"`
	ScatterModels   []dashboardScatterModel  `json:"scatter_models"`
	ScatterUsers    []dashboardScatterUser   `json:"scatter_users"`
	Sankey          dashboardSankey          `json:"sankey"`
}

func (s *Service) getUsageDashboardHandler(w http.ResponseWriter, r *http.Request, user auth.User) {
	f, errCode, errMsg := parseUsageFilter(r, user, false)
	if errCode != "" {
		httpapi.WriteErrorCode(w, http.StatusBadRequest, errCode, errMsg)
		return
	}
	report, err := s.usageDashboard(r.Context(), time.Now(), f)
	if err != nil {
		httpapi.Fail(s.log, w, r, err)
		return
	}
	httpapi.WriteJSON(w, http.StatusOK, report)
}

func (s *Service) queryWindowTotals(ctx context.Context, start, end time.Time, f usageFilter) (dashboardTotals, error) {
	args := []any{start, end}
	runWhere := f.buildRunWhere(&args)
	cmpWhere := f.buildCompactionWhere(&args)
	var tot dashboardTotals
	var compRead, compIn, repRead, repIn, stepIn int64
	var modelTokens, chatRuns, chatTokens, invRuns, invTokens int64
	err := s.pool.QueryRow(ctx, `
		WITH step_tot AS (
		  SELECT count(*) AS calls,
		         count(DISTINCT st.run_id) AS model_runs,
		         count(DISTINCT st.run_id) FILTER (WHERE ar.kind = 'chat') AS chat_runs,
		         count(DISTINCT st.run_id) FILTER (WHERE ar.kind = 'investigation') AS inv_runs,
		         count(*) FILTER (WHERE st.status = 'error') AS errors,
		         COALESCE(sum(st.retries), 0)::bigint AS retries,
		         count(*) FILTER (WHERE st.status = 'error' AND st.error_code IN ('http_429', 'rate_limited')) AS rate_limited,
		         count(*) FILTER (WHERE st.status = 'error' AND st.error_code IS NOT NULL) AS error_code_reported,
		         COALESCE(sum(GREATEST(0, COALESCE(st.input_tokens, 0) - COALESCE(st.cache_read_tokens, 0) - COALESCE(st.cache_write_tokens, 0))), 0)::bigint AS uncached_in,
		         COALESCE(sum(COALESCE(st.cache_read_tokens, 0)), 0)::bigint AS cache_read,
		         COALESCE(sum(COALESCE(st.cache_write_tokens, 0)), 0)::bigint AS cache_write,
		         COALESCE(sum(GREATEST(0, COALESCE(st.output_tokens, 0) - COALESCE(st.thinking_tokens, 0))), 0)::bigint AS non_think_out,
		         COALESCE(sum(COALESCE(st.thinking_tokens, 0)), 0)::bigint AS thinking,
		         COALESCE(sum(COALESCE(st.input_tokens, 0)), 0)::bigint AS total_in,
		         COALESCE(sum(COALESCE(st.output_tokens, 0)), 0)::bigint AS total_out,
		         COALESCE(sum(st.cache_read_tokens) FILTER (WHERE (st.context_parts->'cache_read_complete') = 'true'::jsonb AND st.cache_read_tokens IS NOT NULL AND st.input_tokens > 0), 0)::bigint AS complete_cache_read,
		         COALESCE(sum(st.input_tokens) FILTER (WHERE (st.context_parts->'cache_read_complete') = 'true'::jsonb AND st.cache_read_tokens IS NOT NULL AND st.input_tokens > 0), 0)::bigint AS complete_input,
		         COALESCE(sum(st.cache_read_tokens) FILTER (WHERE st.cache_read_tokens IS NOT NULL AND st.input_tokens > 0), 0)::bigint AS reported_cache_read,
		         COALESCE(sum(st.input_tokens) FILTER (WHERE st.cache_read_tokens IS NOT NULL AND st.input_tokens > 0), 0)::bigint AS reported_input,
		         COALESCE(sum(st.input_tokens) FILTER (WHERE st.input_tokens > 0), 0)::bigint AS step_input,
		         COALESCE(sum(COALESCE(st.input_tokens, 0) + COALESCE(st.output_tokens, 0)) FILTER (WHERE ar.kind = 'chat'), 0)::bigint AS chat_tokens,
		         COALESCE(sum(COALESCE(st.input_tokens, 0) + COALESCE(st.output_tokens, 0)) FILTER (WHERE ar.kind = 'investigation'), 0)::bigint AS inv_tokens,
		         percentile_cont(0.5) WITHIN GROUP (ORDER BY st.duration_ms) FILTER (WHERE st.status <> 'running') AS p50_ms,
		         percentile_cont(0.95) WITHIN GROUP (ORDER BY st.duration_ms) FILTER (WHERE st.status <> 'running') AS p95_ms
		    FROM agent_steps st
		    JOIN agent_runs ar ON ar.id = st.run_id
		   WHERE st.kind = 'model' AND st.started_at >= $1 AND st.started_at < $2 AND `+runWhere+`
		),
		run_tot AS (
		  SELECT count(*) AS runs,
		         count(*) FILTER (WHERE ar.status = 'limit') AS limit_hits
		    FROM agent_runs ar
		   WHERE ar.started_at >= $1 AND ar.started_at < $2 AND `+runWhere+`
		),
		cmp_tot AS (
		  SELECT count(*) AS compactions,
		         COALESCE(sum(c.input_tokens), 0)::bigint AS input_tokens,
		         COALESCE(sum(c.output_tokens), 0)::bigint AS output_tokens
		    FROM assistant_compactions c
		    JOIN assistant_conversations ac ON ac.id = c.conversation_id
		    LEFT JOIN users u ON u.id = ac.user_id
		   WHERE c.created_at >= $1 AND c.created_at < $2 AND `+cmpWhere+`
		)
		SELECT rt.runs, st.calls, st.errors, st.retries, rt.limit_hits, ct.compactions,
		       st.rate_limited, st.error_code_reported,
		       st.uncached_in + ct.input_tokens,
		       st.cache_read,
		       st.cache_write,
		       st.non_think_out + ct.output_tokens,
		       st.thinking,
		       st.total_in + ct.input_tokens,
		       st.total_out + ct.output_tokens,
		       st.complete_cache_read, st.complete_input,
		       st.reported_cache_read, st.reported_input, st.step_input,
		       st.p50_ms, st.p95_ms,
		       st.model_runs, st.total_in + st.total_out,
		       st.chat_runs, st.chat_tokens, st.inv_runs, st.inv_tokens
		  FROM step_tot st, run_tot rt, cmp_tot ct`,
		args...,
	).Scan(
		&tot.Runs, &tot.Calls, &tot.Errors, &tot.Retries, &tot.LimitHits, &tot.Compactions,
		&tot.RateLimited, &tot.ErrorCodeReported,
		&tot.Input, &tot.CacheRead, &tot.CacheWrite, &tot.Output, &tot.Thinking,
		&tot.TotalInput, &tot.TotalOutput,
		&compRead, &compIn, &repRead, &repIn, &stepIn,
		&tot.P50MS, &tot.P95MS,
		&tot.ModelRuns, &modelTokens, &chatRuns, &chatTokens, &invRuns, &invTokens,
	)
	if err != nil {
		return dashboardTotals{}, err
	}
	tot.TotalTokens = tot.Input + tot.CacheRead + tot.CacheWrite + tot.Output + tot.Thinking
	tot.CacheHitRatio = cacheHitRatioPreferred(compRead, compIn, repRead, repIn)
	tot.CacheReportedRatio = ratioPtr(repIn, stepIn)
	// Averages describe runs with model calls in the window, not compactions
	// or all runs whose start timestamp happens to fall in it.
	tot.AvgTokensPerRun = avgPtr(modelTokens, tot.ModelRuns)
	tot.AvgTokensPerChat = avgPtr(chatTokens, chatRuns)
	tot.AvgTokensPerInvest = avgPtr(invTokens, invRuns)
	return tot, nil
}

func (s *Service) usageDashboard(ctx context.Context, now time.Time, f usageFilter) (dashboardReport, error) {
	idx, starts, ends, labels := timeutil.DayBuckets(now, f.loc, f.days)
	windowStart, windowEnd := starts[0], ends[len(ends)-1]
	prevStart := windowStart.AddDate(0, 0, -f.days)

	report := dashboardReport{
		Days:            f.days,
		TZ:              f.tz,
		Scope:           f.scope,
		IncludeSystem:   f.includeSystem,
		CostsByCurrency: []CurrencyCost{},
		PricingCoverage: dashboardPricingCoverage{
			UnpricedModels:  []string{},
			UnmatchedModels: []string{},
			AmbiguousModels: []string{},
		},
		Daily:         make([]dashboardDailyPoint, len(labels)),
		ByKind:        []dashboardByKind{},
		ByModel:       []dashboardByModel{},
		ByUser:        []dashboardByUser{},
		ScatterModels: []dashboardScatterModel{},
		ScatterUsers:  []dashboardScatterUser{},
		Sankey:        dashboardSankey{Nodes: []dashboardSankeyNode{}, Links: []dashboardSankeyLink{}},
	}
	for i, lbl := range labels {
		report.Daily[i] = dashboardDailyPoint{Date: lbl, CostsByCurrency: []CurrencyCost{}}
	}

	type costSliceRow struct {
		dayIdx                                                   int
		kind, userKey, modelName                                 string
		modelID                                                  *int64
		uncachedIn, cacheRead, cacheWrite, nonThinkOut, thinking int64
	}
	type kindRowData struct {
		row                              dashboardByKind
		compRead, compIn, repRead, repIn int64
	}
	type modelRowData struct {
		row                                      dashboardByModel
		compRead, compIn, repRead, repIn, stepIn int64
		compactionTokens                         int64
	}
	type userRowData struct {
		row                              dashboardByUser
		compRead, compIn, repRead, repIn int64
		compactionTokens                 int64
	}

	var (
		priceIdx      *modelPriceIndex
		totals        dashboardTotals
		prevTotals    dashboardTotals
		dailyPoints   = make([]dashboardDailyPoint, len(labels))
		costSlices    []costSliceRow
		kindRowsData  []kindRowData
		modelRowsData []modelRowData
		userRowsData  []userRowData
	)
	for i, lbl := range labels {
		dailyPoints[i] = dashboardDailyPoint{Date: lbl, CostsByCurrency: []CurrencyCost{}}
	}

	eg, gctx := errgroup.WithContext(ctx)
	eg.Go(func() error {
		var err error
		priceIdx, err = s.loadModelPriceIndex(gctx)
		return err
	})
	eg.Go(func() error {
		var err error
		totals, err = s.queryWindowTotals(gctx, windowStart, windowEnd, f)
		if err != nil {
			return fmt.Errorf("query dashboard totals: %w", err)
		}
		return nil
	})
	eg.Go(func() error {
		var err error
		prevTotals, err = s.queryWindowTotals(gctx, prevStart, windowStart, f)
		if err != nil {
			return fmt.Errorf("query dashboard prev totals: %w", err)
		}
		return nil
	})
	eg.Go(func() error {
		// Daily step/run/compaction metrics (excluding costs, computed below from exact per-day model slices).
		dailyArgs := []any{idx, starts, ends}
		runWhereDaily := shiftFilterWhere(f, &dailyArgs, func(fl usageFilter, a *[]any) string { return fl.buildRunWhere(a) })
		cmpWhereDaily := shiftFilterWhere(f, &dailyArgs, func(fl usageFilter, a *[]any) string { return fl.buildCompactionWhere(a) })
		dailyRows, err := s.pool.Query(gctx, `
			WITH days(i, s, e) AS (
			  SELECT * FROM unnest($1::int[], $2::timestamptz[], $3::timestamptz[])
			),
			step_agg AS (
			  SELECT d.i,
			         count(*) AS calls,
			         count(*) FILTER (WHERE st.status = 'error') AS errors,
			         COALESCE(sum(st.retries), 0)::bigint AS retries,
			         count(*) FILTER (WHERE st.status = 'error' AND st.error_code IN ('http_429', 'rate_limited')) AS rate_limited,
			         COALESCE(sum(GREATEST(0, COALESCE(st.input_tokens, 0) - COALESCE(st.cache_read_tokens, 0) - COALESCE(st.cache_write_tokens, 0))), 0)::bigint AS uncached_in,
			         COALESCE(sum(COALESCE(st.cache_read_tokens, 0)), 0)::bigint AS cache_read,
			         COALESCE(sum(COALESCE(st.cache_write_tokens, 0)), 0)::bigint AS cache_write,
			         COALESCE(sum(GREATEST(0, COALESCE(st.output_tokens, 0) - COALESCE(st.thinking_tokens, 0))), 0)::bigint AS non_think_out,
			         COALESCE(sum(COALESCE(st.thinking_tokens, 0)), 0)::bigint AS thinking,
			         COALESCE(sum(COALESCE(st.input_tokens, 0)), 0)::bigint AS total_in,
			         COALESCE(sum(COALESCE(st.output_tokens, 0)), 0)::bigint AS total_out,
			         COALESCE(sum(st.cache_read_tokens) FILTER (WHERE (st.context_parts->'cache_read_complete') = 'true'::jsonb AND st.cache_read_tokens IS NOT NULL AND st.input_tokens > 0), 0)::bigint AS complete_cache_read,
			         COALESCE(sum(st.input_tokens) FILTER (WHERE (st.context_parts->'cache_read_complete') = 'true'::jsonb AND st.cache_read_tokens IS NOT NULL AND st.input_tokens > 0), 0)::bigint AS complete_input,
			         COALESCE(sum(st.cache_read_tokens) FILTER (WHERE st.cache_read_tokens IS NOT NULL AND st.input_tokens > 0), 0)::bigint AS reported_cache_read,
			         COALESCE(sum(st.input_tokens) FILTER (WHERE st.cache_read_tokens IS NOT NULL AND st.input_tokens > 0), 0)::bigint AS reported_input,
			         COALESCE(sum(st.input_tokens) FILTER (WHERE st.input_tokens > 0), 0)::bigint AS step_input,
			         percentile_cont(0.5) WITHIN GROUP (ORDER BY st.duration_ms) FILTER (WHERE st.status <> 'running') AS p50_ms,
			         percentile_cont(0.95) WITHIN GROUP (ORDER BY st.duration_ms) FILTER (WHERE st.status <> 'running') AS p95_ms
			    FROM days d
			    JOIN agent_steps st ON st.kind = 'model' AND st.started_at >= d.s AND st.started_at < d.e
			    JOIN agent_runs ar ON ar.id = st.run_id
			   WHERE `+runWhereDaily+`
			   GROUP BY d.i
			),
			run_agg AS (
			  SELECT d.i,
			         count(*) FILTER (WHERE ar.status = 'limit') AS limit_hits
			    FROM days d
			    JOIN agent_runs ar ON ar.started_at >= d.s AND ar.started_at < d.e
			   WHERE `+runWhereDaily+`
			   GROUP BY d.i
			),
			cmp_agg AS (
			  SELECT d.i,
			         COALESCE(sum(c.input_tokens), 0)::bigint AS input_tokens,
			         COALESCE(sum(c.output_tokens), 0)::bigint AS output_tokens
			    FROM days d
			    JOIN assistant_compactions c ON c.created_at >= d.s AND c.created_at < d.e
			    JOIN assistant_conversations ac ON ac.id = c.conversation_id
			    LEFT JOIN users u ON u.id = ac.user_id
			   WHERE `+cmpWhereDaily+`
			   GROUP BY d.i
			)
			SELECT d.i,
			       COALESCE(sa.uncached_in, 0) + COALESCE(ca.input_tokens, 0),
			       COALESCE(sa.cache_read, 0),
			       COALESCE(sa.cache_write, 0),
			       COALESCE(sa.non_think_out, 0) + COALESCE(ca.output_tokens, 0),
			       COALESCE(sa.thinking, 0),
			       COALESCE(sa.total_in, 0) + COALESCE(ca.input_tokens, 0),
			       COALESCE(sa.total_out, 0) + COALESCE(ca.output_tokens, 0),
			       COALESCE(sa.complete_cache_read, 0),
			       COALESCE(sa.complete_input, 0),
			       COALESCE(sa.reported_cache_read, 0),
			       COALESCE(sa.reported_input, 0),
			       COALESCE(sa.step_input, 0),
			       COALESCE(sa.calls, 0),
			       COALESCE(sa.errors, 0),
			       COALESCE(sa.retries, 0),
			       COALESCE(ra.limit_hits, 0),
			       COALESCE(sa.rate_limited, 0),
			       sa.p50_ms,
			       sa.p95_ms
			  FROM days d
			  LEFT JOIN step_agg sa ON sa.i = d.i
			  LEFT JOIN run_agg ra ON ra.i = d.i
			  LEFT JOIN cmp_agg ca ON ca.i = d.i
			 ORDER BY d.i ASC`,
			dailyArgs...,
		)
		if err != nil {
			return fmt.Errorf("query dashboard daily: %w", err)
		}
		defer dailyRows.Close()
		for dailyRows.Next() {
			var i int
			var pt dashboardDailyPoint
			var compRead, compIn, repRead, repIn, stepIn int64
			if err := dailyRows.Scan(
				&i, &pt.Input, &pt.CacheRead, &pt.CacheWrite, &pt.Output, &pt.Thinking,
				&pt.TotalInput, &pt.TotalOutput,
				&compRead, &compIn, &repRead, &repIn, &stepIn,
				&pt.Calls, &pt.Errors, &pt.Retries, &pt.LimitHits, &pt.RateLimited,
				&pt.P50MS, &pt.P95MS,
			); err != nil {
				return fmt.Errorf("scan dashboard daily: %w", err)
			}
			pt.Date = labels[i]
			pt.TotalTokens = pt.Input + pt.CacheRead + pt.CacheWrite + pt.Output + pt.Thinking
			pt.CacheHitRatio = cacheHitRatioPreferred(compRead, compIn, repRead, repIn)
			pt.CacheReportedRatio = ratioPtr(repIn, stepIn)
			pt.CostsByCurrency = []CurrencyCost{}
			dailyPoints[i] = pt
		}
		return dailyRows.Err()
	})
	eg.Go(func() error {
		// Daily x model cost slices (exact, never averages rates across days or models).
		costArgs := []any{idx, starts, ends}
		costRunWhere := shiftFilterWhere(f, &costArgs, func(fl usageFilter, a *[]any) string { return fl.buildRunWhere(a) })
		costCmpWhere := shiftFilterWhere(f, &costArgs, func(fl usageFilter, a *[]any) string { return fl.buildCompactionWhere(a) })
		costRows, err := s.pool.Query(gctx, `
			WITH days(i, s, e) AS (
			  SELECT * FROM unnest($1::int[], $2::timestamptz[], $3::timestamptz[])
			)
			SELECT d.i, ar.kind,
			       CASE
			         WHEN ar.user_id IS NOT NULL THEN COALESCE(NULLIF(ar.username, ''), 'user:' || ar.user_id::text)
			         WHEN ar.kind = 'investigation' THEN 'system_investigation'
			         WHEN ar.kind = 'workflow' THEN 'system_workflow'
			         ELSE 'system'
			       END AS user_key,
			       ar.model_id,
			       COALESCE(NULLIF(ar.model_name, ''), 'unknown') AS model_name,
			       COALESCE(sum(GREATEST(0, COALESCE(st.input_tokens, 0) - COALESCE(st.cache_read_tokens, 0) - COALESCE(st.cache_write_tokens, 0))), 0)::bigint,
			       COALESCE(sum(COALESCE(st.cache_read_tokens, 0)), 0)::bigint,
			       COALESCE(sum(COALESCE(st.cache_write_tokens, 0)), 0)::bigint,
			       COALESCE(sum(GREATEST(0, COALESCE(st.output_tokens, 0) - COALESCE(st.thinking_tokens, 0))), 0)::bigint,
			       COALESCE(sum(COALESCE(st.thinking_tokens, 0)), 0)::bigint
			  FROM days d
			  JOIN agent_steps st ON st.kind = 'model' AND st.started_at >= d.s AND st.started_at < d.e
			  JOIN agent_runs ar ON ar.id = st.run_id
			 WHERE `+costRunWhere+`
			 GROUP BY 1, 2, 3, 4, 5
			UNION ALL
			SELECT d.i, 'compaction',
			       CASE
			         WHEN ac.user_id IS NOT NULL THEN COALESCE(NULLIF(u.username, ''), 'user:' || ac.user_id::text)
			         ELSE 'system'
			       END AS user_key,
			       c.model_id,
			       COALESCE(NULLIF(c.model_name, ''), 'unknown') AS model_name,
			       COALESCE(sum(c.input_tokens), 0)::bigint,
			       0::bigint, 0::bigint,
			       COALESCE(sum(c.output_tokens), 0)::bigint,
			       0::bigint
			  FROM days d
			  JOIN assistant_compactions c ON c.created_at >= d.s AND c.created_at < d.e
			  JOIN assistant_conversations ac ON ac.id = c.conversation_id
			  LEFT JOIN users u ON u.id = ac.user_id
			 WHERE `+costCmpWhere+`
			 GROUP BY 1, 2, 3, 4, 5`,
			costArgs...,
		)
		if err != nil {
			return fmt.Errorf("query dashboard cost slices: %w", err)
		}
		defer costRows.Close()
		for costRows.Next() {
			var cs costSliceRow
			if err := costRows.Scan(&cs.dayIdx, &cs.kind, &cs.userKey, &cs.modelID, &cs.modelName, &cs.uncachedIn, &cs.cacheRead, &cs.cacheWrite, &cs.nonThinkOut, &cs.thinking); err != nil {
				return fmt.Errorf("scan dashboard cost slice: %w", err)
			}
			costSlices = append(costSlices, cs)
		}
		return costRows.Err()
	})
	eg.Go(func() error {
		kindArgs := []any{windowStart, windowEnd}
		kindRunWhere := f.buildRunWhere(&kindArgs)
		kindCmpWhere := f.buildCompactionWhere(&kindArgs)
		kindRows, err := s.pool.Query(gctx, `
			WITH step_kind AS (
			  SELECT ar.kind,
			         count(*) AS calls,
			         count(*) FILTER (WHERE st.status = 'error') AS errors,
			         COALESCE(sum(GREATEST(0, COALESCE(st.input_tokens, 0) - COALESCE(st.cache_read_tokens, 0) - COALESCE(st.cache_write_tokens, 0))), 0)::bigint AS uncached_in,
			         COALESCE(sum(COALESCE(st.cache_read_tokens, 0)), 0)::bigint AS cache_read,
			         COALESCE(sum(COALESCE(st.cache_write_tokens, 0)), 0)::bigint AS cache_write,
			         COALESCE(sum(GREATEST(0, COALESCE(st.output_tokens, 0) - COALESCE(st.thinking_tokens, 0))), 0)::bigint AS non_think_out,
			         COALESCE(sum(COALESCE(st.thinking_tokens, 0)), 0)::bigint AS thinking,
			         COALESCE(sum(st.cache_read_tokens) FILTER (WHERE (st.context_parts->'cache_read_complete') = 'true'::jsonb AND st.cache_read_tokens IS NOT NULL AND st.input_tokens > 0), 0)::bigint AS complete_cache_read,
			         COALESCE(sum(st.input_tokens) FILTER (WHERE (st.context_parts->'cache_read_complete') = 'true'::jsonb AND st.cache_read_tokens IS NOT NULL AND st.input_tokens > 0), 0)::bigint AS complete_input,
			         COALESCE(sum(st.cache_read_tokens) FILTER (WHERE st.cache_read_tokens IS NOT NULL AND st.input_tokens > 0), 0)::bigint AS reported_cache_read,
			         COALESCE(sum(st.input_tokens) FILTER (WHERE st.cache_read_tokens IS NOT NULL AND st.input_tokens > 0), 0)::bigint AS reported_input
			    FROM agent_steps st
			    JOIN agent_runs ar ON ar.id = st.run_id
			   WHERE st.kind = 'model' AND st.started_at >= $1 AND st.started_at < $2 AND `+kindRunWhere+`
			   GROUP BY ar.kind
			),
			run_kind AS (
			  SELECT ar.kind,
			         count(*) AS runs,
			         count(*) FILTER (WHERE ar.status = 'limit') AS limit_hits
			    FROM agent_runs ar
			   WHERE ar.started_at >= $1 AND ar.started_at < $2 AND `+kindRunWhere+`
			   GROUP BY ar.kind
			)
			SELECT COALESCE(k.kind, s.kind), COALESCE(k.runs, 0), COALESCE(s.calls, 0), COALESCE(s.errors, 0), COALESCE(k.limit_hits, 0),
			       COALESCE(s.uncached_in, 0), COALESCE(s.cache_read, 0), COALESCE(s.cache_write, 0),
			       COALESCE(s.non_think_out, 0), COALESCE(s.thinking, 0),
			       COALESCE(s.complete_cache_read, 0), COALESCE(s.complete_input, 0),
			       COALESCE(s.reported_cache_read, 0), COALESCE(s.reported_input, 0)
			  FROM run_kind k
			  FULL OUTER JOIN step_kind s ON s.kind = k.kind
			UNION ALL
			SELECT 'compaction', count(*), 0::bigint, 0::bigint, 0::bigint,
			       COALESCE(sum(c.input_tokens), 0)::bigint, 0::bigint, 0::bigint,
			       COALESCE(sum(c.output_tokens), 0)::bigint, 0::bigint,
			       0::bigint, 0::bigint, 0::bigint, 0::bigint
			  FROM assistant_compactions c
			  JOIN assistant_conversations ac ON ac.id = c.conversation_id
			  LEFT JOIN users u ON u.id = ac.user_id
			 WHERE c.created_at >= $1 AND c.created_at < $2 AND `+kindCmpWhere+`
			HAVING count(*) > 0`,
			kindArgs...,
		)
		if err != nil {
			return fmt.Errorf("query dashboard by kind: %w", err)
		}
		defer kindRows.Close()
		for kindRows.Next() {
			var kd kindRowData
			if err := kindRows.Scan(
				&kd.row.Kind, &kd.row.Runs, &kd.row.Calls, &kd.row.Errors, &kd.row.LimitHits,
				&kd.row.Input, &kd.row.CacheRead, &kd.row.CacheWrite, &kd.row.Output, &kd.row.Thinking,
				&kd.compRead, &kd.compIn, &kd.repRead, &kd.repIn,
			); err != nil {
				return fmt.Errorf("scan dashboard by kind: %w", err)
			}
			kindRowsData = append(kindRowsData, kd)
		}
		return kindRows.Err()
	})
	eg.Go(func() error {
		modelArgs := []any{windowStart, windowEnd}
		modelRunWhere := f.buildRunWhere(&modelArgs)
		modelCmpWhere := f.buildCompactionWhere(&modelArgs)
		modelRows, err := s.pool.Query(gctx, fmt.Sprintf(`
			WITH step_model AS (
			  SELECT COALESCE(NULLIF(ar.model_name, ''), 'unknown') AS model,
			         count(DISTINCT st.run_id) AS runs,
			         count(*) AS calls,
			         count(*) FILTER (WHERE st.status = 'error') AS errors,
			         COALESCE(sum(st.retries), 0)::bigint AS retries,
			         count(*) FILTER (WHERE st.status = 'error' AND st.error_code IN ('http_429', 'rate_limited')) AS rate_limited,
			         COALESCE(sum(GREATEST(0, COALESCE(st.input_tokens, 0) - COALESCE(st.cache_read_tokens, 0) - COALESCE(st.cache_write_tokens, 0))), 0)::bigint AS uncached_in,
			         COALESCE(sum(COALESCE(st.cache_read_tokens, 0)), 0)::bigint AS cache_read,
			         COALESCE(sum(COALESCE(st.cache_write_tokens, 0)), 0)::bigint AS cache_write,
			         COALESCE(sum(GREATEST(0, COALESCE(st.output_tokens, 0) - COALESCE(st.thinking_tokens, 0))), 0)::bigint AS non_think_out,
			         COALESCE(sum(COALESCE(st.thinking_tokens, 0)), 0)::bigint AS thinking,
			         COALESCE(sum(st.cache_read_tokens) FILTER (WHERE (st.context_parts->'cache_read_complete') = 'true'::jsonb AND st.cache_read_tokens IS NOT NULL AND st.input_tokens > 0), 0)::bigint AS complete_cache_read,
			         COALESCE(sum(st.input_tokens) FILTER (WHERE (st.context_parts->'cache_read_complete') = 'true'::jsonb AND st.cache_read_tokens IS NOT NULL AND st.input_tokens > 0), 0)::bigint AS complete_input,
			         COALESCE(sum(st.cache_read_tokens) FILTER (WHERE st.cache_read_tokens IS NOT NULL AND st.input_tokens > 0), 0)::bigint AS reported_cache_read,
			         COALESCE(sum(st.input_tokens) FILTER (WHERE st.cache_read_tokens IS NOT NULL AND st.input_tokens > 0), 0)::bigint AS reported_input,
			         COALESCE(sum(st.input_tokens) FILTER (WHERE st.input_tokens > 0), 0)::bigint AS step_input,
			         percentile_cont(0.5) WITHIN GROUP (ORDER BY st.duration_ms) FILTER (WHERE st.status <> 'running') AS p50_ms,
			         percentile_cont(0.95) WITHIN GROUP (ORDER BY st.duration_ms) FILTER (WHERE st.status <> 'running') AS p95_ms
			    FROM agent_steps st
			    JOIN agent_runs ar ON ar.id = st.run_id
			   WHERE st.kind = 'model' AND st.started_at >= $1 AND st.started_at < $2 AND %s
			   GROUP BY 1
			),
			cmp_model AS (
			  SELECT COALESCE(NULLIF(c.model_name, ''), 'unknown') AS model,
			         COALESCE(sum(c.input_tokens), 0)::bigint AS input_tokens,
			         COALESCE(sum(c.output_tokens), 0)::bigint AS output_tokens
			    FROM assistant_compactions c
			    JOIN assistant_conversations ac ON ac.id = c.conversation_id
			    LEFT JOIN users u ON u.id = ac.user_id
			   WHERE c.created_at >= $1 AND c.created_at < $2 AND %s
			   GROUP BY 1
			),
			combined AS (
			  SELECT COALESCE(s.model, c.model) AS model,
			         COALESCE(c.input_tokens + c.output_tokens, 0) AS compaction_tokens,
			         COALESCE(s.runs, 0)::bigint AS runs,
			         COALESCE(s.calls, 0)::bigint AS calls,
			         COALESCE(s.errors, 0)::bigint AS errors,
			         COALESCE(s.retries, 0)::bigint AS retries,
			         COALESCE(s.rate_limited, 0)::bigint AS rate_limited,
			         COALESCE(s.uncached_in, 0) + COALESCE(c.input_tokens, 0) AS uncached_in,
			         COALESCE(s.cache_read, 0)::bigint AS cache_read,
			         COALESCE(s.cache_write, 0)::bigint AS cache_write,
			         COALESCE(s.non_think_out, 0) + COALESCE(c.output_tokens, 0) AS non_think_out,
			         COALESCE(s.thinking, 0)::bigint AS thinking,
			         COALESCE(s.complete_cache_read, 0)::bigint AS complete_cache_read,
			         COALESCE(s.complete_input, 0)::bigint AS complete_input,
			         COALESCE(s.reported_cache_read, 0)::bigint AS reported_cache_read,
			         COALESCE(s.reported_input, 0)::bigint AS reported_input,
			         COALESCE(s.step_input, 0)::bigint AS step_input,
			         s.p50_ms,
			         s.p95_ms
			    FROM step_model s
			    FULL OUTER JOIN cmp_model c ON c.model = s.model
			)
			SELECT model, runs, calls, errors, retries, rate_limited,
			       uncached_in, cache_read, cache_write, non_think_out, thinking,
			       uncached_in + cache_read + cache_write + non_think_out + thinking AS total_tokens,
			       complete_cache_read, complete_input, reported_cache_read, reported_input, step_input, p50_ms, p95_ms, compaction_tokens
			  FROM combined
			 ORDER BY total_tokens DESC, calls DESC, model ASC`, modelRunWhere, modelCmpWhere),
			modelArgs...,
		)
		if err != nil {
			return fmt.Errorf("query dashboard by model: %w", err)
		}
		defer modelRows.Close()
		for modelRows.Next() {
			var md modelRowData
			if err := modelRows.Scan(
				&md.row.Model, &md.row.Runs, &md.row.Calls, &md.row.Errors, &md.row.Retries, &md.row.RateLimited,
				&md.row.Input, &md.row.CacheRead, &md.row.CacheWrite, &md.row.Output, &md.row.Thinking,
				&md.row.TotalTokens, &md.compRead, &md.compIn, &md.repRead, &md.repIn, &md.stepIn, &md.row.P50MS, &md.row.P95MS, &md.compactionTokens,
			); err != nil {
				return fmt.Errorf("scan dashboard by model: %w", err)
			}
			modelRowsData = append(modelRowsData, md)
		}
		return modelRows.Err()
	})
	if f.scope == "all" {
		eg.Go(func() error {
			userArgs := []any{windowStart, windowEnd}
			userRunWhere := f.buildRunWhere(&userArgs)
			userCmpWhere := f.buildCompactionWhere(&userArgs)
			userRows, err := s.pool.Query(gctx, fmt.Sprintf(`
				WITH step_user AS (
				  SELECT CASE
				           WHEN ar.user_id IS NOT NULL THEN COALESCE(NULLIF(ar.username, ''), 'user:' || ar.user_id::text)
				           WHEN ar.kind = 'investigation' THEN 'system_investigation'
				           WHEN ar.kind = 'workflow' THEN 'system_workflow'
				           ELSE 'system'
				         END AS user_key,
				         CASE
				           WHEN ar.user_id IS NOT NULL THEN 'human'
				           WHEN ar.kind = 'investigation' THEN 'system_investigation'
				           WHEN ar.kind = 'workflow' THEN 'system_workflow'
				           ELSE 'system'
				         END AS actor_type,
				         count(DISTINCT st.run_id) AS runs,
				         count(*) AS calls,
				         count(*) FILTER (WHERE st.status = 'error') AS errors,
				         COALESCE(sum(GREATEST(0, COALESCE(st.input_tokens, 0) - COALESCE(st.cache_read_tokens, 0) - COALESCE(st.cache_write_tokens, 0))), 0)::bigint AS uncached_in,
				         COALESCE(sum(COALESCE(st.cache_read_tokens, 0)), 0)::bigint AS cache_read,
				         COALESCE(sum(COALESCE(st.cache_write_tokens, 0)), 0)::bigint AS cache_write,
				         COALESCE(sum(GREATEST(0, COALESCE(st.output_tokens, 0) - COALESCE(st.thinking_tokens, 0))), 0)::bigint AS non_think_out,
				         COALESCE(sum(COALESCE(st.thinking_tokens, 0)), 0)::bigint AS thinking,
				         COALESCE(sum(st.cache_read_tokens) FILTER (WHERE (st.context_parts->'cache_read_complete') = 'true'::jsonb AND st.cache_read_tokens IS NOT NULL AND st.input_tokens > 0), 0)::bigint AS complete_cache_read,
				         COALESCE(sum(st.input_tokens) FILTER (WHERE (st.context_parts->'cache_read_complete') = 'true'::jsonb AND st.cache_read_tokens IS NOT NULL AND st.input_tokens > 0), 0)::bigint AS complete_input,
				         COALESCE(sum(st.cache_read_tokens) FILTER (WHERE st.cache_read_tokens IS NOT NULL AND st.input_tokens > 0), 0)::bigint AS reported_cache_read,
				         COALESCE(sum(st.input_tokens) FILTER (WHERE st.cache_read_tokens IS NOT NULL AND st.input_tokens > 0), 0)::bigint AS reported_input
				    FROM agent_steps st
				    JOIN agent_runs ar ON ar.id = st.run_id
				   WHERE st.kind = 'model' AND st.started_at >= $1 AND st.started_at < $2 AND %s
				   GROUP BY 1, 2
				),
				cmp_user AS (
				  SELECT CASE
				           WHEN ac.user_id IS NOT NULL THEN COALESCE(NULLIF(u.username, ''), 'user:' || ac.user_id::text)
				           ELSE 'system'
				         END AS user_key,
				         CASE WHEN ac.user_id IS NOT NULL THEN 'human' ELSE 'system' END AS actor_type,
				         COALESCE(sum(c.input_tokens), 0)::bigint AS input_tokens,
				         COALESCE(sum(c.output_tokens), 0)::bigint AS output_tokens
				    FROM assistant_compactions c
				    JOIN assistant_conversations ac ON ac.id = c.conversation_id
				    LEFT JOIN users u ON u.id = ac.user_id
				   WHERE c.created_at >= $1 AND c.created_at < $2 AND %s
				   GROUP BY 1, 2
				),
				combined AS (
				  SELECT COALESCE(s.user_key, c.user_key) AS user_key,
				         COALESCE(c.input_tokens + c.output_tokens, 0) AS compaction_tokens,
				         COALESCE(s.actor_type, c.actor_type) AS actor_type,
				         COALESCE(s.runs, 0)::bigint AS runs,
				         COALESCE(s.calls, 0)::bigint AS calls,
				         COALESCE(s.errors, 0)::bigint AS errors,
				         COALESCE(s.uncached_in, 0) + COALESCE(c.input_tokens, 0) AS uncached_in,
				         COALESCE(s.cache_read, 0)::bigint AS cache_read,
				         COALESCE(s.cache_write, 0)::bigint AS cache_write,
				         COALESCE(s.non_think_out, 0) + COALESCE(c.output_tokens, 0) AS non_think_out,
				         COALESCE(s.thinking, 0)::bigint AS thinking,
				         COALESCE(s.complete_cache_read, 0)::bigint AS complete_cache_read,
				         COALESCE(s.complete_input, 0)::bigint AS complete_input,
				         COALESCE(s.reported_cache_read, 0)::bigint AS reported_cache_read,
				         COALESCE(s.reported_input, 0)::bigint AS reported_input
				    FROM step_user s
				    FULL OUTER JOIN cmp_user c ON c.user_key = s.user_key AND c.actor_type = s.actor_type
				)
				SELECT user_key, actor_type, runs, calls, errors,
				       uncached_in, cache_read, cache_write, non_think_out, thinking,
				       uncached_in + cache_read + cache_write + non_think_out + thinking AS total_tokens,
				       complete_cache_read, complete_input, reported_cache_read, reported_input, compaction_tokens
				  FROM combined
				 ORDER BY total_tokens DESC, runs DESC, user_key ASC, actor_type ASC`, userRunWhere, userCmpWhere),
				userArgs...,
			)
			if err != nil {
				return fmt.Errorf("query dashboard by user: %w", err)
			}
			defer userRows.Close()
			for userRows.Next() {
				var ud userRowData
				if err := userRows.Scan(
					&ud.row.Key, &ud.row.ActorType, &ud.row.Runs, &ud.row.Calls, &ud.row.Errors,
					&ud.row.Input, &ud.row.CacheRead, &ud.row.CacheWrite, &ud.row.Output, &ud.row.Thinking,
					&ud.row.TotalTokens, &ud.compRead, &ud.compIn, &ud.repRead, &ud.repIn, &ud.compactionTokens,
				); err != nil {
					return fmt.Errorf("scan dashboard by user: %w", err)
				}
				userRowsData = append(userRowsData, ud)
			}
			return userRows.Err()
		})
	}
	if err := eg.Wait(); err != nil {
		return dashboardReport{}, err
	}

	report.Totals = totals
	report.PrevTotals = prevTotals
	report.Daily = dailyPoints

	dailyCostAcc := make([]map[string]*currencyCostBucket, len(labels))
	for i := range dailyCostAcc {
		dailyCostAcc[i] = map[string]*currencyCostBucket{}
	}
	totalCostAcc := map[string]*currencyCostBucket{}
	kindCostAcc := map[string]map[string]*currencyCostBucket{}
	userCostAcc := map[string]map[string]*currencyCostBucket{}

	// Build Sankey kind->model and model->token flows from exact daily x model slices.
	sankeyKindModel := map[string]int64{}
	sankeyModelTok := map[string]int64{}
	modelCostAcc := map[string]*modelCostRollup{}
	unpricedSet := map[string]bool{}
	unmatchedSet := map[string]bool{}
	ambiguousSet := map[string]bool{}
	var cov dashboardPricingCoverage

	for _, cs := range costSlices {
		tokTotal := cs.uncachedIn + cs.cacheRead + cs.cacheWrite + cs.nonThinkOut + cs.thinking
		if tokTotal > 0 {
			sankeyKindModel[cs.kind+"\x00"+cs.modelName] += tokTotal
			if cs.uncachedIn > 0 {
				sankeyModelTok[cs.modelName+"\x00uncached_input"] += cs.uncachedIn
			}
			if cs.cacheRead > 0 {
				sankeyModelTok[cs.modelName+"\x00cache_read"] += cs.cacheRead
			}
			if cs.cacheWrite > 0 {
				sankeyModelTok[cs.modelName+"\x00cache_write"] += cs.cacheWrite
			}
			if cs.nonThinkOut > 0 {
				sankeyModelTok[cs.modelName+"\x00output"] += cs.nonThinkOut
			}
			if cs.thinking > 0 {
				sankeyModelTok[cs.modelName+"\x00thinking"] += cs.thinking
			}
		}
		cov.TotalTokens += tokTotal
		status, matched := priceIdx.match(cs.modelID, cs.modelName)
		var res ModelCostResult
		var pricedTok, unpricedTok int64
		if status == "priced" {
			res = computeModelCost(cs.uncachedIn, cs.cacheRead, cs.cacheWrite, cs.nonThinkOut, cs.thinking, matched.price)
			pricedTok, unpricedTok = splitCostTokens(cs.uncachedIn, cs.cacheRead, cs.cacheWrite, cs.nonThinkOut, cs.thinking, matched.price)
			if !res.Priced {
				status = "unpriced"
			} else if res.Partial {
				status = "partial"
			}
		}
		mr := modelCostAcc[cs.modelName]
		if mr == nil {
			mr = &modelCostRollup{matched: matched}
			modelCostAcc[cs.modelName] = mr
		} else if mr.matched != matched {
			// ID and unique alias lookups share one index entry. A different or
			// unresolved entry rules out a single tariff for this entire name.
			mr.matched = nil
		}
		if tokTotal == 0 {
			continue
		}
		if mr.status == "" || mr.status == "priced" {
			mr.status = status
		}
		switch status {
		case "priced", "partial":
			cov.PricedTokens += pricedTok
			cov.UnpricedTokens += unpricedTok
			if unpricedTok > 0 {
				unpricedSet[cs.modelName] = true
			}
			addCurrencyCost(totalCostAcc, res)
			addCurrencyCost(dailyCostAcc[cs.dayIdx], res)
			if kindCostAcc[cs.kind] == nil {
				kindCostAcc[cs.kind] = map[string]*currencyCostBucket{}
			}
			addCurrencyCost(kindCostAcc[cs.kind], res)
			if userCostAcc[cs.userKey] == nil {
				userCostAcc[cs.userKey] = map[string]*currencyCostBucket{}
			}
			addCurrencyCost(userCostAcc[cs.userKey], res)
			mr.add(res)
		case "unpriced":
			cov.UnpricedTokens += tokTotal
			unpricedSet[cs.modelName] = true
		case "ambiguous":
			cov.AmbiguousTokens += tokTotal
			ambiguousSet[cs.modelName] = true
		default:
			cov.UnmatchedTokens += tokTotal
			unmatchedSet[cs.modelName] = true
		}
	}

	cov.PricedRatio = ratioPtr(cov.PricedTokens, cov.TotalTokens)
	cov.UnpricedModels = sortedKeys(unpricedSet)
	cov.UnmatchedModels = sortedKeys(unmatchedSet)
	cov.AmbiguousModels = sortedKeys(ambiguousSet)
	report.PricingCoverage = cov
	report.CostsByCurrency = sortedCurrencyCosts(totalCostAcc)
	for i := range report.Daily {
		report.Daily[i].CostsByCurrency = sortedCurrencyCosts(dailyCostAcc[i])
	}

	for _, kd := range kindRowsData {
		row := kd.row
		row.TotalTokens = row.Input + row.CacheRead + row.CacheWrite + row.Output + row.Thinking
		row.CacheHitRatio = cacheHitRatioPreferred(kd.compRead, kd.compIn, kd.repRead, kd.repIn)
		row.CostsByCurrency = sortedCurrencyCosts(kindCostAcc[row.Kind])
		report.ByKind = append(report.ByKind, row)
	}

	for _, md := range modelRowsData {
		row := md.row
		row.CacheHitRatio = cacheHitRatioPreferred(md.compRead, md.compIn, md.repRead, md.repIn)
		row.CacheReportedRatio = ratioPtr(md.repIn, md.stepIn)
		row.AvgTokensPerRun = avgPtr(row.TotalTokens-md.compactionTokens, row.Runs)
		if mr := modelCostAcc[row.Model]; mr != nil {
			row.PricingStatus = mr.status
			if row.PricingStatus == "" {
				row.PricingStatus = "unpriced"
			} else if mr.matched != nil {
				id := mr.matched.id
				row.ModelID = &id
				if mr.matched.price != nil {
					cur := mr.matched.price.Currency
					row.Currency = &cur
					row.InputPricePerM = mr.matched.price.InputPerM
					row.OutputPricePerM = mr.matched.price.OutputPerM
				}
			}
			costs := sortedCurrencyCosts(mr.costs)
			if len(costs) > 0 {
				row.CostsByCurrency = costs
				// Separate days or model IDs may have contributed both priced and
				// uncovered tokens to this display name. Retain the known subtotal.
				if mr.status != "priced" {
					row.PricingStatus = "partial"
				}
			}
			if len(costs) == 1 {
				tot := costs[0].TotalCost
				row.Cost = &dashboardModelCost{Currency: costs[0].Currency, TotalCost: &tot, CacheSavings: costs[0].CacheSavings}
			} else if len(costs) > 1 {
				// Avoid picking a single currency header when multiple currencies exist on one model row.
				row.Currency = nil
			}
		} else {
			status, matched := priceIdx.match(nil, row.Model)
			row.PricingStatus = status
			if matched != nil {
				id := matched.id
				row.ModelID = &id
			}
		}
		report.ByModel = append(report.ByModel, row)
		if row.AvgTokensPerRun != nil && row.TotalTokens > 0 {
			report.ScatterModels = append(report.ScatterModels, dashboardScatterModel{
				Key:             row.Model,
				Label:           row.Model,
				AvgTokensPerRun: *row.AvgTokensPerRun,
				CacheHitRatio:   row.CacheHitRatio,
				TotalTokens:     row.TotalTokens,
				Calls:           row.Calls,
				Errors:          row.Errors,
				P95MS:           row.P95MS,
			})
		}
	}

	for _, ud := range userRowsData {
		row := ud.row
		row.Username = row.Key
		row.CacheHitRatio = cacheHitRatioPreferred(ud.compRead, ud.compIn, ud.repRead, ud.repIn)
		row.AvgTokensPerRun = avgPtr(row.TotalTokens-ud.compactionTokens, row.Runs)
		row.CostsByCurrency = sortedCurrencyCosts(userCostAcc[row.Key])
		report.ByUser = append(report.ByUser, row)
		if row.AvgTokensPerRun != nil && row.TotalTokens > 0 {
			report.ScatterUsers = append(report.ScatterUsers, dashboardScatterUser{
				Key:             row.Key,
				Label:           row.Username,
				ActorType:       row.ActorType,
				AvgTokensPerRun: *row.AvgTokensPerRun,
				CacheHitRatio:   row.CacheHitRatio,
				TotalTokens:     row.TotalTokens,
				Runs:            row.Runs,
				Calls:           row.Calls,
			})
		}
	}

	report.Sankey = buildDashboardSankey(sankeyKindModel, sankeyModelTok)
	return report, nil
}

type modelCostRollup struct {
	status  string
	matched *indexedModel
	costs   map[string]*currencyCostBucket
}

func (r *modelCostRollup) add(res ModelCostResult) {
	if !res.Priced || res.TotalCost == nil || res.Currency == "" {
		return
	}
	if r.costs == nil {
		r.costs = map[string]*currencyCostBucket{}
	}
	addCurrencyCost(r.costs, res)
}

func shiftFilterWhere(f usageFilter, args *[]any, build func(usageFilter, *[]any) string) string {
	return build(f, args)
}

func sortedKeys(set map[string]bool) []string {
	if len(set) == 0 {
		return []string{}
	}
	out := make([]string, 0, len(set))
	for k := range set {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

func buildDashboardSankey(kindModel, modelTok map[string]int64) dashboardSankey {
	nodeMap := map[string]dashboardSankeyNode{}
	addNode := func(key, name, cat string) {
		if _, ok := nodeMap[key]; !ok {
			nodeMap[key] = dashboardSankeyNode{Key: key, Name: name, Category: cat}
		}
	}
	links := make([]dashboardSankeyLink, 0, len(kindModel)+len(modelTok))
	for pair, val := range kindModel {
		if val <= 0 {
			continue
		}
		parts := strings.SplitN(pair, "\x00", 2)
		if len(parts) != 2 {
			continue
		}
		src := "kind:" + parts[0]
		dst := "model:" + parts[1]
		addNode(src, parts[0], "kind")
		addNode(dst, parts[1], "model")
		links = append(links, dashboardSankeyLink{Source: src, Target: dst, Value: val})
	}
	for pair, val := range modelTok {
		if val <= 0 {
			continue
		}
		parts := strings.SplitN(pair, "\x00", 2)
		if len(parts) != 2 {
			continue
		}
		src := "model:" + parts[0]
		dst := "tok:" + parts[1]
		addNode(src, parts[0], "model")
		addNode(dst, parts[1], "token")
		links = append(links, dashboardSankeyLink{Source: src, Target: dst, Value: val})
	}
	nodes := make([]dashboardSankeyNode, 0, len(nodeMap))
	for _, n := range nodeMap {
		nodes = append(nodes, n)
	}
	sort.Slice(nodes, func(i, j int) bool {
		if nodes[i].Category != nodes[j].Category {
			return nodes[i].Category < nodes[j].Category
		}
		return nodes[i].Key < nodes[j].Key
	})
	sort.Slice(links, func(i, j int) bool {
		if links[i].Value != links[j].Value {
			return links[i].Value > links[j].Value
		}
		if links[i].Source != links[j].Source {
			return links[i].Source < links[j].Source
		}
		return links[i].Target < links[j].Target
	})
	return dashboardSankey{Nodes: nodes, Links: links}
}

// --- Heatmap (7 x 24) ---

type heatmapCell struct {
	DOW           int      `json:"dow"` // 0 = Monday .. 6 = Sunday
	Hour          int      `json:"hour"`
	Calls         int64    `json:"calls"`
	Tokens        int64    `json:"tokens"`
	Errors        int64    `json:"errors"`
	CacheHitRatio *float64 `json:"cache_hit_ratio"`
}

type heatmapResponse struct {
	Days  int           `json:"days"`
	TZ    string        `json:"tz"`
	Scope string        `json:"scope"`
	Cells []heatmapCell `json:"cells"`
}

// buildHourBuckets walks real [start, end) local hour boundaries so DST 23h/25h days
// never spill into adjacent days or lose the repeated hour.
func buildHourBuckets(now time.Time, loc *time.Location, days int) (dows, hours []int32, starts, ends []time.Time) {
	if loc == nil {
		loc = time.UTC
	}
	_, dayStarts, dayEnds, _ := timeutil.DayBuckets(now, loc, days)
	total := days * 24
	dows = make([]int32, 0, total)
	hours = make([]int32, 0, total)
	starts = make([]time.Time, 0, total)
	ends = make([]time.Time, 0, total)
	for i := range dayStarts {
		for cur := dayStarts[i]; cur.Before(dayEnds[i]); {
			next := cur.Add(time.Hour)
			if next.After(dayEnds[i]) {
				next = dayEnds[i]
			}
			local := cur.In(loc)
			dow := (int(local.Weekday()) + 6) % 7 // Monday = 0 .. Sunday = 6
			dows = append(dows, int32(dow))
			hours = append(hours, int32(local.Hour()))
			starts = append(starts, cur)
			ends = append(ends, next)
			cur = next
		}
	}
	return dows, hours, starts, ends
}

func (s *Service) getUsageHeatmapHandler(w http.ResponseWriter, r *http.Request, user auth.User) {
	f, errCode, errMsg := parseUsageFilter(r, user, false)
	if errCode != "" {
		httpapi.WriteErrorCode(w, http.StatusBadRequest, errCode, errMsg)
		return
	}
	resp, err := s.usageHeatmap(r.Context(), time.Now(), f)
	if err != nil {
		httpapi.Fail(s.log, w, r, err)
		return
	}
	httpapi.WriteJSON(w, http.StatusOK, resp)
}

func (s *Service) usageHeatmap(ctx context.Context, now time.Time, f usageFilter) (heatmapResponse, error) {
	dows, hours, starts, ends := buildHourBuckets(now, f.loc, f.days)
	args := []any{dows, hours, starts, ends}
	runWhere := f.buildRunWhere(&args)
	cmpWhere := f.buildCompactionWhere(&args)

	rows, err := s.pool.Query(ctx, `
		WITH slots(dow, hour, s, e) AS (
		  SELECT * FROM unnest($1::int[], $2::int[], $3::timestamptz[], $4::timestamptz[])
		),
		filtered_steps AS (
		  SELECT st.id, st.started_at, st.status, st.input_tokens, st.output_tokens, st.cache_read_tokens, st.context_parts
		    FROM agent_steps st
		    JOIN agent_runs ar ON ar.id = st.run_id
		   WHERE st.kind = 'model'
		     AND st.started_at >= (SELECT min(s) FROM slots)
		     AND st.started_at < (SELECT max(e) FROM slots)
		     AND `+runWhere+`
		  UNION ALL
		  -- A compaction consumes tokens, but is neither a model step nor a cache observation.
		  SELECT NULL, c.created_at, NULL, c.input_tokens, c.output_tokens, NULL, NULL
		    FROM assistant_compactions c
		    JOIN assistant_conversations ac ON ac.id = c.conversation_id
		    LEFT JOIN users u ON u.id = ac.user_id
		   WHERE c.created_at >= (SELECT min(s) FROM slots)
		     AND c.created_at < (SELECT max(e) FROM slots)
		     AND `+cmpWhere+`
		)
		SELECT sl.dow, sl.hour,
		       count(fs.id)::bigint AS calls,
		       COALESCE(sum(COALESCE(fs.input_tokens, 0) + COALESCE(fs.output_tokens, 0)), 0)::bigint AS tokens,
		       count(fs.id) FILTER (WHERE fs.status = 'error')::bigint AS errors,
		       COALESCE(sum(fs.cache_read_tokens) FILTER (WHERE (fs.context_parts->'cache_read_complete') = 'true'::jsonb AND fs.cache_read_tokens IS NOT NULL AND fs.input_tokens > 0), 0)::bigint,
		       COALESCE(sum(fs.input_tokens) FILTER (WHERE (fs.context_parts->'cache_read_complete') = 'true'::jsonb AND fs.cache_read_tokens IS NOT NULL AND fs.input_tokens > 0), 0)::bigint,
		       COALESCE(sum(fs.cache_read_tokens) FILTER (WHERE fs.cache_read_tokens IS NOT NULL AND fs.input_tokens > 0), 0)::bigint,
		       COALESCE(sum(fs.input_tokens) FILTER (WHERE fs.cache_read_tokens IS NOT NULL AND fs.input_tokens > 0), 0)::bigint
		  FROM slots sl
		  LEFT JOIN filtered_steps fs ON fs.started_at >= sl.s AND fs.started_at < sl.e
		 GROUP BY sl.dow, sl.hour
		 ORDER BY sl.dow ASC, sl.hour ASC`,
		args...,
	)
	if err != nil {
		return heatmapResponse{}, fmt.Errorf("query usage heatmap: %w", err)
	}
	defer rows.Close()

	cells := make([]heatmapCell, 0, 168)
	for rows.Next() {
		var c heatmapCell
		var compRead, compIn, repRead, repIn int64
		if err := rows.Scan(&c.DOW, &c.Hour, &c.Calls, &c.Tokens, &c.Errors, &compRead, &compIn, &repRead, &repIn); err != nil {
			return heatmapResponse{}, fmt.Errorf("scan usage heatmap: %w", err)
		}
		c.CacheHitRatio = cacheHitRatioPreferred(compRead, compIn, repRead, repIn)
		cells = append(cells, c)
	}
	if err := rows.Err(); err != nil {
		return heatmapResponse{}, err
	}
	return heatmapResponse{Days: f.days, TZ: f.tz, Scope: f.scope, Cells: cells}, nil
}

// --- Top Runs ---

type usageRunItem struct {
	ID               int64     `json:"id"`
	Kind             string    `json:"kind"`
	Status           string    `json:"status"`
	StopReason       string    `json:"stop_reason"`
	Username         string    `json:"username"`
	ActorType        string    `json:"actor_type"`
	ModelName        string    `json:"model_name"`
	ModelID          *int64    `json:"model_id"`
	StartedAt        time.Time `json:"started_at"`
	DurationMS       int64     `json:"duration_ms"`
	Steps            int       `json:"steps"`
	ToolCalls        int       `json:"tool_calls"`
	InputTokens      int64     `json:"input_tokens"`
	CacheReadTokens  int64     `json:"cache_read_tokens"`
	CacheWriteTokens int64     `json:"cache_write_tokens"`
	OutputTokens     int64     `json:"output_tokens"`
	ThinkingTokens   int64     `json:"thinking_tokens"`
	TotalTokens      int64     `json:"total_tokens"`
	CacheHitRatio    *float64  `json:"cache_hit_ratio"`
	Errors           int64     `json:"errors"`
	Retries          int64     `json:"retries"`
	RateLimited      int64     `json:"rate_limited"`
	Cost             *float64  `json:"cost"`
	Currency         *string   `json:"currency"`
	PricingStatus    string    `json:"pricing_status"`
	DrillURL         *string   `json:"drill_url"`
	Title            string    `json:"title"`
}

type usageRunsResponse struct {
	Items  []usageRunItem `json:"items"`
	Total  int64          `json:"total"`
	Limit  int            `json:"limit"`
	Offset int            `json:"offset"`
	Sort   string         `json:"sort"`
	TZ     string         `json:"tz"`
	Scope  string         `json:"scope"`
}

func (s *Service) getUsageRunsHandler(w http.ResponseWriter, r *http.Request, user auth.User) {
	f, errCode, errMsg := parseUsageFilter(r, user, true)
	if errCode != "" {
		httpapi.WriteErrorCode(w, http.StatusBadRequest, errCode, errMsg)
		return
	}
	q := r.URL.Query()
	sortBy := strings.TrimSpace(q.Get("sort"))
	if sortBy == "" {
		sortBy = "tokens"
	}
	switch sortBy {
	case "tokens", "cost", "duration", "steps", "cache_hit":
	default:
		httpapi.WriteErrorCode(w, http.StatusBadRequest, "llm.invalid_sort", "sort 参数必须是 tokens、cost、duration、steps 或 cache_hit")
		return
	}
	limit := defaultRunsLim
	if raw := strings.TrimSpace(q.Get("limit")); raw != "" {
		v, err := strconv.Atoi(raw)
		if err != nil || v < 1 || v > maxDashboardRunsLim {
			httpapi.WriteErrorCode(w, http.StatusBadRequest, "llm.invalid_limit", fmt.Sprintf("limit 必须在 1 到 %d 之间", maxDashboardRunsLim))
			return
		}
		limit = v
	}
	offset := 0
	if raw := strings.TrimSpace(q.Get("offset")); raw != "" {
		v, err := strconv.Atoi(raw)
		if err != nil || v < 0 {
			httpapi.WriteErrorCode(w, http.StatusBadRequest, "llm.invalid_offset", "offset 必须是非负整数")
			return
		}
		offset = v
	}
	resp, err := s.usageRuns(r.Context(), time.Now(), f, user.ID, sortBy, limit, offset)
	if err != nil {
		httpapi.Fail(s.log, w, r, err)
		return
	}
	httpapi.WriteJSON(w, http.StatusOK, resp)
}

func (s *Service) usageRuns(ctx context.Context, now time.Time, f usageFilter, viewerUserID int64, sortBy string, limit, offset int) (usageRunsResponse, error) {
	_, starts, ends, _ := timeutil.DayBuckets(now, f.loc, f.days)
	windowStart, windowEnd := starts[0], ends[len(ends)-1]
	if f.date != "" {
		dayStart, err := time.ParseInLocation("2006-01-02", f.date, f.loc)
		if err == nil {
			windowStart = dayStart
			windowEnd = dayStart.AddDate(0, 0, 1)
		}
	}

	orderExpr := "total_tokens DESC"
	switch sortBy {
	case "duration":
		orderExpr = "duration_ms DESC, total_tokens DESC"
	case "steps":
		orderExpr = "steps DESC, total_tokens DESC"
	case "cache_hit":
		orderExpr = "cache_hit_sort DESC NULLS LAST, total_tokens DESC"
	case "cost":
		orderExpr = "currency ASC NULLS LAST, cost DESC NULLS LAST, total_tokens DESC"
	}

	// A run can contribute on more than one local date. Include runs that started
	// without a model step, but never carry their lifetime token counters across days.
	args := []any{windowStart, windowEnd}
	runWhere := f.buildRunWhere(&args)
	cmpWhere := f.buildCompactionWhere(&args)
	scope := `WITH run_ids AS (
			SELECT id FROM agent_runs WHERE started_at >= $1 AND started_at < $2
			UNION
			SELECT run_id FROM agent_steps WHERE kind = 'model' AND started_at >= $1 AND started_at < $2
		), selected_runs AS (
			SELECT ar.* FROM run_ids JOIN agent_runs ar ON ar.id = run_ids.id WHERE ` + runWhere + `
		), compactions AS (
			SELECT c.id, c.conversation_id, c.model_id, c.model_name, c.created_at, c.input_tokens, c.output_tokens,
			       COALESCE(NULLIF(u.username, ''), 'user:' || ac.user_id::text) AS username
			  FROM assistant_compactions c
			  JOIN assistant_conversations ac ON ac.id = c.conversation_id
			  LEFT JOIN users u ON u.id = ac.user_id
			 WHERE c.created_at >= $1 AND c.created_at < $2 AND ` + cmpWhere + `
		)`
	priceIdx, err := s.loadModelPriceIndex(ctx)
	if err != nil {
		return usageRunsResponse{}, err
	}
	args = append(args, limit, offset, viewerUserID)
	viewerP := len(args)
	args = append(args, priceIdx.usageRates())
	// Rank the complete filtered set in Postgres before joining per-page details.
	rows, err := s.pool.Query(ctx, scope+fmt.Sprintf(`,
		entries AS (
			SELECT ar.id, ar.kind, ar.status, ar.stop_reason, ar.username,
			       CASE
			         WHEN ar.user_id IS NOT NULL THEN 'human'
			         WHEN ar.kind = 'investigation' THEN 'system_investigation'
			         WHEN ar.kind = 'workflow' THEN 'system_workflow'
			         ELSE 'system'
			       END AS actor_type,
			       COALESCE(NULLIF(ar.model_name, ''), 'unknown') AS model_name,
			       ar.model_id, ar.started_at,
			       CASE WHEN ar.ended_at IS NOT NULL THEN GREATEST(0, (EXTRACT(EPOCH FROM (ar.ended_at - ar.started_at)) * 1000)::bigint) ELSE 0::bigint END AS duration_ms,
			       ar.steps, ar.tool_calls,
			       sa.uncached_in, sa.cache_read, sa.cache_write, sa.non_think_out, sa.thinking,
			       (sa.uncached_in + sa.cache_read + sa.cache_write + sa.non_think_out + sa.thinking) AS total_tokens,
			       CASE
			         WHEN sa.complete_input > 0 THEN sa.complete_cache_read::float8 / sa.complete_input
			         WHEN sa.reported_input > 0 THEN sa.reported_cache_read::float8 / sa.reported_input
			       END AS cache_hit_sort,
			       sa.errors, sa.retries, sa.rate_limited, NULL::bigint AS compaction_conversation_id
			  FROM selected_runs ar
			  CROSS JOIN LATERAL (
			    SELECT count(*) FILTER (WHERE st.status = 'error') AS errors,
		             COALESCE(sum(st.retries), 0)::bigint AS retries,
		             count(*) FILTER (WHERE st.status = 'error' AND st.error_code IN ('http_429', 'rate_limited')) AS rate_limited,
		             COALESCE(sum(GREATEST(0, COALESCE(st.input_tokens, 0) - COALESCE(st.cache_read_tokens, 0) - COALESCE(st.cache_write_tokens, 0))), 0)::bigint AS uncached_in,
		             COALESCE(sum(COALESCE(st.cache_read_tokens, 0)), 0)::bigint AS cache_read,
		             COALESCE(sum(COALESCE(st.cache_write_tokens, 0)), 0)::bigint AS cache_write,
		             COALESCE(sum(GREATEST(0, COALESCE(st.output_tokens, 0) - COALESCE(st.thinking_tokens, 0))), 0)::bigint AS non_think_out,
		             COALESCE(sum(COALESCE(st.thinking_tokens, 0)), 0)::bigint AS thinking,
		             COALESCE(sum(st.cache_read_tokens) FILTER (WHERE (st.context_parts->'cache_read_complete') = 'true'::jsonb AND st.cache_read_tokens IS NOT NULL AND st.input_tokens > 0), 0)::bigint AS complete_cache_read,
		             COALESCE(sum(st.input_tokens) FILTER (WHERE (st.context_parts->'cache_read_complete') = 'true'::jsonb AND st.cache_read_tokens IS NOT NULL AND st.input_tokens > 0), 0)::bigint AS complete_input,
		             COALESCE(sum(st.cache_read_tokens) FILTER (WHERE st.cache_read_tokens IS NOT NULL AND st.input_tokens > 0), 0)::bigint AS reported_cache_read,
		             COALESCE(sum(st.input_tokens) FILTER (WHERE st.cache_read_tokens IS NOT NULL AND st.input_tokens > 0), 0)::bigint AS reported_input
			      FROM agent_steps st
			     WHERE st.run_id = ar.id AND st.kind = 'model'
			       AND st.started_at >= $1 AND st.started_at < $2
			  ) sa
			UNION ALL
			SELECT c.id, 'compaction', 'completed', '', c.username, 'human',
			       COALESCE(NULLIF(c.model_name, ''), 'unknown'), c.model_id, c.created_at,
			       0, 0, 0, c.input_tokens, 0, 0, c.output_tokens, 0, c.input_tokens + c.output_tokens,
			       NULL, 0, 0, 0, c.conversation_id
			  FROM compactions c
		), rates AS (
			SELECT * FROM jsonb_to_recordset($%d::jsonb) AS p(
			  lookup_key text, match_status text, price_currency text,
			  input_price_per_m numeric, output_price_per_m numeric,
			  cache_read_price_per_m numeric, cache_write_price_per_m numeric)
		), rated AS (
			SELECT e.*, m.*,
			       (CASE WHEN m.input_price_per_m IS NOT NULL THEN e.uncached_in ELSE 0 END
			      + CASE WHEN m.cache_read_price_per_m IS NOT NULL THEN e.cache_read ELSE 0 END
			      + CASE WHEN m.cache_write_price_per_m IS NOT NULL THEN e.cache_write ELSE 0 END
			      + CASE WHEN m.output_price_per_m IS NOT NULL THEN e.non_think_out + e.thinking ELSE 0 END) AS priced_tokens
			  FROM entries e
			  LEFT JOIN rates m ON m.lookup_key = CASE WHEN e.model_id > 0 THEN 'id:' || e.model_id::text ELSE 'name:' || btrim(e.model_name) END
		), priced AS (
			SELECT rated.*,
			       CASE WHEN match_status IS DISTINCT FROM 'priced' THEN COALESCE(match_status, 'unmatched')
			            WHEN priced_tokens = 0 THEN 'unpriced'
			            WHEN priced_tokens < total_tokens THEN 'partial'
			            ELSE 'priced' END AS pricing_status,
			       CASE WHEN priced_tokens > 0 THEN price_currency END AS currency,
			       CASE WHEN priced_tokens > 0 THEN
			         (uncached_in * COALESCE(input_price_per_m, 0)
			          + cache_read * COALESCE(cache_read_price_per_m, 0)
			          + cache_write * COALESCE(cache_write_price_per_m, 0)
			          + (non_think_out + thinking) * COALESCE(output_price_per_m, 0)) / 1000000
			       END AS cost
			  FROM rated
		), base AS (
			SELECT priced.*, count(*) OVER () AS full_count
			  FROM priced
			 ORDER BY %s, kind, id DESC
			 LIMIT $%d OFFSET $%d
		)
		SELECT b.id, b.kind, b.status, b.stop_reason, b.username, b.actor_type,
		       b.model_name, b.model_id, b.started_at, b.duration_ms, b.steps, b.tool_calls,
		       b.uncached_in, b.cache_read, b.cache_write, b.non_think_out, b.thinking, b.total_tokens,
		       b.cache_hit_sort, b.errors, b.retries, b.rate_limited,
		       b.pricing_status, b.currency, b.cost::float8, b.full_count,
		       CASE WHEN $%d::bigint > 0 AND ac.user_id = $%d THEN ac.id END,
		       CASE WHEN $%d::bigint > 0 AND ac.user_id = $%d THEN ac.title END,
		       ir.incident_id, ir.report_id, inc.title, wf.workflow_id, wf.workflow_run_id, wf.workflow_name
		  FROM base b
		  LEFT JOIN LATERAL (
		    SELECT m.conversation_id FROM assistant_messages m WHERE m.run_id = b.id ORDER BY m.id LIMIT 1
		  ) am ON b.kind = 'chat'
		  LEFT JOIN assistant_conversations ac ON ac.id = COALESCE(am.conversation_id, b.compaction_conversation_id)
		  LEFT JOIN LATERAL (
		    SELECT r.id AS report_id, r.incident_id FROM investigation_reports r WHERE r.run_id = b.id ORDER BY r.id DESC LIMIT 1
		  ) ir ON b.kind = 'investigation'
		  LEFT JOIN incidents inc ON inc.id = ir.incident_id
		  LEFT JOIN LATERAL (
		    SELECT wr.workflow_id, wr.id AS workflow_run_id, w.name AS workflow_name
		      FROM workflow_run_steps wrs
		      JOIN workflow_runs wr ON wr.id = wrs.run_id
		      JOIN workflows w ON w.id = wr.workflow_id
		     WHERE wrs.output ? 'agent_run_id'
		       AND (wrs.output->>'agent_run_id') ~ '^[0-9]{1,18}$'
		       AND (wrs.output->>'agent_run_id')::bigint = b.id
		     LIMIT 1
		  ) wf ON b.kind = 'workflow'
		 ORDER BY %s, b.kind, b.id DESC`, viewerP+1, orderExpr, viewerP-2, viewerP-1, viewerP, viewerP, viewerP, viewerP, orderExpr), args...)
	if err != nil {
		return usageRunsResponse{}, fmt.Errorf("query usage runs: %w", err)
	}
	defer rows.Close()
	var total int64
	items := make([]usageRunItem, 0, limit)
	for rows.Next() {
		var it usageRunItem
		var convID, incID, reportID, wfID, wfRunID *int64
		var convTitle, incTitle, wfName *string
		if err := rows.Scan(
			&it.ID, &it.Kind, &it.Status, &it.StopReason, &it.Username, &it.ActorType,
			&it.ModelName, &it.ModelID, &it.StartedAt, &it.DurationMS, &it.Steps, &it.ToolCalls,
			&it.InputTokens, &it.CacheReadTokens, &it.CacheWriteTokens, &it.OutputTokens, &it.ThinkingTokens, &it.TotalTokens,
			&it.CacheHitRatio, &it.Errors, &it.Retries, &it.RateLimited,
			&it.PricingStatus, &it.Currency, &it.Cost, &total,
			&convID, &convTitle, &incID, &reportID, &incTitle, &wfID, &wfRunID, &wfName,
		); err != nil {
			return usageRunsResponse{}, fmt.Errorf("scan usage run: %w", err)
		}
		if it.Username == "" && it.ActorType != "human" {
			it.Username = it.ActorType
		}
		switch {
		case convID != nil:
			u := fmt.Sprintf("/assistant/%d", *convID)
			it.DrillURL = &u
			if convTitle != nil {
				it.Title = *convTitle
			}
		case incID != nil && reportID != nil:
			u := fmt.Sprintf("/incidents/%d?report=%d#investigation", *incID, *reportID)
			it.DrillURL = &u
			if incTitle != nil {
				it.Title = *incTitle
			}
		case wfID != nil && wfRunID != nil:
			u := fmt.Sprintf("/workflows/%d/runs/%d", *wfID, *wfRunID)
			it.DrillURL = &u
			if wfName != nil {
				it.Title = *wfName
			}
		}
		items = append(items, it)
	}

	if err := rows.Err(); err != nil {
		return usageRunsResponse{}, err
	}
	if offset > 0 && len(items) == 0 {
		// No row available to carry the window count on a stale or out-of-range page.
		if err := s.pool.QueryRow(ctx, scope+` SELECT (SELECT count(*) FROM selected_runs) + (SELECT count(*) FROM compactions)`, args[:viewerP-3]...).Scan(&total); err != nil {
			return usageRunsResponse{}, fmt.Errorf("count usage runs: %w", err)
		}
	}

	return usageRunsResponse{
		Items:  items,
		Total:  total,
		Limit:  limit,
		Offset: offset,
		Sort:   sortBy,
		TZ:     f.tz,
		Scope:  f.scope,
	}, nil
}
