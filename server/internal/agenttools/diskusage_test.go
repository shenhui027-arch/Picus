package agenttools

import (
	"encoding/json"
	"io"
	"net/http"
	"testing"

	"picus/internal/auth"
)

func TestDiskUsageReadsBoundedSnapshot(t *testing.T) {
	requests := 0
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests++
		q := r.URL.Query()
		if r.Method != http.MethodGet || r.URL.Path != "/api/v1/devices/disk-usage" ||
			q.Get("host") != "node-1" || q.Get("mountpoint") != "/data" {
			t.Fatalf("unexpected request %s %s", r.Method, r.URL)
		}
		_, _ = io.WriteString(w, `{"device":{"device_id":42,"device_name":"node-1","edge_runtime":"host"},"snapshot":{"mountpoint":"/data","filesystem_type":"ext4","files":[{"path":"/data/large","allocated_bytes":4096}],"scan_limited":true}}`)
	})
	tool := toolNamed(t, Investigation(handler), "get_disk_usage")
	if !tool.ReadOnly {
		t.Fatal("disk usage must be read-only")
	}
	for range 3 {
		res, err := tool.Run(t.Context(), auth.User{Role: "viewer"}, json.RawMessage(`{"host":"node-1","mountpoint":"/data"}`))
		var out struct {
			Limited bool                    `json:"scan_limited"`
			Files   []struct{ Path string } `json:"files"`
			Device  struct {
				ID      int64  `json:"device_id"`
				Runtime string `json:"edge_runtime"`
			} `json:"device"`
		}
		if err != nil || json.Unmarshal([]byte(res.Content), &out) != nil || !out.Limited || len(out.Files) != 1 || out.Files[0].Path != "/data/large" ||
			out.Device.ID != 42 || out.Device.Runtime != "host" {
			t.Fatalf("unexpected snapshot %s, %v", res.Content, err)
		}
	}
	if _, err := tool.Run(t.Context(), auth.User{Role: "viewer"}, json.RawMessage(`{"host":"node-1","mountpoint":"/data"}`)); err == nil || requests != 3 {
		t.Fatalf("scan allowance lost: requests=%d, err=%v", requests, err)
	}
}
