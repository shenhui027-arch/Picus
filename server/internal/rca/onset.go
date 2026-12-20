package rca

import (
	"math"
	"sort"
	"time"
)

// MetricKind decides how a series is prepared and which floor its scale gets.
type MetricKind string

const (
	MetricErrorRate  MetricKind = "error_rate" // failed / total, judged on the counts
	MetricLatency    MetricKind = "latency"    // a quantile in seconds; heavy-tailed, judged on its logarithm
	MetricTraffic    MetricKind = "traffic"    // requests per second, judged on its logarithm
	MetricSaturation MetricKind = "saturation" // a ratio of a limit (0..1) or a raw gauge
)

// Status of a metric over the window.
const (
	StatusAnomalous    = "anomalous"
	StatusNormal       = "normal"
	StatusMissing      = "missing"      // the store has no such series (or no point of it) in the window
	StatusInsufficient = "insufficient" // there is data, but too little to judge: short baseline, too few requests
)

// Shapes of an anomaly. A spike and a step must not be treated alike when ordering who was first.
const (
	ShapeSpike        = "spike"        // back to the baseline within a few points
	ShapeStep         = "step"         // a lasting shift
	ShapeRamp         = "ramp"         // a gradual drift
	ShapeRecovered    = "recovered"    // ended stretch; RecoveredAt confirms a sustained observed return
	ShapeIntermittent = "intermittent" // repeated short excursions accumulate enough abnormal time
)

// Onset is the verdict on one metric of one object.
type Onset struct {
	Status    string
	Direction string // "up" or "down" for a detected episode; empty without an episode
	// Start..End is the interval the change began in. It is an interval because a sampled series
	// cannot say more: two onsets whose intervals overlap are simultaneous.
	Start, End  time.Time
	DetectedAt  time.Time // when the deviation had lasted long enough to count
	RecoveredAt time.Time // observed return after the detected episode; zero when recovery is unknown
	Shape       string
	// Score is the largest same-direction robust deviation in the detected episode, measured
	// against the median and interquartile range before its onset (BARO). It is not a probability.
	Score    float64
	Baseline float64 // median before the onset, in the metric's own unit
	Peak     float64 // the same-direction extreme of the detected episode, in the metric's own unit
	// ReferenceBaseline is the initial median used to detect episodes. The summary carries it
	// even if the selected episode has its own earlier baseline.
	ReferenceBaseline float64
	referenceSpread   float64
	AbnormalDuration  time.Duration // observed time beyond the detection threshold in this episode
	Quality           Quality
	Why               string  // one short Chinese sentence for Insufficient / Missing or a recurring baseline pattern
	Episodes          []Onset // all episode verdicts; entries never contain nested Episodes

	Earlier    []time.Time   // starts of comparable earlier episodes, in ascending order
	Known      []Window      // judgeable sampling intervals across the series; only the summary carries them
	Step       time.Duration // preserve sampling when comparing episode histories
	RateWindow time.Duration // preserve smoothing lag when comparing episode histories
}

// ReferenceUpScore reports a sample's upward robust deviation against the detection
// baseline, even when that sample did not belong to a detected episode.
func (o Onset) ReferenceUpScore(kind MetricKind, sample float64) float64 {
	if o.referenceSpread == 0 {
		return math.NaN()
	}
	delta := onsetValue(kind, sample) - onsetValue(kind, o.ReferenceBaseline)
	return math.Max(0, delta/o.referenceSpread)
}

// Quality says how far the baseline can be trusted.
type Quality struct {
	ScaleFloored bool    // the spread of the baseline was below the floor, so the floor was the scale
	Contaminated bool    // the baseline itself held outliers that were set aside
	Recurring    bool    // the detected stretch repeats a pattern already present before it
	MissingRatio float64 // share of grid points without a sample
	LowVolume    bool    // too few requests for an error rate or latency quantile to mean much
}

// OnsetOptions are the starting values. They are tuned on the evaluation set and none of
// them is settled; durations and counts use real units, never a number of points, so that a 15 s
// and a 60 s scrape interval are judged alike.
type OnsetOptions struct {
	FaultStart  time.Time     // anchor the baseline and episode selection to this fault window
	FaultEnd    time.Time     // exclusive fault-window end; zero uses the end of the series
	Threshold   float64       // robust deviation that counts as abnormal
	Sustain     time.Duration // how long it has to last
	Backtrack   time.Duration // how far back from the detection the onset is searched
	MinRequests float64       // requests in the judged stretch below which an error rate is Insufficient
	MinBaseline time.Duration // baseline shorter than this is Insufficient
	Smoothing   time.Duration // latency rate window whose repeated observations share one burst of evidence
	// MinValue is the absolute floor an upward deviation must also exceed, in the metric's own unit
	// (seconds, ratio...): the anomaly rule pack's detect.absolute_min (anomaly.OnsetOptions), so the
	// detector and the alert agree on what is too small to matter. Zero means none.
	MinValue float64
}

