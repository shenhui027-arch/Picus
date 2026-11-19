package agenttools

import (
	"encoding/json"
	"fmt"
	"testing"
	"time"
)

// A range result keeps the outline of each series: a few key points and where it strayed.
func TestPromQLDigestKeepsTheShape(t *testing.T) {
	ts := &toolset{verdicts: DefaultVerdicts()}
	var samples [][2]any
	for i := range 30 {
		v := 1.0
		if i >= 12 && i < 18 {
			v = 10
		}
		samples = append(samples, [2]any{fmt.Sprintf("t%02d", i), v})
	}
	raw, _ := json.Marshal(promqlOut{Mode: "range", Series: []seriesView{{Labels: map[string]string{"instance": "a"}, Points: 30, Samples: samples}}})
	short, conclusion, ok := digestOf(ts.verdicts, ts.digestPromQL)(string(raw))
	if !ok || conclusion != "" {
		t.Fatalf("digest %v %q", ok, conclusion)
	}
	var got struct {
		Series []struct {
			Samples   [][2]any
			Deviation struct{ Start, End [2]any }
		}
	}
	if err := json.Unmarshal([]byte(short), &got); err != nil || len(got.Series) != 1 {
		t.Fatalf("digest %s: %v", short, err)
	}
	s := got.Series[0]
	if len(s.Samples) > maxKeyPoints || s.Deviation.Start[0] != "t12" || s.Deviation.End[0] != "t17" {
		t.Fatalf("series %+v", s)
	}
}

// Many lines that differ only in their numbers are one pattern; the newest lines stay as they are.
func TestLogQLDigestGroupsLines(t *testing.T) {
	at := time.Date(2026, 11, 13, 9, 0, 0, 0, time.UTC)
	var lines []logqlLine
	for i := range 20 {
		lines = append(lines, logqlLine{Time: at.Add(-time.Duration(i) * time.Second).Format(time.RFC3339), Level: "error",
			Line: fmt.Sprintf("connection to 10.0.0.%d:3306 refused after %d ms", i, 100+i)})
	}
	raw, _ := json.Marshal(logqlOut{Returned: len(lines), Lines: lines})
	short, _, ok := digestOf(DefaultVerdicts(), digestLogQL)(string(raw))
	var got struct {
		Patterns []struct{ Count int }
		Lines    []logqlLine
	}
	if !ok || json.Unmarshal([]byte(short), &got) != nil || len(got.Patterns) != 1 || got.Patterns[0].Count != 20 || len(got.Lines) != latestLines {
		t.Fatalf("digest %v: %s", ok, short)
	}
}
