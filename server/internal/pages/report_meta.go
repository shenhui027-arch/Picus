package pages

import (
	"cmp"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"
	"time"

	"picus/internal/agent"
	"picus/internal/redact"
)

// SourceMeta is the public description of a data source, for the appendix.
type SourceMeta struct {
	Title       string `json:"title,omitempty"`
	Datasource  string `json:"datasource,omitempty"` // e.g. prometheus, loki, tempo, edge
	Query       string `json:"query,omitempty"`      // masked like the body
	WindowStart string `json:"window_start,omitempty"`
	WindowEnd   string `json:"window_end,omitempty"`
	StepSeconds int    `json:"step_seconds,omitempty"`
	Samples     int    `json:"samples,omitempty"`
	FetchedAt   string `json:"fetched_at,omitempty"`
}

// Recommendation is one suggested action in the summary.
type Recommendation struct {
	Text  string `json:"text"`
	Kind  string `json:"kind,omitempty"` // immediate | follow_up | prevent
	Owner string `json:"owner,omitempty"`
	Due   string `json:"due,omitempty"` // date
}

// Period is the reporting period or the fault window.
type Period struct {
	Start string `json:"start"`
	End   string `json:"end"`
}

// BlockSubject is what a block is about, for its sub-caption.
type BlockSubject struct {
	Object string `json:"object,omitempty"`
	Metric string `json:"metric,omitempty"`
	Window string `json:"window,omitempty"`
}

// Chart series roles drive line style and colour.
const (
	SeriesActual   = "actual"
	SeriesPrevious = "previous"
	SeriesBaseline = "baseline"
	SeriesForecast = "forecast"
)

// ChartAnnotation is an event line on a time chart.
type ChartAnnotation struct {
	At    string `json:"at"`   // RFC 3339
	Kind  string `json:"kind"` // alert | deploy | restart | recovered
	Label string `json:"label,omitempty"`
}

// ChartWindow is the query window the time axis spans (not only the observed part).
type ChartWindow struct {
	Start string `json:"start"`
	End   string `json:"end"`
}

// IncidentPeak is an alert value or the saved maximum of a cited time series.
type IncidentPeak struct {
	Metric, Unit, At string
	Value            float64
	SeriesRef        string
}

type IncidentThreshold struct {
	Metric, Unit string
	Value        float64
	RuleExpr     string
	Scope        map[string]string
}

// ProcessFacts are the investigation's own numbers, shown in the process block, not as KPIs.
type ProcessFacts struct {
	Evidence       int `json:"evidence"`
	Gaps           int `json:"gaps"`
	Checks         int `json:"checks"`
	RunTimeSeconds int `json:"run_time_seconds"`
}

// StepSourceMeta records the original observation time even when a later call reuses its data.
func StepSourceMeta(step agent.Step) *SourceMeta {
	meta := &SourceMeta{}
	if !step.StartedAt.IsZero() {
		meta.FetchedAt = step.StartedAt.Add(time.Duration(step.DurationMS) * time.Millisecond).UTC().Format(time.RFC3339Nano)
	}
	if step.Span != nil {
		meta.WindowStart = step.Span.Start.UTC().Format(time.RFC3339Nano)
		meta.WindowEnd = step.Span.End.UTC().Format(time.RFC3339Nano)
	}
	return meta
}

func (r *resolver) sourceMeta(s Source) *SourceMeta {
	data, _ := r.object(s)
	meta := SourceMeta{}
	if s.Meta != nil {
		meta = *s.Meta
	}
	meta.Title = cmp.Or(meta.Title, str(data["title"]), s.Summary)
	meta.Query = cmp.Or(meta.Query, str(data["query"]), str(data["traceql"]), str(data["selector"]))
	meta.Datasource = cmp.Or(meta.Datasource, str(data["datasource"]), str(data["source"]))
	if meta.Datasource == "" {
		switch s.Kind {
		case "query_promql":
			meta.Datasource = "prometheus"
		case "query_logql", "log_stats", "log_overview", "log_samples":
			meta.Datasource = "loki"
		case "get_trace", "search_traces", "query_traces":
			meta.Datasource = "tempo"
		case "get_restarts":
			meta.Datasource = "edge"
		default:
			meta.Datasource = "platform"
		}
	}
	if window := rangeWindow(data); window != [2]float64{} {
		meta.WindowStart, meta.WindowEnd = chartTime(window[0]), chartTime(window[1])
	} else if at, ok := timestamp(data["at"]); ok && meta.WindowStart == "" {
		meta.WindowStart, meta.WindowEnd = chartTime(at), chartTime(at)
	}
	meta.StepSeconds = cmp.Or(meta.StepSeconds, int(count(data["step_seconds"])), int(count(record(data["timeline"])["step_seconds"])))
	if meta.Samples == 0 {
		switch {
		case s.Kind == "query_promql" && str(data["mode"]) == "range":
			for _, row := range list(data["series"]) {
				series := record(row)
				meta.Samples += int(cmp.Or(count(series["points"]), float64(len(list(series["samples"])))))
			}
		case s.Kind == "log_stats":
			meta.Samples = len(list(record(data["timeline"])["points"]))
		default:
			meta.Samples = int(cmp.Or(count(data["returned"]), float64(len(list(data["items"]))), float64(len(list(data["rows"])))))
		}
	}
	meta.Query, _ = redact.String(meta.Query)
	meta.Query = truncate(meta.Query, 4000)
	meta.Title, _ = redact.String(meta.Title)
	meta.Title = truncate(meta.Title, 160)
	meta.Datasource, _ = redact.String(meta.Datasource)
	return &meta
}