const (
	onsetThreshold   = 3.5              // NIST's robust outlier cutoff is the initial detection threshold.
	onsetSustain     = 2 * time.Minute  // A two-minute stretch separates a change from scrape noise.
	onsetBacktrack   = 15 * time.Minute // Bound the split search to the recent lead-up to detection.
	onsetMinRequests = 30               // Fewer requests do not support a useful error-rate estimate.
	onsetMinBaseline = 5 * time.Minute  // Require several minutes of observed history before judging a change.

	onsetMADConsistency     = 1.4826          // Convert the median absolute deviation to a normal-equivalent scale.
	onsetMedianShare        = 0.05            // Keep a minimum band even when the baseline barely moves.
	onsetLatencyFloor       = 0.001           // One millisecond in log1p seconds prevents sub-millisecond quantile noise dominating.
	onsetTrafficFloor       = 0.05            // A small band in log1p requests/second tolerates nearly idle counter noise.
	onsetSaturationFloor    = 0.01            // A one-percentage-point band avoids treating tiny gauge changes as saturation.
	onsetErrorRateFloor     = 0.001           // A tenth of a percentage point prevents a zero-error baseline giving infinite scores.
	onsetWilsonZ            = 1.96            // Use a 95 percent Wilson interval rather than a ratio alone.
	onsetQuantileJump       = 0.90            // An ordinary high baseline jump describes observed histogram quantization.
	onsetHistogramJumpRatio = 3               // Bound learned quantization to modest baseline jumps; larger moves still need outlier rejection.
	onsetSpikeDuration      = 3 * time.Minute // A short excursion that returns is a spike; longer ones are recovered changes.
	onsetRampCorrelation    = 0.8             // A sustained near-linear drift distinguishes a ramp from a lasting level shift.
	onsetIntermittentRuns   = 2               // Require recurrence so one short excursion cannot establish intermittent failure.

	onsetIntermittentBaseShare = 0.05 // More than five percent abnormal baseline time is an existing pattern, not a new intermittent fault.
	onsetIntermittentRatio     = 3    // Require several times the baseline duty cycle to separate recurrence from ordinary tail noise.
	onsetIntermittentShareGap  = 0.05 // A five-percentage-point increase remains meaningful even when the baseline duty cycle is zero.
	onsetRecurringPeak         = 0.5  // Half the current deviation still marks the same failure at a lighter load; a smaller bump is background.
	onsetRecurringRuns         = 2    // Two baseline stretches establish repetition instead of relying on one historical glitch.
)

// DefaultOnsetOptions returns the starting values.
func DefaultOnsetOptions() OnsetOptions {
	return OnsetOptions{
		Threshold: onsetThreshold, Sustain: onsetSustain, Backtrack: onsetBacktrack,
		MinRequests: onsetMinRequests, MinBaseline: onsetMinBaseline,
	}
}

// DetectOnset judges one series (latency, traffic, saturation) against its own earlier part.
//
// Steps: prepare (logarithm for latency and traffic; NaN stays NaN), judge against the
// first part of the series with its outliers set aside (scale = the largest of the MAD-derived
// value, a share of the median and the floor of the kind; a deviation counts only when it lasts
// opt.Sustain, continuously or across recurring short excursions with a duty cycle above baseline), walk back at most opt.Backtrack
// from the detection to the split that minimises the spread on both sides and report it as an
// interval, classify the shape, and score with the baseline taken only from before the onset.
//
// A series with no point at all is Missing; one whose baseline is too short is Insufficient.
// Operations investigate the episode overlapping the incident, while brief dips need sustained recovery before closing it.
func DetectOnset(kind MetricKind, s Series, opt OnsetOptions) Onset {
	opt = onsetOptions(opt)
	values := onsetPrepare(kind, s.Values)
	result, baseEnd, center, scale := onsetInitial(kind, s, values, opt)
	if result.Status != StatusNormal {
		return result
	}
	return onsetDetectEpisodes(kind, s, values, nil, nil, baseEnd, center, scale, 0, result, opt)
}

