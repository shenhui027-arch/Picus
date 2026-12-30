package devices_test

import (
	"encoding/json"
	"net/http"
	"testing"

	"picus/internal/devices"
)

func TestInspectionTargetPickerUsesIDCursorAndLiteralSearch(t *testing.T) {
	e := setup(t, "")
	mustExec(t, e.pool, `INSERT INTO devices (id, name, last_seen_at) OVERRIDING SYSTEM VALUE VALUES
		(3, 'same', NULL), (8, 'same', now()), (27, 'tail%_Host', NULL)`)
	const path = "/api/v1/devices/inspection-targets"
	page := func(query string) ([]devices.InspectionTarget, *int64) {
		t.Helper()
		status, data := e.do("GET", path+query, e.viewerCookie, nil)
		var result struct {
			Items []devices.InspectionTarget `json:"items"`
			Next  *int64                     `json:"next_after"`
		}
		if status != http.StatusOK || json.Unmarshal(data, &result) != nil || result.Items == nil {
			t.Fatalf("%s: %d %s", query, status, data)
		}
		return result.Items, result.Next
	}
	items, next := page("?after=0&limit=2")
	if len(items) != 2 || items[0].ID != 3 || items[0].Status != "offline" ||
		items[1].ID != 8 || items[1].Status != "online" || next == nil || *next != 8 {
		t.Fatalf("first page: %+v next=%v", items, next)
	}
	mustExec(t, e.pool, `UPDATE devices SET name = 'aaa' WHERE id = 27`)
	items, next = page("?limit=2&after=8")
	if len(items) != 1 || items[0].ID != 27 || items[0].Name != "aaa" || next != nil {
		t.Fatalf("renamed tail: %+v next=%v", items, next)
	}
	for _, query := range []string{"?q=27", "?q=%20AA%20"} {
		items, next = page(query)
		if len(items) != 1 || items[0].ID != 27 || next != nil {
			t.Fatalf("%s: %+v next=%v", query, items, next)
		}
	}
	if items, next = page("?q=%25_"); len(items) != 0 || next != nil {
		t.Fatalf("wildcard search returned %+v next=%v", items, next)
	}
	for _, query := range []string{"?after=-1", "?after=abc", "?limit=0", "?limit=501"} {
		if status, _ := e.do("GET", path+query, e.viewerCookie, nil); status != http.StatusBadRequest {
			t.Fatalf("%s: status=%d", query, status)
		}
	}
}
