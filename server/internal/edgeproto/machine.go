package edgeproto

import (
	"encoding/hex"
	"strings"
)

// NormalizeMachineID trims and lowercases a machine-id and returns it when it is usable: 32 hex
// digits, not all zeros (the uninitialized value images ship with). Anything else is "". The Edge
// applies it before reporting HostFacts.MachineID and the server again when it receives one.
func NormalizeMachineID(raw string) string {
	id := strings.ToLower(strings.TrimSpace(raw))
	if len(id) != 32 || strings.Trim(id, "0") == "" {
		return ""
	}
	if _, err := hex.DecodeString(id); err != nil {
		return ""
	}
	return id
}

// NormalizeBootID returns a boot_id in its canonical form (a lowercase UUID), or "" when raw is not one.
func NormalizeBootID(raw string) string {
	id := strings.ToLower(strings.TrimSpace(raw))
	if len(id) != 36 {
		return ""
	}
	for i := range len(id) {
		c := id[i]
		switch i {
		case 8, 13, 18, 23:
			if c != '-' {
				return ""
			}
		default:
			if (c < '0' || c > '9') && (c < 'a' || c > 'f') {
				return ""
			}
		}
	}
	return id
}