// DetectErrorRateOnset judges an error rate from its two counts per grid step (failed and total
// requests in that step), not from the ratio: with few requests a ratio means little. On top of
// DetectOnset's rules it needs opt.MinRequests in the judged stretch and the lower bound of the
// interval estimate of the abnormal rate above the upper bound of the baseline's.
//
// total missing everywhere is Missing. Wherever total has a sample, an absent failed sample
// means zero failures because a counter does not exist before its first failure. Query failures
// and incomplete responses must be handled by the telemetry boundary before calling this function.
// Sparse failures establish an incident only with sustained count-based evidence, just as historical episodes must.
func DetectErrorRateOnset(failed, total Series, opt OnsetOptions) Onset {
	opt = onsetOptions(opt)
	values := make([]float64, len(total.Values))
	failures := make([]float64, len(values))
	counts := make([]float64, len(values))
	present := 0
	for i, count := range total.Values {
		values[i] = math.NaN()
		if !onsetFinite(count) || count < 0 {
			continue
		}
		present++
		if count == 0 {
			continue
		}
		failure := onsetCountAt(failed, total.At(i))
		if !onsetFinite(failure) {
			failure = 0
		}
		counts[i], failures[i] = count, math.Min(math.Max(failure, 0), count)
		values[i] = failures[i] / count
	}
	if present == 0 {
		return Onset{Status: StatusMissing, Why: "没有请求量数据", Quality: Quality{MissingRatio: 1}}
	}
	result, baseEnd, center, scale := onsetInitial(MetricErrorRate, total, values, opt)
	result.Quality.MissingRatio = 1 - float64(present)/float64(len(total.Values))
	if result.Status != StatusNormal {
		var baseTotal float64
		for i := 0; i < baseEnd; i++ {
			baseTotal += counts[i]
		}
		result.Quality.LowVolume = baseTotal < opt.MinRequests
		if result.Status == StatusMissing {
			result.Status, result.Why = StatusInsufficient, "请求量不足，无法判断错误率"
			result.Quality.LowVolume = true
		}
		return result
	}
	var baseFailed, baseTotal float64
	for i := 0; i < baseEnd; i++ {
		// Include every original baseline request; excluding elevated periods biases its error rate downward.
		baseFailed += failures[i]
		baseTotal += counts[i]
	}
	if baseTotal < opt.MinRequests {
		result.Status, result.Why, result.Quality.LowVolume = StatusInsufficient, "基线请求量不足，无法判断错误率", true
		return result
	}
	_, baseUpper := onsetWilson(baseFailed, baseTotal)
	available := -1
	var availableTotal, observedTotal float64
	fullStretch := false
	// Lookback can reveal an onset, but coverage must come from within the fault window.
	// A rate sample represents one step of requests ending at its timestamp.
	// Compare the bucket start for coverage only. Keep onset timestamps intact.
	bucketStart := func(i int) time.Time {
		at := total.At(i)
		if total.RateWindow > 0 {
			return at.Add(-total.Step)
		}
		return at
	}
	first, end := len(values)/2, len(values)
	if !opt.FaultStart.IsZero() {
		first = sort.Search(len(values), func(i int) bool { return !bucketStart(i).Before(opt.FaultStart) })
	}
	if !opt.FaultEnd.IsZero() {
		end = sort.Search(len(values), func(i int) bool { return !bucketStart(i).Before(opt.FaultEnd) })
	}
	for i := first; i < end; i++ {
		// Zero requests and missing scrapes both interrupt evidence of a sustained error rate.
		if !onsetFinite(values[i]) {
			available, availableTotal = -1, 0
			continue
		}
		if available < 0 {
			available = i
		}
		availableTotal += counts[i]
		observedTotal += counts[i]
		if time.Duration(i-available+1)*total.Step >= opt.Sustain && availableTotal >= opt.MinRequests {
			fullStretch = true
		}
	}
	result = onsetDetectEpisodes(MetricErrorRate, total, values, failures, counts, baseEnd, center, scale, baseUpper, result, opt)
	if len(result.Episodes) > 0 {
		return result
	}
	if !fullStretch {
		result.Status, result.Why = StatusInsufficient, "请求量不足或采样不连续，无法判断错误率"
		result.Quality.LowVolume = observedTotal < opt.MinRequests
	}
	return result
}

func onsetOptions(opt OnsetOptions) OnsetOptions {
	defaults := DefaultOnsetOptions()
	if opt.Threshold <= 0 {
		opt.Threshold = defaults.Threshold
	}
	if opt.Sustain <= 0 {
		opt.Sustain = defaults.Sustain
	}
	if opt.Backtrack <= 0 {
		opt.Backtrack = defaults.Backtrack
	}
	if opt.MinRequests <= 0 {
		opt.MinRequests = defaults.MinRequests
	}
	if opt.MinBaseline <= 0 {
		opt.MinBaseline = defaults.MinBaseline
	}
	return opt
}

func onsetFinite(v float64) bool { return !math.IsNaN(v) && !math.IsInf(v, 0) }

func onsetSearchStart(s Series, opt OnsetOptions) int {
	if opt.FaultStart.IsZero() || s.Step <= 0 {
		return len(s.Values) / 2
	}
	start := opt.FaultStart.Add(-opt.Backtrack - opt.Sustain)
	if !start.After(s.Start) {
		return 0
	}
	i := int((start.Sub(s.Start)-1)/s.Step) + 1
	return min(i, len(s.Values))
}

type onsetEpisode struct {
	first, detected, end, peak, direction int
	intermittent                          bool
}

type onsetRun struct{ first, end, direction int }

