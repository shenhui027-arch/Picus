package alertmanager

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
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
		{"fingerprint":"fp2","status":{"state":"active"}},
		{"fingerprint":"fp4","status":{"state":"suppressed","silencedBy":["s1"],"inhibitedBy":["i1"]}}
	]`)}
	t.Run("unions all members", func(t *testing.T) {
		peer := alertMember(t, http.StatusOK, `[
			{"fingerprint":"fp2","status":{"state":"suppressed"}},
			{"fingerprint":"fp3","status":{"state":"unprocessed"}},
			{"fingerprint":"fp4","status":{"state":"suppressed","silencedBy":["s1","s2"],"inhibitedBy":["i1","i2"]}}
		]`)
		client := New(primary, []string{peer})
		got, err := client.ActiveFingerprints(ctx)
		if err != nil || len(got) != 4 || got["fp1"].State != "active" ||
			got["fp2"].State != "suppressed" || got["fp3"].State != "unprocessed" || got["fp4"].State != "suppressed" ||
			!slices.Equal(got["fp4"].SilencedBy, []string{"s1", "s2"}) || !slices.Equal(got["fp4"].InhibitedBy, []string{"i1", "i2"}) {
			t.Fatalf("unexpected merged alerts: %v, err = %v", got, err)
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
}
