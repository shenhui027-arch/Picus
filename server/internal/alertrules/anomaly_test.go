package alertrules

import "testing"

// Bundled: the one rule file holds picus-custom and picus-anomaly; the reload is confirmed against
// the alerts of both.
func TestAnomalyBundledWritesBothGroups(t *testing.T) {
	t.Skip("TODO(codex)")
	// TODO(codex): 参照 reload_test.go 的假 Prometheus：无自定义规则时也写出 picus-anomaly 组；
	//   confirmLoaded 期望条数 = 自定义启用数 + 异常告警数；重载失败时整个文件（两组）回滚到上一份。
}

// File (Edge-managed): ManagedContent is the same two-group file.
func TestAnomalyManagedContentIncludesPack(t *testing.T) {
	t.Skip("TODO(codex)")
}

// Ruler: the anomaly group is posted as its own group in the namespace, deleted when nothing is
// enabled, and both groups are restored when either fails.
func TestAnomalyRulerPostsSecondGroup(t *testing.T) {
	t.Skip("TODO(codex)")
	// TODO(codex): 参照 ruler_test.go 的假 Ruler：POST <ruler>/<ns> 两次（picus-custom、picus-anomaly），
	//   GET/DELETE 走 <ruler>/<ns>/picus-anomaly；第二组 POST 失败时两组都恢复成原样。
}

// Drift tells the anomaly group apart: its recording rules are not "extra rules" of picus-custom.
func TestAnomalyDriftComparedSeparately(t *testing.T) {
	t.Skip("TODO(codex)")
}

// An anomaly alert name that a built-in rule already uses is refused; a custom rule cannot take an
// anomaly alert name either.
func TestAnomalyNameConflicts(t *testing.T) {
	t.Skip("TODO(codex)")
}

// The list shows anomaly rules with source "anomaly", their parameters and live state, and does not
// list the picus-anomaly group's alerts a second time as builtin or external.
func TestAnomalyListed(t *testing.T) {
	t.Skip("TODO(codex)")
}

// A change of the anomaly catalogs is delivered through the publisher alertrules registers.
func TestAnomalyCatalogPublishes(t *testing.T) {
	t.Skip("TODO(codex)")
}
