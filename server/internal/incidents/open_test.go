package incidents

import (
	"context"
	"testing"

	"github.com/jackc/pgx/v5"

	"picus/internal/auth"
)

func TestOpenCreatesOnceAndMergesIntoOpenIncident(t *testing.T) {
	e := newEnv(t, testToken)
	ctx := context.Background()
	open := func(text string) Incident {
		t.Helper()
		var inc Incident
		err := pgx.BeginFunc(ctx, e.pool, func(tx pgx.Tx) (err error) {
			inc, err = e.service.Open(ctx, tx, NewIncident{
				GroupKey: "inspection:1:3:disk", Title: "巡检发现：web-01 磁盘异常", Description: "/ 93.0%", Severity: "P2",
				Labels: map[string]string{"source": "inspection"}, TimelineCode: "opened_by_test", TimelineParams: map[string]any{"n": text},
			})
			return err
		})
		if err != nil {
			t.Fatal(err)
		}
		return inc
	}

	first := open("第一次")
	if first.Status != StatusFiring || first.Severity != "P2" || first.Labels["source"] != "inspection" {
		t.Fatalf("created incident = %+v", first)
	}
	if kinds := e.changes.kinds(); len(kinds) != 1 || kinds[0] != ChangeCreated {
		t.Fatalf("hooks = %v, want one created", kinds)
	}
	if opened := e.changes.of(ChangeCycleOpened); len(opened) != 1 || opened[0].Cycle.TriggerCount != 1 {
		t.Fatalf("cycle opened = %+v, want one", opened)
	}

	second := open("第二次")
	if second.ID != first.ID {
		t.Fatalf("same group key opened incident %d, want %d", second.ID, first.ID)
	}
	if got := len(e.changes.kinds()) + len(e.changes.of(ChangeCycleOpened)); got != 2 {
		t.Fatalf("merging into an open incident ran the hooks again: %d changes", got)
	}
	timeline := e.timeline(first.ID)
	if len(timeline) != 2 || timeline[0].Code != "opened_by_test" || timeline[0].Params["n"] != "第二次" || timeline[1].Params["n"] != "第一次" || timeline[0].Kind != "system" {
		t.Fatalf("timeline = %+v", timeline)
	}

	// A closed incident is over: the same key opens a new one.
	if err := e.service.act(ctx, first.ID, "close", auth.User{Username: "admin", Role: "admin"}, "", false, false); err != nil {
		t.Fatal(err)
	}
	if third := open("第三次"); third.ID == first.ID {
		t.Fatal("a closed incident was reused")
	}
}
