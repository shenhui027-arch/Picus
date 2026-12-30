package llm

import (
	"fmt"
	"math"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"picus/internal/auth"
	"picus/internal/llm/catalog"
)

func f64(v float64) *float64 { return &v }
func str(v string) *string   { return &v }
func i64(v int64) *int64     { return &v }

func TestUsageCoverageKeepsEstimatesOutOfCosts(t *testing.T) {
	setup(t)
	ctx := t.Context()
	_, err := testPool.Exec(ctx, `
		WITH provider AS (
		  INSERT INTO llm_providers(kind, name) VALUES ('openai', 'coverage') RETURNING id
		)
		INSERT INTO llm_models(provider_id, name, model, price_currency, input_price_per_m)
		SELECT id, model, model, 'USD', 2 FROM provider
		CROSS JOIN (VALUES ('mixed'), ('missing')) AS prices(model);
		WITH runs AS (
		  INSERT INTO agent_runs(kind, status, model_name, started_at)
		  VALUES ('chat', 'completed', 'mixed', '2096-04-15 12:00:00+00'),
		         ('chat', 'completed', 'missing', '2096-04-15 12:00:00+00')
		  RETURNING id, model_name, started_at
		)
		INSERT INTO agent_steps(run_id, seq, kind, status, input_tokens, output_tokens, retries, context_parts, started_at)
		SELECT id, 1, 'model', 'ok', CASE WHEN model_name = 'mixed' THEN 1000000 END,
		       CASE WHEN model_name = 'mixed' THEN 0 END, (model_name = 'mixed')::int,
		       jsonb_build_object('usage_coverage', jsonb_build_object(
		         'reported_calls', (model_name = 'mixed')::int, 'missing_calls', 1, 'estimated_input_tokens', 300)),
		       started_at FROM runs`)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Date(2096, 4, 15, 18, 0, 0, 0, time.UTC)
	f := usageFilter{scope: "all", includeSystem: true, loc: time.UTC, tz: "UTC", days: 7, kind: "chat"}
	d, err := testService.usageDashboard(ctx, now, f)
	if err != nil {
		t.Fatal(err)
	}
	if d.Totals.TotalTokens != 1_000_000 || d.PricingCoverage.TotalTokens != 1_000_000 ||
		len(d.CostsByCurrency) != 1 || d.CostsByCurrency[0].TotalCost != 2 || d.PrevTotals.UsageCoverage.ReportedRatio != nil ||
		len(d.ByModel) != 2 || d.ByModel[0].PricingStatus != "partial" || d.ByModel[1].Cost != nil || len(d.ByModel[1].CostsByCurrency) != 0 {
		t.Fatalf("reported tokens and cost: %+v %+v %+v", d.Totals, d.CostsByCurrency, d.ByModel)
	}
	page, err := testService.usageRuns(ctx, now, f, 0, "cost", 10, 0)
	if err != nil || len(page.Items) != 2 || page.Items[0].PricingStatus != "partial" ||
		page.Items[0].Cost == nil || *page.Items[0].Cost != 2 || page.Items[1].Cost != nil || page.Items[1].Currency != nil ||
		page.Items[1].UsageCoverage.MissingCalls != 1 || page.Items[1].UsageCoverage.ReportedRatio == nil || *page.Items[1].UsageCoverage.ReportedRatio != 0 {
		t.Fatalf("per-run subtotals: %+v %v", page, err)
	}
	old, err := testService.usage(ctx, now, time.UTC, 7, auth.User{Role: "admin"})
	if err != nil {
		t.Fatal(err)
	}
	heat, err := testService.usageHeatmap(ctx, now, f)
	if err != nil {
		t.Fatal(err)
	}
	var slot usageCoverage
	for _, cell := range heat.Cells {
		if cell.Calls > 0 {
			slot = cell.UsageCoverage
		} else if cell.UsageCoverage.ReportedRatio != nil {
			t.Fatalf("empty slot has coverage: %+v", cell)
		}
	}
	want := UsageCounts{ReportedCalls: 1, MissingCalls: 2, EstimatedInputTokens: 600}
	for _, got := range []usageCoverage{d.Totals.UsageCoverage, d.Daily[6].UsageCoverage, d.ByKind[0].UsageCoverage,
		d.ByUser[0].UsageCoverage, old.Totals.UsageCoverage, slot} {
		if got.UsageCounts != want || got.ReportedRatio == nil || *got.ReportedRatio != 1.0/3 {
			t.Fatalf("coverage %+v, want %+v", got, want)
		}
	}
}

