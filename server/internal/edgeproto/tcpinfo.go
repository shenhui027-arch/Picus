package edgeproto

import (
	"net/netip"
	"strconv"
	"time"
)

// TCPServerRTTKey identifies connections accepted on port from one peer IP.
func TCPServerRTTKey(port uint16, peer netip.Addr) string {
	return strconv.Itoa(int(port)) + "@" + peer.Unmap().String()
}

const (
	MethodTCPInfo      = "tcp.info"
	MethodTCPInfoLocal = "tcp.info_local"
)

// TCPInfoParams filters existing connections by their remote endpoint, local port, or both.
type TCPInfoParams struct {
	Remote    string `json:"remote,omitempty"`
	LocalPort uint16 `json:"local_port,omitempty"`
}

type TCPInfoSample struct {
	Local        string `json:"local,omitempty"`
	Remote       string `json:"remote,omitempty"`
	RTTUS        uint32 `json:"rtt_us"`
	RTTVarUS     uint32 `json:"rttvar_us"`
	MinRTTUS     uint32 `json:"min_rtt_us,omitempty"`
	TotalRetrans uint32 `json:"total_retrans"`
}

type TCPInfoComparison struct {
	Count    int    `json:"count"`
	MinRTTUS uint32 `json:"min_rtt_us,omitempty"`
	MaxRTTUS uint32 `json:"max_rtt_us,omitempty"`
}

type TCPInfoCandidate struct {
	TCPInfoSample
	RTTAboveMinUS uint32 `json:"rtt_above_min_us,omitempty"`
}

type TCPInfoSnapshot struct {
	Remote         string             `json:"remote,omitempty"`
	LocalPort      uint16             `json:"local_port,omitempty"`
	ObservedAt     time.Time          `json:"observed_at"`
	Connections    []TCPInfoSample    `json:"connections"`
	Matched        int                `json:"matched"`
	OtherRTT       TCPInfoComparison  `json:"other_destination_rtt"`
	SameRemotePort []TCPInfoCandidate `json:"same_remote_port_candidates,omitempty"`
	RTTOutlier     *TCPInfoCandidate  `json:"rtt_outlier,omitempty"`
	ScanLimited    bool               `json:"scan_limited,omitempty"`
}