// A past episode cannot explain a later alert; retain every episode and choose an incident-overlapping summary only after scanning.
// Repetition contaminates the reference period; it does not make a detected failure healthy.
func onsetDetectEpisodes(kind MetricKind, s Series, values, failures, counts []float64, baseEnd int, center, scale, baseUpper float64, result Onset, opt OnsetOptions) Onset {
	result.Known = onsetKnown(s, values, counts, opt)
	threshold := opt.Threshold * scale
	runs := onsetRuns(kind, values, center, threshold, opt)
	var episodes []onsetEpisode
	for _, direction := range []int{1, -1} {
		if direction < 0 && (kind == MetricErrorRate || kind == MetricSaturation) {
			continue
		}
		for i := 0; i < len(values); {
			if !onsetFinite(values[i]) || float64(direction)*(values[i]-center) <= threshold {
				i++
				continue
			}
			end, peak := onsetExcursion(values, s.Step, i, direction, center, threshold, opt)
			detected := onsetSustained(kind, values, failures, counts, s.Step, i, end, direction, center, threshold, baseUpper, opt)
			if detected >= 0 {
				episodes = append(episodes, onsetEpisode{first: i, detected: detected, end: end, peak: peak, direction: direction})
			}
			i = end
		}
	}
	if kind != MetricLatency {
		opt.Smoothing = 0
	}
	intermittent := onsetIntermittent(values, failures, counts, s.Step, runs, episodes, center, threshold, baseUpper, opt)
	all := append(append([]onsetEpisode(nil), episodes...), onsetMergeEpisodes(values, intermittent)...)
	historical := append(append([]onsetEpisode(nil), episodes...), intermittent...)
	var accepted []onsetEpisode
	for _, episode := range intermittent {
		var history []onsetEpisode
		for _, prior := range historical {
			if onsetIndependent(prior, episode, baseEnd, s.Step, opt) {
				history = append(history, prior)
			}
		}
		baselineShare := onsetEpisodeShare(values, history, 0, baseEnd, episode.direction, center, threshold)
		left := max(0, episode.detected+1-max(1, int(opt.Backtrack/s.Step)))
		windowShare := onsetEpisodeShare(values, []onsetEpisode{episode}, left, episode.detected+1, episode.direction, center, threshold)
		if !onsetFinite(baselineShare) || baselineShare > onsetIntermittentBaseShare ||
			windowShare < baselineShare*onsetIntermittentRatio || windowShare-baselineShare < onsetIntermittentShareGap {
			continue
		}
		accepted = append(accepted, episode)
	}
	for _, episode := range append(episodes, onsetMergeEpisodes(values, accepted)...) {
		verdict := onsetResult(kind, s, values, counts, episode, result.Quality, opt)
		for _, value := range values[episode.first:episode.end] {
			if onsetFinite(value) && float64(episode.direction)*(value-center) > threshold {
				verdict.AbnormalDuration += s.Step
			}
		}
		if earlier := onsetRecurring(values, s, all, episode, center, opt); len(earlier) > 0 {
			verdict.Earlier = earlier
			verdict.Quality.Recurring, verdict.Quality.Contaminated = true, true
			// Earlier episodes may fall inside the fault window, so recurrence does not imply baseline-only history.
			verdict.Why = "此前也出现过同样的异常，不是这次才开始的"
		}
		result.Episodes = append(result.Episodes, verdict)
	}
	return onsetSelect(s, result, opt)
}

// The same duration, request floor and interval estimate must qualify both an incident and its historical counterparts.
func onsetSustained(kind MetricKind, values, failures, counts []float64, step time.Duration, first, end, direction int, center, threshold, baseUpper float64, opt OnsetOptions) int {
	run := -1
	var failed, total float64
	for i := first; i < end; i++ {
		if !onsetFinite(values[i]) || float64(direction)*(values[i]-center) <= threshold ||
			(direction > 0 && opt.MinValue > 0 && onsetRaw(kind, values[i]) <= opt.MinValue) {
			run, failed, total = -1, 0, 0
			continue
		}
		if run < 0 {
			run = i
		}
		if counts != nil {
			failed += failures[i]
			total += counts[i]
		}
		if time.Duration(i-run+1)*step < opt.Sustain {
			continue
		}
		if counts == nil {
			return i
		}
		if total >= opt.MinRequests {
			if lower, _ := onsetWilson(failed, total); lower > baseUpper {
				return i
			}
		}
	}
	return -1
}

// Short bursts remain separate observations even when recovery hysteresis keeps the incident open.
func onsetRuns(kind MetricKind, values []float64, center, threshold float64, opt OnsetOptions) []onsetRun {
	var runs []onsetRun
	for i, value := range values {
		direction := 0
		if onsetFinite(value) && value-center > threshold && (opt.MinValue <= 0 || onsetRaw(kind, value) > opt.MinValue) {
			direction = 1
		} else if onsetFinite(value) && center-value > threshold && kind != MetricErrorRate && kind != MetricSaturation {
			direction = -1
		}
		if direction == 0 {
			continue
		}
		if len(runs) > 0 && runs[len(runs)-1].end == i && runs[len(runs)-1].direction == direction {
			runs[len(runs)-1].end = i + 1
		} else {
			runs = append(runs, onsetRun{first: i, end: i + 1, direction: direction})
		}
	}
	return runs
}

