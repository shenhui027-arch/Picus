package incidents

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestSafeLink(t *testing.T) {
	for _, tt := range []struct{ address, want string }{
		{"http://docs.example.com/runbook", "http://docs.example.com/runbook"},
		{" HTTPS://docs.example.com/disk full ", "https://docs.example.com/disk%20full"},
		{"javascript:alert(1)", ""},
		{"data:text/html,hello", ""},
		{"/runbook", ""},
		{"//docs.example.com/runbook", ""},
		{"https:///runbook", ""},
		{"https://user:pass@docs.example.com/runbook", ""},
		{"https://user@docs.example.com/runbook", ""},
	} {
		if got := SafeLink(tt.address); got != tt.want {
			t.Errorf("SafeLink(%q) = %q, want %q", tt.address, got, tt.want)
		}
	}
}

func TestNotesOf(t *testing.T) {
	const (
		first  = "https://docs.example.com/first"
		second = "https://docs.example.com/second"
		third  = "https://docs.example.com/third"
	)
	prefix := strings.Repeat("磁", maxNoteRunes)
	alerts := []Alert{
		{Name: "original", Description: "disks\tfull", RunbookURL: first},
		{Name: "blank", Description: "  \n", RunbookURL: first},
		{Name: "replica", Description: " replica\n is behind ", RunbookURL: second},
		{Name: "duplicate", Description: "replica is    behind", RunbookURL: third},
		{Name: "disk-a", Description: prefix + "a", RunbookURL: "https://docs.example.com/fourth"},
		{Name: "disk-b", Description: prefix + "b"},
		{Name: "cache", Description: "cache misses"},
		{Name: "database", Description: "too many connections"},
		{Name: "overflow", Description: "extra note"},
	}
	notes := NotesOf(alerts, " disks full ")
	want := []AlertNote{
		{Alert: "replica", Description: "replica is behind"},
		{Alert: "disk-a", Description: prefix + "…"},
		{Alert: "disk-b", Description: prefix + "…"},
		{Alert: "cache", Description: "cache misses"},
		{Alert: "database", Description: "too many connections"},
	}
	if notes.Empty() || !slices.Equal(notes.Descriptions, want) || !slices.Equal(notes.Runbooks, []string{first, second, third}) {
		t.Fatalf("notes = %+v", notes)
	}
	if notes := NotesOf([]Alert{{Description: "disks\tfull"}, {Description: "  "}}, "disks full"); !notes.Empty() {
		t.Fatalf("extra notes = %+v", notes)
	}
}

// The detail lists the alerts firing first with their annotations; a runbook that is not http(s)
// never leaves the server, and Runbook takes the first safe one in the same order.
func TestDetailListsAlertAnnotations(t *testing.T) {
	e := newEnv(t, testToken)
	first := firing("DiskFull", "fp1", t0)
	first.Annotations["description"] = "  /data 使用率 95%  "
	first.Annotations["runbook_url"] = "javascript:alert(1)"
	second := firing("DiskFull", "fp2", t0.Add(time.Minute))
	second.Annotations["runbook"] = "https://wiki.example.com/disk"
	e.mustSend(first, second)
	e.mustSend(resolved(second))
	inc := e.only()

	rec := e.do("GET", fmt.Sprintf("/api/v1/incidents/%d", inc.ID), "", e.login("viewer1", "viewer"))
	if rec.Code != http.StatusOK {
		t.Fatalf("detail: %d %s", rec.Code, rec.Body)
	}
	var body struct {
		Alerts []Alert `json:"alerts"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if len(body.Alerts) != 2 || body.Alerts[0].Fingerprint != "fp1" || body.Alerts[0].Status != "firing" ||
		body.Alerts[0].Description != "/data 使用率 95%" || body.Alerts[0].RunbookURL != "" || body.Alerts[0].Summary != "DiskFull 摘要" ||
		body.Alerts[1].Status != "resolved" || body.Alerts[1].RunbookURL != "https://wiki.example.com/disk" || body.Alerts[1].Name != "DiskFull" {
		t.Fatalf("alerts: %+v", body.Alerts)
	}
	if strings.Contains(rec.Body.String(), "javascript:") {
		t.Fatalf("unsafe runbook in the detail: %s", rec.Body)
	}
	if got, err := Runbook(context.Background(), e.pool, inc.ID); err != nil || got != "https://wiki.example.com/disk" {
		t.Fatalf("runbook %q %v", got, err)
	}
}
