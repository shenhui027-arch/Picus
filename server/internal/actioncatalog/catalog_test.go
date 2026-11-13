package actioncatalog

import (
	"errors"
	"reflect"
	"testing"
)

func TestCommands(t *testing.T) {
	tests := []struct {
		name     string
		action   string
		params   map[string]string
		want     [][]string
		badParam string // the parameter the error names; empty when the call succeeds
	}{
		{name: "unit gets the service suffix", action: "service.restart", params: map[string]string{"unit": "nginx"},
			want: [][]string{{"systemctl", "restart", "--", "nginx.service"}, {"systemctl", "is-active", "--", "nginx.service"}}},
		{name: "templated unit", action: "service.restart", params: map[string]string{"unit": "getty@tty1.service"},
			want: [][]string{{"systemctl", "restart", "--", "getty@tty1.service"}, {"systemctl", "is-active", "--", "getty@tty1.service"}}},
		{name: "unit with a shell separator", action: "service.restart", params: map[string]string{"unit": "a;b"}, badParam: "unit"},
		{name: "unit that is an option", action: "service.restart", params: map[string]string{"unit": "--force"}, badParam: "unit"},
		{name: "unit with a space", action: "service.restart", params: map[string]string{"unit": "a b"}, badParam: "unit"},
		{name: "unit with a slash", action: "service.restart", params: map[string]string{"unit": "../x"}, badParam: "unit"},
		{name: "missing unit", action: "service.restart", params: nil, badParam: "unit"},
		{name: "extra parameter", action: "service.restart", params: map[string]string{"unit": "nginx", "now": "1"}, badParam: "now"},

		{name: "cleanup below a root", action: "files.cleanup", params: map[string]string{"dir": "/var/log/app", "older_than_days": "7"},
			want: [][]string{{"find", "/var/log/app", "-xdev", "-type", "f", "-mtime", "+7", "-print", "-delete"}}},
		{name: "tmp itself", action: "files.cleanup", params: map[string]string{"dir": "/tmp", "older_than_days": "1"},
			want: [][]string{{"find", "/tmp", "-xdev", "-type", "f", "-mtime", "+1", "-print", "-delete"}}},
		{name: "a root other than tmp itself", action: "files.cleanup", params: map[string]string{"dir": "/var/log", "older_than_days": "7"}, badParam: "dir"},
		{name: "path traversal", action: "files.cleanup", params: map[string]string{"dir": "/var/log/../../etc", "older_than_days": "7"}, badParam: "dir"},
		{name: "dot dot in a name", action: "files.cleanup", params: map[string]string{"dir": "/tmp/a..b", "older_than_days": "7"}, badParam: "dir"},
		{name: "unclean path", action: "files.cleanup", params: map[string]string{"dir": "/tmp/a/", "older_than_days": "7"}, badParam: "dir"},
		{name: "relative path", action: "files.cleanup", params: map[string]string{"dir": "tmp/a", "older_than_days": "7"}, badParam: "dir"},
		{name: "prefix that is not a parent", action: "files.cleanup", params: map[string]string{"dir": "/tmpfoo", "older_than_days": "7"}, badParam: "dir"},
		{name: "root", action: "files.cleanup", params: map[string]string{"dir": "/", "older_than_days": "7"}, badParam: "dir"},
		{name: "outside the roots", action: "files.cleanup", params: map[string]string{"dir": "/etc", "older_than_days": "7"}, badParam: "dir"},
		{name: "control character", action: "files.cleanup", params: map[string]string{"dir": "/tmp/a\nb", "older_than_days": "7"}, badParam: "dir"},
		{name: "days below range", action: "files.cleanup", params: map[string]string{"dir": "/tmp", "older_than_days": "0"}, badParam: "older_than_days"},
		{name: "days above range", action: "files.cleanup", params: map[string]string{"dir": "/tmp", "older_than_days": "3651"}, badParam: "older_than_days"},
		{name: "days with a sign", action: "files.cleanup", params: map[string]string{"dir": "/tmp", "older_than_days": "+7"}, badParam: "older_than_days"},
		{name: "days not a number", action: "files.cleanup", params: map[string]string{"dir": "/tmp", "older_than_days": "7 -o"}, badParam: "older_than_days"},

		{name: "diagnostics", action: "diag.collect", params: map[string]string{},
			want: [][]string{{"uname", "-a"}, {"uptime"}, {"df", "-h"}, {"free", "-m"}, {"ps", "aux"}}},
		{name: "diagnostics take no parameters", action: "diag.collect", params: map[string]string{"x": "1"}, badParam: "x"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := Commands(tt.action, tt.params)
			if tt.badParam != "" {
				var pe *ParamError
				if !errors.As(err, &pe) || pe.Param != tt.badParam {
					t.Fatalf("want a ParamError for %q, got %v (commands %q)", tt.badParam, err, got)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(got, tt.want) {
				t.Fatalf("got %q, want %q", got, tt.want)
			}
		})
	}
}

func TestUnknownAction(t *testing.T) {
	if _, err := Commands("shell.exec", map[string]string{"cmd": "rm -rf /"}); !errors.Is(err, ErrUnknownAction) {
		t.Fatalf("got %v", err)
	}
}
