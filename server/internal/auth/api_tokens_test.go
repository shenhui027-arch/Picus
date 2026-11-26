package auth

import (
	"context"
	"errors"
	"testing"
	"time"
)

func TestAPITokenCreationRejectsInvalidInput(t *testing.T) {
	now := time.Now()
	for _, tc := range []struct {
		name      string
		scopes    []string
		expiresAt time.Time
		want      error
	}{
		{" ", nil, now.Add(time.Hour), ErrInvalidAPITokenName},
		{"script\x00name", nil, now.Add(time.Hour), ErrInvalidAPITokenName},
		{"script", nil, time.Time{}, ErrInvalidAPITokenExpiry},
		{"script", nil, now.Add(-time.Hour), ErrInvalidAPITokenExpiry},
		{"script", nil, now.Add(366 * 24 * time.Hour), ErrInvalidAPITokenExpiry},
		{"script", []string{"actions"}, now.Add(time.Hour), ErrInvalidAPITokenScope},
		{"script", []string{ScopeReports, ScopeReports}, now.Add(time.Hour), ErrInvalidAPITokenScope},
	} {
		// Validation has to run before generating or storing a credential.
		_, token, err := (&Service{}).CreateAPIToken(context.Background(), User{}, tc.name, tc.scopes, tc.expiresAt)
		if token != "" || !errors.Is(err, tc.want) {
			t.Errorf("input %q / %v / %s: got %v, want %v", tc.name, tc.scopes, tc.expiresAt, err, tc.want)
		}
	}
}
