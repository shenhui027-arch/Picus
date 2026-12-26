package alertmanager

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"picus/internal/config"
)

type sources struct{ url string }

func TestApprovedSilenceDoesNotRetryAmbiguousPOST(t *testing.T) {
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/api/v2/silences" {
			t.Errorf("unexpected %s %s", r.Method, r.URL)
		}
		if calls.Add(1) == 1 {
			w.WriteHeader(http.StatusBadGateway)
			return
		}
		_, _ = w.Write([]byte(`{"silenceID":"duplicate"}`))
	}))
	defer server.Close()
	client := New(sources{url: server.URL}, []string{server.URL})
	if _, err := client.CreateSilenceOnce(t.Context(), NewSilence{}); err == nil || calls.Load() != 1 {
		t.Fatalf("single attempt: err=%v posts=%d", err, calls.Load())
	}
	calls.Store(0)
	if id, err := client.CreateSilence(t.Context(), NewSilence{}); err != nil || calls.Load() != 2 || id != "duplicate" {
		t.Fatalf("ordinary failover: id=%q err=%v posts=%d", id, err, calls.Load())
	}
}

func (s sources) Source(string) config.Component { return config.Component{URL: s.url} }

// member answers DELETE /api/v2/silence/{id} with status (0: the member is down).
func member(t *testing.T, status int) string {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodDelete || r.URL.Path != "/api/v2/silence/s1" {
			http.NotFound(w, r)
			return
		}
		w.WriteHeader(status)
	}))
	t.Cleanup(server.Close)
	if status == 0 {
		server.Close()
	}
	return server.URL
}

// #253: a member that has not heard of the silence yet must not stop it being ended on another.
func TestExpireSilenceAcrossMembers(t *testing.T) {
	cases := []struct {
		name         string
		first, other int
		want         func(error) bool
	}{
		{"404 then ended", http.StatusNotFound, http.StatusOK, func(err error) bool { return err == nil }},
		{"404 everywhere", http.StatusNotFound, http.StatusNotFound, func(err error) bool { return errors.Is(err, ErrSilenceNotFound) }},
		{"404 and one down", http.StatusNotFound, 0, func(err error) bool { return err != nil && !errors.Is(err, ErrSilenceNotFound) }},
		{"down then ended", 0, http.StatusOK, func(err error) bool { return err == nil }},
	}
	for _, c := range cases {
		client := New(sources{url: member(t, c.first)}, []string{member(t, c.other)})
		if err := client.ExpireSilence(context.Background(), "s1"); !c.want(err) {
			t.Errorf("%s: %v", c.name, err)
		}
	}
}
