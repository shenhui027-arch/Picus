package workflows

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestParseCronAndNext(t *testing.T) {
	locSH, err := time.LoadLocation("Asia/Shanghai")
	if err != nil {
		t.Fatal(err)
	}
	t.Run("every 15 minutes", func(t *testing.T) {
		sched, err := ParseCron("*/15 * * * *")
		if err != nil {
			t.Fatalf("ParseCron: %v", err)
		}
		base := time.Date(2026, 6, 1, 10, 7, 30, 0, time.UTC)
		runs, err := sched.NextN(base, time.UTC, 4)
		if err != nil {
			t.Fatalf("NextN: %v", err)
		}
		want := []string{
			"2026-06-01T10:15:00Z",
			"2026-06-01T10:30:00Z",
			"2026-06-01T10:45:00Z",
			"2026-06-01T11:00:00Z",
		}
		for i, w := range want {
			if got := runs[i].Format(time.RFC3339); got != w {
				t.Errorf("run[%d] = %s, want %s", i, got, w)
			}
		}
	})

	t.Run("weekday 09:30 in Asia/Shanghai", func(t *testing.T) {
		sched, err := ParseCron("30 9 * * 1-5")
		if err != nil {
			t.Fatalf("ParseCron: %v", err)
		}
		// 2026-06-05 is Friday; after 09:30 -> next is Monday 2026-06-08 09:30+08:00.
		base := time.Date(2026, 6, 5, 9, 30, 0, 0, locSH)
		next, err := sched.Next(base, locSH)
		if err != nil {
			t.Fatalf("Next: %v", err)
		}
		if want := "2026-06-08T09:30:00+08:00"; next.Format(time.RFC3339) != want {
			t.Fatalf("got %s, want %s", next.Format(time.RFC3339), want)
		}
	})

	t.Run("dow 0 and 7 both mean Sunday, 5-7 means Fri-Sun", func(t *testing.T) {
		s0, err := ParseCron("0 8 * * 0")
		if err != nil {
			t.Fatal(err)
		}
		s7, err := ParseCron("0 8 * * 7")
		if err != nil {
			t.Fatal(err)
		}
		base := time.Date(2026, 6, 6, 12, 0, 0, 0, time.UTC) // Saturday
		n0, err := s0.Next(base, time.UTC)
		if err != nil {
			t.Fatal(err)
		}
		n7, err := s7.Next(base, time.UTC)
		if err != nil {
			t.Fatal(err)
		}
		if !n0.Equal(n7) || n0.Weekday() != time.Sunday {
			t.Fatalf("dow 0=%s dow 7=%s", n0, n7)
		}
		sRange, err := ParseCron("0 8 * * 5-7")
		if err != nil {
			t.Fatal(err)
		}
		runs, err := sRange.NextN(time.Date(2026, 6, 4, 12, 0, 0, 0, time.UTC), time.UTC, 3)
		if err != nil {
			t.Fatal(err)
		}
		if runs[0].Weekday() != time.Friday || runs[1].Weekday() != time.Saturday || runs[2].Weekday() != time.Sunday {
			t.Fatalf("5-7 weekdays = %v, %v, %v", runs[0].Weekday(), runs[1].Weekday(), runs[2].Weekday())
		}
	})

	t.Run("lists, steps, and Vixie DOM/DOW OR matching", func(t *testing.T) {
		// 1st of month OR Monday at 00:00.
		sched, err := ParseCron("0 0 1 * 1")
		if err != nil {
			t.Fatal(err)
		}
		// 2026-05-31 is Sunday -> June 1 (Monday) matches, then June 8 (Monday) matches.
		runs, err := sched.NextN(time.Date(2026, 5, 31, 0, 0, 0, 0, time.UTC), time.UTC, 2)
		if err != nil {
			t.Fatal(err)
		}
		if runs[0].Day() != 1 || runs[1].Day() != 8 {
			t.Fatalf("runs = %v", runs)
		}
	})
}

