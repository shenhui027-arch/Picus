package telemetry

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

// The service graph returns the calls with traffic within the window asked for, whatever their
// current rate; the rates only come along for display.
func TestServiceGraphReadsTrafficWithinTheWindow(t *testing.T) {
	var mu sync.Mutex
	var queries []string
	prom := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		q := r.Form.Get("query")
		mu.Lock()
		queries = append(queries, q)
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		var body string
		switch {
		case strings.Contains(q, "increase(traces_service_graph_request_total[90s])"):
			// b -> c had calls a minute ago and none in the last five: still traffic.
			body = promVector(promSample(3, "client", "a", "server", "b"), promSample(1, "client", "b", "server", "c"))
		case strings.Contains(q, "rate(traces_service_graph_request_failed_total[5m])"):
			body = promVector(promSample(0.5, "client", "a", "server", "b"))
		case strings.Contains(q, "rate(traces_service_graph_request_total[5m])"):
			body = promVector(promSample(2, "client", "a", "server", "b"), promSample(4, "client", "x", "server", "y"))
		default:
			body = promVector()
		}
		_, _ = w.Write([]byte(body))
	}))
	defer prom.Close()
	m := newModule(prom.URL, "", "")
	got, err := m.ServiceGraph(context.Background(), 90*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	byPair := map[string]GraphEdge{}
	for _, e := range got {
		byPair[e.Client+">"+e.Server] = e
	}
	if len(got) != 2 || !byPair["a>b"].Traffic || byPair["a>b"].Rate != 2 || byPair["a>b"].FailedRate != 0.5 ||
		!byPair["b>c"].Traffic || byPair["b>c"].Rate != 0 {
		t.Fatalf("edges = %+v, want a>b and b>c with traffic, x>y left out", got)
	}
}

func TestActiveServices(t *testing.T) {
	prom := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		w.Header().Set("Content-Type", "application/json")
		if strings.HasPrefix(r.Form.Get("query"), traceProbePrefix) {
			_, _ = w.Write([]byte(promVector()))
			return
		}
		if q := r.Form.Get("query"); !strings.Contains(q, "increase(traces_spanmetrics_calls_total[120s]) > 0") {
			t.Errorf("query = %q", q)
		}
		_, _ = w.Write([]byte(promVector(promSample(1, "service", "web", "service_namespace", "shop", "deployment_environment", "prod"))))
	}))
	defer prom.Close()
	got, err := newModule(prom.URL, "", "").ActiveServices(context.Background(), 2*time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0] != (ServiceID{Name: "web", Namespace: "shop", Environment: "prod"}) {
		t.Fatalf("active = %+v", got)
	}
}
