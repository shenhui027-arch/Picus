package actioncatalog

import (
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"testing"
)

// The change actions are not proposable on their own: List (the approvals page, the AI,
// workflows) leaves them out, ListAll and Lookup have them.
func TestChangeActionsAreChangeOnly(t *testing.T) {
	for _, id := range []string{"package.switch_version", "service.reload", "config.backup", "config.apply", "config.restore"} {
		a, ok := Lookup(id)
		if !ok || !a.ChangeOnly {
			t.Errorf("%s: registered %v, change only %v", id, ok, a.ChangeOnly)
		}
		for _, listed := range List() {
			if listed.ID == id {
				t.Errorf("%s is in List", id)
			}
		}
	}
	if len(ListAll()) != len(List())+5 {
		t.Errorf("ListAll %d, List %d", len(ListAll()), len(List()))
	}
}

// Every change action has an approval class: none of them may ever be covered by a group approval.
func TestChangeActionsAlwaysPerHost(t *testing.T) {
	for _, id := range []string{"package.switch_version", "service.reload", "config.backup", "config.apply", "config.restore", "service.restart"} {
		if a, _ := Lookup(id); !a.PerHostAlways() {
			t.Errorf("%s may be group-approved", id)
		}
	}
	if a, _ := Lookup("diag.collect"); a.PerHostAlways() {
		t.Error("diag.collect has an approval class")
	}
}

// ChangeSteps requires the runtime parameters Steps lets a plan leave out.
func TestChangeStepsRequiresRuntimeParams(t *testing.T) {
	check := func(action string, params map[string]string, missing string) {
		t.Helper()
		if _, err := Steps(action, params); err != nil {
			t.Fatalf("plan %s: %v", action, err)
		}
		var bad *ParamError
		if _, err := ChangeSteps(action, params); !errors.As(err, &bad) || bad.Param != missing || bad.Reason != "required" {
			t.Fatalf("runtime %s without %s: %v", action, missing, err)
		}
	}
	check("package.switch_version", map[string]string{"package": "example", "from_version": "1.0", "to_version": "2.0"}, "artifact")
	apply := map[string]string{"root": "/etc/example", "file": "app.conf", "fields": `{"workers":"4"}`}
	check("config.apply", apply, "baseline")
	apply["baseline"] = strings.Repeat("a", 64)
	check("config.apply", apply, "backup_id")
	for _, id := range []string{"files.cleanup", "diag.collect"} {
		if _, err := ChangeSteps(id, nil); !errors.Is(err, ErrNotChangeAction) {
			t.Errorf("ordinary-only action %s: %v", id, err)
		}
	}
	if _, err := ChangeSteps("missing.action", nil); !errors.Is(err, ErrUnknownAction) {
		t.Fatalf("missing action: %v", err)
	}
}

func TestServiceRestartSharesCatalogSteps(t *testing.T) {
	a, ok := Lookup("service.restart")
	if !ok || a.ChangeOnly || !a.SupportsChange() || !a.PerHostAlways() {
		t.Fatalf("restart action: %+v", a)
	}
	params := map[string]string{"unit": "worker"}
	want, err := Steps(a.ID, params)
	if err != nil {
		t.Fatal(err)
	}
	if got, err := ChangeSteps(a.ID, params); err != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("change steps = %v, %v, want %v", got, err, want)
	}
}

// Out-of-range parameters (越界参数) are refused by kind, naming the parameter, never the value.
func TestChangeParamKinds(t *testing.T) {
	many := map[string]string{}
	for i := range MaxConfigFields + 1 {
		many[fmt.Sprintf("field%d", i)] = "value"
	}
	manyJSON, err := json.Marshal(many)
	if err != nil {
		t.Fatal(err)
	}
	invalid := map[string][]string{
		KindPackage: {"-x", "a b", "package;id"},
		KindVersion: {"1.2/3", "", strings.Repeat("1", 129), "1:2:3"},
		KindDigest:  {strings.Repeat("A", 64), strings.Repeat("a", 63)},
		KindRelFile: {"../x", "/etc/x", "a//b", "a\nb", "."},
		KindFields: {
			"not JSON", string(manyJSON), `{"x":"a;b"}`, `{"x":"a#b"}`, `{"x":"a{b"}`, `{"x":"a\"b"}`,
			`{"x":"a\nb"}`, `{"x":"` + strings.Repeat("a", MaxConfigFieldValue+1) + `"}`, `{"x":1}`,
			`{"x":null}`, `{}`, `null`,
		},
		KindBackupID: {"bk-1234", "bk-" + strings.Repeat("A", 32)},
	}
	for kind, examples := range invalid {
		for _, raw := range examples {
			if value, reason := checkChangeKind(Param{Kind: kind}, raw); value != "" || reason == "" {
				t.Errorf("%s allowed %q", kind, raw)
			}
		}
	}
	canonical, err := CanonicalFields(` { "z":"4", "a":"2" }`)
	if err != nil || canonical != `{"a":"2","z":"4"}` {
		t.Fatalf("canonical fields: %q, %v", canonical, err)
	}
	if again, err := CanonicalFields(canonical); err != nil || again != canonical {
		t.Fatalf("canonical fields changed on repeat: %q, %v", again, err)
	}
}