// Repeated short bursts, including sustained spikes, matter together when their cumulative abnormal time and counts establish failure.
// A slow-request burst stays visible throughout its rate window, so its smoothing tail supplies no additional duration or recurrence evidence.
func onsetIntermittent(values, failures, counts []float64, step time.Duration, runs []onsetRun, sustained []onsetEpisode, center, threshold, baseUpper float64, opt OnsetOptions) []onsetEpisode {
	var short []onsetRun
	for _, run := range runs {
		if time.Duration(run.end-run.first)*step > onsetSpikeDuration && time.Duration(run.end-run.first)*step >= opt.Sustain {
			continue
		}
		covered := false
		for _, episode := range sustained {
			if episode.direction == run.direction && run.first >= episode.first && run.end <= episode.end &&
				(episode.end == len(values) || time.Duration(episode.end-episode.first)*step > onsetSpikeDuration) {
				covered = true
				break
			}
		}
		if !covered {
			short = append(short, run)
		}
	}
	windowSteps := max(1, int(opt.Backtrack/step))
	smoothingTail := max(0, opt.Smoothing-step)
	var episodes []onsetEpisode
	for r, current := range short {
		for i := current.first; i < current.end; i++ {
			left := max(0, i+1-windowSteps)
			first, peak, segments := -1, i, 0
			var abnormal time.Duration
			var failed, total float64
			for _, run := range short[:r+1] {
				lo, hi := max(left, run.first), min(i+1, run.end)
				if run.direction != current.direction || lo >= hi {
					continue
				}
				effective := min(time.Duration(hi-lo)*step, max(0, time.Duration(hi-run.first)*step-smoothingTail))
				if effective == 0 {
					continue
				}
				if first < 0 {
					first = lo
				}
				segments++
				abnormal += effective
				for j := lo; j < hi; j++ {
					if float64(current.direction)*(values[j]-values[peak]) > 0 {
						peak = j
					}
					if counts != nil {
						failed += failures[j]
						total += counts[j]
					}
				}
			}
			if segments < onsetIntermittentRuns || abnormal < opt.Sustain {
				continue
			}
			if counts != nil {
				if total < opt.MinRequests {
					continue
				}
				if lower, _ := onsetWilson(failed, total); lower <= baseUpper {
					continue
				}
			}
			end, tailPeak := onsetExcursion(values, step, current.first, current.direction, center, threshold, opt)
			if float64(current.direction)*(values[tailPeak]-values[peak]) > 0 {
				peak = tailPeak
			}
			episodes = append(episodes, onsetEpisode{first: first, detected: i, end: end, peak: peak, direction: current.direction, intermittent: true})
		}
	}
	return episodes
}

// Overlapping detection windows describe one intermittent incident, but only after each window has passed its evidence checks.
func onsetMergeEpisodes(values []float64, episodes []onsetEpisode) []onsetEpisode {
	var merged []onsetEpisode
	for _, episode := range episodes {
		found := false
		for j := len(merged) - 1; j >= 0; j-- {
			prior := &merged[j]
			if prior.direction != episode.direction {
				continue
			}
			if episode.first < prior.end {
				prior.end = max(prior.end, episode.end)
				if float64(episode.direction)*(values[episode.peak]-values[prior.peak]) > 0 {
					prior.peak = episode.peak
				}
				found = true
			}
			break
		}
		if !found {
			merged = append(merged, episode)
		}
	}
	return merged
}

// Isolated failures do not establish a historical duty cycle; only episodes that pass the incident's evidence requirements count.
func onsetEpisodeShare(values []float64, episodes []onsetEpisode, first, end, direction int, center, threshold float64) float64 {
	observed, abnormal := 0, 0
	for i := first; i < end; i++ {
		if !onsetFinite(values[i]) {
			continue
		}
		observed++
		if float64(direction)*(values[i]-center) <= threshold {
			continue
		}
		for _, episode := range episodes {
			if episode.direction == direction && i >= episode.first && i < episode.end {
				abnormal++
				break
			}
		}
	}
	if observed == 0 {
		return math.NaN()
	}
	return float64(abnormal) / float64(observed)
}

// Comparable independent failures establish recurrence, not health; an unrecovered fault is still one episode.
// Every episode recovered at least opt.Sustain before this onset counts as history, wherever it falls in the baseline.
// Load and recovery change the duration of each episode, and a mild one in between can go
// undetected, so no regular interval is required. Severity is: only earlier failures at least
// onsetRecurringPeak of this one are the same failure happening before; a small background bump is
// not, and must not later be taken as proof that the alerting object shrugged this failure off.
// Recurrence only annotates the anomaly; it never turns it into health.
// Sustained and intermittent labels reflect episode splitting, so they do not distinguish failure patterns.
func onsetRecurring(values []float64, s Series, episodes []onsetEpisode, detected onsetEpisode, center float64, opt OnsetOptions) []time.Time {
	var starts []int
	peak := float64(detected.direction) * (values[detected.peak] - center)
	for _, episode := range episodes {
		if episode.direction == detected.direction && time.Duration(detected.first-episode.end)*s.Step >= opt.Sustain &&
			float64(episode.direction)*(values[episode.peak]-center) >= onsetRecurringPeak*peak {
			starts = append(starts, episode.first)
		}
	}
	if len(starts) < onsetRecurringRuns {
		return nil
	}
	sort.Ints(starts)
	earlier := make([]time.Time, len(starts))
	for i, start := range starts {
		earlier[i] = s.At(start)
	}
	return earlier
}

