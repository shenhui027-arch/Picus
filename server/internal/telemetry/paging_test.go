package telemetry

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strconv"
	"testing"
	"time"
)

func TestLogQueryPagesAcrossTiedNanoseconds(t *testing.T) {
	checkLogPages(t, 25, 9, 12, 10)
	checkLogPages(t, 25, 9, 12, 1)
}

func TestLogQueryFillsPageAfterReachingLokiFetchLimit(t *testing.T) {
	checkLogPages(t, 5200, 0, 4500, 1000)
}

func checkLogPages(t *testing.T, rows, tiedStart, tiedEnd, limit int) {
	t.Helper()
	base := fixedNow.Add(-time.Hour).UnixNano()
	timestamps := make([]int64, rows)
	for i := range timestamps {
		timestamps[i] = base + int64(rows-i)*int64(time.Millisecond)
	}
	for i := tiedStart; i < tiedEnd; i++ {
		timestamps[i] = timestamps[tiedStart]
	}
	loki := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/loki/api/v1/query_range" {
			http.NotFound(w, r)
			return
		}
		q := r.URL.Query()
		start, _ := strconv.ParseInt(q.Get("start"), 10, 64)
		end, _ := strconv.ParseInt(q.Get("end"), 10, 64)
		limit, _ := strconv.Atoi(q.Get("limit"))
		if start != base || q.Get("direction") != "backward" || limit > lokiPage {
			t.Errorf("Loki query = %v", q)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		streams := []struct {
			Stream map[string]string `json:"stream"`
			Values [][2]string       `json:"values"`
		}{
			{Stream: map[string]string{"service_name": "web"}},
			{Stream: map[string]string{"service_name": "db"}},
		}
		for i, ns := range timestamps {
			if ns < start || ns >= end || limit == 0 {
				continue
			}
			streams[i%2].Values = append(streams[i%2].Values, [2]string{strconv.FormatInt(ns, 10), strconv.Itoa(i)})
			limit--
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"data": map[string]any{"resultType": "streams", "result": streams}})
	}))
	defer loki.Close()
	m := newModule("", loki.URL, "")

	target := "/?query=" + url.QueryEscape(`{service_name=~".+"}`) + "&limit=" + strconv.Itoa(limit) + rangeQuery
	seen := make(map[int]bool, rows)
	previous := float64(fixedNow.UnixMilli())
	next := ""
	for page := 0; ; page++ {
		if page >= (rows+limit-1)/limit {
			t.Fatal("log pagination did not finish")
		}
		body := readTelemetryPage(t, m.logQuery, target, next)
		items := body["items"].([]any)
		if want := min(limit, rows-page*limit); len(items) != want {
			t.Fatalf("page %d contains %d rows, want %d", page, len(items), want)
		}
		for _, raw := range items {
			item := raw.(map[string]any)
			i, err := strconv.Atoi(item["line"].(string))
			if err != nil || i < 0 || i >= rows || seen[i] {
				t.Fatalf("unexpected or repeated log row %v", item)
			}
			if ts := item["time"].(float64); ts > previous || ts != nsToMs(timestamps[i]) {
				t.Fatalf("wrong order after %v: %v", previous, item)
			}
			seen[i], previous = true, item["time"].(float64)
		}
		next = body["next_cursor"].(string)
		if next == "" {
			break
		}
	}
	if len(seen) != rows {
		t.Fatalf("received %d unique rows, want %d", len(seen), rows)
	}
}

type tempoSearchHit struct {
	ID           string                    `json:"traceID"`
	StartNs      int64                     `json:"startTimeUnixNano,string"`
	ServiceStats map[string]map[string]int `json:"serviceStats,omitempty"`
}

func earliestTempoStore(hits []tempoSearchHit) *fakeStore {
	f := &fakeStore{}
	f.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		f.mu.Lock()
		f.requests = append(f.requests, recordedRequest{r.URL.Path, q})
		f.mu.Unlock()
		start, _ := strconv.ParseInt(q.Get("start"), 10, 64)
		end, _ := strconv.ParseInt(q.Get("end"), 10, 64)
		limit, _ := strconv.Atoi(q.Get("limit"))
		found := []tempoSearchHit{}
		for _, hit := range hits {
			// Include the exact upper boundary, as Tempo may return overlapping traces.
			if hit.StartNs >= start*int64(time.Second) && hit.StartNs <= end*int64(time.Second) && len(found) < limit {
				found = append(found, hit)
			}
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"traces": found})
	}))
	return f
}

func readTelemetryPage(t *testing.T, handler handlerFunc, target, cursor string) map[string]any {
	t.Helper()
	if cursor != "" {
		target += "&cursor=" + url.QueryEscape(cursor)
	}
	rec := call(handler, target)
	if rec.Code != http.StatusOK {
		t.Fatalf("status %d: %s", rec.Code, rec.Body.String())
	}
	return decode(t, rec)
}

func TestTraceSearchPagesNewestFirstAgainstEarliestTempoResults(t *testing.T) {
	start := fixedNow.Add(-time.Minute).UnixNano()
	var hits []tempoSearchHit
	var want []string
	for i := range 25 {
		ns := start + int64(i)*int64(time.Second)
		if i >= 18 && i <= 20 {
			ns = start + int64(18*time.Second) + int64(i-18)
		}
		id := fmt.Sprintf("%032x", i+1)
		hits = append(hits, tempoSearchHit{ID: id, StartNs: ns})
		want = append(want, id)
	}
	slices.Reverse(want)
	checkTracePages(t, hits, want, "/?limit=5"+rangeQuery, false)
}

