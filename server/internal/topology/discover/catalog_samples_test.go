package discover

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	filecatalog "picus/internal/catalog"
	"picus/internal/catalog/catalogtest"
	"picus/internal/topology/catalog"
)

func TestBuiltinCatalogSamples(t *testing.T) {
	files, err := catalog.BuiltinFiles()
	if err != nil {
		t.Fatal(err)
	}
	catalogtest.RunSamples(t, files, func(f catalog.Family) []catalog.Sample { return f.Samples }, func(s catalog.Sample) error {
		process := s.Process
		if s.MainClass != "" {
			process = s.MainClass
		}
		wantRole := s.ExpectRole
		var infraErr error
		switch {
		case wantRole == catalog.InfraDaemon:
			if !InfrastructureProcess(process) {
				infraErr = fmt.Errorf("%q was not identified as an infrastructure process", process)
			}
			wantRole = ""
		case wantRole == "" && s.Expect != "":
			wantRole = RoleMiddleware
		}
		got := recognizeProcess(catalog.Active(), process, s.Image, s.Ports)
		if got.Role != wantRole || got.Subtype != s.Expect || got.Monitors != s.ExpectMonitors {
			return errors.Join(infraErr, fmt.Errorf("%+v: got %+v, want role %q subtype %q monitors %q",
				s, got, wantRole, s.Expect, s.ExpectMonitors))
		}
		return infraErr
	})
}

func TestSiteComponentRecognition(t *testing.T) {
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, catalog.SiteDir), 0o755); err != nil {
		t.Fatal(err)
	}
	for name, body := range map[string]string{
		"10-acme.yaml": `
family: acme-cache
kind: middleware
protocol_family: redis
aliases: [acme-kv]
match: {process: ["acme-cache-server*"]}
`,
		"20-starrocks.yaml": `
- family: starrocks
  roles:
    - role: FE
      match: {image: ["registry.local/bigdata/sr-fe:3.3"]}
`,
	} {
		if err := os.WriteFile(filepath.Join(root, catalog.SiteDir, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	previous := catalog.Active()
	t.Cleanup(func() { catalog.Use(previous) })
	if err := filecatalog.Activate(root); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		signals                 ListenerSignals
		role, subtype, monitors string
	}{
		{ListenerSignals{Process: "acme-cache-serv", Port: 13306}, RoleMiddleware, "acme-cache", ""},
		{ListenerSignals{Process: "acme-kv_exporter", Port: 9100}, RoleCollector, "", "acme-cache"},
		{ListenerSignals{Process: "acme-kv"}, RoleUnidentified, "acme-cache", ""},
		{ListenerSignals{Image: "registry.local/bigdata/sr-fe:3.3", Port: 18030}, RoleMiddleware, "starrocks_fe", ""},
		{ListenerSignals{Image: "other.local/bigdata/sr-fe:3.3", Port: 18030}, "", "", ""},
	} {
		got := RecognizeListener(tc.signals)
		if got.Role != tc.role || got.Subtype != tc.subtype || got.Monitors != tc.monitors {
			t.Errorf("%+v: got %+v, want role %q subtype %q monitors %q", tc.signals, got, tc.role, tc.subtype, tc.monitors)
		}
	}
	if got := SubtypeFamily("acme-cache"); got != "redis" {
		t.Errorf("protocol family = %q", got)
	}
}
