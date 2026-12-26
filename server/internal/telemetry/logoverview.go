package telemetry

import (
	"context"
	"math"
	"net/http"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"time"

	"golang.org/x/sync/errgroup"

	"picus/internal/auth"
	"picus/internal/httpapi"
	"picus/internal/logpattern"
)

const (
	levelLabel     = "detected_level"
	textLevelLabel = "severity_text" // where Loki keeps an OTLP log's severityText
	// Level classes as Loki line pipelines. Severe is warn and above as the store labels it; known
	// is every level the store can label; suspect is a line with no known level whose text reads
	// like a problem, which is treated as severe so a rare error is not lost in a sample.
	severeLevels = "error|warn|warning|fatal|critical"
	lowLevels    = "info|debug|trace"

	overviewTimeout      = 25 * time.Second
	overviewConcurrency  = 4
	maxOverviewQueries   = 120     // Loki queries of one overview
	maxOverviewLines     = 100_000 // log lines read by one overview
	fullFetchCap         = 20_000  // a class with at most this many lines is read whole
	lokiPage             = 5_000   // Loki's default max_entries_limit_per_query
	lowFullCap           = 3_000   // a non-severe class with at most this many lines is read whole
	sampleBudget         = 4_000   // lines sampled from a larger non-severe class of one window
	peelSliceLines       = 150
	maxPeelSlices        = 30
	maxPeeled            = 6
	peelCoverage         = 0.95
	maxOverviewTemplates = 100
	maxFaultWindow       = 6 * time.Hour
	maxBaselineLookback  = 24 * time.Hour
	maxWindowLines       = 20_000_000 // above this the overview is refused: narrow the window or the selector
	defaultSamples       = 5
	maxSamples           = 50
	statsBuckets         = 12
	maxStatsServices     = 20

	peelResidualCap        = 2_000
	peelResidualSlices     = 4
	peelResidualSliceLines = 25
	maxPeelShapes          = 8
	maxPeelTails           = 3
	maxPeelShapeBytes      = 8192
)

type logOverview struct {
	Selector       string             `json:"selector"`
	Fault          overviewSpan       `json:"fault"`
	Baseline       []overviewSpan     `json:"baseline"`
	Lines          overviewLines      `json:"lines"`
	Templates      []overviewTemplate `json:"templates"`
	Rest           overviewRest       `json:"rest"`
	Unmerged       []overviewUnmerged `json:"unmerged"`
	Scan           overviewScan       `json:"scan"`
	SourceKind     string             `json:"source_kind,omitempty"`
	SourceSnapshot string             `json:"source_snapshot,omitempty"`
	Status         string             `json:"status,omitempty"`
	Coverage       *LogCoverage       `json:"coverage,omitempty"`
}

type overviewSpan struct {
	Start int64 `json:"start"`
	End   int64 `json:"end"`
}

type overviewLines struct {
	Fault    overviewClassLines `json:"fault"`
	Baseline overviewClassLines `json:"baseline"`
}

type overviewClassLines struct {
	Severe int64 `json:"severe"`
	Other  int64 `json:"other"`
}

type overviewTemplate struct {
	ID                string           `json:"id"`
	Change            string           `json:"change"`
	Level             string           `json:"level"`
	Service           string           `json:"service"`
	Template          string           `json:"template"`
	Count             int64            `json:"count"`
	BaselineCount     int64            `json:"baseline_count"`
	Estimated         bool             `json:"estimated"`
	BaselineEstimated bool             `json:"baseline_estimated"`
	RateRatio         float64          `json:"rate_ratio,omitempty"`
	FirstNS           string           `json:"first_ns"`
	LastNS            string           `json:"last_ns"`
	Query             string           `json:"query"`
	Anchor            string           `json:"anchor,omitempty"`
	Samples           []overviewSample `json:"samples"`
}

type overviewSample struct {
	NS        string        `json:"ns"`
	Line      string        `json:"line"`
	Baseline  *int64        `json:"baseline,omitempty"` // tails only: same full shape in the baseline; nil when unchecked
	RecordRef *LogRecordRef `json:"record_ref,omitempty"`
}

type overviewRest struct {
	Templates int   `json:"templates"`
	Lines     int64 `json:"lines"`
}

type overviewUnmerged struct {
	Service       string           `json:"service"`
	Level         string           `json:"level"`
	Count         int64            `json:"count"`
	BaselineCount int64            `json:"baseline_count"`
	Query         string           `json:"query"`
	Sample        overviewSample   `json:"sample"`
	Singles       []overviewSample `json:"singles"`
}

