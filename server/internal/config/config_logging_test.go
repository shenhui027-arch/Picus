package config

import (
	"strings"
	"testing"
)

func TestLoggingPolicy(t *testing.T) {
	t.Setenv("PICUS_NATIVE_HOME", "")
	legacy, err := Parse(nil)
	if err != nil {
		t.Fatal(err)
	}
	for key, want := range map[string]string{
		"logging.file.enabled": "false", "logging.file.directory": "/var/log/picus",
		"logging.file.max_size_mb": "50", "logging.file.max_backups": "3", "logging.file.max_age_days": "14",
	} {
		if got, err := legacy.Lookup(key); err != nil || got != want {
			t.Fatalf("%s = %q, %v", key, got, err)
		}
	}
	for _, bad := range []string{
		"directory: /data", "directory: /var/log/../log/picus", "max_size_mb: 0", "max_age_days: -1", "max_backups: 0",
	} {
		if _, err := Parse([]byte("logging:\n  file:\n    " + bad + "\n")); err == nil || !strings.Contains(err.Error(), "logging.file.") {
			t.Errorf("accepted invalid logging setting %q or unhelpful error: %v", bad, err)
		}
	}
	if _, err := Parse([]byte("logging:\n  level: verbose\n")); err == nil {
		t.Fatal("accepted invalid log level")
	}
	t.Setenv("PICUS_NATIVE_HOME", "/opt/my-picus")
	native, err := Parse([]byte("logging:\n  level: warn\n  file:\n    enabled: true\n"))
	if err != nil || native.Logging.File.Directory != "/opt/my-picus/logs/picus" || !native.Logging.File.Enabled {
		t.Fatalf("native config %v, %v", native.Logging, err)
	}
}
