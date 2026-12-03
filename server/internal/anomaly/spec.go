package anomaly

import (
	"github.com/prometheus/common/model"

	"picus/internal/rca"
)

// Category is one of the kinds of metric the pack covers. Every category is "higher is worse":
// the pack only detects upward deviations.
type Category string

const (
	CategoryLatency    Category = "latency"    // a latency quantile, in seconds
	CategoryErrorRate  Category = "error_rate" // failed / total, a ratio 0..1
	CategorySaturation Category = "saturation" // how busy a resource is (load per core, throttling)
	CategoryBacklog    Category = "backlog"    // work waiting (consumer lag, queue depth)
	// CategoryGrowth is a slow climb over hours (a memory, connection or file descriptor leak) that
	// the day baseline would absorb. It is judged by GrowthParams, not by baseline × ratio alone.
	CategoryGrowth Category = "growth"
)

// Categories lists the categories in display order.
var Categories = []Category{CategoryLatency, CategoryErrorRate, CategorySaturation, CategoryBacklog, CategoryGrowth}

// Form is the runtime form a rule is written for. Rules are generic per form, never per service of
// one site (memory: 规则要通用，按运行形态写).
type Form string

const (
	FormService   Form = "service"   // an entry point seen in traces (spanmetrics)
	FormHost      Form = "host"      // a machine (node_exporter, otel hostmetrics)
	FormContainer Form = "container" // a container (cAdvisor)
	FormPod       Form = "pod"       // a Kubernetes pod
	FormProcess   Form = "process"   // a bare process (process-exporter)
	FormComponent Form = "component" // a middleware or database instance, named by its component family
)

// Profile is one anomaly-profiles entry: the parameters shared by every rule of its category and by
// rca.DetectOnset for the matching metric kind. Key: category.
type Profile struct {
	Category Category `yaml:"category"`
	// OnsetKind is the rca.MetricKind the investigation detector judges this category as.
	// Backlog and growth are judged as saturation (a raw gauge).
	OnsetKind rca.MetricKind `yaml:"onset_kind"`
	Severity  string         `yaml:"severity"` // critical, error, warning or info (alertrules severities)
	Baseline  Baseline       `yaml:"baseline"`
	Seasonal  Seasonal       `yaml:"seasonal"`
	Detect    Detect         `yaml:"detect"`
	Onset     OnsetParams    `yaml:"onset"`
	// Growth is required for CategoryGrowth and must be absent for every other category.
	Growth *GrowthParams `yaml:"growth,omitempty"`
	// ExcludeMetrics are metric name globs (path.Match) this category refuses: 0/1 states, quantities
	// with a physical limit, info and timestamp series. A rule whose signal selects one is invalid.
	ExcludeMetrics []string `yaml:"exclude_metrics"`
}

// Baseline is how the normal level is learnt.
type Baseline struct {
	Window   model.Duration `yaml:"window"`   // quantile_over_time range, e.g. 1d
	Quantile float64        `yaml:"quantile"` // 0 < q < 1, e.g. 0.95: the upper edge of normal
	// ExcludeRecent leaves the last stretch out of the window (PromQL offset), so an episode does
	// not raise its own baseline while it lasts. Must be at least Detect.For.
	ExcludeRecent model.Duration `yaml:"exclude_recent"`
	// MinCoverage is the share of the window that must hold samples before the rule may fire:
	// a freshly deployed rule or a very sparse series has no baseline worth trusting.
	MinCoverage float64 `yaml:"min_coverage"`
}

// Seasonal compares with the same time a week earlier.
type Seasonal struct {
	Weekly bool `yaml:"weekly"`
	// Window is the stretch around the same time last week the weekly baseline is taken over,
	// centered: offset 1w - window/2.
	Window model.Duration `yaml:"window"`
}

// Detect is what the alert requires. For, AbsoluteMin and the volume guard are the parameters
// shared with rca.DetectOnset (see onset.go).
type Detect struct {
	For model.Duration `yaml:"for"` // how long the deviation must last; rca Sustain
	// Ratio: the value must exceed baseline × ratio (the larger of the day and the week baseline).
	Ratio float64 `yaml:"ratio"`
	// AbsoluteMin: the value must also exceed this, in the signal's unit; rca MinValue. Optional in
	// a profile whose unit is universal (latency seconds, error ratio), required otherwise.
	AbsoluteMin *float64 `yaml:"absolute_min,omitempty"`
	// NewNormalAfter: a deviation lasting this long is the new normal (after a release) and stops
	// firing until the baseline has caught up. Zero disables it.
	NewNormalAfter model.Duration `yaml:"new_normal_after"`
}

