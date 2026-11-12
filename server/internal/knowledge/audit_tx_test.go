package knowledge

import (
	"context"
	"testing"
)

// failAudit makes every insert into audit_log fail until the test ends.
func failAudit(t *testing.T, env *testEnv) {
	t.Helper()
	ctx := context.Background()
	for _, statement := range []string{
		`CREATE OR REPLACE FUNCTION knowledge_test_fail_audit() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN RAISE EXCEPTION 'audit unavailable'; END $$`,
		`CREATE TRIGGER knowledge_test_fail_audit BEFORE INSERT ON audit_log FOR EACH ROW EXECUTE FUNCTION knowledge_test_fail_audit()`,
	} {
		if _, err := env.pool.Exec(ctx, statement); err != nil {
			t.Fatal(err)
		}
	}
	t.Cleanup(func() {
		_, _ = env.pool.Exec(context.Background(), `DROP TRIGGER IF EXISTS knowledge_test_fail_audit ON audit_log`)
		_, _ = env.pool.Exec(context.Background(), `DROP FUNCTION IF EXISTS knowledge_test_fail_audit()`)
	})
}

// A change that cannot be audited must not happen: the replacement is rolled back with its audit row.
func TestFailedAuditKeepsReplacedDocument(t *testing.T) {
	env := newTestEnv(t)
	if first := env.upload("operator", []testFile{{"keep.md", "# 旧版\n\n旧版独有词。"}}, nil); first.Imported != 1 {
		t.Fatalf("first import: %+v", first)
	}
	failAudit(t, env)
	response := env.upload("operator", []testFile{{"keep.md", "# 新版\n\n新版独有词。"}}, nil)
	if response.Failed != 1 || response.Items[0].OK {
		t.Fatalf("replace: %+v", response)
	}
	if found, _ := env.search(q("旧版独有词")); found.Total != 1 {
		t.Errorf("old content lost: %+v", found)
	}
	if found, _ := env.search(q("新版独有词")); found.Total != 0 {
		t.Errorf("new content visible: %+v", found)
	}
}
