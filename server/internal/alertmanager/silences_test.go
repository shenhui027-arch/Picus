package alertmanager

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"picus/internal/config"
)

type sources struct{ url string }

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
