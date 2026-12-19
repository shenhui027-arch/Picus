package silences

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"picus/internal/alertmanager"
	"picus/internal/auth"
	"picus/internal/config"
	"picus/internal/testdb"
)

var testDatabase = testdb.New("silences")

func TestMain(m *testing.M) { os.Exit(testDatabase.Run(m)) }

func openPool(t *testing.T) *pgxpool.Pool { return testDatabase.Pool(t) }

// fakeAM keeps silences and alerts the way an Alertmanager member does.
type fakeAM struct {
	*httptest.Server
	mu       sync.Mutex
	silences []map[string]any
	alerts   []map[string]any
	created  []map[string]any
	expired  []string
	reject   string // answers POST /api/v2/silences with 400 and this text
}

func newFakeAM(t *testing.T) *fakeAM {
	f := &fakeAM{}
	f.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/v2/silences":
			_ = json.NewEncoder(w).Encode(f.silences)
		case r.Method == http.MethodPost && r.URL.Path == "/api/v2/silences":
			if f.reject != "" {
				http.Error(w, f.reject, http.StatusBadRequest)
				return
			}
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			f.created = append(f.created, body)
			_ = json.NewEncoder(w).Encode(map[string]string{"silenceID": "new-1"})
		case r.Method == http.MethodDelete && strings.HasPrefix(r.URL.Path, "/api/v2/silence/"):
			id := strings.TrimPrefix(r.URL.Path, "/api/v2/silence/")
			if id == "missing" {
				http.Error(w, "silence not found", http.StatusNotFound)
				return
			}
			f.expired = append(f.expired, id)
		case r.Method == http.MethodGet && r.URL.Path == "/api/v2/alerts":
			_ = json.NewEncoder(w).Encode(f.alerts)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(f.Close)
	return f
}

type sources struct{ url string }

func (s *sources) Source(string) config.Component { return config.Component{URL: s.url} }

func newModule(t *testing.T, am, peer *fakeAM) (*Module, *sources) {
	t.Helper()
	pool := openPool(t)
	src := &sources{url: am.URL}
	var peers []string
	if peer != nil {
		peers = []string{peer.URL}
	}
	return New(pool, alertmanager.New(src, peers), slog.New(slog.NewTextHandler(io.Discard, nil))), src
}

var operator = auth.User{Username: "ops", DisplayName: "值班甲", Role: "operator"}

func call(t *testing.T, handler func(http.ResponseWriter, *http.Request, auth.User), method, path, body string, pathID string) (int, map[string]any) {
	t.Helper()
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	if pathID != "" {
		req.SetPathValue("id", pathID)
	}
	rec := httptest.NewRecorder()
	handler(rec, req, operator)
	var out map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &out)
	return rec.Code, out
}

func TestNotConfigured(t *testing.T) {
	m, src := newModule(t, newFakeAM(t), nil)
	src.url = ""
	if code, out := call(t, m.list, "GET", "/api/v1/silences", "", ""); code != 200 || out["configured"] != false {
		t.Fatalf("list: %d %v", code, out)
	}
	if code, out := call(t, m.create, "POST", "/api/v1/silences", `{}`, ""); code != 409 || out["code"] != "silences.not_configured" {
		t.Fatalf("create: %d %v", code, out)
	}
}

func TestCreateSendsConditionsAndAudits(t *testing.T) {
	am := newFakeAM(t)
	m, _ := newModule(t, am, nil)
	var refreshes int
	m.OnChange(func() { refreshes++ })
	ends := time.Now().Add(2 * time.Hour).UTC().Format(time.RFC3339)
	code, out := call(t, m.create, "POST", "/api/v1/silences", `{"matchers":[{"name":"alertname","value":"DiskFull","is_equal":true},
		{"name":"host","value":"web-01","is_equal":true},{"name":"severity","value":"info","is_equal":false}],"ends_at":"`+ends+`","comment":"  计划维护  "}`, "")
	if code != 201 || out["id"] != "new-1" {
		t.Fatalf("create: %d %v", code, out)
	}
	if refreshes != 1 {
		t.Fatalf("created silence triggered %d suppression refreshes, want 1", refreshes)
	}
	got := am.created[0]
	if got["createdBy"] != "值班甲" || got["comment"] != "计划维护" {
		t.Fatalf("posted %v", got)
	}
	matchers := got["matchers"].([]any)
	last := matchers[2].(map[string]any)
	if len(matchers) != 3 || last["name"] != "severity" || last["isEqual"] != false || last["isRegex"] != false {
		t.Fatalf("matchers %v", matchers)
	}
	var n int
	if err := openPool(t).QueryRow(context.Background(), `SELECT count(*) FROM audit_log WHERE action = 'silence.create' AND target = 'silence:new-1'`).Scan(&n); err != nil || n != 1 {
		t.Fatalf("audit rows %d, %v", n, err)
	}
}