func TestCompactionUsageCoverage(t *testing.T) {
	setup(t)
	ctx := t.Context()
	_, err := testPool.Exec(ctx, `
		WITH provider AS (
		  INSERT INTO llm_providers(kind, name) VALUES ('openai', 'compact') RETURNING id
		)
		INSERT INTO llm_models(provider_id, name, model, price_currency, input_price_per_m, output_price_per_m)
		SELECT id, 'summary', 'summary', 'USD', 2, 0 FROM provider;
		WITH conv AS (
		  INSERT INTO assistant_conversations(user_id) SELECT id FROM users WHERE username = 'admin' RETURNING id
		)
		INSERT INTO assistant_compactions(conversation_id, upto_message_id, summary, language, model_name,
		    input_tokens, output_tokens, usage_complete, created_at)
		SELECT id, h, 'summary', 'en', 'summary', 1000000, out_tokens, complete,
		       '2095-04-15 00:00:00+00'::timestamptz + h * interval '1 hour'
		FROM conv CROSS JOIN (VALUES (12, 0, false), (13, 0, true), (14, 0, NULL), (15, 7, NULL)) v(h, out_tokens, complete)`)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Date(2095, 4, 15, 18, 0, 0, 0, time.UTC)
	f := usageFilter{scope: "all", includeSystem: true, loc: time.UTC, tz: "UTC", days: 7, kind: "compaction"}
	d, err := testService.usageDashboard(ctx, now, f)
	if err != nil || len(d.ByModel) != 1 || d.ByModel[0].PricingStatus != "partial" || d.Totals.TotalTokens != 4_000_007 ||
		len(d.CostsByCurrency) != 1 || d.CostsByCurrency[0].TotalCost != 8 {
		t.Fatalf("compaction totals %+v, model %+v, error %v", d.Totals, d.ByModel, err)
	}
	old, err := testService.usage(ctx, now, time.UTC, 7, auth.User{Role: "admin"})
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []usageCoverage{old.Totals.UsageCoverage, d.Totals.UsageCoverage, d.ByModel[0].UsageCoverage, d.Daily[6].UsageCoverage} {
		if c.ReportedCalls != 2 || c.MissingCalls != 2 || c.ReportedRatio == nil || *c.ReportedRatio != 0.5 {
			t.Fatalf("wrong compaction coverage %+v", c)
		}
	}
	page, err := testService.usageRuns(ctx, now, f, 0, "cost", 10, 0)
	if err != nil || len(page.Items) != 4 {
		t.Fatalf("compaction runs %+v, %v", page, err)
	}
	for _, item := range page.Items {
		complete := item.StartedAt.UTC().Hour()%2 == 1
		if item.Cost == nil || *item.Cost != 2 || (item.PricingStatus == "priced") != complete ||
			(item.UsageCoverage.ReportedCalls == 1) != complete || (item.UsageCoverage.MissingCalls == 1) == complete {
			t.Fatalf("compaction detail %+v", item)
		}
	}
	heat, err := testService.usageHeatmap(ctx, now, f)
	if err != nil {
		t.Fatal(err)
	}
	var slots int
	for _, cell := range heat.Cells {
		if cell.Tokens > 0 {
			slots++
			if cell.Calls != 0 || cell.UsageCoverage.ReportedRatio == nil || *cell.UsageCoverage.ReportedRatio != float64(cell.Hour%2) {
				t.Fatalf("compaction slot %+v", cell)
			}
		}
	}
	if slots != 4 {
		t.Fatalf("got %d compaction slots", slots)
	}
}

