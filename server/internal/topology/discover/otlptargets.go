package discover

import (
	"slices"

	"picus/internal/edgeproto"
)

// AttrOTLPTargets holds the configured OTLP targets on a service placement edge.
const AttrOTLPTargets = "otlp_targets"

func addOTLPTargets(edge *Edge, identity *edgeproto.ServiceIdentity) {
	if edge == nil || identity == nil || identity.Name == "" || identity.Inferred() {
		return
	}
	targets, _ := edge.Detail[AttrOTLPTargets].([]edgeproto.OTLPTarget)
	for _, target := range identity.OTLPTargets {
		if len(targets) >= 12 {
			break
		}
		switch target.Signal {
		case "traces", "metrics", "logs":
		default:
			continue
		}
		if (target.Source != "env" && target.Source != "jvm") ||
			(target.Scope != "signal" && target.Scope != "global") ||
			target.Endpoint == "" || edgeproto.SafeOTLPEndpoint(target.Endpoint) != target.Endpoint ||
			slices.Contains(targets, target) {
			continue
		}
		targets = append(targets, target)
	}
	if len(targets) > 0 {
		if edge.Detail == nil {
			edge.Detail = map[string]any{}
		}
		edge.Detail[AttrOTLPTargets] = targets
	}
}
