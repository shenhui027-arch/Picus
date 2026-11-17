package agenttools

import (
	"testing"
	"time"
)

// A report's rejections (its review's and people's feedback) come out as one, the latest, with the
// best score; a report that was also confirmed has its rejection after the confirmation.
func TestOneRejectionPerReport(t *testing.T) {
	t0 := time.Date(2026, 11, 1, 8, 0, 0, 0, time.UTC)
	cases := []similarCase{
		{Kind: "rejected", ReportID: 7, Lesson: "older", score: 30, at: t0},
		{Kind: "postmortem", score: 25},
		{Kind: "rejected", ReportID: 7, Lesson: "newer", score: 12, at: t0.Add(time.Hour)},
		{Kind: "rejected", ReportID: 9, Lesson: "only", score: 40, at: t0},
		{Kind: "confirmed", ReportID: 9, score: 20},
		{Kind: "rejected", Lesson: "no report", score: 5},
	}
	out := oneRejectionPerReport(cases)
	if len(out) != 5 {
		t.Fatalf("got %d cases: %+v", len(out), out)
	}
	if c := out[0]; c.ReportID != 7 || c.Lesson != "newer" || c.score != 30 {
		t.Fatalf("report 7: %+v", c)
	}
	var rejected9, confirmed9 similarCase
	for _, c := range out {
		if c.ReportID == 9 && c.Kind == "rejected" {
			rejected9 = c
		}
		if c.ReportID == 9 && c.Kind == "confirmed" {
			confirmed9 = c
		}
	}
	if rejected9.score >= confirmed9.score {
		t.Fatalf("the rejection of a confirmed report is not after it: %d >= %d", rejected9.score, confirmed9.score)
	}
}
