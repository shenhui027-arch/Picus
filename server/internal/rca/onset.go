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
	ShapeRecovered    = "recovered"    // was abnormal for a while and is back to the baseline at the end
	ShapeIntermittent = "intermittent" // repeated short excursions accumulate enough abnormal time
)

// Onset is the verdict on one metric of one object.
type Onset struct {
	Status    string
	Direction string // "up" or "down"; "" unless anomalous
	// Start..End is the interval the change began in. It is an interval because a sampled series
	// cannot say more: two onsets whose intervals overlap are simultaneous.
	Start, End  time.Time
	DetectedAt  time.Time // when the deviation had lasted long enough to count
	RecoveredAt time.Time // the first observed baseline sample after the last abnormal sample
	Shape       string
	// Score is the largest robust deviation after the onset, measured against the median and the
	// interquartile range of the points before it (BARO). It orders; it is not a probability.
	Score    float64
	Baseline float64 // median before the onset, in the metric's own unit
	Peak     float64 // the most extreme value after the onset, in the metric's own unit
	Quality  Quality
	Why      string // one short Chinese sentence for Insufficient / Missing; "" otherwise
}

// Quality says how far the baseline can be trusted.
type Quality struct {
	ScaleFloored bool    // the spread of the baseline was below the floor, so the floor was the scale
	Contaminated bool    // the baseline itself held outliers that were set aside
	MissingRatio float64 // share of grid points without a sample
	LowVolume    bool    // too few requests for an error rate to mean much
}

// OnsetOptions are the starting values of §4.3. They are tuned on the evaluation set and none of
// them is settled; durations and counts use real units, never a number of points, so that a 15 s
// and a 60 s scrape interval are judged alike.
type OnsetOptions struct {
	FaultStart  time.Time     // anchor the search to the lead-up to this fault window
	Threshold   float64       // robust deviation that counts as abnormal
	Sustain     time.Duration // how long it has to last
	Backtrack   time.Duration // how far back from the detection the onset is searched
	MinRequests float64       // requests in the judged stretch below which an error rate is Insufficient
	MinBaseline time.Duration // baseline shorter than this is Insufficient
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
// Steps (§4.3): prepare (logarithm for latency and traffic; NaN stays NaN), judge against the
// first part of the series with its outliers set aside (scale = the largest of the MAD-derived
// value, a share of the median and the floor of the kind; a deviation counts only when it lasts
// opt.Sustain, continuously or across recurring short excursions with a duty cycle above baseline), walk back at most opt.Backtrack
// from the detection to the split that minimises the spread on both sides and report it as an
// interval, classify the shape, and score with the baseline taken only from before the onset.
//
// A series with no point at all is Missing; one whose baseline is too short is Insufficient.
func DetectOnset(kind MetricKind, s Series, opt OnsetOptions) Onset {
	opt = onsetOptions(opt)
	values := onsetPrepare(kind, s.Values)
	result, baseEnd, center, scale := onsetInitial(kind, s, values, opt)
	if result.Status != StatusNormal {
		return result
	}
	run, direction := -1, 0
	searchStart := onsetSearchStart(s, opt)
	for i := searchStart; i < len(values); i++ {
		delta := values[i] - center
		dir := 0
		if onsetFinite(delta) && math.Abs(delta) > opt.Threshold*scale {
			if delta > 0 {
				dir = 1
			} else if kind != MetricSaturation {
				dir = -1
			}
		}
		if dir == 0 {
			run, direction = -1, 0
			continue
		}
		if dir != direction {
			run, direction = i, dir
		}
		if time.Duration(i-run+1)*s.Step >= opt.Sustain {
			return onsetResult(kind, s, values, nil, run, i, direction, false, result.Quality, opt)
		}
	}
	if first, detected, dir := onsetIntermittent(kind, s, values, nil, nil, searchStart, baseEnd, center, scale, 0, opt); first >= 0 {
		return onsetResult(kind, s, values, nil, first, detected, dir, true, result.Quality, opt)
	}
	return result
}

// DetectErrorRateOnset judges an error rate from its two counts per grid step (failed and total
// requests in that step), not from the ratio: with few requests a ratio means little. On top of
// DetectOnset's rules it needs opt.MinRequests in the judged stretch and the lower bound of the
// interval estimate of the abnormal rate above the upper bound of the baseline's.
//
// total missing everywhere is Missing. Wherever total has a sample, an absent failed sample
// means zero failures because a counter does not exist before its first failure. Query failures
// and incomplete responses must be handled by the telemetry boundary before calling this function.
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
		// Binomial evidence includes every original baseline request, including robust outliers.
		baseFailed += failures[i]
		baseTotal += counts[i]
	}
	if baseTotal < opt.MinRequests {
		result.Status, result.Why, result.Quality.LowVolume = StatusInsufficient, "基线请求量不足，无法判断错误率", true
		return result
	}
	_, baseUpper := onsetWilson(baseFailed, baseTotal)
	run, available := -1, -1
	var stretchFailed, stretchTotal, availableTotal, observedTotal float64
	fullStretch := false
	searchStart := onsetSearchStart(total, opt)
	for i := searchStart; i < len(values); i++ {
		// Zero requests and missing scrapes both interrupt evidence of a sustained error rate.
		if !onsetFinite(values[i]) {
			run, available = -1, -1
			stretchFailed, stretchTotal, availableTotal = 0, 0, 0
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
		if (values[i]-center)/scale <= opt.Threshold {
			run, stretchFailed, stretchTotal = -1, 0, 0
			continue
		}
		if run < 0 {
			run = i
		}
		stretchFailed += failures[i]
		stretchTotal += counts[i]
		if time.Duration(i-run+1)*total.Step < opt.Sustain || stretchTotal < opt.MinRequests {
			continue
		}
		lower, _ := onsetWilson(stretchFailed, stretchTotal)
		if lower > baseUpper {
			return onsetResult(MetricErrorRate, total, values, counts, run, i, 1, false, result.Quality, opt)
		}
	}
	if first, detected, dir := onsetIntermittent(MetricErrorRate, total, values, failures, counts, searchStart, baseEnd, center, scale, baseUpper, opt); first >= 0 {
		return onsetResult(MetricErrorRate, total, values, counts, first, detected, dir, true, result.Quality, opt)
	}
	if !fullStretch {
		result.Status, result.Why = StatusInsufficient, "请求量不足或采样不连续，无法判断错误率"
		result.Quality.LowVolume = observedTotal < opt.MinRequests
	}
	return result
}