type overviewScan struct {
	Queries                int  `json:"queries"`
	LinesRead              int  `json:"lines_read"`
	SevereComplete         bool `json:"severe_complete"`
	OtherSampled           bool `json:"other_sampled"`
	BaselineSevereComplete bool `json:"baseline_severe_complete"`
	BaselineOtherSampled   bool `json:"baseline_other_sampled"`
	// The sampled info-and-below classes of a window had every line outside their flooding
	// templates read whole, so a one-off line was not left to the sample.
	OtherRareComplete         bool             `json:"other_rare_complete"`
	BaselineOtherRareComplete bool             `json:"baseline_other_rare_complete"`
	Peeled                    []overviewPeeled `json:"peeled"`
	LimitsHit                 []string         `json:"limits_hit"`
	Failed                    []overviewFailed `json:"failed"`
	FaultSevereComplete       bool             `json:"fault_severe_complete"`
	Gaps                      []overviewGap    `json:"gaps"`
}

type overviewGap struct {
	Window string `json:"window"`
	Levels string `json:"levels"`
	Start  int64  `json:"start"`
	End    int64  `json:"end"`
	Reason string `json:"reason"`
}

type overviewPeeled struct {
	Window    string           `json:"window"`
	Service   string           `json:"service"`
	Anchor    string           `json:"anchor"`
	Lines     int64            `json:"lines"`                // count coverage: lines holding the anchor, counted by Loki
	Unshaped  int64            `json:"unshaped"`             // lines holding the anchor that match no sampled shape
	Content   string           `json:"content"`              // "complete" or "partial": whether those lines were all read
	Query     string           `json:"query,omitempty"`      // when partial: LogQL for the lines not read
	Tails     []overviewSample `json:"tails,omitempty"`      // lines that match the flood's first MaxTokens tokens but not its tail
	TailLines int64            `json:"tail_lines,omitempty"` // lines sharing the flood prefix with a different tail
	TailQuery string           `json:"tail_query,omitempty"` // LogQL for tails and any other unshaped lines
	tailBase  string           // bucket query for the baseline check
	tailRaw   []string         // untruncated first physical lines of Tails
}

type overviewFailed struct {
	Query string `json:"query"`
	Error string `json:"error"`
}

