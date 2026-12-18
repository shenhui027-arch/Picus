package store

import (
	"testing"
	"time"
)

func TestParsePoolConfigDefaultsAndOverrides(t *testing.T) {
	t.Run("defaults when omitted", func(t *testing.T) {
		cfg, err := parsePoolConfig("postgres://picus:pw@127.0.0.1:5432/picus?sslmode=disable")
		if err != nil {
			t.Fatal(err)
		}
		if cfg.MaxConns < 16 {
			t.Fatalf("MaxConns = %d, want >= 16", cfg.MaxConns)
		}
		if cfg.MaxConnLifetime != 30*time.Minute {
			t.Fatalf("MaxConnLifetime = %v, want 30m", cfg.MaxConnLifetime)
		}
		if cfg.MaxConnIdleTime != 5*time.Minute {
			t.Fatalf("MaxConnIdleTime = %v, want 5m", cfg.MaxConnIdleTime)
		}
		if cfg.HealthCheckPeriod != time.Minute {
			t.Fatalf("HealthCheckPeriod = %v, want 1m", cfg.HealthCheckPeriod)
		}
	})

	t.Run("respects explicit pool query params", func(t *testing.T) {
		cfg, err := parsePoolConfig("postgres://picus:pw@127.0.0.1:5432/picus?sslmode=disable&pool_max_conns=8&pool_max_conn_lifetime=10m&pool_max_conn_idle_time=2m&pool_health_check_period=30s")
		if err != nil {
			t.Fatal(err)
		}
		if cfg.MaxConns != 8 {
			t.Fatalf("MaxConns = %d, want 8", cfg.MaxConns)
		}
		if cfg.MaxConnLifetime != 10*time.Minute {
			t.Fatalf("MaxConnLifetime = %v, want 10m", cfg.MaxConnLifetime)
		}
		if cfg.MaxConnIdleTime != 2*time.Minute {
			t.Fatalf("MaxConnIdleTime = %v, want 2m", cfg.MaxConnIdleTime)
		}
		if cfg.HealthCheckPeriod != 30*time.Second {
			t.Fatalf("HealthCheckPeriod = %v, want 30s", cfg.HealthCheckPeriod)
		}
	})
}
