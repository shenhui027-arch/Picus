package edgeproto

// # Protocol versions and features
//
// The tunnel protocol has a version, separate from the Edge's and the platform's release
// versions. Each end speaks a closed range of versions; after hello the server answers hello_ack
// with the highest version both speak, or with why there is none. Until hello_ack the server
// sends no request and opens no stream; a device whose Edge is below the server's minimum stays
// online (identity, version, heartbeat) and gets no business call.
//
// What an Edge can do inside a version is said by features: groups of methods and streams that
// stand or fall together (FeatureOf). A published group is frozen. A new method or stream uses
// a new group or a versioned group name. The minimum protocol version is raised only when
// security or semantics cannot coexist with older peers, and only after an Edge that speaks
// the new version has been released, so every device has an upgrade path.
//
// An Edge that sends a hello without Protocol predates negotiation. The server treats it as
// {1, 1} with the fixed BaselineFeatures set, even as negotiating Edges gain new features.
//
// A request whose method the Edge does not implement is answered with Code CodeUnimplemented.
// The Edge answers unknown frame types with an ID with an Error frame. An Error frame ends a
// stream when Ref is its opening frame type and the ID matches. The Edge ignores Error frames.

const (
	// ProtocolMin and ProtocolMax are the versions this build speaks, at either end.
	ProtocolMin = 1
	ProtocolMax = 1
)

// Message types of the negotiation.
const (
	TypeHelloAck = "hello_ack" // server -> Edge, the answer to hello
	TypeError    = "error"     // Edge -> server, a frame with an ID it cannot handle
)

// Features, each the set of methods and stream types FeatureOf assigns to it.
const (
	FeatureTopology  = "topology"
	FeatureSNMP      = "snmp"
	FeatureKube      = "kube"
	FeatureAction    = "action"
	FeatureInspect   = "inspect"
	FeatureRestarts  = "restarts"
	FeatureTerminal  = "terminal"
	FeatureFile      = "file"
	FeatureSecurity  = "security" // host threat monitoring (security.go)
	FeatureSkillTool = "skilltool"
	// FeatureSNMPProfile is snmp.walk_profile (Edge 1.0.5): walking a device as its vendor profile says.
	FeatureSNMPProfile = "snmp.profile"
)

// BaselineFeatures is the fixed assumed feature set for a legacy hello without Protocol.
// Leave this list unchanged when introducing new features.
var BaselineFeatures = []string{FeatureTopology, FeatureSNMP, FeatureKube, FeatureAction, FeatureInspect, FeatureRestarts, FeatureTerminal, FeatureFile}

// Features is every feature of this build: the baseline and the ones added since. A negotiating
// Edge names the ones it implements in its hello.
var Features = append(append([]string{}, BaselineFeatures...), FeatureSecurity, FeatureSkillTool, FeatureSecurityParams, FeatureSNMPProfile, FeatureManaged)

// FeatureOf maps each request method and each stream-opening frame type to its feature. "ping"
// belongs to none: every Edge answers it. A method or stream type missing here cannot be sent.
var FeatureOf = map[string]string{
	MethodTopologyObserve: FeatureTopology,
	MethodSNMPProbe:       FeatureSNMP,
	MethodSNMPWalk:        FeatureSNMP,
	MethodSNMPWalkProfile: FeatureSNMPProfile,
	MethodKubeGet:         FeatureKube,
	MethodActionRun:       FeatureAction,
	MethodInspectRun:      FeatureInspect,
	MethodRestartsList:    FeatureRestarts,
	MethodSecurityScan:    FeatureSecurity,
	MethodSkillToolRun:    FeatureSkillTool,
	MethodManagedWrite:    FeatureManaged,
	TypeTermOpen:          FeatureTerminal,
	TypeFileOpen:          FeatureFile,
}

// ProtocolRange is a closed range of protocol versions.
type ProtocolRange struct {
	Min int `json:"min"`
	Max int `json:"max"`
}

// Hello status values in HelloAck.Status.
const (
	LinkOK             = "ok"
	LinkEdgeOutdated   = "edge_outdated"   // the Edge speaks only versions below the server's minimum
	LinkServerOutdated = "server_outdated" // the Edge speaks only versions above the server's maximum
)

// HelloAck is the server's answer to hello.
type HelloAck struct {
	// Protocol is the version chosen, 0 when the ranges do not meet (Status says which side is old).
	Protocol int           `json:"protocol"`
	Status   string        `json:"status"`
	Server   ProtocolRange `json:"server"`
	// ServerVersion is the platform's release version, shown in the Edge's log.
	ServerVersion string `json:"server_version"`
	// RecommendedEdge is the Edge release the platform ships, empty when it ships none.
	RecommendedEdge string `json:"recommended_edge,omitempty"`
}

// Response and Error codes. The text in Response.Error stays for people and logs; programs look
// at the code.
const (
	CodeUnimplemented = "unimplemented" // the Edge has no such method or stream type
	CodeBusy          = "busy"          // every request slot is taken
	CodeBadRequest    = "bad_request"   // the request did not decode
	CodeCancelled     = "cancelled"     // the tunnel ended while the request ran
)

// Error answers a frame the Edge cannot handle: Ref is its type, ID its ID.
type Error struct {
	Ref    string `json:"ref"`
	Code   string `json:"code"`
	Detail string `json:"detail,omitempty"`
}

// Negotiate picks the highest version both ranges hold, or says which side is too old.
func Negotiate(edge, server ProtocolRange) (version int, status string) {
	switch {
	case edge.Max < server.Min:
		return 0, LinkEdgeOutdated
	case edge.Min > server.Max:
		return 0, LinkServerOutdated
	default:
		return min(edge.Max, server.Max), LinkOK
	}
}