func TestCreateRefusals(t *testing.T) {
	am := newFakeAM(t)
	m, _ := newModule(t, am, nil)
	ends := time.Now().Add(time.Hour).UTC().Format(time.RFC3339)
	past := time.Now().Add(-time.Hour).UTC().Format(time.RFC3339)
	for _, c := range []struct{ body, code string }{
		{`{"matchers":[],"ends_at":"` + ends + `","comment":"x"}`, "silences.matchers_required"},
		{`{"matchers":[{"name":"job","value":"a.*","is_equal":true,"is_regex":true}],"ends_at":"` + ends + `","comment":"x"}`, "silences.matcher_invalid"},
		{`{"matchers":[{"name":"bad-name","value":"a","is_equal":true}],"ends_at":"` + ends + `","comment":"x"}`, "silences.matcher_invalid"},
		{`{"matchers":[{"name":"job","value":"","is_equal":true}],"ends_at":"` + ends + `","comment":"x"}`, "silences.matcher_invalid"},
		{`{"matchers":[{"name":"job","value":"a","is_equal":false}],"ends_at":"` + ends + `","comment":"x"}`, "silences.matchers_all_negative"},
		{`{"matchers":[{"name":"job","value":"a","is_equal":true}],"ends_at":"` + past + `","comment":"x"}`, "silences.time_invalid"},
		{`{"matchers":[{"name":"job","value":"a","is_equal":true}],"ends_at":"` + ends + `","comment":"   "}`, "silences.comment_required"},
	} {
		if code, out := call(t, m.create, "POST", "/api/v1/silences", c.body, ""); code != 400 || out["code"] != c.code {
			t.Errorf("%s: %d %v", c.body, code, out)
		}
	}
	if len(am.created) != 0 {
		t.Fatal("a refused silence reached Alertmanager")
	}
	am.reject = "bad matcher"
	code, out := call(t, m.create, "POST", "/api/v1/silences", `{"matchers":[{"name":"job","value":"a","is_equal":true}],"ends_at":"`+ends+`","comment":"x"}`, "")
	if code != 400 || out["code"] != "silences.rejected" || out["params"].(map[string]any)["detail"] != "bad matcher" {
		t.Fatalf("rejected: %d %v", code, out)
	}
}

// Every member is asked; one that says an alert is silenced wins, and the newer copy of a silence is kept.
func TestMembersAreMerged(t *testing.T) {
	am, peer := newFakeAM(t), newFakeAM(t)
	m, _ := newModule(t, am, peer)
	now := time.Now().UTC()
	silence := func(id, state, comment string, updated, ends time.Time) map[string]any {
		return map[string]any{"id": id, "status": map[string]string{"state": state}, "comment": comment, "createdBy": "a",
			"matchers": []map[string]any{{"name": "host", "value": "web-01", "isEqual": true, "isRegex": false}},
			"startsAt": now.Add(-time.Hour), "endsAt": ends, "updatedAt": updated}
	}
	am.silences = []map[string]any{silence("s1", "active", "old", now.Add(-time.Minute), now.Add(time.Hour)), silence("s0", "expired", "done", now, now.Add(-time.Minute))}
	peer.silences = []map[string]any{silence("s1", "active", "new", now, now.Add(time.Hour))}
	code, out := call(t, m.list, "GET", "/api/v1/silences", "", "")
	list := out["silences"].([]any)
	if code != 200 || len(list) != 2 || list[0].(map[string]any)["comment"] != "new" || list[1].(map[string]any)["status"] != "expired" {
		t.Fatalf("list: %d %v", code, out)
	}

	alert := func(state string, silenced []string) map[string]any {
		return map[string]any{"fingerprint": "f1", "labels": map[string]string{"alertname": "DiskFull", "host": "web-01"}, "startsAt": now,
			"status": map[string]any{"state": state, "silencedBy": silenced, "inhibitedBy": []string{}}}
	}
	am.alerts = []map[string]any{alert("active", nil)}
	peer.alerts = []map[string]any{alert("suppressed", []string{"s1"})}
	code, out = call(t, m.preview, "POST", "/api/v1/silences/preview", `{"matchers":[{"name":"host","value":"web-01","is_equal":true}]}`, "")
	alerts := out["alerts"].([]any)
	if code != 200 || out["total"] != float64(1) || alerts[0].(map[string]any)["state"] != "suppressed" {
		t.Fatalf("preview: %d %v", code, out)
	}
	code, out = call(t, m.labels, "GET", "/api/v1/silences/labels", "", "")
	if code != 200 || len(out["labels"].(map[string]any)["host"].([]any)) != 1 {
		t.Fatalf("labels: %d %v", code, out)
	}
}

func TestExpire(t *testing.T) {
	am := newFakeAM(t)
	m, _ := newModule(t, am, nil)
	var refreshes int
	m.OnChange(func() { refreshes++ })
	if code, _ := call(t, m.expire, "DELETE", "/api/v1/silences/s1", "", "s1"); code != 204 || len(am.expired) != 1 || am.expired[0] != "s1" {
		t.Fatalf("expire: %d %v", code, am.expired)
	}
	if code, out := call(t, m.expire, "DELETE", "/api/v1/silences/missing", "", "missing"); code != 404 || out["code"] != "silences.not_found" {
		t.Fatalf("expire missing: %d %v", code, out)
	}
	am.Close()
	if code, out := call(t, m.expire, "DELETE", "/api/v1/silences/s1", "", "s1"); code != 502 || out["code"] != "silences.unreachable" {
		t.Fatalf("expire unreachable: %d %v", code, out)
	}
	if refreshes != 1 {
		t.Fatalf("expire triggered %d suppression refreshes, want 1 for the successful expiry", refreshes)
	}
}

type structuredRejectErr struct{ detail string }

func (e structuredRejectErr) Error() string  { return alertmanager.ErrRejected.Error() }
func (e structuredRejectErr) Detail() string { return e.detail }

func TestRejectedDetailStructuredAndJoined(t *testing.T) {
	if got := rejectedDetail(structuredRejectErr{detail: "structured matcher error"}); got != "structured matcher error" {
		t.Fatalf("structured detail = %q", got)
	}
	joined := errors.Join(errors.New("member 1 down"), fmt.Errorf("%w: bad matcher", alertmanager.ErrRejected))
	if got := rejectedDetail(joined); got != "bad matcher" {
		t.Fatalf("joined detail = %q, want bad matcher", got)
	}
}
