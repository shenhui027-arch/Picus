package rca

import (
	"testing"
	"time"
)

func TestRankOnsetOrder(t *testing.T) {
	for _, tc := range []struct {
		name    string
		minutes [][2]int
		want    []float64
		tied    []bool
	}{
		{"chained overlap", [][2]int{{0, 1}, {1, 2}, {2, 3}}, []float64{1, 1, 2}, []bool{true, true, false}},
		{"disjoint", [][2]int{{0, 1}, {2, 3}, {4, 5}}, []float64{1, 2, 3}, []bool{false, false, false}},
		{"all overlap", [][2]int{{0, 4}, {1, 3}, {2, 5}}, []float64{1, 1, 1}, []bool{true, true, true}},
		{"unknown", [][2]int{{0, 1}, {1, 2}, {2, 3}}, []float64{1, 1, 2, 2.5}, []bool{true, true, false, false}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			items := make([]*rankItem, len(tc.want))
			for i := range items {
				items[i] = &rankItem{}
				if i < len(tc.minutes) {
					bounds := tc.minutes[i]
					items[i].order = &Onset{Start: t0.Add(time.Duration(bounds[0]) * time.Minute), End: t0.Add(time.Duration(bounds[1]) * time.Minute)}
					items[i].known[2] = true
				}
			}
			rankSignalsTogether(items)
			for i, item := range items {
				want := SignalRank{Signal: "order", Rank: tc.want[i], Tied: tc.tied[i], Neutral: i >= len(tc.minutes)}
				if got := item.candidate.Ranks[2]; got != want {
					t.Errorf("item %d order rank = %+v, want %+v", i, got, want)
				}
			}
		})
	}
}