// Absence of a failure is evidence only where continuous samples and request volume could have detected it.
// Low traffic may need longer than the sustain floor to collect enough requests, just as incident detection does.
func onsetKnown(s Series, values, counts []float64, opt OnsetOptions) []Window {
	points := int((opt.Sustain + s.Step - 1) / s.Step)
	var known []Window
	var total float64
	first := 0
	for i, value := range values {
		if !onsetFinite(value) {
			first, total = i+1, 0
			continue
		}
		if counts != nil {
			total += counts[i]
		}
		for i-first+1 > points && (counts == nil || total-counts[first] >= opt.MinRequests) {
			if counts != nil {
				total -= counts[first]
			}
			first++
		}
		if i-first+1 < points || counts != nil && total < opt.MinRequests {
			continue
		}
		start, end := s.At(first), s.At(i+1)
		if len(known) > 0 && !start.After(known[len(known)-1].End) {
			known[len(known)-1].End = end
		} else {
			known = append(known, Window{Start: start, End: end})
		}
	}
	return known
}

// Only a full observed recovery separates historical work from the same incident continuing out of the baseline.
func onsetIndependent(earlier, detected onsetEpisode, baseEnd int, step time.Duration, opt OnsetOptions) bool {
	return earlier.end <= baseEnd && time.Duration(detected.first-earlier.end)*step >= opt.Sustain
}

// The active incident takes precedence over historical excursions, and recovered episodes retain their actual recovery time.
func onsetSelect(s Series, result Onset, opt OnsetOptions) Onset {
	if len(result.Episodes) == 0 {
		return result
	}
	faultStart, faultEnd := opt.FaultStart, opt.FaultEnd
	if faultStart.IsZero() {
		faultStart = s.At(onsetSearchStart(s, opt))
	}
	if faultEnd.IsZero() {
		faultEnd = s.At(len(s.Values))
	}
	sort.SliceStable(result.Episodes, func(i, j int) bool { return result.Episodes[i].Start.Before(result.Episodes[j].Start) })
	priority := func(episode Onset) int {
		if !episode.Start.Before(faultEnd) || !episode.RecoveredAt.IsZero() && !episode.RecoveredAt.After(faultStart) {
			return 0
		}
		p := 1
		if episode.Shape != ShapeSpike {
			p++
			if episode.RecoveredAt.IsZero() || !episode.RecoveredAt.Before(faultEnd) {
				p++
			}
		}
		return p
	}
	distance := func(episode Onset) time.Duration {
		if !episode.Start.Before(faultEnd) {
			return episode.Start.Sub(faultEnd)
		}
		if !episode.RecoveredAt.IsZero() && !episode.RecoveredAt.After(faultStart) {
			return faultStart.Sub(episode.RecoveredAt)
		}
		return 0
	}
	selected := result.Episodes[0]
	for _, episode := range result.Episodes[1:] {
		if priority(episode) > priority(selected) || priority(episode) == priority(selected) &&
			(distance(episode) < distance(selected) || distance(episode) == distance(selected) && episode.End.After(selected.End)) {
			selected = episode
		}
	}
	selected.Episodes = result.Episodes
	selected.Known = result.Known
	selected.ReferenceBaseline = result.ReferenceBaseline
	selected.referenceSpread = result.referenceSpread
	return selected
}

func onsetPrepare(kind MetricKind, raw []float64) []float64 {
	values := make([]float64, len(raw))
	for i, value := range raw {
		values[i] = onsetValue(kind, value)
	}
	return values
}

func onsetValue(kind MetricKind, value float64) float64 {
	if !onsetFinite(value) || value < 0 {
		return math.NaN()
	}
	if kind == MetricLatency || kind == MetricTraffic {
		return math.Log1p(value)
	}
	return value
}

func onsetRaw(kind MetricKind, value float64) float64 {
	if kind == MetricLatency || kind == MetricTraffic {
		return math.Expm1(value)
	}
	return value
}

