package rca

import "time"

// Kinds of state change. A rise in latency or errors is a symptom; a candidate is
// an object together with the change of state that would cause it, when one was seen.
const (
	ChangeInstances   = "instances"   // the instances of a service were replaced: a release or a restart
	ChangeSaturation  = "saturation"  // a resource is running out: connections, disk, memory, CPU
	ChangeTraffic     = "traffic"     // the load on the object rose
	ChangeUnavailable = "unavailable" // calls to it are refused
	ChangeUnknown     = "unknown"     // nothing was seen; the object is a candidate without a cause
)

// Change is one change of state seen on an object.
type Change struct {
	DetailMessages []Message `json:"detail_messages,omitempty"`
	TrafficOrigin  string    `json:"-"`
	Kind           string
	What           string // which resource or which instances, as read from the store
	At             Window // when it began, as an interval
	Detail         string // one short Chinese sentence with the numbers
	Query          string // the query that shows it, so a reader can run it again
}

// MetricOnset is an onset with what it was measured on.
type MetricOnset struct {
	displayMetric string // language-neutral name when a caller's observation is attributed to the callee
	Metric        string // "error_rate", "p99", "rps", "client_p99", "server_p99", or a resource name
	Kind          MetricKind
	Onset         Onset
	Query         string
	Source        string   // "callers" for an aggregate observed by callers, empty for the object's own metrics
	ExtraFailures *float64 // additional failed requests per second above the baseline; nil when unknown
}

// CallEdge is one direction of calling. Errors and latency travel from Server to Client.
type CallEdge struct {
	Client, Server string
	// Metrics measured on the edge itself (client side and, where the callee reports, server side).
	// A callee that is slow for its callers and normal by its own account points between the two.
	Onsets []MetricOnset
}

// ObjectSignals is everything known about one object. A nil slice or a zero count with the
// matching Missing entry means "not known", never "nothing wrong".
type ObjectSignals struct {
	Name    string
	Kind    string
	Hosts   []string // all hosts running instances of this service; nil when not known
	Onsets  []MetricOnset
	Changes []Change
	// From the trace summary: failed traces ending at this object, slow traces whose time goes here.
	Errors []ErrorStat
	Slows  []SlowStat
	Sides  []ErrorStat // handled branch failures; retry evidence and caveats, never root-cause support
	// From the log overview: warn-and-above templates of this object that are new or surged.
	Templates []LogSignal
	Missing   []string // what could not be read for this object: "metrics", "traces", "logs"
}

// LogSignal is one template of the log overview that speaks about an object.
type LogSignal struct {
	ID        string
	Change    string // "new", "surge", … as the overview names it
	Level     string
	Lines     int
	FirstSeen time.Time
	Text      string
	Reporter  string // original writer when a dependency error is attributed to the object it names
}

// Input is one ranking problem.
type Input struct {
	Alert             string     // the object the alert names; where the search starts, not a suspect by itself
	AlertMetric       MetricKind // the triggering error-rate or latency metric; empty when unknown
	AlertAt           time.Time
	AlertHistory      time.Duration  // own metric history before Fault.Start; -1 means unknown or inapplicable
	Location          *time.Location // nil means UTC for evidence text
	Fault             Window
	Objects           []ObjectSignals
	Edges             []CallEdge
	TraceObjects      []string // objects and edges traversed by the sampled fault-window failed/slow traces
	TraceSamples      int      // complete failed/slow traces supporting absence from TraceObjects
	ErrorTraceSamples int      // sampled failed traces; only this symptom's samples enable its primary-evidence layer
	SlowTraceSamples  int      // sampled slow traces; only this symptom's samples enable its primary-evidence layer
	// What was not looked at for the whole problem: no trace store, no change data, budget ran out.
	Unchecked []string
}

