package llm

import (
	"context"
	"fmt"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"

	"golang.org/x/sync/errgroup"

	"picus/internal/auth"
	"picus/internal/httpapi"
	"picus/internal/timeutil"
)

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

// Append filters after the existing window or bucket parameters.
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
	UsageCoverage usageCoverage `json:"usage_coverage"`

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
	UsageCoverage usageCoverage `json:"usage_coverage"`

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
	UsageCoverage usageCoverage `json:"usage_coverage"`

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
	UsageCoverage usageCoverage `json:"usage_coverage"`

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
	UsageCoverage usageCoverage `json:"usage_coverage"`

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

func (s *Service) usageDashboard(ctx context.Context, now time.Time, f usageFilter) (dashboardReport, error) {
	idx, starts, ends, labels := timeutil.DayBuckets(now, f.loc, f.days)
	windowStart, windowEnd := starts[0], ends[len(ends)-1]
	prevStart := windowStart.AddDate(0, 0, -f.days)

	var data dashboardData
	eg, gctx := errgroup.WithContext(ctx)
	eg.Go(func() error {
		var err error
		data.priceIdx, err = s.loadModelPriceIndex(gctx)
		return err
	})
	eg.Go(func() error {
		var err error
		data.totals, err = s.queryWindowTotals(gctx, windowStart, windowEnd, f)
		if err != nil {
			return fmt.Errorf("query dashboard totals: %w", err)
		}
		return nil
	})
	eg.Go(func() error {
		var err error
		data.prevTotals, err = s.queryWindowTotals(gctx, prevStart, windowStart, f)
		if err != nil {
			return fmt.Errorf("query dashboard prev totals: %w", err)
		}
		return nil
	})
	eg.Go(func() error {
		var err error
		data.daily, err = s.queryDashboardDaily(gctx, f, idx, starts, ends, labels)
		return err
	})
	eg.Go(func() error {
		var err error
		data.costSlices, err = s.queryDashboardCostSlices(gctx, f, idx, starts, ends)
		return err
	})
	eg.Go(func() error {
		var err error
		data.kinds, err = s.queryDashboardByKind(gctx, f, windowStart, windowEnd)
		return err
	})
	eg.Go(func() error {
		var err error
		data.models, err = s.queryDashboardByModel(gctx, f, windowStart, windowEnd)
		return err
	})
	if f.scope == "all" {
		eg.Go(func() error {
			var err error
			data.users, err = s.queryDashboardByUser(gctx, f, windowStart, windowEnd)
			return err
		})
	}
	if err := eg.Wait(); err != nil {
		return dashboardReport{}, err
	}
	return buildDashboardReport(f, data), nil
}

func buildDashboardReport(f usageFilter, data dashboardData) dashboardReport {
	report := dashboardReport{
		Days:          f.days,
		TZ:            f.tz,
		Scope:         f.scope,
		IncludeSystem: f.includeSystem,
		Totals:        data.totals,
		PrevTotals:    data.prevTotals,
		Daily:         data.daily,
		ByKind:        []dashboardByKind{},
		ByModel:       []dashboardByModel{},
		ByUser:        []dashboardByUser{},
		ScatterModels: []dashboardScatterModel{},
		ScatterUsers:  []dashboardScatterUser{},
	}
	breakdown := data.applyCosts(&report)

	for _, kd := range data.kinds {
		row := kd.row
		row.TotalTokens = row.Input + row.CacheRead + row.CacheWrite + row.Output + row.Thinking
		row.CacheHitRatio = cacheHitRatioPreferred(kd.compRead, kd.compIn, kd.repRead, kd.repIn)
		row.CostsByCurrency = sortedCurrencyCosts(breakdown.byKind[row.Kind])
		row.UsageCoverage = breakdown.kindCounts[row.Kind].coverage()
		report.ByKind = append(report.ByKind, row)
	}

	for _, md := range data.models {
		row := md.row
		row.CacheHitRatio = cacheHitRatioPreferred(md.compRead, md.compIn, md.repRead, md.repIn)
		row.CacheReportedRatio = ratioPtr(md.repIn, md.stepIn)
		row.AvgTokensPerRun = avgPtr(row.TotalTokens-md.compactionTokens, row.Runs)
		if mr := breakdown.byModel[row.Model]; mr != nil {
			row.UsageCoverage = mr.counts.coverage()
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
				if mr.status != "priced" || mr.counts.MissingCalls > 0 {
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
			status, matched := data.priceIdx.match(nil, row.Model)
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

	for _, ud := range data.users {
		row := ud.row
		row.Username = row.Key
		row.CacheHitRatio = cacheHitRatioPreferred(ud.compRead, ud.compIn, ud.repRead, ud.repIn)
		row.AvgTokensPerRun = avgPtr(row.TotalTokens-ud.compactionTokens, row.Runs)
		row.CostsByCurrency = sortedCurrencyCosts(breakdown.byUser[row.Key])
		row.UsageCoverage = breakdown.userCounts[row.Key].coverage()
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

	return report
}

type dashboardCosts struct {
	byKind                 map[string]map[string]*currencyCostBucket
	byUser                 map[string]map[string]*currencyCostBucket
	byModel                map[string]*modelCostRollup
	kindCounts, userCounts map[string]UsageCounts
}

// Derive all cost breakdowns and token flows from the same per-day model slices.
func (data dashboardData) applyCosts(report *dashboardReport) dashboardCosts {
	dailyCostAcc := make([]map[string]*currencyCostBucket, len(report.Daily))
	for i := range dailyCostAcc {
		dailyCostAcc[i] = map[string]*currencyCostBucket{}
	}
	totalCostAcc := map[string]*currencyCostBucket{}
	kindCostAcc := map[string]map[string]*currencyCostBucket{}
	userCostAcc := map[string]map[string]*currencyCostBucket{}
	kindCounts, userCounts := map[string]UsageCounts{}, map[string]UsageCounts{}
	dailyCounts := make([]UsageCounts, len(report.Daily))

	// Build Sankey kind->model and model->token flows from exact daily x model slices.
	sankeyKindModel := map[string]int64{}
	sankeyModelTok := map[string]int64{}
	modelCostAcc := map[string]*modelCostRollup{}
	unpricedSet := map[string]bool{}
	unmatchedSet := map[string]bool{}
	ambiguousSet := map[string]bool{}
	var cov dashboardPricingCoverage

	for _, cs := range data.costSlices {
		// Missing usage contributes to coverage even for a slice with no billable tokens.
		kindCounts[cs.kind] = kindCounts[cs.kind].Plus(cs.counts)
		userCounts[cs.userKey] = userCounts[cs.userKey].Plus(cs.counts)
		dailyCounts[cs.dayIdx] = dailyCounts[cs.dayIdx].Plus(cs.counts)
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
		status, matched := data.priceIdx.match(cs.modelID, cs.modelName)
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
		mr.counts = mr.counts.Plus(cs.counts)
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
		report.Daily[i].UsageCoverage = dailyCounts[i].coverage()
		report.Daily[i].CostsByCurrency = sortedCurrencyCosts(dailyCostAcc[i])
	}

	report.Sankey = buildDashboardSankey(sankeyKindModel, sankeyModelTok)
	return dashboardCosts{byKind: kindCostAcc, byUser: userCostAcc, byModel: modelCostAcc, kindCounts: kindCounts, userCounts: userCounts}
}

type modelCostRollup struct {
	counts  UsageCounts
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
