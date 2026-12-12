package agenttools

import (
	"encoding/json"
	"strings"
	"testing"
)

// No record is one sentence, and it says whether the window was watched: "no restart" only then.
func TestGetRestartsConcludesQuietOrBlind(t *testing.T) {
	devices := ok(`{"items": [{"id": 3, "name": "web-01", "status": "online", "facts": {"hostname": "web-01"}}]}`)
	for _, c := range []struct {
		coverage, want string
	}{
		{`{"state": "observed", "missing": []}`, "确认没有重启"},
		{`{"state": "partial", "forms": [{"form": "process"}], "missing": [{"host": "device:3", "form": "process", "reason": "gap:read_failed"}]}`, "部分时段采集失败"},
		{`{"state": "partial", "forms": [{"form": "pod"}], "missing": [{"host": "kube:4", "form": "pod", "reason": "gap:list_truncated"}]}`, "部分时段 Pod 列表不完整"},
		{`{"state": "unobservable", "missing": [{"host": "device:3", "host_name": "web-01", "form": "systemd", "reason": "journal_denied"}]}`, "无法完整观察"},
	} {
		f := newFake(map[string]reply{
			"GET /api/v1/devices":  devices,
			"GET /api/v1/restarts": ok(`{"items": [], "total": 0, "coverage": ` + c.coverage + `}`),
		})
		res, err := run(t, f, nil, "get_restarts", `{"host": "WEB-01"}`)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(res.Conclusion, c.want) {
			t.Errorf("coverage %s: conclusion %q, want it to say %q", c.coverage, res.Conclusion, c.want)
		}
		var out struct {
			Coverage map[string]json.RawMessage `json:"coverage"`
		}
		if err := json.Unmarshal([]byte(res.Content), &out); err != nil || len(out.Coverage) != 2 ||
			out.Coverage["state"] == nil || out.Coverage["missing"] == nil {
			t.Fatalf("unexpected tool coverage: %s (%v)", res.Content, err)
		}
		for _, call := range f.all() {
			if call.path == "/api/v1/restarts" && call.query.Get("device_id") != "3" {
				t.Errorf("asked for %v, want device 3", call.query)
			}
		}
	}
}