func TestUsageReferencePrice(t *testing.T) {
	const base, name = "https://api.deepseek.com/v1", "deepseek-v4-flash"
	ref, ok := catalog.LookupPrice(KindOpenAI, base, name)
	if !ok || ref.Input == nil || ref.Output == nil {
		t.Fatal("expected a reference rate for the official endpoint")
	}
	t.Run("no mixing with partial overrides", func(t *testing.T) {
		for _, m := range []Model{
			{PriceCurrency: &ref.Currency},
			{CacheReadPricePerM: f64(0)},
			{PriceCurrency: &ref.Currency, InputPricePerM: f64(0)},
		} {
			m.ID, m.ReferencePrice = 1, &ref
			_, matched := buildModelPriceIndex([]Model{m}).match(&m.ID, "")
			if m.InputPricePerM == nil && matched.price != nil || m.InputPricePerM != nil &&
				(matched.price == nil || matched.price.InputPerM != m.InputPricePerM || matched.price.OutputPerM != nil) {
				t.Fatalf("mixed manual and catalog prices: %+v", matched.price)
			}
		}
	})
	t.Run("dashboard and cost pages", func(t *testing.T) {
		setup(t)
		ctx := t.Context()
		var id int64
		err := testPool.QueryRow(ctx, `
			WITH provider AS (
			  INSERT INTO llm_providers(kind, name, base_url) VALUES ('openai', 'reference', $1) RETURNING id
			)
			INSERT INTO llm_models(provider_id, name, model)
			SELECT id, 'flash', $2 FROM provider RETURNING id`, base, name).Scan(&id)
		if err != nil {
			t.Fatal(err)
		}
		m, err := testService.Model(ctx, id)
		if err != nil || m.ReferencePrice == nil || m.PriceCurrency != nil || m.InputPricePerM != nil || m.OutputPricePerM != nil ||
			m.CacheReadPricePerM != nil || m.CacheWritePricePerM != nil {
			t.Fatalf("reference must remain separate from editable fields: %+v, %v", m, err)
		}
		_, err = testPool.Exec(ctx, `
			WITH runs AS (
			  INSERT INTO agent_runs(kind, status, model_name, model_id, started_at)
			  VALUES ('chat','completed','flash',$1,'2097-04-15 12:00:00+00'),
			         ('chat','completed','flash',NULL,'2097-04-15 12:00:00+00')
			  RETURNING id, model_id
			)
			INSERT INTO agent_steps(run_id, seq, kind, status, input_tokens, started_at)
			SELECT id,1,'model','ok',CASE WHEN model_id IS NULL THEN 1000000 ELSE 2000000 END,
			       '2097-04-15 12:00:00+00' FROM runs`, id)
		if err != nil {
			t.Fatal(err)
		}
		now := time.Date(2097, 4, 15, 18, 0, 0, 0, time.UTC)
		f := usageFilter{scope: "all", includeSystem: true, loc: time.UTC, tz: "UTC", days: 7, kind: "chat"}
		d, err := testService.usageDashboard(ctx, now, f)
		if err != nil {
			t.Fatal(err)
		}
		want := 3 * *ref.Input
		if len(d.CostsByCurrency) != 1 || d.CostsByCurrency[0].Currency != ref.Currency ||
			math.Abs(d.CostsByCurrency[0].TotalCost-want) > 1e-9 || len(d.ByModel) != 1 || d.ByModel[0].Cost == nil ||
			d.ByModel[0].Cost.TotalCost == nil || math.Abs(*d.ByModel[0].Cost.TotalCost-want) > 1e-9 {
			t.Fatalf("wrong reference estimate: totals=%+v models=%+v", d.CostsByCurrency, d.ByModel)
		}
		for offset, units := range []float64{2, 1} {
			page, err := testService.usageRuns(ctx, now, f, 0, "cost", 1, offset)
			if err != nil || page.Total != 2 || len(page.Items) != 1 || page.Items[0].Cost == nil ||
				page.Items[0].Currency == nil || *page.Items[0].Currency != ref.Currency || math.Abs(*page.Items[0].Cost-units**ref.Input) > 1e-9 {
				t.Fatalf("wrong price for ID or alias on page %d: %+v, %v", offset, page, err)
			}
		}
		if _, err := testPool.Exec(ctx, `UPDATE llm_models SET price_currency=$2, input_price_per_m=0 WHERE id=$1`, id, ref.Currency); err != nil {
			t.Fatal(err)
		}
		m, err = testService.Model(ctx, id)
		if err != nil || m.ReferencePrice == nil || m.InputPricePerM == nil || *m.InputPricePerM != 0 || m.OutputPricePerM != nil {
			t.Fatalf("manual price must preserve the reference for comparison: %+v, %v", m, err)
		}
		d, err = testService.usageDashboard(ctx, now, f)
		if err != nil || len(d.ByModel) != 1 || d.ByModel[0].ModelID == nil || *d.ByModel[0].ModelID != id ||
			d.ByModel[0].InputPricePerM == nil || *d.ByModel[0].InputPricePerM != 0 || d.ByModel[0].PricingStatus != "priced" {
			t.Fatalf("ID and unique alias should share the explicit zero tariff: %+v, %v", d.ByModel, err)
		}

		// The legacy alias is now ambiguous. Both known IDs still contribute
		// their own costs, but neither tariff describes the whole display row.
		_, err = testPool.Exec(ctx, `
			WITH second AS (
			  INSERT INTO llm_models(provider_id, name, model, price_currency, input_price_per_m)
			  SELECT provider_id, name, 'second-flash', 'USD', 2 FROM llm_models WHERE id=$1 RETURNING id, name
			), run AS (
			  INSERT INTO agent_runs(kind, status, model_name, model_id, started_at)
			  SELECT 'chat', 'completed', name, id, '2097-04-15 12:00:00+00' FROM second RETURNING id, started_at
			)
			INSERT INTO agent_steps(run_id, seq, kind, status, input_tokens, started_at)
			SELECT id, 1, 'model', 'ok', 1000000, started_at FROM run`, id)
		if err != nil {
			t.Fatal(err)
		}
		d, err = testService.usageDashboard(ctx, now, f)
		if err != nil || len(d.ByModel) != 1 || d.PricingCoverage.AmbiguousTokens != 1_000_000 || d.PricingCoverage.PricedTokens != 3_000_000 {
			t.Fatalf("same-name model coverage: %+v, %v", d.PricingCoverage, err)
		}
		row := d.ByModel[0]
		if row.ModelID != nil || row.InputPricePerM != nil || row.OutputPricePerM != nil || row.PricingStatus != "partial" ||
			row.Cost == nil || row.Cost.Currency != "USD" || row.Cost.TotalCost == nil || *row.Cost.TotalCost != 2 {
			t.Fatalf("mixed models should retain the subtotal without a single identity or rate: %+v", row)
		}
	})
}

