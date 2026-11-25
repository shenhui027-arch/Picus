package pages

// Report document fields (docs/设计/报告体系重设计.md §8.2). Types only; the resolver and
// FromReport fill them (TODO(codex)).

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

// IncidentPeak is the worst value of the alerting metric and its threshold.
type IncidentPeak struct {
	Metric    string   `json:"metric"`
	Value     float64  `json:"value"`
	Unit      string   `json:"unit,omitempty"`
	Threshold *float64 `json:"threshold,omitempty"`
	At        string   `json:"at,omitempty"`
}

// ProcessFacts are the investigation's own numbers, shown in the process block, not as KPIs.
type ProcessFacts struct {
	Evidence       int `json:"evidence"`
	Gaps           int `json:"gaps"`
	Checks         int `json:"checks"`
	RunTimeSeconds int `json:"run_time_seconds"`
}
