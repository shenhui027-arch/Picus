package main

import (
	"errors"
	"fmt"
	"testing"

	"picus/internal/edge"
)

func TestExitCode(t *testing.T) {
	for _, tt := range []struct {
		name string
		err  error
		want int
	}{
		{"success", nil, 0},
		{"revoked", edge.ErrRevoked, 3},
		{"wrapped revoked", fmt.Errorf("x: %w", edge.ErrRevoked), 3},
		{"other error", errors.New("x"), 1},
	} {
		t.Run(tt.name, func(t *testing.T) {
			if got := exitCode(tt.err); got != tt.want {
				t.Errorf("exitCode(%v) = %d, want %d", tt.err, got, tt.want)
			}
		})
	}
}
