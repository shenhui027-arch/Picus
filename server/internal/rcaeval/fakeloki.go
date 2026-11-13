package rcaeval

import (
	"net/http"
	"sort"
	"strconv"
	"strings"
	"sync/atomic"

	"picus/internal/logeval"
)

// Loki wraps logeval's stand-in: it adds the label values endpoint the service overview asks, and
// can be down (503 to everything), as a scenario may require.
type Loki struct {
	inner    *logeval.Loki
	lines    []logeval.Line
	down     bool
	refused  atomic.Int64
	labelReq atomic.Int64
}

func newLoki(lines []logeval.Line, down bool) *Loki {
	return &Loki{inner: logeval.NewLoki(lines, map[string]string{"deployment_environment": environment}), lines: lines, down: down}
}

// Queries is the number of requests served or refused.
func (l *Loki) Queries() int {
	return l.inner.Queries() + int(l.refused.Load()) + int(l.labelReq.Load())
}

func (l *Loki) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if l.down {
		l.refused.Add(1)
		http.Error(w, "upstream connect error or disconnect/reset before headers. reset reason: connection refused", http.StatusServiceUnavailable)
		return
	}
	if r.URL.Path == "/loki/api/v1/label/service_name/values" {
		l.labelReq.Add(1)
		start, _ := strconv.ParseInt(r.URL.Query().Get("start"), 10, 64)
		end, err := strconv.ParseInt(r.URL.Query().Get("end"), 10, 64)
		if err != nil {
			end = 1<<63 - 1
		}
		seen := map[string]bool{}
		// Every stream carries deployment_environment="production"; a selector asking for another
		// environment (the overview asks for the demo one) matches nothing.
		if q := r.URL.Query().Get("query"); q != "" && !strings.Contains(q, environment) {
			writeJSON(w, map[string]any{"status": "success", "data": []string{}})
			return
		}
		for _, line := range l.lines {
			if line.NS >= start && line.NS <= end {
				seen[line.Service] = true
			}
		}
		names := make([]string, 0, len(seen))
		for n := range seen {
			names = append(names, n)
		}
		sort.Strings(names)
		writeJSON(w, map[string]any{"status": "success", "data": names})
		return
	}
	l.inner.ServeHTTP(w, r)
}