func TestTraceSearchResumesAfterRequestBudget(t *testing.T) {
	start := fixedNow.Add(-120 * time.Second).UnixNano()
	for _, keep := range [][]int{{0, 23, 55, 93, 119}, {0, 23}} {
		t.Run(fmt.Sprint(keep), func(t *testing.T) {
			var hits []tempoSearchHit
			var want []string
			for i := range 240 {
				id := fmt.Sprintf("%032x", i+1)
				hit := tempoSearchHit{ID: id, StartNs: start + int64(i/2)*int64(time.Second) + int64(i%2)}
				if i%2 == 0 && slices.Contains(keep, i/2) {
					want = append(want, id)
				} else {
					hit.ServiceStats = map[string]map[string]int{"web": {"errorCount": 1}}
				}
				hits = append(hits, hit)
			}
			slices.Reverse(want)
			checkTracePages(t, hits, want, "/?limit=5&status=ok"+rangeQuery, true)
		})
	}
}

func checkTracePages(t *testing.T, hits []tempoSearchHit, want []string, target string, budgetExpected bool) {
	t.Helper()
	tempo := earliestTempoStore(hits)
	defer tempo.Close()
	m := newModule("", "", tempo.URL)
	var got []string
	next := ""
	for page := 0; ; page++ {
		if page >= 10 {
			t.Fatal("trace pagination did not finish")
		}
		before := len(sliceBounds(t, tempo))
		body := readTelemetryPage(t, m.traceSearch, target, next)
		count := len(sliceBounds(t, tempo)) - before
		next = body["next_cursor"].(string)
		if count > 40 || body["truncated"] != (count == 40 && next != "") {
			t.Fatalf("page %d: requests %d, truncated %v, next %q", page, count, body["truncated"], next)
		}
		if page == 0 && budgetExpected && (count != 40 || next == "") {
			t.Fatalf("first page did not hit the request budget: %v (%d requests)", body, count)
		}
		items := body["items"].([]any)
		if len(items) > 5 || (!budgetExpected && len(items) != min(5, len(want)-len(got))) {
			t.Fatalf("page %d contains %d traces", page, len(items))
		}
		for _, item := range items {
			got = append(got, item.(map[string]any)["trace_id"].(string))
		}
		if next == "" {
			break
		}
	}
	if !slices.Equal(got, want) {
		t.Fatalf("trace IDs in order = %v, want %v", got, want)
	}
}

func TestTraceSearchMarksFullSingleSecondAsSample(t *testing.T) {
	start := fixedNow.Add(-10 * time.Second)
	var hits []tempoSearchHit
	for i := range 105 {
		hits = append(hits, tempoSearchHit{ID: fmt.Sprintf("%032x", i+1), StartNs: start.UnixNano() + int64(i)})
	}
	tempo := earliestTempoStore(hits)
	defer tempo.Close()
	m := newModule("", "", tempo.URL)
	target := fmt.Sprintf("/?limit=5&start=%d&end=%d", start.Unix(), start.Unix()+1)
	body := readTelemetryPage(t, m.traceSearch, target, "")
	if body["truncated"] != true || body["next_cursor"] == "" || len(body["items"].([]any)) != 5 {
		t.Fatalf("sampled page = %v", body)
	}
}

func TestTelemetryRejectsInvalidCursor(t *testing.T) {
	m := newModule("", "", "")
	logTarget := "/?query=%7B%7D" + rangeQuery
	traceTarget := "/?q=%7B%7D" + rangeQuery
	assertInvalid := func(t *testing.T, handler handlerFunc, target, cursor string) {
		t.Helper()
		rec := call(handler, target+"&cursor="+url.QueryEscape(cursor))
		if rec.Code != http.StatusBadRequest || decode(t, rec)["code"] != "telemetry.invalid_cursor" {
			t.Fatalf("status %d: %s", rec.Code, rec.Body.String())
		}
	}
	assertInvalid(t, m.logQuery, logTarget, "not a cursor!")
	assertInvalid(t, m.traceSearch, traceTarget, "not a cursor!")
	logReq, traceReq := httptest.NewRequest(http.MethodGet, logTarget, nil), httptest.NewRequest(http.MethodGet, traceTarget, nil)
	tr, _ := m.parseRange(logReq)
	logPage, _ := readPageCursor[logCursor](logReq, &tr, lokiSource, "{}", "")
	tracePage, _ := readPageCursor[traceCursor](traceReq, &tr, tempoSource, "{}", "")
	for _, outside := range []time.Time{tr.start.Add(-time.Second), tr.end.Add(time.Second)} {
		logPage.Position.EndNs = outside.UnixNano()
		tracePage.Position.EndSec = outside.Unix()
		assertInvalid(t, m.logQuery, logTarget, encodeCursor(logPage))
		assertInvalid(t, m.traceSearch, traceTarget, encodeCursor(tracePage))
	}
	logPage.Position.EndNs = tr.start.UnixNano()
	tracePage.Position.EndSec = tr.start.Unix()
	assertInvalid(t, m.logQuery, "/?query=%7Bother%7D"+rangeQuery, encodeCursor(logPage))
	assertInvalid(t, m.traceSearch, traceTarget+"&status=ok", encodeCursor(tracePage))
}
