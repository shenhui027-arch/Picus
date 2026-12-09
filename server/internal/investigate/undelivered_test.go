package investigate

import (
	"slices"
	"strings"
	"testing"
	"time"

	"picus/internal/incidents"
)

// A member the first message only counted never reached the model: the report must not record it as
// seen, and the console counts it as not delivered rather than as having joined late (#732).
func TestUnlistedMemberIsNotSeenUntilShown(t *testing.T) {
	anchor := time.Date(2026, 12, 9, 10, 0, 0, 0, time.UTC)
	g := &incidents.Group{ID: 1, PrimaryID: 1}
	for i := int64(1); i <= maxListedMembers+1; i++ {
		started := anchor.Add(time.Duration(i) * time.Minute)
		g.Members = append(g.Members, incidents.GroupMember{
			Incident: incidents.Incident{ID: i, StartedAt: started, Status: incidents.StatusResolved},
			JoinedAt: started,
		})
	}
	g.MemberCount = len(g.Members)
	d := incidentDetail{Incident: incidents.Incident{ID: 2}, Group: g}

	message := groupMessage(d, time.UTC)
	listed := listedMembers(g, 2)
	var omitted int64
	for _, gm := range g.Members {
		if !slices.ContainsFunc(listed, func(l incidents.GroupMember) bool { return l.ID == gm.ID }) {
			omitted = gm.ID
		}
	}
	if omitted == 0 || !strings.Contains(message, "另有 1 个事件未列出") {
		t.Fatalf("expected one member left out of the first message: omitted=%d\n%s", omitted, message)
	}

	seen, episodes := seenMembers(d, nil, nil, nil, nil)
	if slices.Contains(seen, omitted) {
		t.Fatalf("the omitted member #%d was recorded as seen: %v", omitted, seen)
	}
	if _, ok := episodes[omitted]; ok {
		t.Fatalf("the omitted member's episode was recorded: %v", episodes[omitted])
	}
	if len(seen) != maxListedMembers {
		t.Fatalf("seen %d members, want the %d listed", len(seen), maxListedMembers)
	}

	started := anchor.Add(time.Hour)
	report := Report{Status: StatusAwaitingReview, StartedAt: &started, ReasonParams: map[string]any{paramSeen: toAny(seen)}}
	gm := *member(g, omitted)
	if saw, recurred := lookedEpisode(report, gm); saw || recurred {
		t.Fatalf("the omitted member counts as looked at: saw=%v recurred=%v", saw, recurred)
	}
	if !inGroupAtStart(report, gm) {
		t.Fatal("the omitted member was in the group when the run started: not delivered, not late")
	}
	late := gm
	late.JoinedAt = started.Add(time.Minute)
	if inGroupAtStart(report, late) {
		t.Fatal("a member joining after the start is late")
	}

	// Once concurrent_alerts shows it, the member and its episode reached the model.
	om := member(g, omitted)
	run := &concurrentRun{views: []digestedView{{InGroup: []alertView{{ID: omitted, StartedAt: om.StartedAt.Format(time.RFC3339)}}}}}
	seen, episodes = seenMembers(d, nil, run, nil, nil)
	if !slices.Contains(seen, omitted) || !episodes[omitted].Equal(om.StartedAt) {
		t.Fatalf("a member the tool showed is seen with its episode: seen=%v episode=%v", seen, episodes[omitted])
	}
}

func toAny(ids []int64) []any {
	out := make([]any, len(ids))
	for i, id := range ids {
		out[i] = float64(id)
	}
	return out
}
