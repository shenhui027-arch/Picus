package alertmanager

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"picus/internal/httpapi"
)

func alertMember(t *testing.T, status int, body string) string {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != "/api/v2/alerts" {
			http.NotFound(w, r)
			return
		}
		query := r.URL.Query()
		if len(query) != 4 || query.Get("active") != "true" || query.Get("silenced") != "true" ||
			query.Get("inhibited") != "true" || query.Get("unprocessed") != "true" {
			t.Errorf("unexpected alert query: %v", query)
			http.Error(w, "unexpected alert query", http.StatusBadRequest)
			return
		}
		w.WriteHeader(status)
		_, _ = io.WriteString(w, body)
	}))
	t.Cleanup(server.Close)
	return server.URL
}

func TestActiveFingerprints(t *testing.T) {
	ctx := context.Background()
	primary := sources{url: alertMember(t, http.StatusOK, `[
		{"fingerprint":"fp1","startsAt":"2026-11-12T10:00:00Z","status":{"state":"active"}},
		{"fingerprint":"fp2","startsAt":"2026-11-12T10:00:00.123Z","status":{"state":"active"}},
		{"fingerprint":"fp4","status":{"state":"suppressed","silencedBy":["s1"],"inhibitedBy":["i1"]}}
	]`)}
	t.Run("unions all members", func(t *testing.T) {
		peer := alertMember(t, http.StatusOK, `[
			{"fingerprint":"fp1","startsAt":"2026-11-12T10:30:00Z","status":{"state":"suppressed","silencedBy":["new"]}},
			{"fingerprint":"fp2","startsAt":"2026-11-12T18:00:00.123+08:00","status":{"state":"suppressed"}},
			{"fingerprint":"fp3","status":{"state":"unprocessed"}},
			{"fingerprint":"fp4","status":{"state":"suppressed","silencedBy":["s1","s2"],"inhibitedBy":["i1","i2"]}}
		]`)
		client := New(primary, []string{peer})
		got, err := client.ActiveFingerprints(ctx)
		start := time.Date(2026, 11, 12, 10, 0, 0, 0, time.UTC)
		oldRound, newRound := got["fp1"][start], got["fp1"][start.Add(30*time.Minute)]
		sameRound := got["fp2"][start.Add(123*time.Millisecond)]
		oneMember, bothMembers := got["fp3"][time.Time{}], got["fp4"][time.Time{}]
		if err != nil || len(got) != 4 || len(got["fp1"]) != 2 ||
			!oldRound.Uncertain || oldRound.State != "active" || len(oldRound.SilencedBy) != 0 ||
			!newRound.Uncertain || newRound.State != "suppressed" || !slices.Equal(newRound.SilencedBy, []string{"new"}) ||
			len(got["fp2"]) != 1 || sameRound.Uncertain || sameRound.State != "suppressed" ||
			!oneMember.Uncertain || oneMember.State != "unprocessed" || bothMembers.Uncertain || bothMembers.State != "suppressed" ||
			!slices.Equal(bothMembers.SilencedBy, []string{"s1", "s2"}) || !slices.Equal(bothMembers.InhibitedBy, []string{"i1", "i2"}) {
			t.Fatalf("unexpected merged alerts: %v, err = %v", got, err)
		}
	})
	t.Run("matches a stored microsecond timestamp to the API round", func(t *testing.T) {
		got, err := New(primary, nil).ActiveFingerprints(ctx)
		local := time.Date(2026, 11, 12, 10, 0, 0, 123456000, time.UTC)
		if round, ok := got.Lookup("fp2", local); err != nil || !ok || round.Uncertain || round.State != "active" {
			t.Fatalf("round for local start %v = %+v, found=%v err=%v", local, round, ok, err)
		}
	})
	t.Run("one failed member fails the lookup", func(t *testing.T) {
		peer := alertMember(t, http.StatusServiceUnavailable, "unavailable")
		client := New(primary, []string{peer})
		if got, err := client.ActiveFingerprints(ctx); err == nil || got != nil {
			t.Fatalf("fingerprints = %v, err = %v, want error and no fingerprints", got, err)
		}
		if got, err := client.Alerts(ctx, nil); err != nil || len(got) != 3 {
			t.Fatalf("Alerts = %v, err = %v, want three alerts from the responding member", got, err)
		}
	})
	t.Run("no configured member", func(t *testing.T) {
		client := New(sources{}, nil)
		if got, err := client.ActiveFingerprints(ctx); !errors.Is(err, ErrNotConfigured) || got != nil {
			t.Fatalf("fingerprints = %v, err = %v, want ErrNotConfigured", got, err)
		}
	})
	t.Run("hardened transport and bounded response body", func(t *testing.T) {
		client := New(primary, nil)
		tr := client.http.Transport.(*http.Transport)
		if tr.Proxy != nil || client.http.Timeout <= 0 {
			t.Fatalf("transport hardening: Proxy=%v Timeout=%v", tr.Proxy != nil, client.http.Timeout)
		}
		if err := httpapi.SafeDialControl("tcp", "169.254.169.254:80", nil); err == nil {
			t.Fatal("expected metadata IP to be blocked")
		}
		if err := httpapi.SafeDialControl("tcp", "0.0.0.0:80", nil); err == nil {
			t.Fatal("expected unspecified IP to be blocked")
		}
		if err := httpapi.SafeDialControl("tcp", "127.0.0.1:9093", nil); err != nil {
			t.Fatalf("expected loopback IP to be allowed: %v", err)
		}
		oversize := alertMember(t, http.StatusOK, `[{"fingerprint":"`+strings.Repeat("a", maxResponseBytes+10)+`"}]`)
		if _, err := New(sources{url: oversize}, nil).Alerts(ctx, nil); err == nil {
			t.Fatal("expected oversized response body to fail")
		}
	})
}
