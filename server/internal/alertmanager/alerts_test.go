package alertmanager

import (
	"context"
	"errors"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"testing"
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
		{"fingerprint":"fp1","status":{"state":"active"}},
		{"fingerprint":"fp2","status":{"state":"suppressed"}}
	]`)}
	t.Run("unions all members", func(t *testing.T) {
		peer := alertMember(t, http.StatusOK, `[
			{"fingerprint":"fp2","status":{"state":"suppressed"}},
			{"fingerprint":"fp3","status":{"state":"unprocessed"}}
		]`)
		client := New(primary, []string{peer})
		got, err := client.ActiveFingerprints(ctx)
		want := map[string]struct{}{"fp1": {}, "fp2": {}, "fp3": {}}
		if err != nil || !maps.Equal(got, want) {
			t.Fatalf("fingerprints = %v, err = %v, want %v", got, err, want)
		}
	})
	t.Run("one failed member fails the lookup", func(t *testing.T) {
		peer := alertMember(t, http.StatusServiceUnavailable, "unavailable")
		client := New(primary, []string{peer})
		if got, err := client.ActiveFingerprints(ctx); err == nil || got != nil {
			t.Fatalf("fingerprints = %v, err = %v, want error and no fingerprints", got, err)
		}
		if got, err := client.Alerts(ctx, nil); err != nil || len(got) != 2 {
			t.Fatalf("Alerts = %v, err = %v, want two alerts from the responding member", got, err)
		}
	})
	t.Run("no configured member", func(t *testing.T) {
		client := New(sources{}, nil)
		if got, err := client.ActiveFingerprints(ctx); !errors.Is(err, ErrNotConfigured) || got != nil {
			t.Fatalf("fingerprints = %v, err = %v, want ErrNotConfigured", got, err)
		}
	})
}
