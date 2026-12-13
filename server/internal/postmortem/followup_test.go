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
	episodeID := int64(10)
	current := Postmortem{Status: StatusConfirmed, EpisodeID: &episodeID, ActionItems: []ActionItem{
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
	seen := observeActions(items, []episode{{StartedAt: completed}, {StartedAt: now}, {StartedAt: now.Add(time.Hour)}}, 2, true, now)
	if o := seen[items[0].ID]; len(seen) != 1 || o.Count != 1 || o.Finished || o.LatestAt == nil || !o.LatestAt.Equal(now) {
		t.Fatalf("observation: %+v", seen)
	}
	items[0].Effect = "inconclusive"
	if err := prepareActions(t.Context(), nil, current, slices.Clone(items), user, now); err == nil {
		t.Fatal("accepted a review without explanation")
	}
	items[0].EffectNote = "  waiting for peak load  "
	unassigned := current
	unassigned.EpisodeID = nil
	if err := prepareActions(t.Context(), nil, unassigned, slices.Clone(items), user, now); err == nil {
		t.Fatal("accepted review without an episode")
	}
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
	items[0].ReviewHistory = []ActionReview{{ReviewedBy: "forged"}}
	save(items)
	if h := items[0].ReviewHistory; len(h) != 1 || h[0].ReviewedBy != "ops" || h[0].EffectNote != "waiting for peak load" ||
		h[0].Evidence != "" || h[0].ReviewedAt == nil || !h[0].ReviewedAt.Equal(reviewed) {
		t.Fatalf("archived review: %+v", h)
	}
	if items[0].Effect != "" || items[0].ReviewedAt != nil || items[0].EffectNote != "" || !items[0].CompletedAt.Equal(completed) {
		t.Fatalf("changed evidence kept old assessment: %+v", items)
	}
	items[0].Effect, items[0].EffectNote = "effective", "checked again"
	save(items)
	items[0].Status = "open"
	save(items)
	if h := items[0].ReviewHistory; len(h) != 2 || h[1].Effect != "effective" || h[1].Evidence != "Revised evidence" {
		t.Fatalf("reopened history: %+v", h)
	}
	if err := prepareActions(t.Context(), nil, current, slices.Clone(items[1:]), user, now); err == nil {
		t.Fatal("discarded review history by deleting a reopened item")
	}
	if items[0].Effect != "" || items[0].EffectNote != "" || items[0].ReviewedAt != nil || items[0].ReviewedBy != "" || items[0].CompletedAt != nil {
		t.Fatalf("reopened: %+v", items)
	}
	items[0].Status = "done"
	save(items)
	if items[0].CompletedAt == nil || !items[0].CompletedAt.After(reviewed) {
		t.Fatalf("second completion: %+v", items)
	}
	items[0].Effect, items[0].EffectNote = "effective", "checked after reopening"
	save(items)
	items[0].EffectNote = "corrected review"
	save(items)
	items[0].Effect, items[0].EffectNote = "", ""
	save(items)
	save(items)
	if h := items[0].ReviewHistory; len(h) != 4 || h[2].EffectNote != "checked after reopening" || h[3].EffectNote != "corrected review" {
		t.Fatalf("replaced and withdrawn reviews: %+v", h)
	}
}

func TestReviewDeadlineAndRecurrences(t *testing.T) {
	zone := time.FixedZone("site", 8*3600)
	midnight := time.Date(2026, 12, 13, 0, 0, 0, 0, zone)
	end := midnight.Add(-time.Minute)
	completed := end.Add(-7 * 24 * time.Hour)
	items := []ActionItem{
		{ID: "pending", Status: "done", CompletedAt: &completed},
		{ID: "reviewed", Status: "done", CompletedAt: &completed, Effect: "inconclusive"},
		{ID: "missing", Status: "done"},
	}
	later := []episode{{ID: 1, StartedAt: completed}, {ID: 2, StartedAt: end.Add(time.Second)}}
	for i := 0; i < 6; i++ {
		later = append(later, episode{ID: int64(i + 3), StartedAt: end.Add(-time.Duration(i) * time.Minute)})
	}
	due := observeActions(items, later, 2, true, end)
	o := due["pending"]
	if len(due) != 2 || !o.ReviewDue || o.ReviewOverdue || due["reviewed"].ReviewDue || o.Count != 6 ||
		len(o.Recurrences) != 5 || o.Recurrences[0].EpisodeID != 3 || o.Recurrences[0].EpisodeNumber != 4 {
		t.Fatalf("due: %+v", due)
	}
	if !observeActions(items, later, 2, true, midnight)["pending"].ReviewOverdue ||
		observeActions(items, later, 2, false, midnight)["pending"].ReviewDue {
		t.Fatal("wrong review status at site midnight or in a draft")
	}
}
