package hostrules

import (
	"strings"
	"testing"
	"time"

	"picus/internal/edgeproto"
)

func TestOSEndOfLife(t *testing.T) {
	rule, ok := Lookup(OSEndOfLife)
	if !ok || rule.Facts == nil || rule.Scanned() {
		t.Fatalf("os_end_of_life is not a platform rule: %+v", rule)
	}
	day := func(s string) time.Time {
		at, err := time.Parse(time.DateOnly, s)
		if err != nil {
			t.Fatal(err)
		}
		return at.Add(12 * time.Hour)
	}
	now := day("2026-11-19")
	cases := []struct {
		name              string
		os, platform, ver string
		at                time.Time
		state             string
		eol               string // the reported end of life; empty for no item
	}{
		{name: "centos 7 point release", os: "linux", platform: "centos", ver: "7.9.2009", at: now, state: edgeproto.SecurityOK, eol: "2024-06-30"},
		{name: "centos 8", os: "linux", platform: "centos", ver: "8", at: now, state: edgeproto.SecurityOK, eol: "2021-12-31"},
		// The prefix must end at a dot: 7 is not 70.
		{name: "prefix needs a dot", os: "linux", platform: "centos", ver: "70.1", at: now, state: edgeproto.SecurityOK},
		{name: "debian 10 is not debian 1", os: "linux", platform: "debian", ver: "10.13", at: now, state: edgeproto.SecurityOK, eol: "2024-06-30"},
		{name: "debian 11 just ended", os: "linux", platform: "debian", ver: "11.7", at: now, state: edgeproto.SecurityOK, eol: "2026-08-31"},
		{name: "debian 12 supported", os: "linux", platform: "debian", ver: "12.5", at: now, state: edgeproto.SecurityOK},
		{name: "ubuntu 20.04 point release", os: "linux", platform: "ubuntu", ver: "20.04.6", at: now, state: edgeproto.SecurityOK, eol: "2025-05-31"},
		{name: "ubuntu 22.04 supported", os: "linux", platform: "ubuntu", ver: "22.04", at: now, state: edgeproto.SecurityOK},
		// Only after the last day of support, not on it.
		{name: "on the last day", os: "linux", platform: "ubuntu", ver: "20.04", at: day("2025-05-31"), state: edgeproto.SecurityOK},
		{name: "the day after", os: "linux", platform: "ubuntu", ver: "20.04", at: day("2025-06-01"), state: edgeproto.SecurityOK, eol: "2025-05-31"},
		{name: "before the end", os: "linux", platform: "debian", ver: "11", at: day("2026-01-01"), state: edgeproto.SecurityOK},
		// RHEL and its rebuilds share one table under their reported names.
		{name: "redhat", os: "linux", platform: "redhat", ver: "7.9", at: now, state: edgeproto.SecurityOK, eol: "2024-06-30"},
		{name: "oracle", os: "linux", platform: "oracle", ver: "6.10", at: now, state: edgeproto.SecurityOK, eol: "2020-11-30"},
		{name: "ol", os: "linux", platform: "ol", ver: "7", at: now, state: edgeproto.SecurityOK, eol: "2024-06-30"},
		{name: "case of the platform", os: "Linux", platform: "Ubuntu", ver: "18.04", at: now, state: edgeproto.SecurityOK, eol: "2023-05-31"},
		// A system the table does not know is never guessed at.
		{name: "kylin", os: "linux", platform: "kylin", ver: "V10", at: now, state: edgeproto.SecurityOK},
		{name: "rocky", os: "linux", platform: "rocky", ver: "8.9", at: now, state: edgeproto.SecurityOK},
		{name: "unknown version", os: "linux", platform: "centos", ver: "", at: now, state: edgeproto.SecurityOK},
		{name: "windows", os: "windows", platform: "centos", ver: "7", at: now, state: edgeproto.SecurityNotApplicable},
		{name: "no os", platform: "centos", ver: "7", at: now, state: edgeproto.SecurityNotApplicable},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			items, state := rule.Facts(edgeproto.HostFacts{OS: tc.os, Platform: tc.platform, PlatformVersion: tc.ver}, tc.at)
			if state != tc.state {
				t.Fatalf("state %q, want %q", state, tc.state)
			}
			if tc.eol == "" {
				if len(items) != 0 {
					t.Fatalf("items %+v", items)
				}
				return
			}
			if len(items) != 1 {
				t.Fatalf("items %+v", items)
			}
			item := items[0]
			// The platform is reported lower case so one release keeps one fingerprint.
			platform := strings.ToLower(tc.platform)
			if item.Key != "os" || item.Attrs["platform"] != platform || item.Fingerprint != platform+" "+tc.ver || item.Attrs["version"] != tc.ver || item.Attrs["eol"] != tc.eol {
				t.Fatalf("item %+v", item)
			}
			if level, ok := rule.Judged(ChangeFound, item); !ok || level != Medium {
				t.Fatalf("level %q %v", level, ok)
			}
		})
	}
}
