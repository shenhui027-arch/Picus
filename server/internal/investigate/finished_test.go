package investigate

import (
	"context"
	"encoding/json"
	"slices"
	"testing"

	"github.com/jackc/pgx/v5"
)

func TestWaivedChecks(t *testing.T) {
	problems := []draftProblem{
		{Code: "ruled_out_uncited", Params: map[string]any{"top": "C1", "top_object": "192.168.10.100"}},
		{Code: "earlier_top_root_cause"},
	}
	memory := []Gap{
		{Code: "tools_missing", Params: map[string]any{"problems": problems}},
		{Code: "check_waived", Params: map[string]any{"problems": problems}},
	}
	raw, err := json.Marshal(memory)
	if err != nil {
		t.Fatal(err)
	}
	var stored []Gap
	if err := json.Unmarshal(raw, &stored); err != nil {
		t.Fatal(err)
	}
	want := []WaivedCheck{
		{Code: "ruled_out_uncited", TopObject: "192.168.10.100"},
		{Code: "earlier_top_root_cause"},
	}
	for _, tc := range []struct {
		name string
		gaps []Gap
	}{{"memory", memory}, {"stored", stored}} {
		t.Run(tc.name, func(t *testing.T) {
			if got := WaivedChecks(tc.gaps); !slices.Equal(got, want) {
				t.Fatalf("waived checks = %+v, want %+v", got, want)
			}
		})
	}
}

func TestConcludedCarriesSystemGaps(t *testing.T) {
	setup(t, nil)
	report := seedReport(t, StatusAwaitingReview)
	ctx := context.Background()
	tx, err := testPool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)
	const gaps = `[{"code":"tools_missing"},{"code":"check_waived","params":{"problems":[{"code":"ruled_out_uncited","params":{"top":"C1","top_object":"192.168.10.100"}}]}}]`
	if _, err := tx.Exec(ctx, `UPDATE investigation_reports SET system_gaps = $2 WHERE id = $1`, report.ID, gaps); err != nil {
		t.Fatal(err)
	}
	var got []Concluded
	var module Module
	module.OnConcluded(func(_ context.Context, _ pgx.Tx, c Concluded) error {
		got = append(got, c)
		return nil
	})
	if err := module.concluded(ctx, tx, report.ID); err != nil {
		t.Fatal(err)
	}
	want := []WaivedCheck{{Code: "ruled_out_uncited", TopObject: "192.168.10.100"}}
	if len(got) != 1 || got[0].ReportID != report.ID || len(got[0].SystemGaps) != 2 ||
		got[0].SystemGaps[0].Code != "tools_missing" || !slices.Equal(WaivedChecks(got[0].SystemGaps), want) {
		t.Fatalf("concluded hooks got %+v", got)
	}
}
