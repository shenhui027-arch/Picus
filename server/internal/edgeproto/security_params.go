package edgeproto

// FeatureSecurityParams says an Edge reads SecurityScanParams.CheckParams. It has no method of its
// own: an Edge that implements security.scan with check parameters names it, an older one does not
// and keeps its built-in thresholds. The scan itself is gated by FeatureSecurity only.
const FeatureSecurityParams = "security.params"

// CheckParams are the reporting thresholds of the checks, by check ID and parameter name, as the
// platform's host check catalog states them (package hostrules). An Edge uses its built-in value for
// any check or parameter that is missing, ignores names it does not know, and clamps every value to
// the range it accepts, so no value can make a check unbounded.
type CheckParams map[string]map[string]float64