func onsetInitial(kind MetricKind, s Series, values []float64, opt OnsetOptions) (Onset, int, float64, float64) {
	result := Onset{Status: StatusNormal, Step: s.Step, RateWindow: s.RateWindow}
	valid := 0
	for _, value := range values {
		if onsetFinite(value) {
			valid++
		}
	}
	result.Quality.MissingRatio = 1
	if len(values) > 0 {
		result.Quality.MissingRatio -= float64(valid) / float64(len(values))
	}
	if valid == 0 {
		result.Status, result.Why = StatusMissing, "时段内没有指标样本"
		return result, 0, 0, 0
	}
	// The baseline is the first half of the window, kept clear of the onset search. A system that
	// came up recently, or a service that started reporting recently, has no history there: then
	// whatever it has before the onset search is the baseline.
	searchStart := onsetSearchStart(s, opt)
	baseEnd := min(len(values)/2, searchStart)
	center, scale, clean, floored, contaminated := onsetReference(kind, values[:baseEnd], opt)
	if time.Duration(len(clean))*s.Step < opt.MinBaseline && searchStart > baseEnd {
		baseEnd = searchStart
		center, scale, clean, floored, contaminated = onsetReference(kind, values[:baseEnd], opt)
	}
	result.Quality.ScaleFloored, result.Quality.Contaminated = floored, contaminated
	if s.Step <= 0 || time.Duration(len(clean))*s.Step < opt.MinBaseline {
		result.Status, result.Why = StatusInsufficient, "可用基线不足，无法判断异常"
		return result, baseEnd, center, scale
	}
	result.Baseline = onsetRaw(kind, center)
	result.ReferenceBaseline = result.Baseline
	result.referenceSpread = onsetScoreSpread(kind, center, clean)
	result.Peak = result.Baseline
	// Earlier excursions belong to the baseline quality, not this fault's onset search.
	for i := 0; i < searchStart; i++ {
		if onsetFinite(values[i]) && math.Abs(values[i]-center) > opt.Threshold*scale {
			result.Quality.Contaminated = true
		}
	}
	return result, baseEnd, center, scale
}

func onsetFloor(kind MetricKind, center float64) float64 {
	floor := onsetSaturationFloor
	switch kind {
	case MetricLatency:
		floor = onsetLatencyFloor
	case MetricTraffic:
		floor = onsetTrafficFloor
	case MetricErrorRate:
		floor = onsetErrorRateFloor
	}
	return math.Max(floor, math.Abs(center)*onsetMedianShare)
}

// Keep the median reference: lowering the center or scale can turn threshold jitter into false failures.
// Failures occupying over half the baseline can remain hidden; do not lower the reference to compensate.
func onsetReference(kind MetricKind, values []float64, opt OnsetOptions) (float64, float64, []float64, bool, bool) {
	clean := make([]float64, 0, len(values))
	for _, value := range values {
		if onsetFinite(value) {
			clean = append(clean, value)
		}
	}
	if len(clean) == 0 {
		return 0, onsetFloor(kind, 0), clean, true, false
	}
	center := onsetQuantile(clean, 0.5)
	floor := onsetFloor(kind, center)
	if kind == MetricLatency {
		// Only jumps already observed in the baseline can widen the quantization band.
		jumps := make([]float64, 0, len(values))
		for i := 1; i < len(values); i++ {
			if onsetFinite(values[i-1]) && onsetFinite(values[i]) {
				left, right := onsetRaw(kind, values[i-1]), onsetRaw(kind, values[i])
				jump := 0.0
				if math.Min(left, right) > 0 && math.Max(left, right)/math.Min(left, right) <= onsetHistogramJumpRatio {
					jump = math.Abs(values[i] - values[i-1])
				}
				jumps = append(jumps, jump)
			}
		}
		if len(jumps) > 0 {
			floor = math.Max(floor, onsetQuantile(jumps, onsetQuantileJump)/opt.Threshold)
		}
	}
	deviations := make([]float64, len(clean))
	for i, value := range clean {
		deviations[i] = math.Abs(value - center)
	}
	scale := math.Max(onsetMADConsistency*onsetQuantile(deviations, 0.5), floor)
	kept := clean[:0]
	for _, value := range clean {
		if math.Abs(value-center) <= opt.Threshold*scale {
			kept = append(kept, value)
		}
	}
	contaminated := len(kept) < len(clean)
	center = onsetQuantile(kept, 0.5)
	deviations = deviations[:len(kept)]
	for i, value := range kept {
		deviations[i] = math.Abs(value - center)
	}
	floor = math.Max(floor, onsetFloor(kind, center))
	madScale := onsetMADConsistency * onsetQuantile(deviations, 0.5)
	return center, math.Max(madScale, floor), kept, madScale < floor, contaminated
}

func onsetQuantile(values []float64, q float64) float64 {
	if len(values) == 0 {
		return 0
	}
	sorted := append([]float64(nil), values...)
	sort.Float64s(sorted)
	index := q * float64(len(sorted)-1)
	lo := int(index)
	if lo+1 == len(sorted) {
		return sorted[lo]
	}
	return sorted[lo] + (sorted[lo+1]-sorted[lo])*(index-float64(lo))
}

func onsetScoreSpread(kind MetricKind, center float64, clean []float64) float64 {
	return math.Max(onsetQuantile(clean, 0.75)-onsetQuantile(clean, 0.25), onsetFloor(kind, center))
}

func onsetCountAt(s Series, at time.Time) float64 {
	if len(s.Values) == 0 {
		return 0
	}
	if s.Step <= 0 || at.Before(s.Start) {
		return math.NaN()
	}
	elapsed := at.Sub(s.Start)
	if elapsed%s.Step != 0 {
		return math.NaN()
	}
	i := int(elapsed / s.Step)
	if i >= len(s.Values) || !onsetFinite(s.Values[i]) {
		return math.NaN()
	}
	return s.Values[i]
}

