package postmortem

import (
	"slices"
	"testing"
	"time"

	"picus/internal/auth"
)

func TestFollowUpLifecycle(t *testing.T) {
	now := time.Date(2026, 12, 12, 12, 0, 0, 0, time.UTC)
	user := auth.User{Username: "ops"}
	current := Postmortem{Status: StatusConfirmed, ActionItems: []ActionItem{
		{Text: "Legacy", Status: "done"},
		{Text: "New check", Status: "open", OwnerKind: "team", Owner: "Ops"},
	}}
	save := func(items []ActionItem) {
		t.Helper()
		if err := prepareActions(t.Context(), nil, current, items, user, now); err != nil {
			t.Fatal(err)
		}
		current.ActionItems = slices.Clone(items)
		now = now.Add(time.Hour)
	}
	items := slices.Clone(current.ActionItems)
	identifyLegacy(items)
	items[0], items[1] = items[1], items[0]
	items[0].Status = "done"
	forged := now.Add(-24 * time.Hour)
	items[0].CompletedAt = &forged
	items[0].ReviewedAt, items[0].ReviewedBy = &forged, "someone"
	completed := now
	save(items)
	if items[1].CompletedAt != nil || items[0].CompletedAt == nil || !items[0].CompletedAt.Equal(completed) ||
		items[0].ReviewedAt != nil || items[0].ReviewedBy != "" || items[0].ID == "" || items[0].ID == items[1].ID {
		t.Fatalf("completion after reorder: %+v", items)
	}
	seen := observeActions(items, []episode{{StartedAt: completed}, {StartedAt: now}, {StartedAt: now.Add(time.Hour)}}, now)
	if o := seen[items[0].ID]; len(seen) != 1 || o.Count != 1 || o.Finished || o.LatestAt == nil || !o.LatestAt.Equal(now) {
		t.Fatalf("observation: %+v", seen)
	}
	items[0].Effect = "inconclusive"
	if err := prepareActions(t.Context(), nil, current, slices.Clone(items), user, now); err == nil {
		t.Fatal("accepted a review without explanation")
	}
	items[0].EffectNote = "  waiting for peak load  "
	reviewed := now
	save(items)
	user.Username = "other"
	save(items)
	if items[0].ReviewedBy != "ops" || items[0].ReviewedAt == nil || !items[0].ReviewedAt.Equal(reviewed) ||
		items[0].EffectNote != "waiting for peak load" || !items[0].CompletedAt.Equal(completed) {
		t.Fatalf("review after unrelated save: %+v", items)
	}
	duplicate := []ActionItem{items[0], items[0]}
	if err := prepareActions(t.Context(), nil, current, duplicate, user, now); err == nil {
		t.Fatal("accepted duplicate action identity")
	}
	items[0].Evidence = "Revised evidence"
	save(items)
	if items[0].Effect != "" || items[0].ReviewedAt != nil || items[0].EffectNote != "" || !items[0].CompletedAt.Equal(completed) {
		t.Fatalf("changed evidence kept old assessment: %+v", items)
	}
	items[0].Effect, items[0].EffectNote = "effective", "checked again"
	save(items)
	items[0].Status = "open"
	save(items)
	if items[0].Effect != "" || items[0].EffectNote != "" || items[0].ReviewedAt != nil || items[0].ReviewedBy != "" || items[0].CompletedAt != nil {
		t.Fatalf("reopened: %+v", items)
	}
	items[0].Status = "done"
	save(items)
	if items[0].CompletedAt == nil || !items[0].CompletedAt.After(reviewed) {
		t.Fatalf("second completion: %+v", items)
	}
}
