package skills

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

func TestTransportCheckScript(t *testing.T) {
	sh, err := exec.LookPath("sh")
	if err != nil {
		t.Skip("sh is unavailable")
	}
	script, err := filepath.Abs(filepath.Join(shippedDir, "service-latency", "scripts", "transport_check.sh"))
	if err != nil {
		t.Fatal(err)
	}
	controls := []string{
		"0 0 192.0.2.1:41001 192.0.2.21:443\n cubic rtt:1/0.1\n",
		"0 0 192.0.2.1:41002 192.0.2.22:8080\n cubic rtt:2/0.1\n",
		"0 0 192.0.2.1:41003 192.0.2.23:6379\n cubic rtt:3/0.1\n",
	}
	for _, tc := range []struct {
		name, rtt, minInfo, status, basis string
		controls                          int
		minDelta                          float64
		elevated                          bool
	}{
		{"fixed high RTT", "75", " minrtt:75", "no_link_baseline", "", 3, 0, false},
		{"same connection increase", "105", " minrtt:75", "ok", "min_rtt", 2, 30, true},
		{"same connection below threshold", "77", " minrtt:75", "ok", "min_rtt", 3, 2, false},
		{"new connection without history", "300", " minrtt:299.7", "no_link_baseline", "", 3, 0.3, false},
		{"kernel has no min RTT", "300", "", "no_link_baseline", "", 3, 0, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			// Other peers on port 3306 and the server side of 3306 are excluded from controls.
			output := "Recv-Q Send-Q Local Address:Port Peer Address:Port\n" +
				"0 0 192.0.2.1:42001 [::ffff:192.0.2.10]:3306\n cubic rtt:" + tc.rtt + "/0.1" + tc.minInfo + "\n" +
				"0 0 192.0.2.1:42002 192.0.2.11:3306\n cubic rtt:450/0.1 minrtt:450\n" +
				"0 0 192.0.2.1:3306 192.0.2.12:42003\n cubic rtt:450/0.1 minrtt:450\n" +
				strings.Join(controls[:tc.controls], "")
			for name, content := range map[string]string{
				"ss":        "#!/bin/sh\n[ \"$*\" = '-tin state established' ] || exit 1\nprintf . >> calls\ncat ss-output\n",
				"sleep":     "#!/bin/sh\nexit 0\n",
				"ss-output": output,
			} {
				if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o700); err != nil {
					t.Fatal(err)
				}
			}
			cmd := exec.CommandContext(t.Context(), sh, "-c", `cd "$1" || exit; PATH="$PWD:$PATH"; export PATH; shift; exec sh "$@"`,
				"transport-test", filepath.ToSlash(dir), filepath.ToSlash(script), "3306", "client", "--remote-ip", "192.0.2.10")
			data, err := cmd.CombinedOutput()
			if err != nil {
				t.Fatalf("transport_check: %v\n%s", err, data)
			}
			var got struct {
				Status       string   `json:"status"`
				Matched      int      `json:"matched"`
				RTT          float64  `json:"rtt_ms"`
				MinDelta     *float64 `json:"rtt_minus_min_ms"`
				HostBaseline *float64 `json:"host_baseline_rtt_ms"`
				HostDelta    *float64 `json:"rtt_minus_host_ms"`
				Elevated     *bool    `json:"elevated"`
				Basis        string   `json:"basis"`
			}
			if err := json.Unmarshal(data, &got); err != nil {
				t.Fatalf("invalid JSON: %v\n%s", err, data)
			}
			rtt, _ := strconv.ParseFloat(tc.rtt, 64)
			if got.Status != tc.status || got.Matched != 1 || got.RTT != rtt || got.Basis != tc.basis ||
				(tc.status == "no_link_baseline" && got.Elevated != nil) ||
				(tc.status == "ok" && (got.Elevated == nil || *got.Elevated != tc.elevated)) {
				t.Fatalf("unexpected verdict: %s", data)
			}
			if tc.controls == 3 && (got.HostBaseline == nil || *got.HostBaseline != 2 || got.HostDelta == nil || *got.HostDelta != rtt-2) {
				t.Fatalf("wrong host comparison: %s", data)
			}
			if tc.minInfo != "" && (got.MinDelta == nil || *got.MinDelta != tc.minDelta) {
				t.Fatalf("wrong same-connection increase: %s", data)
			}
			if tc.controls < 3 && (got.HostBaseline != nil || got.HostDelta != nil) {
				t.Fatalf("insufficient host comparisons must stay unavailable: %s", data)
			}
			calls, err := os.ReadFile(filepath.Join(dir, "calls"))
			if err != nil || string(calls) != "..." {
				t.Fatalf("want one ss read per sample, got %q (%v)", calls, err)
			}
		})
	}
}
