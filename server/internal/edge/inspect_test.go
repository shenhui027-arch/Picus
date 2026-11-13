package edge

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"picus/internal/actioncatalog"
	"picus/internal/edgeproto"
)

func inspect(t *testing.T, e *Executor, checks ...edgeproto.CheckRequest) edgeproto.InspectResult {
	t.Helper()
	raw, err := json.Marshal(edgeproto.InspectParams{Checks: checks})
	if err != nil {
		t.Fatal(err)
	}
	res, err := e.RunInspection(context.Background(), raw)
	if err != nil {
		t.Fatal(err)
	}
	return res.(edgeproto.InspectResult)
}

func TestRunInspectionRefusesWhatItCannotRun(t *testing.T) {
	res := inspect(t, &Executor{},
		edgeproto.CheckRequest{ID: "reboot"},
		edgeproto.CheckRequest{ID: edgeproto.CheckService},
		edgeproto.CheckRequest{ID: edgeproto.CheckService + "x"},
		edgeproto.CheckRequest{ID: edgeproto.CheckCert, Targets: []string{"no-port", "host:0", ":443"}},
		edgeproto.CheckRequest{ID: edgeproto.CheckTime},
	)
	if time.Since(res.At) > time.Minute || res.At.IsZero() {
		t.Fatalf("At = %v", res.At)
	}
	if len(res.Checks) != 5 {
		t.Fatalf("got %d answers", len(res.Checks))
	}
	if res.Checks[0].Error != edgeproto.ReadingUnsupportedCheck || res.Checks[1].Error != edgeproto.ReadingInvalidTarget {
		t.Fatalf("checks: %+v", res.Checks[:2])
	}
	for _, r := range res.Checks[3].Readings {
		if r.Value != nil || r.Error != edgeproto.ReadingInvalidTarget {
			t.Fatalf("bad target must be a reading with no value and a code: %+v", r)
		}
	}
	if len(res.Checks[4].Readings) != 0 {
		t.Fatalf("time produces no readings: %+v", res.Checks[4])
	}

	for _, raw := range []string{`{"checks": 5}`, `{"checks":[{"id":"disk"},{"id":"disk"}]}`} {
		if _, err := (&Executor{}).RunInspection(context.Background(), json.RawMessage(raw)); err == nil || err.Error() != "invalid_request" {
			t.Errorf("%s: %v, want invalid_request", raw, err)
		}
	}
}

func TestRunInspectionReadsCertificateExpiry(t *testing.T) {
	srv := httptest.NewTLSServer(http.NotFoundHandler()) // on loopback: always allowed
	defer srv.Close()
	closed := httptest.NewServer(http.NotFoundHandler())
	deadAddr := closed.Listener.Addr().String()
	closed.Close()
	scope, _ := actioncatalog.ParseScope(false, "", "", "listed.invalid:443")

	res := inspect(t, &Executor{Scope: scope}, edgeproto.CheckRequest{ID: edgeproto.CheckCert,
		Targets: []string{srv.Listener.Addr().String(), deadAddr, "listed.invalid:443", "elsewhere.invalid:443"}})
	readings := res.Checks[0].Readings
	if len(readings) != 4 {
		t.Fatalf("readings = %+v", readings)
	}
	live, dead, listed, unlisted := readings[0], readings[1], readings[2], readings[3]
	if live.Value == nil || *live.Value <= 0 || live.Error != "" {
		t.Fatalf("live endpoint: %+v", live)
	}
	notAfter, err := time.Parse(time.RFC3339, live.Text)
	if err != nil || !notAfter.Equal(srv.Certificate().NotAfter.Truncate(time.Second)) {
		t.Fatalf("NotAfter text %q, want %v", live.Text, srv.Certificate().NotAfter)
	}
	if dead.Value != nil || dead.Error == "" {
		t.Fatalf("unreachable endpoint must be missing, not a number: %+v", dead)
	}
	// A listed name is dialed (and fails to resolve); one not listed is refused without dialing.
	if listed.Value != nil || listed.Error == "" || listed.Error == edgeproto.ReadingTargetNotAllowed {
		t.Fatalf("listed target: %+v", listed)
	}
	if unlisted.Value != nil || unlisted.Error != edgeproto.ReadingTargetNotAllowed {
		t.Fatalf("unlisted target: %+v", unlisted)
	}
}
