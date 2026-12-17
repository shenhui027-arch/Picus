package telemetry

import (
	"strings"

	"picus/internal/rca"
)

func scopedHop(hop coverageHop) bool {
	name := strings.TrimSpace(hop.Service)
	return name != "" && name != "unknown_service" &&
		strings.TrimSpace(hop.Namespace) != "" && strings.TrimSpace(hop.Environment) != ""
}

// Compare inbound spans on this occurrence only. The hop's Failed bit can
// also describe a local child, including a retry that the caller handled.
func coverageErrorPair(prefix []coverageHop, hop coverageHop, entry, downstream *spanView) string {
	if !scopedHop(hop) {
		return ""
	}
	for _, previous := range prefix {
		if !scopedHop(previous) {
			return ""
		}
	}
	left, right := classifyRCASpan(*entry), classifyRCASpan(*downstream)
	switch {
	case left == rca.SpanUnknown || right == rca.SpanUnknown:
		return ""
	case left == rca.SpanFailed && right == rca.SpanFailed:
		return "both"
	case left == rca.SpanFailed:
		return "entry_only"
	case right == rca.SpanFailed:
		return "downstream_only"
	default:
		return "neither"
	}
}

func markSharedDependencies(paths []coveragePath) {
	type dependency struct {
		callers map[ServiceID]struct{}
		hops    []*coverageHop
	}
	dependencies := make(map[ServiceID]*dependency)
	identity := func(hop coverageHop) (ServiceID, bool) {
		return ServiceID{Name: hop.Service, Namespace: hop.Namespace, Environment: hop.Environment}, scopedHop(hop)
	}
	for _, path := range paths {
		end := len(path.Hops)
		if path.Inferred {
			end--
		}
		for i := 1; i < end; i++ {
			caller, callerValid := identity(path.Hops[i-1])
			target, targetValid := identity(path.Hops[i])
			if !callerValid || !targetValid || caller == target {
				continue
			}
			dep := dependencies[target]
			if dep == nil {
				dep = &dependency{callers: make(map[ServiceID]struct{})}
				dependencies[target] = dep
			}
			dep.callers[caller] = struct{}{}
			dep.hops = append(dep.hops, &path.Hops[i])
		}
	}
	for _, dep := range dependencies {
		count := len(dep.callers)
		if count < 2 {
			continue
		}
		for _, hop := range dep.hops {
			hop.SharedCallers = count
		}
	}
}