// Overlaps tells whether two onsets began at the same time as far as the data can say.
func Overlaps(a, b Onset) bool {
	return a.Status == StatusAnomalous && b.Status == StatusAnomalous &&
		!a.End.Before(b.Start) && !b.End.Before(a.Start)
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

func onsetIntermittent(kind MetricKind, s Series, values, failures, counts []float64, start, baseEnd int, center, scale, baseUpper float64, opt OnsetOptions) (int, int, int) {
	type excursion struct {
		first, last, direction int
	}
	// Compare duty cycles on the original samples with the same threshold and direction;
	// trimming the baseline first would hide the very recurrence this comparison must reject.
	share := func(lo, hi, direction int) float64 {
		observed, abnormal := 0, 0
		for _, value := range values[lo:hi] {
			if !onsetFinite(value) {
				continue
			}
			observed++
			if float64(direction)*(value-center) > opt.Threshold*scale {
				abnormal++
			}
		}
		if observed == 0 {
			return math.NaN()
		}
		// A grid sample represents one step, so the ratio is also a duration share.
		return float64(abnormal) / float64(observed)
	}
	baselineShares := map[int]float64{1: share(0, baseEnd, 1), -1: share(0, baseEnd, -1)}
	recentStart := opt.FaultStart.Add(-opt.Sustain)
	if opt.FaultStart.IsZero() {
		recentStart = s.At(len(values) - 1).Add(-opt.Sustain)
	}
	windowSteps := max(1, int(opt.Backtrack/s.Step))
	runs := make([]excursion, 0)
	direction := 0
	for i := start; i < len(values); i++ {
		delta := values[i] - center
		dir := 0
		if onsetFinite(delta) && math.Abs(delta) > opt.Threshold*scale {
			if delta > 0 {
				dir = 1
			} else if counts == nil && kind != MetricSaturation {
				dir = -1
			}
		}
		if dir == 0 {
			direction = 0
			continue
		}
		if len(runs) == 0 || dir != direction {
			runs = append(runs, excursion{first: i, last: i, direction: dir})
		} else {
			runs[len(runs)-1].last = i
		}
		direction = dir
		left := max(start, i+1-windowSteps)
		for len(runs) > 0 && runs[0].last < left {
			runs = runs[1:]
		}
		first, segments := -1, 0
		recent := false
		var duration time.Duration
		var failed, total float64
		for _, run := range runs {
			lo := max(left, run.first)
			if run.direction != dir || lo > run.last || time.Duration(run.last-run.first+1)*s.Step >= opt.Sustain {
				continue
			}
			if first < 0 {
				first = lo
			}
			segments++
			recent = recent || !s.At(run.last).Before(recentStart)
			// Each observed grid value represents one step; normal and missing steps add no time.
			duration += time.Duration(run.last-lo+1) * s.Step
			if counts != nil {
				for j := lo; j <= run.last; j++ {
					failed += failures[j]
					total += counts[j]
				}
			}
		}
		if segments < onsetIntermittentRuns || duration < opt.Sustain || !recent {
			continue
		}
		baselineShare, windowShare := baselineShares[dir], share(left, i+1, dir)
		if !onsetFinite(baselineShare) || baselineShare > onsetIntermittentBaseShare ||
			windowShare < baselineShare*onsetIntermittentRatio || windowShare-baselineShare < onsetIntermittentShareGap {
			continue
		}
		if counts != nil {
			if total < opt.MinRequests {
				continue
			}
			lower, _ := onsetWilson(failed, total)
			if lower <= baseUpper {
				continue
			}
		}
		return first, i, dir
	}
	return -1, -1, 0
}

func onsetPrepare(kind MetricKind, raw []float64) []float64 {
	values := append([]float64(nil), raw...)
	for i, value := range values {
		if !onsetFinite(value) || value < 0 {
			values[i] = math.NaN()
		} else if kind == MetricLatency || kind == MetricTraffic {
			values[i] = math.Log1p(value)
		}
	}
	return values
}

func onsetRaw(kind MetricKind, value float64) float64 {
	if kind == MetricLatency || kind == MetricTraffic {
		return math.Expm1(value)
	}
	return value
}

func onsetInitial(kind MetricKind, s Series, values []float64, opt OnsetOptions) (Onset, int, float64, float64) {
	result := Onset{Status: StatusNormal}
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
	baseEnd := len(values) / 2
	searchStart := onsetSearchStart(s, opt)
	if searchStart < baseEnd {
		baseEnd = searchStart
	}
	center, scale, clean, floored, contaminated := onsetReference(kind, values[:baseEnd], opt)
	result.Quality.ScaleFloored, result.Quality.Contaminated = floored, contaminated
	if s.Step <= 0 || time.Duration(len(clean))*s.Step < opt.MinBaseline {
		result.Status, result.Why = StatusInsufficient, "可用基线不足，无法判断异常"
		return result, baseEnd, center, scale
	}
	result.Baseline = onsetRaw(kind, center)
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

func onsetResult(kind MetricKind, s Series, values, weights []float64, first, detected, direction int, intermittent bool, quality Quality, opt OnsetOptions) Onset {
	lo := detected - int(opt.Backtrack/s.Step)
	if lo < 0 {
		lo = 0
	}
	if !opt.FaultStart.IsZero() {
		lo = max(lo, onsetSearchStart(s, opt))
	}
	split, best := first, math.Inf(1)
	if !intermittent {
		for i := lo + 1; i <= first; i++ {
			cost := onsetSpread(values, weights, lo, i) + onsetSpread(values, weights, i, detected+1)
			if cost < best {
				split, best = i, cost
			}
		}
	}
	center, scale, clean, floored, contaminated := onsetReference(kind, values[:split], opt)
	quality.ScaleFloored, quality.Contaminated = floored, quality.Contaminated || contaminated
	result := Onset{
		Status: StatusAnomalous, Start: s.At(split - 1), End: s.At(split), DetectedAt: s.At(detected),
		Baseline: onsetRaw(kind, center), Quality: quality, Direction: "up",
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
	spread := math.Max(onsetQuantile(clean, 0.75)-onsetQuantile(clean, 0.25), onsetFloor(kind, center))
	peak, shapePeak, peakIndex := center, center, split
	for i := split; i < len(values); i++ {
		if !onsetFinite(values[i]) {
			continue
		}
		// BARO measures the whole post-onset tail; shape still describes the detected excursion.
		if math.Abs(values[i]-center) > math.Abs(peak-center) {
			peak = values[i]
		}
		if float64(direction)*(values[i]-center) > float64(direction)*(shapePeak-center) {
			shapePeak, peakIndex = values[i], i
		}
	}
	if intermittent {
		// Keep the direction whose duty cycle passed the baseline comparison.
		peak = shapePeak
	}
	result.Score, result.Peak = math.Abs(peak-center)/spread, onsetRaw(kind, peak)
	if peak < center {
		result.Direction = "down"
	}
	shape, recovered := onsetShape(values, s.Step, split, peakIndex, center, scale, opt)
	result.Shape = shape
	if recovered >= 0 {
		result.RecoveredAt = s.At(recovered)
	}
	if intermittent {
		result.Shape = ShapeIntermittent
	}
	return result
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

func onsetShape(values []float64, step time.Duration, split, peakIndex int, center, scale float64, opt OnsetOptions) (string, int) {
	firstAbnormal, lastAbnormal := -1, -1
	tail := make([]float64, 0)
	for i := split; i < len(values); i++ {
		if !onsetFinite(values[i]) {
			continue
		}
		if math.Abs(values[i]-center) > opt.Threshold*scale {
			if firstAbnormal < 0 {
				firstAbnormal = i
			}
			lastAbnormal = i
		}
		if time.Duration(len(values)-1-i)*step <= opt.Sustain {
			tail = append(tail, values[i])
		}
	}
	if len(tail) > 0 && math.Abs(onsetQuantile(tail, 0.5)-center) <= opt.Threshold*scale {
		recovered := -1
		if lastAbnormal >= 0 {
			for i := lastAbnormal + 1; i < len(values); i++ {
				if onsetFinite(values[i]) && math.Abs(values[i]-center) <= opt.Threshold*scale {
					recovered = i
					break
				}
			}
		}
		if firstAbnormal >= 0 && time.Duration(lastAbnormal-firstAbnormal)*step <= onsetSpikeDuration {
			return ShapeSpike, recovered
		}
		return ShapeRecovered, recovered
	}
	if time.Duration(peakIndex-split)*step >= opt.Sustain && onsetCorrelation(values, split, peakIndex+1) >= onsetRampCorrelation {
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