// --action-config refuses fields that load code, widen privileges or leave the file's directory.
func TestParseConfigGrants(t *testing.T) {
	grants, err := ParseConfigGrants("nginx:/etc/app/main.conf=worker_processes|worker_connections,redis:/etc/app/cache.conf=maxmemory,properties:/etc/app/service.properties=log.retention.*")
	if err != nil || len(grants) != 3 || !grants[0].AllowsField("worker_connections") ||
		!grants[1].AllowsField("maxmemory") || !grants[2].AllowsField("log.retention.hours") ||
		grants[2].AllowsField("log.retention.callback.class") {
		t.Fatalf("grants: %+v, %v", grants, err)
	}
	for format, names := range map[string][]string{
		FormatNginx:      {"load_module", "include", "USER", "lua_package_path", "set_by_lua_file", "perl_modules", "js_import", "ssl_certificate_key", "error_log"},
		FormatRedis:      {"loadmodule", "dir", "rename-command", "dbfilename", "requirepass", "masterauth", "aclfile", "include", "lo*"},
		FormatProperties: {"provider.class", "listeners", "advertised.listeners", "log.dirs", "ssl.enabled", "client.sasl.service", "client.password", "authorizer.test", "plugin.x", "adv*"},
	} {
		for _, name := range names {
			if _, err := ParseConfigGrants(format + ":/etc/app/main.conf=" + name); err == nil {
				t.Errorf("allowed %s/%s", format, name)
			}
		}
	}
	for _, raw := range []string{"nginx:main.conf=workers", "toml:/etc/app/main.conf=workers", "nginx:/etc/app/main.conf=workers,redis:/etc/app/main.conf=maxmemory"} {
		if _, err := ParseConfigGrants(raw); err == nil {
			t.Errorf("allowed %q", raw)
		}
	}
}

func TestParseChangeScope(t *testing.T) {
	var scope Scope
	if err := ParseChangeScope(&scope, "", "", "", "", 0); err != nil ||
		scope.Packages == nil || scope.ConfigFiles == nil || scope.BackupMaxMB != 512 {
		t.Fatalf("default scope: %+v, %v", scope, err)
	}
	for _, bad := range []struct {
		packages, packageDir, config, backupDir string
		maxMB                                   int
	}{
		{packages: "-x"}, {packageDir: "/"}, {config: "unknown:/etc/app/main.conf=workers"},
		{backupDir: "tmp/backups"}, {maxMB: -1}, {maxMB: 65537},
	} {
		if err := ParseChangeScope(&scope, bad.packages, bad.packageDir, bad.config, bad.backupDir, bad.maxMB); err == nil {
			t.Errorf("accepted %+v", bad)
		}
	}
}

// 未授权包/配置/服务: Scope.Check gives the change reasons.
func TestScopeCheckChangeActions(t *testing.T) {
	scope, err := ParseScope(true, "worker.service", "", "")
	if err != nil {
		t.Fatal(err)
	}
	err = ParseChangeScope(&scope, "example", "/opt/packages", "nginx:/etc/app/main.conf=workers", "/var/lib/changes", 0)
	if err != nil {
		t.Fatal(err)
	}
	noPackages, noBackup, off := scope, scope, scope
	noPackages.PackageDir, noBackup.BackupDir, off.Actions = "", "", false
	apply := func(file, fields string) map[string]string {
		return map[string]string{"root": "/etc/app", "file": file, "fields": fields}
	}
	for _, tc := range []struct {
		scope  Scope
		action string
		params map[string]string
		want   string
	}{
		{off, "package.switch_version", map[string]string{"package": "example"}, ReasonActionsDisabled},
		{scope, "package.switch_version", map[string]string{"package": "other"}, ReasonPackageNotAllowed},
		{noPackages, "package.switch_version", map[string]string{"package": "example"}, ReasonPackageNotAllowed},
		{scope, "package.switch_version", map[string]string{"package": "example"}, ""},
		{scope, "config.apply", apply("other.conf", `{"workers":"4"}`), ReasonConfigNotAllowed},
		{scope, "config.apply", apply("main.conf", `{"other":"4"}`), ReasonFieldNotAllowed},
		{scope, "config.apply", apply("main.conf", `{"include":"other.conf"}`), ReasonFieldNotAllowed},
		{scope, "config.apply", apply("main.conf", `{"workers":"4"}`), ""},
		{noBackup, "config.apply", apply("main.conf", `{"workers":"4"}`), ReasonBackupNotAllowed},
		{scope, "service.reload", map[string]string{"unit": "foreign"}, ReasonUnitNotAllowed},
		{scope, "service.reload", map[string]string{"unit": "worker"}, ""},
		{scope, "config.backup", map[string]string{"root": "/etc/app"}, ""},
		{scope, "config.restore", map[string]string{"root": "/etc/ap"}, ReasonConfigNotAllowed},
	} {
		if got := tc.scope.Check(tc.action, tc.params); got != tc.want {
			t.Errorf("%s %v: got %q, want %q", tc.action, tc.params, got, tc.want)
		}
	}
}