func TestUsagePartialPricing(t *testing.T) {
	inputOnly := &ModelPrice{Currency: "USD", InputPerM: f64(1)}
	if got := computeModelCost(0, 100, 0, 0, 0, inputOnly); got.Priced || got.TotalCost != nil {
		t.Fatalf("a rate on an unused segment cannot price a cache-only run: %+v", got)
	}
	if got := computeModelCost(1, 0, 0, 0, 0, &ModelPrice{Currency: "USD", InputPerM: f64(0)}); !got.Priced || got.TotalCost == nil || *got.TotalCost != 0 {
		t.Fatalf("an explicit zero tariff must remain priced: %+v", got)
	}
	t.Run("same segment coverage in dashboard and paged details", func(t *testing.T) {
		setup(t)
		ctx := t.Context()
		_, err := testPool.Exec(ctx, `
			WITH provider AS (
			  INSERT INTO llm_providers(kind, name) VALUES ('openai','partial-fixture') RETURNING id
			)
			INSERT INTO llm_models(provider_id, name, model, price_currency, input_price_per_m)
			SELECT id, model, model, 'USD', rate FROM provider
			CROSS JOIN (VALUES ('in-only',1), ('free',0)) AS prices(model, rate);
			WITH runs AS (
			  INSERT INTO agent_runs(kind, status, model_name, started_at)
			  SELECT 'chat','completed',model, '2098-04-15 12:00:00+00'::timestamptz + i * interval '1 minute'
			  FROM (VALUES (1,'in-only'),(2,'in-only'),(3,'in-only'),(4,'free')) v(i,model)
			  RETURNING id, started_at
			)
			INSERT INTO agent_steps(run_id, seq, kind, status, input_tokens, cache_read_tokens, output_tokens, started_at)
			SELECT id,1,'model','ok',inp,cached,outp,started_at
			FROM runs JOIN (VALUES (1,2000000,1000000,500000),(2,100000,0,0),(3,2000000,2000000,0),(4,500000,0,0))
			  v(i,inp,cached,outp) ON i = extract(minute FROM started_at AT TIME ZONE 'UTC')`)
		if err != nil {
			t.Fatal(err)
		}
		now := time.Date(2098, 4, 15, 18, 0, 0, 0, time.UTC)
		f := usageFilter{scope: "all", includeSystem: true, loc: time.UTC, tz: "UTC", days: 7, kind: "chat"}
		d, err := testService.usageDashboard(ctx, now, f)
		if err != nil {
			t.Fatal(err)
		}
		if len(d.CostsByCurrency) != 1 || math.Abs(d.CostsByCurrency[0].TotalCost-1.1) > 1e-9 ||
			d.PricingCoverage.PricedTokens != 1600000 || d.PricingCoverage.UnpricedTokens != 3500000 ||
			len(d.ByModel) != 2 || d.ByModel[0].PricingStatus != "partial" || d.ByModel[0].Cost == nil ||
			d.ByModel[0].Cost.TotalCost == nil || math.Abs(*d.ByModel[0].Cost.TotalCost-1.1) > 1e-9 {
			t.Fatalf("unexpected amount or coverage: %+v %+v %+v", d.CostsByCurrency, d.PricingCoverage, d.ByModel)
		}
		for offset, want := range []struct {
			status string
			cost   *float64
		}{
			{"partial", f64(1)}, {"priced", f64(.1)}, {"priced", f64(0)}, {"unpriced", nil},
		} {
			page, err := testService.usageRuns(ctx, now, f, 0, "cost", 1, offset)
			if err != nil || page.Total != 4 || len(page.Items) != 1 {
				t.Fatalf("page %d: %+v, %v", offset, page, err)
			}
			got := page.Items[0]
			if got.PricingStatus != want.status || (got.Cost == nil) != (want.cost == nil) ||
				(got.Currency == nil) != (want.cost == nil) || got.Cost != nil && math.Abs(*got.Cost-*want.cost) > 1e-9 {
				t.Fatalf("page %d: wrong valuation %+v", offset, got)
			}
		}
	})
}

