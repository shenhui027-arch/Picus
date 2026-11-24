package incidents

// HistoryTopology is the local graph around the incidents in a fault group.
// IDs are local to the snapshot.
type HistoryTopology struct {
	Nodes []HistoryNode `json:"nodes"`
	Edges []HistoryEdge `json:"edges"`
}

type HistoryNode struct {
	ID      int64    `json:"id"`
	Kind    string   `json:"kind"`
	Name    string   `json:"name"`
	Aliases []string `json:"aliases,omitempty"`
	Start   bool     `json:"start,omitempty"`
}

type HistoryEdge struct {
	From     int64  `json:"from"`
	To       int64  `json:"to"`
	Relation string `json:"relation"`
}

// LocateHistoryIncident uses the same object and component resolution as fault grouping.
func LocateHistoryIncident(view TopologyView, inc Incident) []int64 {
	it := &fusionItem{Object: Object{Kind: inc.ObjectKind, Name: inc.Object},
		Service: inc.Service, Labels: inc.Labels, GroupKey: inc.GroupKey}
	if it.Object.Kind == "" {
		it.Object = objectOf(inc.Labels)
	}
	fuser{view: view}.locate([]*fusionItem{it})
	return it.nodes
}

// HistoryAlertScope returns the object kind over which the catalog defines this rule.
func HistoryAlertScope(rule string) string {
	if currentFusion().hostRule(rule) {
		return ObjectHost
	}
	for _, label := range builtinAlertTitleLabels[rule] {
		if label == "service" || label == "service_name" {
			return ObjectService
		}
	}
	return ""
}