func TestCronDSTHandling(t *testing.T) {
	locNY, err := time.LoadLocation("America/New_York")
	if err != nil {
		t.Skipf("America/New_York tzdata unavailable: %v", err)
	}

	// Spring-forward: 2026-03-08 02:00 EST jumps to 03:00 EDT; 02:30 does not exist.
	schedSpring, err := ParseCron("30 2 * * *")
	if err != nil {
		t.Fatal(err)
	}
	beforeSpring := time.Date(2026, 3, 8, 1, 0, 0, 0, locNY)
	nextSpring, err := schedSpring.Next(beforeSpring, locNY)
	if err != nil {
		t.Fatalf("spring Next: %v", err)
	}
	if nextSpring.Day() != 9 || nextSpring.Hour() != 2 || nextSpring.Minute() != 30 {
		t.Fatalf("spring-forward got %s, want 2026-03-09 02:30 EDT", nextSpring.Format(time.RFC3339))
	}

	// Fall-back: 2026-11-01 01:00..01:59 occurs twice (EDT then EST); 03:00 should not loop.
	schedFall, err := ParseCron("0 3 * * *")
	if err != nil {
		t.Fatal(err)
	}
	beforeFall := time.Date(2026, 11, 1, 0, 30, 0, 0, locNY)
	nextFall, err := schedFall.Next(beforeFall, locNY)
	if err != nil {
		t.Fatalf("fall-back Next: %v", err)
	}
	if nextFall.Day() != 1 || nextFall.Hour() != 3 || nextFall.Minute() != 0 {
		t.Fatalf("fall-back got %s, want 2026-11-01 03:00 EST", nextFall.Format(time.RFC3339))
	}
}

func TestParseCronRejectsInvalid(t *testing.T) {
	bad := []string{
		"",
		"* * * *",
		"* * * * * *",
		"60 * * * *",
		"* 24 * * *",
		"* * 0 * *",
		"* * 32 * *",
		"* * * 13 *",
		"* * * * 8",
		"*/0 * * * *",
		"5-2 * * * *",
		"1,,2 * * * *",
		"0 0 30 2 *",
		"0 0 31 4 *",
		"abc * * * *",
	}
	for _, expr := range bad {
		if _, err := ParseCron(expr); err == nil {
			t.Errorf("ParseCron(%q) succeeded, want error", expr)
		}
	}
}

func TestValidateCronRetryOnErrorJoinModeAndNotes(t *testing.T) {
	// Valid cron schedule + retry + on_error + join_mode + notes.
	d := validDefinition()
	d.Trigger = Trigger{Type: TriggerSchedule, Cron: "0 9 * * 1-5", Timezone: "Asia/Shanghai"}
	d.Steps[0].Retry = &RetryPolicy{MaxAttempts: 3, BackoffSeconds: 5}
	d.Steps[0].OnError = OnErrorContinue
	d.Steps[2].JoinMode = JoinModeAny
	d.Notes = []CanvasNote{{ID: "note-1", Title: "Group A", Text: "Query metrics", X: 10, Y: 20, Width: 240, Height: 120, Color: "amber"}}
	if issues := Validate(d, testCatalog); len(issues) != 0 {
		t.Fatalf("valid v0.1.6 definition rejected: %+v", issues)
	}

	// Verify steps.<id>.error reference is allowed for downstream ancestors.
	d.Steps[1].Config = cfg(ConditionConfig{Left: "{{ steps.q.error }}", Op: OpNotEmpty})
	if issues := Validate(d, testCatalog); len(issues) != 0 {
		t.Fatalf("steps.<id>.error reference rejected: %+v", issues)
	}

	// Verify behaviorDefinition ignores canvas Notes changes.
	b1, err := behaviorDefinition(d)
	if err != nil {
		t.Fatal(err)
	}
	d.Notes[0].Text = "Edited note text"
	d.Notes = append(d.Notes, CanvasNote{ID: "note-2", Title: "Another", X: 100, Y: 200, Width: 200, Height: 100})
	b2, err := behaviorDefinition(d)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(b1, b2) {
		t.Fatalf("notes-only change altered behaviorDefinition:\n%s\nvs\n%s", b1, b2)
	}

	cases := []struct {
		name   string
		mutate func(d *Definition)
		code   string
	}{
		{
			name:   "invalid cron",
			mutate: func(d *Definition) { d.Trigger = Trigger{Type: TriggerSchedule, Cron: "99 * * * *"} },
			code:   "bad_cron",
		},
		{
			name: "both cron and interval_minutes set",
			mutate: func(d *Definition) {
				d.Trigger = Trigger{Type: TriggerSchedule, Cron: "0 9 * * *", IntervalMinutes: 60}
			},
			code: "bad_interval",
		},
		{
			name: "invalid timezone",
			mutate: func(d *Definition) {
				d.Trigger = Trigger{Type: TriggerSchedule, Cron: "0 9 * * *", Timezone: "Mars/Olympus"}
			},
			code: "bad_timezone",
		},
		{
			name: "retry rejected on propose",
			mutate: func(d *Definition) {
				d.Steps = []Step{{
					ID: "p", Type: StepPropose,
					Retry:  &RetryPolicy{MaxAttempts: 2, BackoffSeconds: 5},
					Config: cfg(ProposeConfig{Action: "diag.collect", DeviceID: json.RawMessage(`3`), Reason: "r"}),
				}}
				d.Edges = []Edge{{From: TriggerNode, To: "p"}}
			},
			code: "bad_retry",
		},
		{
			name: "retry rejected on wait",
			mutate: func(d *Definition) {
				d.Steps = []Step{{
					ID: "w", Type: StepWait,
					Retry:  &RetryPolicy{MaxAttempts: 2, BackoffSeconds: 5},
					Config: cfg(WaitConfig{Seconds: 10}),
				}}
				d.Edges = []Edge{{From: TriggerNode, To: "w"}}
			},
			code: "bad_retry",
		},
		{
			name: "retry max_attempts out of range",
			mutate: func(d *Definition) {
				d.Steps[0].Retry = &RetryPolicy{MaxAttempts: 4, BackoffSeconds: 5}
			},
			code: "bad_retry",
		},
		{
			name: "retry backoff_seconds out of range",
			mutate: func(d *Definition) {
				d.Steps[0].Retry = &RetryPolicy{MaxAttempts: 2, BackoffSeconds: 61}
			},
			code: "bad_retry",
		},
		{
			name:   "invalid on_error",
			mutate: func(d *Definition) { d.Steps[0].OnError = "ignore" },
			code:   "bad_on_error",
		},
		{
			name:   "invalid join_mode",
			mutate: func(d *Definition) { d.Steps[0].JoinMode = "first" },
			code:   "bad_join_mode",
		},
		{
			name: "duplicate note ids",
			mutate: func(d *Definition) {
				d.Notes = []CanvasNote{{ID: "n1"}, {ID: "n1"}}
			},
			code: "bad_notes",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			def := validDefinition()
			tc.mutate(&def)
			issues := Validate(def, testCatalog)
			for _, issue := range issues {
				if issue.Code == tc.code {
					return
				}
			}
			t.Fatalf("expected issue %q, got %+v", tc.code, issues)
		})
	}
}