func TestUsageDashboardDrilldown(t *testing.T) {
	setup(t)
	ctx := t.Context()
	// The last run has fewer tokens but a much more expensive rate.
	_, err := testPool.Exec(ctx, `
		WITH provider AS (
		  INSERT INTO llm_providers(kind, name) VALUES ('openai', 'usage-fixture') RETURNING id
		)
		INSERT INTO llm_models(provider_id, name, model, price_currency, input_price_per_m)
		SELECT id, model, model, 'USD', rate FROM provider
		CROSS JOIN (VALUES ('cheap',1), ('dear',100)) AS prices(model, rate);
		WITH runs AS (
		  INSERT INTO agent_runs(kind, status, model_name, started_at)
		  SELECT 'chat', 'completed', CASE WHEN i = 501 THEN 'dear' ELSE 'cheap' END,
		         '2099-04-15 12:00:00+00'
		    FROM generate_series(1, 501) i RETURNING id, model_name
		)
		INSERT INTO agent_steps(run_id, seq, kind, status, input_tokens, started_at)
		SELECT id, 1, 'model', 'ok', CASE WHEN model_name = 'dear' THEN 900 ELSE 1000 END,
		       '2099-04-15 12:00:00+00' FROM runs;
	`)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Date(2099, 4, 15, 18, 0, 0, 0, time.UTC)
	f := usageFilter{scope: "all", includeSystem: true, loc: time.UTC, tz: "UTC", days: 7, kind: "chat"}
	page := func(offset int) usageRunsResponse {
		t.Helper()
		out, err := testService.usageRuns(ctx, now, f, 0, "cost", 10, offset)
		if err != nil {
			t.Fatal(err)
		}
		return out
	}
	first, last, past := page(0), page(500), page(501)
	if first.Total != 501 || len(first.Items) != 10 || first.Items[0].ModelName != "dear" ||
		first.Items[0].Cost == nil || math.Abs(*first.Items[0].Cost-0.09) > 1e-9 ||
		len(last.Items) != 1 || last.Items[0].ModelName != "cheap" || past.Total != 501 || len(past.Items) != 0 {
		t.Fatalf("incorrect cost pagination: first=%+v last=%+v past=%+v", first, last, past)
	}

	var incidentID, reportID int64
	err = testPool.QueryRow(ctx, `
		WITH incident AS (
		  INSERT INTO incidents(group_key, title, severity, status, started_at, last_seen_at)
		  VALUES ('usage', 'usage', 'P3', 'resolved', now(), now()) RETURNING id
		), run AS (
		  INSERT INTO agent_runs(kind, status, model_name, started_at)
		  VALUES ('investigation', 'completed', 'unmatched', '2099-04-14 23:59:00+00') RETURNING id
		), steps AS (
		  INSERT INTO agent_steps(run_id, seq, kind, status, input_tokens, started_at)
		  SELECT id, i, 'model', 'ok', tokens, stamp::timestamptz FROM run
		  CROSS JOIN (VALUES (1, 100, '2099-04-14 23:59:00+00'), (2, 900, '2099-04-15 00:01:00+00')) v(i,tokens,stamp)
		)
		INSERT INTO investigation_reports(incident_id, trigger, status, run_id)
		SELECT incident.id, 'manual', 'inconclusive', run.id FROM incident, run RETURNING incident_id, id`).Scan(&incidentID, &reportID)
	if err != nil {
		t.Fatal(err)
	}
	f.kind = "investigation"
	for date, want := range map[string]int64{"2099-04-14": 100, "2099-04-15": 900} {
		f.date = date
		p := page(0)
		if p.Total != 1 || len(p.Items) != 1 || p.Items[0].TotalTokens != want || p.Items[0].Cost != nil ||
			p.Items[0].DrillURL == nil || *p.Items[0].DrillURL != fmt.Sprintf("/incidents/%d?report=%d#investigation", incidentID, reportID) {
			t.Fatalf("wrong contribution or report on %s: %+v", date, p)
		}
	}

	_, err = testPool.Exec(ctx, `
		WITH conv AS (
		  INSERT INTO assistant_conversations(user_id) SELECT id FROM users WHERE username = 'admin' RETURNING id
		)
		INSERT INTO assistant_compactions(conversation_id, upto_message_id, summary, language, input_tokens, output_tokens, created_at)
		SELECT id, 1, 'fixture', 'en', 120, 30, '2099-04-15 12:00:00+00' FROM conv`)
	if err != nil {
		t.Fatal(err)
	}
	f.kind, f.date = "compaction", ""
	heat, err := testService.usageHeatmap(ctx, now, f)
	if err != nil {
		t.Fatal(err)
	}
	var tokens, calls int64
	for _, cell := range heat.Cells {
		tokens += cell.Tokens
		calls += cell.Calls
	}
	cp := page(0)
	if tokens != 150 || calls != 0 || len(cp.Items) != 1 || cp.Items[0].Kind != "compaction" ||
		cp.Items[0].TotalTokens != tokens || cp.Items[0].DrillURL != nil {
		t.Fatalf("compression: tokens=%d calls=%d page=%+v", tokens, calls, cp)
	}

	_, err = testPool.Exec(ctx, `
		WITH runs AS (
		  INSERT INTO agent_runs(kind, status, user_id, username, model_name, started_at)
		  SELECT 'chat', 'completed', users.id, 'user-' || i, 'model-' || i, '2099-04-15 12:00:00+00'
		    FROM users CROSS JOIN generate_series(1,31) i WHERE username = 'admin' RETURNING id
		)
		INSERT INTO agent_steps(run_id, seq, kind, status, input_tokens, started_at)
		SELECT id, 1, 'model', 'ok', 1, '2099-04-15 12:00:00+00' FROM runs`)
	if err != nil {
		t.Fatal(err)
	}
	f.kind = ""
	dashboard, err := testService.usageDashboard(ctx, now, f)
	if err != nil {
		t.Fatal(err)
	}
	if len(dashboard.ByModel) < 31 || len(dashboard.ByUser) < 31 ||
		dashboard.Totals.TotalTokens != 502081 || dashboard.Totals.ModelRuns != 533 || dashboard.Totals.AvgTokensPerRun == nil ||
		math.Abs(*dashboard.Totals.AvgTokensPerRun-501931.0/533) > 1e-8 {
		t.Fatalf("model/user ranks or averages include the wrong population: %d models, %d users, %+v",
			len(dashboard.ByModel), len(dashboard.ByUser), dashboard.Totals)
	}
}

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

