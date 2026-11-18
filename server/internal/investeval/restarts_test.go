package investeval

import (
	"context"
	"encoding/json"
	"slices"
	"testing"
	"time"

	"picus/internal/agent"
	"picus/internal/agenttools"
	"picus/internal/auth"
	"picus/internal/edgeproto"
	"picus/internal/restarts"
)

func TestSimulatedGetRestarts(t *testing.T) {
	for _, tc := range []struct {
		ref     string
		wantOOM bool
	}{
		{"c07/5", true},
		{"c01/6", false},
	} {
		t.Run(tc.ref, func(t *testing.T) {
			class, seed, err := ParseSimRef(tc.ref)
			if err != nil {
				t.Fatal(err)
			}
			query := func() string {
				s, sim, err := Simulate(class, seed, SimEnd)
				if err != nil {
					t.Fatal(err)
				}
				env := simEnvironment(s, sim, func() time.Time { return s.Now }, agenttools.Verdicts{})
				defer env.close()
				index := slices.IndexFunc(env.tools, func(tool agent.Tool) bool { return tool.Name == "get_restarts" })
				if index < 0 {
					t.Fatal("get_restarts tool is missing")
				}
				res, err := env.tools[index].Run(context.Background(), auth.User{Username: "eval", Role: "viewer"}, json.RawMessage("{}"))
				if err != nil {
					t.Fatal(err)
				}
				var got struct {
					Items    []restarts.Record `json:"items"`
					Total    int               `json:"total"`
					Coverage restarts.Coverage `json:"coverage"`
				}
				if err := json.Unmarshal([]byte(res.Content), &got); err != nil {
					t.Fatal(err)
				}
				if got.Items == nil || got.Total != len(got.Items) || (len(got.Items) > 0) != tc.wantOOM {
					t.Fatalf("unexpected restart history: %s", res.Content)
				}
				for _, item := range got.Items {
					if item.Reason != edgeproto.ReasonOOMKill || item.Attrs["service"] != sim.RootObject {
						t.Fatalf("restart = %+v, want OOM for %s", item, sim.RootObject)
					}
				}
				if got.Coverage.State != restarts.CoveragePartial || len(got.Coverage.Missing) != 1 {
					t.Fatalf("unexpected coverage: %s", res.Content)
				}
				gap := got.Coverage.Missing[0]
				if gap.Reason != "not_observed_yet" || gap.To == nil || !gap.To.Equal(sim.Start) {
					t.Fatalf("unexpected gap before %s: %+v", sim.Start, gap)
				}
				return res.Content
			}
			if first, second := query(), query(); first != second {
				t.Fatalf("restart history changed after rebuilding:\n%s\n%s", first, second)
			}
		})
	}
}
