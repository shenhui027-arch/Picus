package agent

// TopologyQuery is one get_topology call: a walk of the topology from a node, as a model asks for it.
type TopologyQuery struct {
	Node      string   // a name or an id; "" asks for the overview
	NodeKind  string   // narrow the start node to this kind; empty: any kind
	Direction string   // "downstream" (what it depends on), "upstream" (what depends on it: the impact), "both"
	Relations []string // follow only these relations; empty: all but monitors
	Kinds     []string // list only nodes of these kinds (the walk still passes through others); empty: all
	Hops      int      // 1..5
	Limit     int      // nodes listed; 0: the configured default
	Detail    bool     // edges and nodes carry sources and last sighting
}
