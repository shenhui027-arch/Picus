package config

import (
	"os"
	"path/filepath"
	"testing"
)

func TestNativeInstallation(t *testing.T) {
	config := filepath.Join(t.TempDir(), "application.yaml")
	write := func(body string) {
		t.Helper()
		if err := os.WriteFile(config, []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
	}
	write("deploy: {ports: {http: '127.0.0.1:6080'}, observability: {bundled: false}}\n")
	t.Setenv("PICUS_NATIVE_HOME", "")
	if c, err := Load(config); err != nil || c.Listen != ":8080" || c.DataDir != "/data" {
		t.Fatalf("Compose defaults: %q %q %v", c.Listen, c.DataDir, err)
	}
	t.Setenv("PICUS_NATIVE_HOME", "/srv/picus")
	if c, err := Load(config); err != nil || c.Listen != "127.0.0.1:6080" ||
		c.DataDir != "/srv/picus/data" || c.EdgeDir != "/srv/picus/lib/edge" || c.RulesDir != "" {
		t.Fatalf("native paths: %q %q %q %v", c.Listen, c.DataDir, c.EdgeDir, err)
	}
	write("deploy: {ports: {http: '6080'}, observability: {bundled: false}}\n")
	if c, err := Load(config); err != nil || c.Listen != ":6080" {
		t.Fatalf("port-only bind: %q %v", c.Listen, err)
	}
	for _, home := range []string{"relative", "/", "/srv/../srv"} {
		t.Setenv("PICUS_NATIVE_HOME", home)
		if _, err := Load(config); err == nil {
			t.Fatalf("unexpected success: %s", home)
		}
	}
	t.Setenv("PICUS_NATIVE_HOME", "/srv/picus")
	for _, body := range []string{
		"deploy: {observability: {bundled: true}}",
		"deploy: {observability: {bundled: false}, data_dir: /opt/other}",
		"database: {password: '@DB_PASSWORD@'}\ndeploy: {observability: {bundled: false}}",
	} {
		write(body)
		if _, err := Load(config); err == nil {
			t.Fatalf("unexpected success: %s", body)
		}
	}
}
