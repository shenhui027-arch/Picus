package httpapi

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestFailFiltersContextCanceled(t *testing.T) {
	for _, tc := range []struct {
		name string
		err  error
	}{
		{name: "direct", err: context.Canceled},
		{name: "wrapped", err: fmt.Errorf("query interrupted: %w", context.Canceled)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var logs bytes.Buffer
			log := slog.New(slog.NewTextHandler(&logs, nil))
			w := httptest.NewRecorder()
			r := httptest.NewRequest(http.MethodGet, "/api/v1/topology/graph", nil)

			Fail(log, w, r, tc.err)

			if logs.Len() != 0 {
				t.Fatalf("expected no error log for canceled request, got %q", logs.String())
			}
			if w.Body.Len() != 0 {
				t.Fatalf("expected empty response body for canceled request, got %q", w.Body.String())
			}
		})
	}

	t.Run("real error logs and returns 500", func(t *testing.T) {
		var logs bytes.Buffer
		log := slog.New(slog.NewTextHandler(&logs, nil))
		w := httptest.NewRecorder()
		r := httptest.NewRequest(http.MethodGet, "/api/v1/topology/graph", nil)

		Fail(log, w, r, errors.New("db down"))

		if !strings.Contains(logs.String(), "request failed") {
			t.Fatalf("expected error log, got %q", logs.String())
		}
		if w.Code != http.StatusInternalServerError || !strings.Contains(w.Body.String(), `"code":"server.internal"`) {
			t.Fatalf("status=%d body=%q", w.Code, w.Body.String())
		}
	})
}