// Evidence is one fact for or against a candidate, with what leads back to the raw data.
type Evidence struct {
	Messages    []Message `json:"-"` // translated in order for the console only
	Signal      string    // "strength", "trace", "order", "change", "log", "topology", "time"
	Text        string    // one Chinese sentence, facts only
	Strength    float64   // within-signal support used only to preserve the strongest evidence when trimming
	TraceIDs    []string
	TemplateIDs []string
	Query       string
}

// SignalRank is where a candidate stands on one signal among all candidates. An unknown
// signal takes the middle rank, marked Neutral; even candidate counts have half ranks.
type SignalRank struct {
	Signal  string
	Rank    float64
	Tied    bool
	Neutral bool
}

// Candidate is one object that may be the root cause.
type Candidate struct {
	Object string
	Kind   string
	Change Change // Kind == ChangeUnknown when no change of state was seen
	// FirstFailure is the call where it first hurt, from the trace summary; nil when traces say nothing.
	FirstFailure *Location
	Onset        *Onset // its earliest onset; nil when metrics or baseline history are insufficient
	Ranks        []SignalRank
	Supports     []Evidence
	Against      []Evidence
}

// Excluded is an object that was looked at and set aside, with the rule that did it.
type Excluded struct {
	Messages []Message `json:"-"`
	Object   string
	Kind     string
	Rule     string // "symptom", "unrelated", "too_late", "baseline"
	Reason   string // one Chinese sentence
}

// Elevated is an unhealthy error-rate baseline, not evidence of a root cause.
type Elevated struct {
	Object, Kind, Metric string
	Baseline             float64
}

// Verdicts of a ranking.
const (
	VerdictCandidates           = "candidates"
	VerdictNoAnomaly            = "no_anomaly"            // nothing in scope changed in a way the data can show
	VerdictInsufficientEvidence = "insufficient_evidence" // the alert's own observations cannot establish normality
	VerdictInsufficientBaseline = "insufficient_baseline" // observations are clues until enough history exists
)

// Result is the answer to an Input.
type Result struct {
	Verdict         string
	Candidates      []Candidate // best first, at most MaxCandidates
	Affected        []string    // objects upstream that are carried along: they should recover with the cause
	Excluded        []Excluded
	BlindSpots      []string // what was not checked or is missing, in Chinese, for the model and the report
	Note            string   // weak trace or log observations that cannot establish an anomaly
	Elevated        []Elevated
	ObservedMetrics []MetricKind // own metrics with normal observations in the fault and comparison windows
	MissingMetrics  []MetricKind // own metrics without samples sufficient to judge in both windows
}

// MaxCandidates keeps the shortlist at the five objects a reader can inspect together.
const MaxCandidates = 5

// UnhealthyErrorRate matches the platform service health verdict: error rates at or above 5% are down.
const UnhealthyErrorRate = 0.05

// Three baseline caveats keep the no-anomaly explanation brief and leave room in the tool output.
const rankElevatedLimit = 3

// A fifth of the sample must end here, or exceed its known baseline share, to explain the alert.
const rankTraceMinContrast = 0.2

// Ten samples avoid promoting a handful of examples; absence additionally requires complete fault traces.
const rankTraceMinSamples = 10

// Two distinct callers failing on the same callee at once point to their shared dependency.
const rankSharedCalleeMinCallers = 2

// About one KiB per grouped gap leaves room for evidence while naming the nearest dependencies first.
const rankBlindSpotRunes = 384

// Allow one sustained-detection interval for rate smoothing when correlating logs and onsets.
const rankLogOnsetTolerance = onsetSustain

// One detection interval tolerates rate-window smoothing without reversing which flow rose first.
const rankTrafficLeadTolerance = onsetSustain

// Propagation is nearly immediate, but rate smoothing plus one sampling step delays detection; allow at least two minutes.
const rankRecurringMinTolerance = 2 * time.Minute

// Most prior episodes must spare the alerting object before recurrence can count as unrelated baseline activity.
const rankRecurringUnsyncedShare = 0.5
