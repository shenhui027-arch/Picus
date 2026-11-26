package actioncatalog

import "testing"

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
	t.Skip("TODO(codex): package.switch_version without artifact -> ParamError artifact; config.apply without baseline / backup_id; " +
		"Steps of the same params succeeds (plan validation); ChangeSteps of service.restart -> ErrNotChangeAction")
}

// Out-of-range parameters (越界参数) are refused by kind, naming the parameter, never the value.
func TestChangeParamKinds(t *testing.T) {
	t.Skip("TODO(codex): table over checkChangeKind: package \"-x\", \"a b\", \"nginx;id\"; version \"1.2/3\", \"\", 129 bytes, " +
		"two epochs; digest upper case / 63 chars; rel_file \"../x\", \"/etc/x\", \"a//b\", \"a\\nb\"; fields not JSON, 17 fields, " +
		"a value with ';', '#', '{', a quote, a newline, 257 bytes, a non-string value; backup_id wrong shape. And CanonicalFields " +
		"sorts keys and is stable.")
}

// --action-config refuses fields that load code, widen privileges or leave the file's directory.
func TestParseConfigGrants(t *testing.T) {
	t.Skip("TODO(codex): valid nginx/redis/properties entries parse; nginx load_module / include / user, redis loadmodule / dir / " +
		"rename-command, properties *.class / listeners / log.dirs refused; a prefix pattern covering a denied field (\"lo*\" for " +
		"redis loadmodule) refused; relative path, unknown format, duplicate path refused.")
}

// 未授权包/配置/服务: Scope.Check gives the change reasons.
func TestScopeCheckChangeActions(t *testing.T) {
	t.Skip("TODO(codex): actions off -> actions_disabled; package not listed / no package dir -> package_not_allowed; config.apply of a " +
		"file without grant -> config_not_allowed, of a field not granted or denied -> field_not_allowed; no backup dir -> " +
		"backup_not_allowed; service.reload of a unit outside --action-units -> unit_not_allowed; allowed cases -> \"\".")
}
