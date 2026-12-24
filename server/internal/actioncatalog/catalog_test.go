package actioncatalog

import (
	"errors"
	"reflect"
	"testing"
)

func TestSteps(t *testing.T) {
	restart := func(unit string) []Step {
		return []Step{
			{Exec: []string{"systemctl", "restart", "--", unit}},
			{Builtin: BuiltinWaitActive, Args: map[string]string{"unit": unit, "timeout_seconds": "30"}},
		}
	}
	cleanup := func(dir, days string) []Step {
		return []Step{{Builtin: BuiltinCleanup, Args: map[string]string{"dir": dir, "older_than_days": days,
			"recursive": "true", "follow_links": "false", "cross_filesystems": "false", "removes": "files"}}}
	}
	tests := []struct {
		name     string
		action   string
		params   map[string]string
		want     []Step
		badParam string // the parameter the error names; empty when the call succeeds
	}{
		{name: "unit gets the service suffix", action: "service.restart", params: map[string]string{"unit": "nginx"}, want: restart("nginx.service")},
		{name: "templated unit", action: "service.restart", params: map[string]string{"unit": "app@1.service"}, want: restart("app@1.service")},
		{name: "unit with a shell separator", action: "service.restart", params: map[string]string{"unit": "a;b"}, badParam: "unit"},
		{name: "unit that is an option", action: "service.restart", params: map[string]string{"unit": "--force"}, badParam: "unit"},
		{name: "unit with a slash", action: "service.restart", params: map[string]string{"unit": "../x"}, badParam: "unit"},
		{name: "not a service", action: "service.restart", params: map[string]string{"unit": "poweroff.target"}, badParam: "unit"},
		{name: "denied unit", action: "service.restart", params: map[string]string{"unit": "systemd-poweroff"}, badParam: "unit"},
		{name: "missing unit", action: "service.restart", params: nil, badParam: "unit"},
		{name: "extra parameter", action: "service.restart", params: map[string]string{"unit": "nginx", "now": "1"}, badParam: "now"},

		// Any clean absolute directory passes here: which ones may be cleaned is the Edge's Scope.
		{name: "cleanup", action: "files.cleanup", params: map[string]string{"dir": "/srv/app/cache", "older_than_days": "7"}, want: cleanup("/srv/app/cache", "7")},
		{name: "dot dot in a name", action: "files.cleanup", params: map[string]string{"dir": "/tmp/a..b", "older_than_days": "7"}, want: cleanup("/tmp/a..b", "7")},
		{name: "path traversal", action: "files.cleanup", params: map[string]string{"dir": "/var/log/../../etc", "older_than_days": "7"}, badParam: "dir"},
		{name: "unclean path", action: "files.cleanup", params: map[string]string{"dir": "/tmp/a/", "older_than_days": "7"}, badParam: "dir"},
		{name: "relative path", action: "files.cleanup", params: map[string]string{"dir": "tmp/a", "older_than_days": "7"}, badParam: "dir"},
		{name: "root", action: "files.cleanup", params: map[string]string{"dir": "/", "older_than_days": "7"}, badParam: "dir"},
		{name: "control character", action: "files.cleanup", params: map[string]string{"dir": "/tmp/a\nb", "older_than_days": "7"}, badParam: "dir"},
		{name: "days below range", action: "files.cleanup", params: map[string]string{"dir": "/tmp", "older_than_days": "0"}, badParam: "older_than_days"},
		{name: "days above range", action: "files.cleanup", params: map[string]string{"dir": "/tmp", "older_than_days": "3651"}, badParam: "older_than_days"},
		{name: "days with a sign", action: "files.cleanup", params: map[string]string{"dir": "/tmp", "older_than_days": "+7"}, badParam: "older_than_days"},

		{name: "docker restart valid name", action: "docker.restart", params: map[string]string{"container": "app_api-1.0"}, want: []Step{
			{Exec: []string{"docker", "restart", "--", "app_api-1.0"}},
		}},
		{name: "docker restart shell separator", action: "docker.restart", params: map[string]string{"container": "app;id"}, badParam: "container"},
		{name: "docker restart flag injection", action: "docker.restart", params: map[string]string{"container": "--force"}, badParam: "container"},
		{name: "docker restart path traversal", action: "docker.restart", params: map[string]string{"container": "../app"}, badParam: "container"},
		{name: "docker restart denied picus container", action: "docker.restart", params: map[string]string{"container": "picus-server"}, badParam: "container"},
		{name: "docker restart missing container", action: "docker.restart", params: nil, badParam: "container"},

		{name: "diagnostics", action: "diag.collect", params: map[string]string{}, want: []Step{
			{Exec: []string{"uname", "-a"}}, {Exec: []string{"uptime"}}, {Exec: []string{"df", "-h"}}, {Exec: []string{"free", "-m"}},
			{Builtin: BuiltinProcesses},
		}},
		{name: "diagnostics take no parameters", action: "diag.collect", params: map[string]string{"x": "1"}, badParam: "x"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := Steps(tt.action, tt.params)
			if tt.badParam != "" {
				var pe *ParamError
				if !errors.As(err, &pe) || pe.Param != tt.badParam {
					t.Fatalf("want a ParamError for %q, got %v (steps %+v)", tt.badParam, err, got)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(got, tt.want) {
				t.Fatalf("got %+v, want %+v", got, tt.want)
			}
		})
	}
	if _, err := Steps("shell.exec", map[string]string{"cmd": "rm -rf /"}); !errors.Is(err, ErrUnknownAction) {
		t.Fatalf("unknown action: %v", err)
	}
}

func TestScope(t *testing.T) {
	s, err := ParseScope(true, "nginx, app-*,worker@1", "/srv/cache", "gw:8443")
	if err != nil {
		t.Fatal(err)
	}
	for unit, want := range map[string]bool{
		"nginx.service":    true,
		"app-api.service":  true,
		"app.service":      false, // the wildcard is a prefix of the name, "app-"
		"worker@1.service": true,
		"worker@2.service": false,
		"redis.service":    false,
		// Built-in denials win over any list.
		"systemd-poweroff.service": false,
		"dbus.service":             false,
		"picus-edge.service":       false,
	} {
		if got := s.AllowsUnit(unit); got != want {
			t.Errorf("AllowsUnit(%q) = %v, want %v", unit, got, want)
		}
	}
	for _, bad := range []string{"systemd-*", "*", "dbus", "getty@tty1", "a;b", "x.socket"} {
		if _, err := ParseScope(true, bad, "", ""); err == nil {
			t.Errorf("ParseScope accepted unit entry %q", bad)
		}
	}
	for _, bad := range []string{"/", "relative", "/a/../b"} {
		if _, err := ParseScope(true, "", bad, ""); err == nil {
			t.Errorf("ParseScope accepted clean dir %q", bad)
		}
	}

	for _, tc := range []struct {
		action string
		params map[string]string
		want   string
	}{
		{"service.restart", map[string]string{"unit": "nginx"}, ""},
		{"service.restart", map[string]string{"unit": "systemd-logind"}, ReasonUnitNotAllowed},
		{"files.cleanup", map[string]string{"dir": "/srv/cache/a"}, ""},
		{"files.cleanup", map[string]string{"dir": "/srv/cachex"}, ReasonDirNotAllowed},
		{"diag.collect", nil, ""},
	} {
		if got := s.Check(tc.action, tc.params); got != tc.want {
			t.Errorf("Check(%s %v) = %q, want %q", tc.action, tc.params, got, tc.want)
		}
	}
	if got := (Scope{}).Check("diag.collect", nil); got != ReasonActionsDisabled {
		t.Errorf("zero scope: %q", got)
	}

	for target, want := range map[string]bool{"gw:8443": true, "GW:8443": true, "gw:443": false, "localhost:9": true, "127.1.2.3:443": true, "[::1]:443": true, "10.0.0.1:22": false} {
		if got := s.AllowsCertTarget(target); got != want {
			t.Errorf("AllowsCertTarget(%q) = %v, want %v", target, got, want)
		}
	}

	// Empty container scope refuses docker.restart by default.
	if got := s.Check("docker.restart", map[string]string{"container": "app-api"}); got != ReasonContainerNotAllowed {
		t.Errorf("Check(docker.restart) with empty container scope = %q, want %q", got, ReasonContainerNotAllowed)
	}
	if err := ParseContainerScope(&s, "redis, app-*"); err != nil {
		t.Fatal(err)
	}
	for container, want := range map[string]bool{
		"redis":        true,
		"app-api":      true,
		"app":          false,
		"postgres":     false,
		"picus":        false,
		"picus-server": false,
		"picus_edge":   false,
	} {
		if got := s.AllowsContainer(container); got != want {
			t.Errorf("AllowsContainer(%q) = %v, want %v", container, got, want)
		}
	}
	for _, bad := range []string{"picus", "picus-*", "*", "--force", "a;b", "a/b"} {
		var tmp Scope
		if err := ParseContainerScope(&tmp, bad); err == nil {
			t.Errorf("ParseContainerScope accepted %q", bad)
		}
	}
	if got := s.Check("docker.restart", map[string]string{"container": "app-worker"}); got != "" {
		t.Errorf("Check(docker.restart allowed) = %q, want empty", got)
	}
	if got := s.Check("docker.restart", map[string]string{"container": "postgres"}); got != ReasonContainerNotAllowed {
		t.Errorf("Check(docker.restart unallowed) = %q, want %q", got, ReasonContainerNotAllowed)
	}
	if got := (Scope{}).Check("docker.restart", map[string]string{"container": "redis"}); got != ReasonActionsDisabled {
		t.Errorf("Check(docker.restart disabled) = %q, want %q", got, ReasonActionsDisabled)
	}
}
