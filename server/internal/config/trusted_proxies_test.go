package config

import (
	"strings"
	"testing"
)

func TestTrustedProxiesValidation(t *testing.T) {
	cfg, err := Parse([]byte("server:\n  trusted_proxies:\n    - 127.0.0.1\n    - 10.0.0.0/8\n"))
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(cfg.Server.TrustedProxies) != 2 {
		t.Fatalf("trusted_proxies = %v, want 2", cfg.Server.TrustedProxies)
	}

	if _, err := Parse([]byte("server:\n  trusted_proxies:\n    - not-an-ip\n")); err == nil || !strings.Contains(err.Error(), "server.trusted_proxies") {
		t.Fatalf("expected invalid trusted_proxies error, got %v", err)
	}
}