func TestBuildHourBucketsDST(t *testing.T) {
	loc, err := time.LoadLocation("America/New_York")
	if err != nil {
		t.Skipf("timezone data unavailable: %v", err)
	}
	// 2026-03-08 is US spring forward (23 hours: 02:00 does not exist).
	springNow := time.Date(2026, 3, 8, 12, 0, 0, 0, loc)
	_, hours, starts, ends := buildHourBuckets(springNow, loc, 1)
	if len(hours) != 23 {
		t.Fatalf("spring-forward day slots = %d, want 23", len(hours))
	}
	for i := range hours {
		if starts[i].In(loc).Hour() != int(hours[i]) {
			t.Fatalf("spring slot %d hour mismatch: got %d, start=%s", i, hours[i], starts[i].In(loc))
		}
		if hours[i] == 2 {
			t.Fatalf("spring-forward day must not emit nonexistent hour 2")
		}
		if i > 0 && !starts[i].Equal(ends[i-1]) {
			t.Fatalf("spring slot %d not contiguous: prev end=%s, start=%s", i, ends[i-1], starts[i])
		}
	}

	// 2026-11-01 is US fall back (25 hours: 01:00 repeats twice).
	fallNow := time.Date(2026, 11, 1, 12, 0, 0, 0, loc)
	_, hours, starts, ends = buildHourBuckets(fallNow, loc, 1)
	if len(hours) != 25 {
		t.Fatalf("fall-back day slots = %d, want 25", len(hours))
	}
	ones := 0
	for i := range hours {
		if starts[i].In(loc).Hour() != int(hours[i]) {
			t.Fatalf("fall slot %d hour mismatch: got %d, start=%s", i, hours[i], starts[i].In(loc))
		}
		if hours[i] == 1 {
			ones++
		}
		if i > 0 && !starts[i].Equal(ends[i-1]) {
			t.Fatalf("fall slot %d not contiguous: prev end=%s, start=%s", i, ends[i-1], starts[i])
		}
	}
	if ones != 2 {
		t.Fatalf("fall-back day hour=1 count = %d, want 2", ones)
	}
}

