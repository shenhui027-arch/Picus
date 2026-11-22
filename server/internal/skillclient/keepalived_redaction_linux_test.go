package skillclient

import (
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestKeepalivedConfigRedaction(t *testing.T) {
	config, err := os.ReadFile("testdata/keepalived.conf")
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(string(config), "\n")
	redacted := strings.Join(maskKeepalivedConfig(lines), "\n")
	for _, value := range []string{"config-secret", "command-secret", "state-secret", "mail.example.org", "private@example.org"} {
		if strings.Contains(redacted, value) {
			t.Errorf("leaked %q", value)
		}
	}
	for _, value := range []string{"auth_pass ***", "script health.sh", "notify_master promote.sh"} {
		if !strings.Contains(redacted, value) {
			t.Errorf("missing %q", value)
		}
	}
	instances, vips := parseKeepalivedVIPs(lines, map[netip.Addr][]string{netip.MustParseAddr("192.0.2.51"): {"eth0"}})
	if len(instances) != 1 || len(vips) != 1 || instances[0]["state"] != "MASTER" ||
		vips[0]["present"] != true || vips[0]["dev"] != "eth0" || vips[0]["label"] != "eth0:vip" || vips[0]["scope"] != "global" {
		t.Errorf("instances=%+v vips=%+v", instances, vips)
	}
}

func TestKeepalivedLogFilters(t *testing.T) {
	process := keepalivedProcess{proc: t.TempDir(), trusted: true}
	if err := os.Mkdir(filepath.Join(process.proc, "fd"), 0o700); err != nil {
		t.Fatal(err)
	}
	const date = "Sun Nov 22 20:22:21 2026: "
	state := []string{
		"(X) Entering MASTER STATE",
		"(X) Transition to BACKUP",
		"(X) Received higher prio advert",
		"(X) Received advert with higher priority",
		"(X) lower prio advert",
		"(X) Received packet",
		"(X) removing VIPs.",
		"(X) Sending gratuitous ARP",
		"(X) FAULT",
	}
	log := []string{date + "Starting Keepalived v2.2.8", date + "(X) debug details"}
	for _, message := range state {
		log = append(log, date+message)
	}
	log = append(log, date+"(X) warning token=fixture-secret")
	if err := os.WriteFile(filepath.Join(process.proc, "fd", "1"), []byte(strings.Join(log, "\n")+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		filter string
		want   []string
	}{
		{"all", log},
		{"state", log[2 : 2+len(state)]},
		{"errors", []string{date + "(X) FAULT", date + "(X) warning token=***"}},
	} {
		t.Run(tc.filter, func(t *testing.T) {
			rows, cut, err := keepalivedLogs(t.Context(), []keepalivedProcess{process}, 50, tc.filter)
			if err != nil || cut || len(rows) != len(tc.want) {
				t.Fatalf("rows=%d cut=%v err=%v, want %d rows", len(rows), cut, err, len(tc.want))
			}
			for i, want := range tc.want {
				if rows[i] != strings.ReplaceAll(want, "fixture-secret", "***") {
					t.Errorf("row %d of %s did not match expected output", i, tc.filter)
				}
			}
		})
	}

	for _, tc := range []struct {
		line string
		want bool
	}{
		{"Keepalived_vrrp[586]: VRRP_Instance(X) Entering MASTER STATE", true},
		{"kernel: VRRP received advert", true},
		{"(X) removing VIPs.", true},
		{"(another-service) received packet", false},
		{"service: warning: invalid packet", false},
	} {
		if got := keepalivedLogMatch(tc.line, "state", true, []string{"(X)"}); got != tc.want {
			t.Errorf("shared log classified %q as %v, want %v", tc.line, got, tc.want)
		}
	}
}
