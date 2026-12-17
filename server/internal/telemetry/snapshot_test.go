package telemetry

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"picus/internal/auth"
	"picus/internal/config"
)

func TestSnapshotReaderPinsSourceAndRejectsEchoedCredentials(t *testing.T) {
	const marker = "synthetic-source-marker"
	prom := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+marker {
			t.Error("missing test authentication")
		}
		label := "node-1"
		if r.FormValue("query") == "echo" {
			label = marker
		}
		fmt.Fprintf(w, `{"status":"success","data":{"resultType":"matrix","result":[
			{"metric":{"instance":%q},"values":[[1790000000,"0"]]}]}}`, label)
	}))
	defer prom.Close()
	sources := fixedSources{"Prometheus": {Name: "Prometheus", URL: prom.URL, AuthHeader: "Bearer " + marker}}
	m := newModule("", "", "")
	m.UseSources(sources)
	user := auth.User{Role: "viewer"}
	read, err := m.SnapshotReader(user)
	if err != nil {
		t.Fatal(err)
	}
	sources["Prometheus"] = config.Component{}
	if _, err := m.SnapshotReader(user); err == nil {
		t.Fatal("new presentation reused a disabled source")
	}
	if rows, err := read(t.Context(), "up", 1790000000, 1790003600, 1); err != nil || len(rows) != 1 {
		t.Fatalf("pinned source: %v, rows=%d", err, len(rows))
	}
	if rows, err := read(t.Context(), "echo", 1790000000, 1790003600, 1); err == nil ||
		rows != nil || strings.Contains(err.Error(), marker) || strings.Contains(err.Error(), prom.URL) {
		t.Fatal("source credential echo was not rejected safely")
	}
}
