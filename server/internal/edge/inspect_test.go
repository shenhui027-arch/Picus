package edge

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"picus/internal/edgeproto"
)

func inspect(t *testing.T, checks ...edgeproto.CheckRequest) edgeproto.InspectResult {
	t.Helper()
	raw, err := json.Marshal(edgeproto.InspectParams{Checks: checks})
	if err != nil {
		t.Fatal(err)
	}
	res, err := RunInspection(context.Background(), raw)
	if err != nil {
		t.Fatal(err)
	}
	return res.(edgeproto.InspectResult)
}

func TestRunInspectionRefusesWhatItCannotRun(t *testing.T) {
	res := inspect(t,
		edgeproto.CheckRequest{ID: "reboot"},
		edgeproto.CheckRequest{ID: edgeproto.CheckService},
		edgeproto.CheckRequest{ID: edgeproto.CheckService, Targets: []string{"nginx; rm -rf /", "../x", "-h"}},
		edgeproto.CheckRequest{ID: edgeproto.CheckCert, Targets: []string{"no-port", "host:0", ":443"}},
		edgeproto.CheckRequest{ID: edgeproto.CheckTime},
	)
	if time.Since(res.At) > time.Minute || res.At.IsZero() {
		t.Fatalf("At = %v", res.At)
	}
	if len(res.Checks) != 5 {
		t.Fatalf("got %d answers", len(res.Checks))
	}
	if res.Checks[0].Error != "unsupported check" {
		t.Fatalf("unknown check: %+v", res.Checks[0])
	}
	if res.Checks[1].Error == "" {
		t.Fatalf("service without targets should be refused: %+v", res.Checks[1])
	}
	for _, i := range []int{2, 3} {
		if len(res.Checks[i].Readings) != 3 {
			t.Fatalf("check %d: %+v", i, res.Checks[i])
		}
		for _, r := range res.Checks[i].Readings {
			if r.Value != nil || r.Error == "" {
				t.Fatalf("bad target must be a reading with no value and an error: %+v", r)
			}
		}
	}
	if len(res.Checks[4].Readings) != 0 {
		t.Fatalf("time produces no readings: %+v", res.Checks[4])
	}
}

func TestRunInspectionReadsCertificateExpiry(t *testing.T) {
	srv := httptest.NewTLSServer(http.NotFoundHandler())
	defer srv.Close()
	closed := httptest.NewServer(http.NotFoundHandler())
	deadAddr := closed.Listener.Addr().String()
	closed.Close()

	res := inspect(t, edgeproto.CheckRequest{ID: edgeproto.CheckCert, Targets: []string{srv.Listener.Addr().String(), deadAddr}})
	readings := res.Checks[0].Readings
	if len(readings) != 2 {
		t.Fatalf("readings = %+v", readings)
	}
	live, dead := readings[0], readings[1]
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
}

func TestRunInspectionRejectsMalformedParams(t *testing.T) {
	if _, err := RunInspection(context.Background(), json.RawMessage(`{"checks": 5}`)); err == nil {
		t.Fatal("want an error for params of the wrong shape")
	}
}