func onsetWilson(failed, total float64) (float64, float64) {
	p := failed / total
	z2 := onsetWilsonZ * onsetWilsonZ
	denominator := 1 + z2/total
	center := (p + z2/(2*total)) / denominator
	half := onsetWilsonZ * math.Sqrt(p*(1-p)/total+z2/(4*total*total)) / denominator
	return math.Max(0, center-half), math.Min(1, center+half)
}

// Incident strength and shape must describe the detected episode, not unrelated changes later in the window.
func onsetResult(kind MetricKind, s Series, values, weights []float64, episode onsetEpisode, quality Quality, opt OnsetOptions) Onset {
	first, detected, direction := episode.first, episode.detected, episode.direction
	lo := detected - int(opt.Backtrack/s.Step)
	if lo < 0 {
		lo = 0
	}
	if !opt.FaultStart.IsZero() {
		lo = max(lo, onsetSearchStart(s, opt))
	}
	lo = min(lo, first)
	split, best := first, math.Inf(1)
	if !episode.intermittent {
		for i := lo + 1; i <= first; i++ {
			cost := onsetSpread(values, weights, lo, i) + onsetSpread(values, weights, i, detected+1)
			if cost < best {
				split, best = i, cost
			}
		}
	}
	center, _, clean, floored, contaminated := onsetReference(kind, values[:split], opt)
	quality.ScaleFloored, quality.Contaminated = floored, quality.Contaminated || contaminated
	result := Onset{
		Status: StatusAnomalous, Start: s.At(split - 1), End: s.At(split), DetectedAt: s.At(detected),
		Baseline: onsetRaw(kind, center), Quality: quality, Direction: "up", Step: s.Step, RateWindow: s.RateWindow,
	}
	if direction < 0 {
		result.Direction = "down"
	}
	// Missing samples widen the onset interval instead of inventing an exact instant in the gap.
	for i := split - 1; i >= 0; i-- {
		if onsetFinite(values[i]) {
			result.Start = s.At(i)
			break
		}
	}
	for i := split; i < len(values); i++ {
		if onsetFinite(values[i]) {
			result.End = s.At(i)
			break
		}
	}
	spread := onsetScoreSpread(kind, center, clean)
	peak := values[episode.peak]
	result.Score, result.Peak = math.Max(0, float64(direction)*(peak-center))/spread, onsetRaw(kind, peak)
	shape, recovered := onsetShape(values, s.Step, first, episode.end, episode.peak, episode.intermittent, opt)
	result.Shape = shape
	if recovered >= 0 {
		result.RecoveredAt = s.At(recovered)
	}
	return result
}

// Recovery needs as much observed time as detection; one normal scrape or a missing scrape cannot close an incident.
func onsetExcursion(values []float64, step time.Duration, first, direction int, center, threshold float64, opt OnsetOptions) (int, int) {
	normal, peakIndex := -1, first
	for i := first; i < len(values); i++ {
		deviation := float64(direction) * (values[i] - center)
		if !onsetFinite(deviation) {
			normal = -1
			continue
		}
		if deviation > threshold {
			normal = -1
			if float64(direction)*(values[i]-values[peakIndex]) > 0 {
				peakIndex = i
			}
			continue
		}
		if normal < 0 {
			normal = i
		}
		if time.Duration(i-normal+1)*step >= opt.Sustain {
			return normal, peakIndex
		}
	}
	return len(values), peakIndex
}

func onsetSpread(values, weights []float64, start, end int) float64 {
	var weight, sum, squares float64
	for i := start; i < end; i++ {
		if !onsetFinite(values[i]) {
			continue
		}
		w := 1.0
		if weights != nil {
			w = weights[i]
		}
		weight += w
		sum += w * values[i]
		squares += w * values[i] * values[i]
	}
	if weight == 0 {
		return math.Inf(1)
	}
	return math.Max(0, squares-sum*sum/weight)
}

// Recovery needs observed baseline data; ordinary gaps between intermittent failures do not establish recovery.
func onsetShape(values []float64, step time.Duration, first, end, peakIndex int, intermittent bool, opt OnsetOptions) (string, int) {
	if intermittent {
		if end < len(values) {
			return ShapeIntermittent, end
		}
		return ShapeIntermittent, -1
	}
	if end < len(values) {
		if time.Duration(end-first)*step <= onsetSpikeDuration {
			return ShapeSpike, end
		}
		return ShapeRecovered, end
	}
	if time.Duration(peakIndex-first)*step >= opt.Sustain && onsetCorrelation(values, first, peakIndex+1) >= onsetRampCorrelation {
		return ShapeRamp, -1
	}
	return ShapeStep, -1
}

func onsetCorrelation(values []float64, start, end int) float64 {
	var n, x, y, xx, yy, xy float64
	for i := start; i < end; i++ {
		if !onsetFinite(values[i]) {
			continue
		}
		xi, yi := float64(i-start), values[i]
		n++
		x += xi
		y += yi
		xx += xi * xi
		yy += yi * yi
		xy += xi * yi
	}
	variance := (n*xx - x*x) * (n*yy - y*y)
	if variance <= 0 {
		return 0
	}
	return math.Abs((n*xy - x*y) / math.Sqrt(variance))
}
