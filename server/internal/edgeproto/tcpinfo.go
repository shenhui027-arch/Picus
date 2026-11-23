package edgeproto

import "time"

const MethodTCPInfo = "tcp.info"

// TCPInfoParams names an existing connection's remote IP and port, never an address to dial.
type TCPInfoParams struct {
	Remote string `json:"remote"`
}

type TCPInfoSample struct {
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

type TCPInfoSnapshot struct {
	Remote      string            `json:"remote"`
	ObservedAt  time.Time         `json:"observed_at"`
	Connections []TCPInfoSample   `json:"connections"`
	Matched     int               `json:"matched"`
	OtherRTT    TCPInfoComparison `json:"other_destination_rtt"`
	ScanLimited bool              `json:"scan_limited,omitempty"`
}