func chartTime(ms float64) string {
	return time.UnixMilli(int64(ms)).UTC().Format(time.RFC3339Nano)
}

func (r *resolver) chartAnnotations(b *ResolvedBlock, start, end float64) []ChartAnnotation {
	var annotations []ChartAnnotation
	for _, ref := range slices.Sorted(maps.Keys(r.sources)) {
		source, err := r.source(ref)
		if err != nil || !validRef(ref) || !oneOf(source.Kind, "incident", "get_restarts", "change", "alert") {
			continue
		}
		data, _ := r.object(source)
		for _, event := range timelineOf(source, data) {
			if event.At < start || event.At > end || len(annotations) >= 20 {
				continue
			}
			kind := event.Kind
			switch kind {
			case "alert_fired", "alert_fired_created", "first_alert":
				kind = "alert"
			case "release", "deployment":
				kind = "deploy"
			case "recovery", "recovered", "auto_resolved", "marked_resolved":
				kind = "recovered"
			}
			if oneOf(kind, "alert", "deploy", "restart", "recovered") {
				label, _ := redact.String(cmp.Or(event.Label, str(event.LabelParams["alert"])))
				a := ChartAnnotation{At: chartTime(event.At), Kind: kind, Label: label}
				if !slices.Contains(annotations, a) {
					annotations = append(annotations, a)
					b.Refs = appendRef(b.Refs, ref)
				}
			}
		}
	}
	slices.SortStableFunc(annotations, func(a, b ChartAnnotation) int {
		at, _ := time.Parse(time.RFC3339Nano, a.At)
		bt, _ := time.Parse(time.RFC3339Nano, b.At)
		return at.Compare(bt)
	})
	return annotations
}

func (r *resolver) chartCaption(block Block, b *ResolvedBlock, language string) {
	if !oneOf(b.Type, "chart", "sparkline") {
		return
	}
	data := record(b.Data)
	if b.State != "ok" {
		b.Takeaway = reportText(language, "本图缺少可用观测。", "本圖缺少可用觀測。", "No usable observations are available for this chart.")
		return
	}
	source, _ := r.source(block.Ref)
	raw, _ := r.object(source)
	meta := r.sourceMeta(source)
	object, _ := redact.String(cmp.Or(source.Object, str(raw["object"]), str(raw["service"])))
	metric, _ := redact.String(cmp.Or(source.Metric, str(raw["metric"]), promChartIdentity(str(raw["query"])).metric))
	subject := BlockSubject{Object: object, Metric: metric}
	if meta.WindowStart != "" && meta.WindowEnd != "" {
		subject.Window = meta.WindowStart + " – " + meta.WindowEnd
	}
	if subject != (BlockSubject{}) {
		b.Subject = &subject
	}
	series, _ := data["series"].([]map[string]any)
	if len(series) > 0 {
		first, startOK := timestamp(meta.WindowStart)
		end, endOK := timestamp(meta.WindowEnd)
		if block.SecondaryRef != nil {
			other, _ := r.source(block.SecondaryRef.Ref)
			m := r.sourceMeta(other)
			a, aOK := timestamp(m.WindowStart)
			z, zOK := timestamp(m.WindowEnd)
			if aOK && zOK {
				if startOK && endOK {
					first, end = min(first, a), max(end, z)
				} else {
					first, end, startOK, endOK = a, z, true, true
				}
			}
		}
		if startOK && endOK && first <= end {
			data["window"] = ChartWindow{Start: chartTime(first), End: chartTime(end)}
			if annotations := r.chartAnnotations(b, first, end); len(annotations) > 0 {
				data["annotations"] = annotations
			}
		}
		var peak *float64
		points, _ := series[0]["points"].([][2]any)
		for _, pair := range points {
			if n, ok := numberValue(pair[1]); ok && (peak == nil || n > *peak) {
				peak = &n
			}
		}
		if peak != nil {
			label := str(series[0]["label"])
			value := strings.TrimSpace(strconv.FormatFloat(*peak, 'g', -1, 64) + " " + str(series[0]["unit"]))
			b.Takeaway = fmt.Sprintf(reportText(language, "%s 的图中最高观测值为 %s。", "%s 的圖中最高觀測值為 %s。", "The highest plotted value for %s was %s."), label, value)
		}
	} else if categories, _ := data["categories"].([]map[string]any); len(categories) > 0 {
		peak := slices.MaxFunc(categories, func(a, b map[string]any) int { return cmp.Compare(count(a["value"]), count(b["value"])) })
		label := strings.Join(appendRef([]string{str(peak["label"])}, str(peak["series"])), " · ")
		b.Takeaway = fmt.Sprintf(reportText(language, "%s 的观测值最高。", "%s 的觀測值最高。", "%s had the highest observed value."), label)
	} else if field, ok := data["field"].(ResolvedField); ok {
		n := strconv.FormatFloat(count(field.Value), 'g', -1, 64)
		value := strings.TrimSpace(n + " " + field.Unit)
		b.Takeaway = fmt.Sprintf(reportText(language, "观测值为 %s。", "觀測值為 %s。", "The observed value was %s."), value)
	}
}
