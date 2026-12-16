package telemetry

import "strings"

func markSharedDependencies(paths []coveragePath) {
	type dependency struct {
		callers map[ServiceID]struct{}
		hops    []*coverageHop
	}
	dependencies := make(map[ServiceID]*dependency)
	identity := func(hop coverageHop) (ServiceID, bool) {
		name := strings.TrimSpace(hop.Service)
		valid := name != "" && name != "unknown_service" &&
			strings.TrimSpace(hop.Namespace) != "" && strings.TrimSpace(hop.Environment) != ""
		return ServiceID{Name: hop.Service, Namespace: hop.Namespace, Environment: hop.Environment}, valid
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
