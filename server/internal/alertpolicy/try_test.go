package alertpolicy

import (
	"encoding/json"
	"testing"
	"time"
)

// A try routes labels through the tree and says which time window holds them back; the windows'
// try lists when they open in the coming days.
func TestTryRoutesAndWindows(t *testing.T) {
	sunday := time.Date(2026, 11, 22, 2, 30, 0, 0, time.FixedZone("CST", 8*3600))
	raw, err := tryPolicies("", json.RawMessage(`{"labels":{"alertname":"X"},"at":"`+sunday.Format(time.RFC3339)+`"}`))
	if err != nil {
		t.Fatal(err)
	}
	hits := raw.(map[string]any)["hits"].([]map[string]any)
	if len(hits) != 1 || hits[0]["name"] != "default" || hits[0]["muted"] != false {
		t.Fatalf("hits = %v", hits)
	}
	muted, by := ActiveIntervals().Mutes(Hit{MuteTimeIntervals: []string{"sunday-maintenance"}}, sunday)
	if !muted || by != "sunday-maintenance" {
		t.Fatalf("mute window: %v %q", muted, by)
	}
	if muted, by := ActiveIntervals().Mutes(Hit{ActiveTimeIntervals: []string{"sunday-maintenance"}}, sunday.Add(3*time.Hour)); !muted || by != "" {
		t.Fatalf("outside the active window: %v %q", muted, by)
	}

	raw, err = tryIntervals("", json.RawMessage(`{"at":"2026-11-20T00:00:00+08:00","days":7}`))
	if err != nil {
		t.Fatal(err)
	}
	interval := raw.(map[string]any)["intervals"].([]map[string]any)[0]
	upcoming := interval["upcoming"].([]map[string]time.Time)
	if len(upcoming) != 1 || !upcoming[0]["start"].Equal(time.Date(2026, 11, 22, 2, 0, 0, 0, time.FixedZone("", 8*3600))) ||
		upcoming[0]["end"].Sub(upcoming[0]["start"]) != 2*time.Hour {
		t.Fatalf("upcoming = %v", upcoming)
	}
}