// GrowthParams judge a slow climb (CategoryGrowth). The alert requires, for Detect.For:
//
//   - deriv(value[Window]) > 0: the level has been rising across the whole window;
//   - rise = value - start > Detect.AbsoluteMin (the rise floor, in the signal's unit) and
//     rise > start × MinRiseRatio, where start = avg_over_time(value[StartWindow] offset Window),
//     the level when the window began;
//   - value > yesterday × Detect.Ratio, where yesterday = avg_over_time(value[DayWindow] offset
//     1d - DayWindow/2), so a climb that happens every day at this hour does not fire;
//   - the baseline coverage and the volume guard, as in the other categories.
//
// There is no new-normal cut-off (Detect.NewNormalAfter must be 0: a leak does not become normal).
// Once firing, the alert holds until the value reaches its recovery reference or the signal
// has been absent for MaxGap. CheckpointLookback controls how far back that reference is read.
type GrowthParams struct {
	Window             model.Duration `yaml:"window"`                        // deriv range and how far back start is, e.g. 6h
	StartWindow        model.Duration `yaml:"start_window"`                  // smoothing of start, e.g. 15m
	MinRiseRatio       float64        `yaml:"min_rise_ratio"`                // rise / start must exceed this, e.g. 0.2
	DayWindow          model.Duration `yaml:"day_window"`                    // stretch around the same time yesterday, e.g. 1h
	MaxGap             model.Duration `yaml:"max_gap,omitempty"`             // maximum time since the last value sample
	CheckpointLookback model.Duration `yaml:"checkpoint_lookback,omitempty"` // range for reading the last recovery checkpoint
}

// OnsetParams are the rca.DetectOnset parameters that have no counterpart in the alert rule.
// Built-in values equal rca's constants, so the investigation keeps its tuned behaviour.
type OnsetParams struct {
	Threshold   float64        `yaml:"threshold"`    // rca Threshold (robust deviation)
	Backtrack   model.Duration `yaml:"backtrack"`    // rca Backtrack
	MinBaseline model.Duration `yaml:"min_baseline"` // rca MinBaseline
	MinRequests float64        `yaml:"min_requests"` // rca MinRequests when the rule has no volume guard
}

// Rule is one anomaly-rules entry: one signal of one runtime form. Key: name.
type Rule struct {
	Name     string   `yaml:"name"` // [a-z][a-z0-9_]*, at most 64 bytes
	Category Category `yaml:"category"`
	Form     Form     `yaml:"form"`
	Title    string   `yaml:"title"` // short Chinese name shown in the console
	// Family is the component family (topology catalog) for form component; the alert carries it
	// as label component, which skill routing matches by alias.
	Family  string  `yaml:"family,omitempty"`
	Source  *Source `yaml:"source,omitempty"`
	Signal  Signal  `yaml:"signal"`
	Volume  *Volume `yaml:"volume,omitempty"`
	Enabled *bool   `yaml:"enabled,omitempty"` // omitted means enabled
	// Mode is ModeActive (also when omitted) or ModeShadow: a shadow rule is generated and evaluated
	// like any other, but its alerts carry LabelShadow and Picus only counts them (noise statistics),
	// opening no incident and notifying no one. New rules can be watched this way before they go live.
	Mode string `yaml:"mode,omitempty"`
	// Severity overrides the profile's.
	Severity string `yaml:"severity,omitempty"`
	// Detect overrides single fields of the profile's detect block (zero values do not override,
	// AbsoluteMin by presence).
	Detect *Detect `yaml:"detect,omitempty"`
	Weekly *bool   `yaml:"weekly,omitempty"` // overrides seasonal.weekly
	// Growth overrides single fields of the profile's growth block (growth rules only; zero values
	// do not override).
	Growth      *GrowthParams `yaml:"growth,omitempty"`
	Summary     string        `yaml:"summary,omitempty"`
	Description string        `yaml:"description,omitempty"`
}

// Source says which metric dialect or data family the signal reads, so the console can tell which
// rules can work on this site and validation can check the dialect exists.
type Source struct {
	Kind string `yaml:"kind"` // dialect (telemetry metric dialect), spanmetrics, or component
	Name string `yaml:"name"` // dialect name (cadvisor, node_exporter...) or component family; empty for spanmetrics
}

// Signal is the value judged.
type Signal struct {
	// Expr is PromQL returning one instantaneous value per object, already aggregated "by" By.
	Expr string   `yaml:"expr"`
	By   []string `yaml:"by"`   // the object labels the result keeps; the alert carries them
	Unit string   `yaml:"unit"` // seconds, ratio, number, bytes...
}

// Volume keeps low-traffic objects out: a quantile of three requests or an error ratio of one
// failure in two says nothing.
type Volume struct {
	Expr string  `yaml:"expr"` // PromQL by the same labels as Signal, e.g. requests per second
	Min  float64 `yaml:"min"`  // below this per second no judgment; rca MinRequests = Min × For
}

// Resolved is a rule with its profile applied: every parameter it is judged by.
type Resolved struct {
	Rule          Rule
	Profile       Profile // with the rule's overrides already applied to Detect, Seasonal and Growth
	Enabled       bool
	Shadow        bool // Rule.Mode == ModeShadow
	Severity      string
	CatalogLayers []string // builtin, file and ui in merge order
}

// Pack is the active, validated catalog.
type Pack struct {
	Profiles map[Category]Profile
	Rules    []Resolved // ordered by name
}