func TestSingleSidedPricingAndMultiCurrencyRollup(t *testing.T) {
	// Single-sided price (input only) with output tokens present must flag MissingBaseRate & Partial.
	inputOnly := &ModelPrice{InputPerM: f64(2.0), Currency: "USD"}
	res := computeModelCost(1_000_000, 0, 0, 500_000, 0, inputOnly)
	if !res.Partial || !res.MissingBaseRate {
		t.Fatalf("expected Partial and MissingBaseRate for input-only pricing with output tokens, got %+v", res)
	}
	priced, unpriced := splitCostTokens(1_000_000, 0, 0, 500_000, 0, inputOnly)
	if priced != 1_000_000 || unpriced != 500_000 {
		t.Fatalf("splitCostTokens = (%d, %d), want (1000000, 500000)", priced, unpriced)
	}

	// Cache-read unpriced with both base rates set: Partial is true, MissingBaseRate is false.
	baseOnly := &ModelPrice{InputPerM: f64(1.0), OutputPerM: f64(2.0), Currency: "USD"}
	bRes := computeModelCost(500_000, 1_000_000, 0, 500_000, 0, baseOnly)
	if !bRes.Partial || bRes.MissingBaseRate {
		t.Fatalf("expected Partial=true MissingBaseRate=false, got %+v", bRes)
	}

	// Multi-currency rollup must keep every currency rather than dropping the second.
	var rollup modelCostRollup
	rollup.add(computeModelCost(1_000_000, 0, 0, 0, 0, &ModelPrice{InputPerM: f64(1.0), OutputPerM: f64(2.0), Currency: "CNY"}))
	rollup.add(computeModelCost(1_000_000, 0, 0, 0, 0, &ModelPrice{InputPerM: f64(3.0), OutputPerM: f64(4.0), Currency: "USD"}))
	costs := sortedCurrencyCosts(rollup.costs)
	if len(costs) != 2 || costs[0].Currency != "CNY" || costs[0].TotalCost != 1 || costs[1].Currency != "USD" || costs[1].TotalCost != 3 {
		t.Fatalf("rollup dropped currency: %+v", costs)
	}
}

