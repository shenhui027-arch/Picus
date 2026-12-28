package telemetry

import (
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"strings"
	"testing"
	"time"

	"picus/internal/config"
)

func TestESLogSeverityTailContract(t *testing.T) {
	for _, engine := range []struct{ name, version, levelField string }{
		{"Elasticsearch", "8.19.0", ""},
		{"OpenSearch", "2.19.0", "severity.keyword"},
	} {
		for _, tail := range []int{0, 2} {
			t.Run(fmt.Sprintf("%s/omitted=%d", engine.name, tail), func(t *testing.T) {
				var docs []fakeESDoc
				add := func(level string) {
					n := int64(len(docs) + 1)
					d := makeDoc("logs-lab", fmt.Sprint(n), n, fixedNow.Add(-time.Minute), false, "checkout", level, "", "", "", "request")
					if engine.levelField != "" {
						delete(d.Source, "log")
						d.Indexed = map[string][]any{engine.levelField: {level}}
					}
					docs = append(docs, d)
				}
				// Every alias ranks below the 20 busiest raw terms. Even one lost
				// bucket would hide a real error or undercount a severity.
				want := map[string]int64{"fatal": 2, "error": 2, "warn": 2}
				for i := range 20 {
					level := fmt.Sprintf("custom-%02d", i)
					want[level] = 2
					add(level)
					add(level)
				}
				for _, level := range []string{"CRIT", "critical", "ERR", "Error", "WARNING", "warn"} {
					add(level)
				}
				wantDetails := maps.Clone(want)
				status := "complete"
				if tail > 0 {
					status = "partial"
					want["other"] = int64(tail)
					for i := range tail {
						level := fmt.Sprintf("rare-%d", i)
						wantDetails[level] = 1
						add(level)
					}
				}
				kind := strings.ToLower(engine.name)
				cluster := newFakeESCluster(kind, engine.version, docs)
				defer cluster.Close()
				m := newESTestModule(config.Component{Name: engine.name, URL: cluster.URL, LogSource: &config.LogSourceConfig{
					Engine: kind, Indices: []string{"logs-lab"}, Fields: config.LogFieldConfig{Level: engine.levelField},
				}})
				target := "/?source=" + kind + "&service=checkout" + rangeQuery
				read := func(h handlerFunc, dst any) {
					t.Helper()
					rec := call(h, target)
					if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), dst) != nil {
						t.Fatalf("unexpected response: %d %s", rec.Code, rec.Body.String())
					}
				}
				var page struct {
					LogEvidence
					HitsTotal int64 `json:"hits_total"`
					Items     []struct{ Level string }
				}
				read(m.logSearch, &page)
				details := map[string]int64{}
				for _, item := range page.Items {
					details[item.Level]++
				}
				if page.Status != "complete" || page.HitsTotal != int64(len(docs)) || !maps.Equal(details, wantDetails) {
					t.Fatalf("listing status %s total %d levels %v, want %v", page.Status, page.HitsTotal, details, wantDetails)
				}
				var stats struct {
					logStatsBody
					LogEvidence
				}
				read(m.logStats, &stats)
				if stats.Total != int64(len(docs)) || len(stats.Services) != 1 || stats.Services[0].Count != stats.Total || len(stats.Points) != 1 {
					t.Fatalf("wrong totals: %+v", stats)
				}
				levels := map[string]int64{}
				for _, l := range stats.Levels {
					levels[l.Level] = l.Count
				}
				var volume struct {
					LogEvidence
					Count int64
					Items []struct {
						Level  string
						Points [][2]int64
					}
				}
				read(m.logVolume, &volume)
				if volume.Count != stats.Total {
					t.Fatalf("volume count %d, want %d", volume.Count, stats.Total)
				}
				byVolume := map[string]int64{}
				for _, item := range volume.Items {
					for _, p := range item.Points {
						byVolume[item.Level] += p[1]
					}
				}
				for name, got := range map[string]map[string]int64{
					"levels": levels, "service": stats.Services[0].Levels, "timeline": stats.Points[0].Counts, "volume": byVolume,
				} {
					if !maps.Equal(got, want) {
						t.Errorf("%s = %v, want %v", name, got, want)
					}
				}
				for name, e := range map[string]LogEvidence{"stats": stats.LogEvidence, "volume": volume.LogEvidence} {
					if e.Status != status || e.Coverage == nil || e.Coverage.Status != status || e.Coverage.Complete != (tail == 0) {
						t.Errorf("%s status %s coverage %+v, want %s", name, e.Status, e.Coverage, status)
					}
				}
			})
		}
	}
}