func TestCronPreviewHTTP(t *testing.T) {
	m := &Module{deps: Deps{Timezone: "Asia/Shanghai"}}

	// Valid request.
	req := httptest.NewRequest(http.MethodPost, "/api/v1/workflows/cron/preview",
		bytes.NewBufferString(`{"cron":"*/30 * * * *","count":3}`))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	m.cronPreviewHTTP(rec, req, adminUser)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", rec.Code, rec.Body.String())
	}
	var resp struct {
		Valid    bool     `json:"valid"`
		Timezone string   `json:"timezone"`
		NextRuns []string `json:"next_runs"`
		Error    string   `json:"error"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	if !resp.Valid || len(resp.NextRuns) != 3 || resp.Timezone != "Asia/Shanghai" {
		t.Fatalf("unexpected preview response: %+v", resp)
	}
	for _, ts := range resp.NextRuns {
		if _, err := time.Parse(time.RFC3339, ts); err != nil {
			t.Errorf("invalid RFC3339 timestamp %q: %v", ts, err)
		}
	}

	// Invalid cron returns valid=false with error message.
	reqBad := httptest.NewRequest(http.MethodPost, "/api/v1/workflows/cron/preview",
		bytes.NewBufferString(`{"cron":"bad cron","timezone":"UTC"}`))
	reqBad.Header.Set("Content-Type", "application/json")
	recBad := httptest.NewRecorder()
	m.cronPreviewHTTP(recBad, reqBad, adminUser)
	if recBad.Code != http.StatusOK {
		t.Fatalf("bad cron status = %d", recBad.Code)
	}
	var badResp struct {
		Valid    bool     `json:"valid"`
		NextRuns []string `json:"next_runs"`
		Error    string   `json:"error"`
	}
	if err := json.Unmarshal(recBad.Body.Bytes(), &badResp); err != nil {
		t.Fatal(err)
	}
	if badResp.Valid || badResp.Error == "" || len(badResp.NextRuns) != 0 {
		t.Fatalf("unexpected bad cron response: %+v", badResp)
	}
}