func TestNonAdminUsageFilterIsolation(t *testing.T) {
	req := httptest.NewRequest("GET", "/api/v1/llm/usage/dashboard?days=7&user=admin&include_system=true", nil)
	nonAdmin := auth.User{ID: 42, Username: "viewer1", Role: "viewer"}
	f, errCode, _ := parseUsageFilter(req, nonAdmin, false)
	if errCode != "" {
		t.Fatalf("unexpected error code: %s", errCode)
	}
	if f.scope != "self" || f.selfUserID != 42 || f.includeSystem || f.user != "" {
		t.Fatalf("non-admin filter leaked scope: %+v", f)
	}
	runArgs := []any{time.Unix(0, 0), time.Unix(60, 0)}
	runWhere := f.buildRunWhere(&runArgs)
	if !strings.Contains(runWhere, "ar.user_id = $3") || len(runArgs) != 3 || runArgs[2] != int64(42) {
		t.Fatalf("runWhere did not isolate user_id: %q args=%v", runWhere, runArgs)
	}
	cmpArgs := []any{time.Unix(0, 0), time.Unix(60, 0)}
	cmpWhere := f.buildCompactionWhere(&cmpArgs)
	if !strings.Contains(cmpWhere, "ac.user_id = $3") || len(cmpArgs) != 3 || cmpArgs[2] != int64(42) {
		t.Fatalf("cmpWhere did not isolate user_id: %q args=%v", cmpWhere, cmpArgs)
	}
}

func TestBuildDashboardReport(t *testing.T) {
	f := usageFilter{days: 2, tz: "UTC", scope: "all", includeSystem: true}
	data := dashboardData{
		priceIdx: buildModelPriceIndex([]Model{
			{ID: 1, Name: "m", PriceCurrency: str("USD"), InputPricePerM: f64(2)},
		}),
		totals:     dashboardTotals{TotalTokens: 1_500_000},
		prevTotals: dashboardTotals{TotalTokens: 900},
		daily:      []dashboardDailyPoint{{Date: "2026-03-01"}, {Date: "2026-03-02", TotalTokens: 1_500_000}},
		costSlices: []costSliceRow{
			{dayIdx: 1, kind: "chat", userKey: "alice", modelName: "m", uncachedIn: 1_000_000, nonThinkOut: 500_000},
		},
		kinds:  []kindRowData{{row: dashboardByKind{Kind: "chat", Input: 1_000_000, Output: 500_000}}},
		models: []modelRowData{{row: dashboardByModel{Model: "m", TotalTokens: 1_500_000, Runs: 2}}},
		users:  []userRowData{{row: dashboardByUser{Key: "alice", TotalTokens: 1_500_000, Runs: 2}}},
	}
	d := buildDashboardReport(f, data)
	if d.Scope != f.scope || !d.IncludeSystem || d.Days != 2 || d.TZ != f.tz || d.Totals != data.totals || d.PrevTotals != data.prevTotals {
		t.Fatalf("wrong window or scope: %+v", d)
	}
	if len(d.Daily) != 2 || d.Daily[0].Date != "2026-03-01" || d.Daily[0].CostsByCurrency == nil || len(d.Daily[0].CostsByCurrency) != 0 {
		t.Fatalf("empty day missing: %+v", d.Daily)
	}
	if len(d.ByKind) != 1 || len(d.ByUser) != 1 || len(d.ByModel) != 1 || d.ByModel[0].PricingStatus != "partial" ||
		d.PricingCoverage.PricedTokens != 1_000_000 || d.PricingCoverage.UnpricedTokens != 500_000 {
		t.Fatalf("missing dimensions or incorrect coverage: %+v", d)
	}
	for _, costs := range [][]CurrencyCost{d.CostsByCurrency, d.Daily[1].CostsByCurrency, d.ByKind[0].CostsByCurrency, d.ByUser[0].CostsByCurrency, d.ByModel[0].CostsByCurrency} {
		if len(costs) != 1 || costs[0].Currency != "USD" || costs[0].TotalCost != 2 {
			t.Fatalf("wrong subtotal: %+v", costs)
		}
	}
	if len(d.ScatterUsers) != 1 || d.ScatterUsers[0].AvgTokensPerRun != 750_000 ||
		len(d.ScatterModels) != 1 || d.ScatterModels[0].AvgTokensPerRun != 750_000 ||
		len(d.Sankey.Links) != 3 || d.Sankey.Links[0].Value != 1_500_000 {
		t.Fatalf("unexpected scatter or token flows: %+v %+v %+v", d.ScatterUsers, d.ScatterModels, d.Sankey)
	}
}