func (m *Module) logOverview(w http.ResponseWriter, r *http.Request, u auth.User) {
	if m.shouldUseESLogs(r) {
		m.esLogOverview(w, r, u)
		return
	}
	selector, err := overviewSelector(r.URL.Query().Get("query"))
	var fault timeRange
	var baseline []timeRange
	if err == nil {
		fault, err = m.parseRange(r)
	}
	if err == nil && fault.end.Sub(fault.start) > maxFaultWindow {
		err = badRequest("telemetry.overview_window_too_wide", "故障时间窗不能超过 6 小时，请缩短")
	}
	if err == nil {
		baseline, err = overviewBaselines(r.URL.Query().Get("baseline"), fault)
	}
	if err != nil {
		m.fail(w, r, lokiSource, err)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), overviewTimeout)
	defer cancel()
	serviceLabel := m.lokiServiceLabel(ctx)
	b := &lokiBudget{}
	jobs := make([]overviewJob, 0, (1+len(baseline))*4)
	for _, class := range overviewClasses() {
		jobs = append(jobs, overviewJob{span: fault, window: logpattern.Fault, class: class, query: selector + class.pipeline, serviceLabel: serviceLabel})
		for _, span := range baseline {
			jobs = append(jobs, overviewJob{span: span, window: logpattern.Baseline, class: class, query: selector + class.pipeline, serviceLabel: serviceLabel})
		}
	}
	// Count failures stay local until the round ends, so one bad class cannot cancel its siblings.
	var counts errgroup.Group
	for i := range jobs {
		counts.Go(func() error {
			jobs[i].count, jobs[i].err = b.count(ctx, m, jobs[i].query, jobs[i].span)
			return nil
		})
	}
	_ = counts.Wait()
	successes := 0
	for _, job := range jobs {
		if job.err == nil {
			successes++
		}
	}
	if successes == 0 {
		m.fail(w, r, lokiSource, jobs[0].err)
		return
	}
	body := logOverview{
		Selector: selector, Fault: overviewSpan{fault.start.Unix(), fault.end.Unix()},
		Baseline: []overviewSpan{}, Templates: []overviewTemplate{}, Unmerged: []overviewUnmerged{},
	}
	baselineSeconds := 0.0
	for _, span := range baseline {
		body.Baseline = append(body.Baseline, overviewSpan{span.start.Unix(), span.end.Unix()})
		baselineSeconds += span.end.Sub(span.start).Seconds()
	}
	for _, job := range jobs {
		if job.err != nil {
			continue
		}
		lines := &body.Lines.Fault
		if job.window == logpattern.Baseline {
			lines = &body.Lines.Baseline
		}
		if job.class.severe {
			lines.Severe += job.count
		} else {
			lines.Other += job.count
		}
	}
	if body.Lines.Fault.Severe+body.Lines.Fault.Other > maxWindowLines {
		m.fail(w, r, lokiSource, badRequest("telemetry.overview_too_many_lines", "这个时间窗内的日志超过 2000 万行，请缩短时间窗或把选择器限定到具体服务"))
		return
	}
	fetched := make([]overviewFetch, len(jobs))
	// Finish the fault window before baseline reads can spend the remaining budget.
	for _, window := range []int{logpattern.Fault, logpattern.Baseline} {
		for _, severe := range []bool{true, false} {
			var reads errgroup.Group
			for i, job := range jobs {
				if job.window != window || job.class.severe != severe {
					continue
				}
				reads.Go(func() error {
					fetched[i] = fetchOverviewClass(ctx, m, b, selector, job)
					return nil
				})
			}
			_ = reads.Wait()
		}
	}
	entries := make([]logpattern.Entry, 0)
	peeled := make([]overviewPeeled, 0)
	gaps := make([]overviewGap, 0)
	severeComplete, otherSampled := true, false
	baselineSevereComplete, baselineOtherSampled := true, false
	faultSevereComplete, faultOtherSampled := true, false
	faultOtherRare, baselineOtherRare := true, true
	for i, result := range fetched {
		entries = append(entries, result.entries...)
		peeled = append(peeled, result.peeled...)
		if jobs[i].class.severe {
			severeComplete = severeComplete && result.complete
			if jobs[i].window == logpattern.Baseline {
				baselineSevereComplete = baselineSevereComplete && result.complete
			}
			if jobs[i].window == logpattern.Fault {
				faultSevereComplete = faultSevereComplete && result.complete
			}
		} else {
			sampled := result.sampled || !result.complete
			otherSampled = otherSampled || sampled
			if jobs[i].window == logpattern.Baseline {
				baselineOtherSampled = baselineOtherSampled || sampled
				baselineOtherRare = baselineOtherRare && (!sampled || result.rareComplete)
			}
			if jobs[i].window == logpattern.Fault {
				faultOtherSampled = faultOtherSampled || sampled
				faultOtherRare = faultOtherRare && (!sampled || result.rareComplete)
			}
		}
		if result.complete {
			continue
		}
		job := jobs[i]
		window, levels, reason := "baseline", "other", "partial"
		if job.window == logpattern.Fault {
			window = "fault"
		}
		if job.class.severe {
			levels = "warn_plus"
		}
		if job.err != nil {
			reason = "failed"
		}
		missing := result.missing
		if len(missing) == 0 {
			missing = []timeRange{job.span}
		}
		// Merge before converting to seconds so a covered slice still separates two gaps.
		slices.SortFunc(missing, func(a, b timeRange) int { return a.start.Compare(b.start) })
		merged := missing[:0]
		for _, span := range missing {
			last := len(merged) - 1
			if last < 0 || span.start.After(merged[last].end) {
				merged = append(merged, span)
			} else if span.end.After(merged[last].end) {
				merged[last].end = span.end
			}
		}
		for _, span := range merged {
			gaps = append(gaps, overviewGap{Window: window, Levels: levels, Start: span.start.Unix(), End: span.end.Unix(), Reason: reason})
		}
	}
	if len(baseline) > 0 {
		for i := range peeled {
			bucket := &peeled[i]
			if bucket.Window != "fault" {
				continue
			}
			for k, raw := range bucket.tailRaw {
				shape := logpattern.LineShape(raw)
				if shape == "" {
					continue
				}
				re, err := regexp.Compile(shape)
				if err != nil || !re.MatchString(raw) {
					continue
				}
				query := bucket.tailBase + " |~ " + strconv.Quote(shape)
				var total int64
				for _, span := range baseline {
					var count int64
					count, err = b.count(ctx, m, query, span)
					if err != nil {
						break
					}
					total += count
					if total > 0 {
						break
					}
				}
				if err == nil {
					bucket.Tails[k].Baseline = &total
				}
			}
		}
	}
	sort.SliceStable(gaps, func(i, j int) bool {
		a, b := gaps[i], gaps[j]
		if a.Window != b.Window {
			return a.Window == "fault"
		}
		if a.Levels != b.Levels {
			return a.Levels == "warn_plus"
		}
		return a.Start < b.Start
	})
	sort.SliceStable(entries, func(i, j int) bool {
		a, c := entries[i], entries[j]
		if a.Window != c.Window {
			return a.Window < c.Window
		}
		if a.NS != c.NS {
			return a.NS < c.NS
		}
		if a.Service != c.Service {
			return a.Service < c.Service
		}
		return a.Raw < c.Raw
	})
	miner := logpattern.NewMiner()
	templateLevels := make(map[*logpattern.Template]map[string]bool)
	type stream struct{ service, level string }
	streamLevels := make(map[stream]map[string]bool)
	for _, entry := range entries {
		template := miner.Add(entry)
		level := logpattern.NormalizeLevel(entry.Level)
		if level == logpattern.LevelUnknown {
			level = logpattern.InferLevel(entry.Raw)
		}
		if template != nil {
			level = template.Level
			if templateLevels[template] == nil {
				templateLevels[template] = make(map[string]bool)
			}
			templateLevels[template][entry.Level] = true
		}
		// A stream can be abandoned after earlier entries already created templates.
		key := stream{entry.Service, level}
		if streamLevels[key] == nil {
			streamLevels[key] = make(map[string]bool)
		}
		streamLevels[key][entry.Level] = true
	}
	body.Scan = b.scan(ctx)
	body.Scan.SevereComplete = severeComplete
	body.Scan.OtherSampled = otherSampled
	body.Scan.BaselineSevereComplete = baselineSevereComplete
	body.Scan.BaselineOtherSampled = baselineOtherSampled
	body.Scan.OtherRareComplete, body.Scan.BaselineOtherRareComplete = faultOtherRare, baselineOtherRare
	body.Scan.Peeled = peeled
	body.Scan.FaultSevereComplete = faultSevereComplete
	body.Scan.Gaps = gaps
	seconds := [2]float64{baselineSeconds, fault.end.Sub(fault.start).Seconds()}
	ranked := logpattern.RankWith(miner.Templates(), seconds, logpattern.RankOptions{
		BaselineUnread: [2]bool{body.Scan.BaselineOtherSampled, !body.Scan.BaselineSevereComplete},
		FaultUnread:    [2]bool{faultOtherSampled, !faultSevereComplete},
	})
	for i, rankedTemplate := range ranked {
		template := rankedTemplate.Template
		count := int64(math.Round(template.Count[logpattern.Fault]))
		if i >= maxOverviewTemplates {
			body.Rest.Templates++
			body.Rest.Lines += count
			continue
		}
		samples := make([]overviewSample, 0, len(template.Samples))
		for _, sample := range template.Samples {
			samples = append(samples, overviewOutputSample(sample))
		}
		body.Templates = append(body.Templates, overviewTemplate{
			ID: template.ID(), Change: rankedTemplate.Change, Level: template.Level, Service: template.Service,
			Template: template.Text(), Count: count, BaselineCount: int64(math.Round(template.Count[logpattern.Baseline])),
			Estimated: template.Estimated[logpattern.Fault] || rankedTemplate.Change == logpattern.ChangeUnread, BaselineEstimated: template.Estimated[logpattern.Baseline],
			RateRatio: math.Round(rankedTemplate.RateRatio*10) / 10,
			FirstNS:   strconv.FormatInt(template.FirstNS, 10), LastNS: strconv.FormatInt(template.LastNS, 10),
			Query:   overviewTemplateQuery(selector, serviceLabel, template.Service, template.Anchor(), templateLevels[template]),
			Samples: samples,
		})
	}
	for _, unmerged := range miner.Unmerged() {
		singles := make([]overviewSample, 0, len(unmerged.Singles))
		for _, sample := range unmerged.Singles {
			singles = append(singles, overviewOutputSample(sample))
		}
		body.Unmerged = append(body.Unmerged, overviewUnmerged{
			Service: unmerged.Service, Level: unmerged.Level,
			Count: int64(math.Round(unmerged.Count[logpattern.Fault])), BaselineCount: int64(math.Round(unmerged.Count[logpattern.Baseline])),
			Query: overviewTemplateQuery(selector, serviceLabel, unmerged.Service, "", streamLevels[stream{unmerged.Service, unmerged.Level}]), Sample: overviewOutputSample(unmerged.Sample),
			Singles: singles,
		})
	}
	httpapi.WriteJSON(w, http.StatusOK, body)
}
