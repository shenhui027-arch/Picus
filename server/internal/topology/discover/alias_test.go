package discover

import "testing"

func TestNormMAC(t *testing.T) {
	for in, want := range map[string]string{
		"00:1b:21:3a:4b:5c": "00:1b:21:3a:4b:5c",
		"00:1B:21:3A:4B:5C": "00:1b:21:3a:4b:5c",
		"00-1B-21-3A-4B-5C": "00:1b:21:3a:4b:5c",
		"001b.213a.4b5c":    "00:1b:21:3a:4b:5c",
		"001B213A4B5C":      "00:1b:21:3a:4b:5c",
		"00:00:00:00:00:00": "", // all zero
		"ff:ff:ff:ff:ff:ff": "", // broadcast
		"01:00:5e:00:00:fb": "", // multicast
		"00:00:5e:00:01:0a": "", // VRRP virtual router, shared by several devices
		"00:00:0c:9f:f0:01": "", // HSRPv2
		"zz:1b:21:3a:4b:5c": "", // invalid
	} {
		got, ok := normMAC(in)
		if ok != (want != "") || got != want {
			t.Errorf("normMAC(%q) = %q, %v; want %q", in, got, ok, want)
		}
	}
}
