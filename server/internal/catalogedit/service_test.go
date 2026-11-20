package catalogedit

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"picus/internal/auth"
	"picus/internal/catalog"
	"picus/internal/httpapi"
	"picus/internal/store"
)

func catalogTestDB(t *testing.T) *pgxpool.Pool {
	t.Helper()
	base := os.Getenv("PICUS_TEST_DATABASE_URL")
	if base == "" {
		t.Skip("PICUS_TEST_DATABASE_URL is not set")
	}
	ctx := context.Background()
	parsed, err := url.Parse(base)
	if err != nil {
		t.Fatal(err)
	}
	admin, err := pgxpool.New(ctx, base)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(admin.Close)
	name := fmt.Sprintf("picus_test_catalogedit_%d", os.Getpid())
	quoted := pgx.Identifier{name}.Sanitize()
	if _, err := admin.Exec(ctx, "CREATE DATABASE "+quoted); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if _, err := admin.Exec(ctx, "DROP DATABASE "+quoted+" WITH (FORCE)"); err != nil {
			t.Error(err)
		}
	})
	parsed.Path = "/" + name
	pool, err := store.Open(ctx, parsed.String())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	return pool
}

type threshold struct {
	ID    string `yaml:"id"`
	Value int    `yaml:"threshold"`
}

type fixture struct {
	*Service
	d           catalog.Domain
	active      atomic.Pointer[map[string]threshold]
	failBuild   bool
	failPublish bool
	activations int
	publishes   int
	draftBuilds int
	liveBuilds  int
}

var fixtureSeq atomic.Uint64

func newFixture(t *testing.T, pool *pgxpool.Pool, dir string) *fixture {
	t.Helper()
	dir = fmt.Sprintf("%s-%d", dir, fixtureSeq.Add(1))
	f := &fixture{Service: New(pool, t.TempDir(), slog.New(slog.NewTextHandler(io.Discard, nil)))}
	resolve := func(root string) (map[string]threshold, error) {
		items, err := catalog.LoadSite[threshold](root, dir)
		if err != nil {
			return nil, err
		}
		values := make(map[string]threshold)
		for _, item := range items {
			if item.Value.Value < 1 {
				return nil, item.Error("threshold", "阈值必须大于零")
			}
			if f.failBuild && root == f.root && item.Value.Value == 9 {
				return nil, item.Error("threshold", "实际目录构建失败")
			}
			values[item.Value.ID] = item.Value
		}
		return values, nil
	}
	f.d = catalog.Domain{
		Name: dir, Dir: dir, Key: catalog.KeyField("id"), Apply: catalog.Hot,
		Build: func(root string) (func(), error) {
			if root == f.root {
				f.liveBuilds++
			} else {
				f.draftBuilds++
			}
			values, err := resolve(root)
			if err != nil {
				return nil, err
			}
			return func() { f.active.Store(&values) }, nil
		},
		Effective: func(root string) ([]catalog.Doc, error) {
			values, err := resolve(root)
			if err != nil {
				return nil, err
			}
			entries := make([]threshold, 0, len(values))
			for _, value := range values {
				entries = append(entries, value)
			}
			return catalog.ValueDocs(entries, func(value threshold) string { return value.ID })
		},
		Publish: func(context.Context) error {
			f.publishes++
			if f.failPublish && f.value("cpu") == 9 {
				return &catalog.PublishError{
					Status: http.StatusServiceUnavailable, Code: "alertrules.reload_failed", Message: "外部发布失败",
					Params: map[string]any{"rule": "cpu"},
				}
			}
			return nil
		},
	}
	catalog.Register(f.d)
	catalog.OnActivate(dir, func() { f.activations++ })
	if _, err := catalog.Reload(f.root, dir); err != nil {
		t.Fatal(err)
	}
	return f
}

func (f *fixture) value(key string) int { return (*f.active.Load())[key].Value }

func (f *fixture) write(t *testing.T, path, data string) {
	t.Helper()
	file := filepath.Join(f.root, f.d.Dir, path)
	if err := os.MkdirAll(filepath.Dir(file), 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file, []byte(data), 0o640); err != nil {
		t.Fatal(err)
	}
}

func (f *fixture) file(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(f.root, f.d.Dir, path))
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func (f *fixture) mutate(t *testing.T, key, op string, in changeInput) commitResult {
	t.Helper()
	result, err := f.commit(t.Context(), f.d, key, op, "tester", in)
	if err != nil {
		t.Fatal(err)
	}
	return result
}

func yamlInput(text string) changeInput { return changeInput{payload: payload{YAML: &text}} }

func (f *fixture) history(t *testing.T, key string) []versionRow {
	t.Helper()
	rows, err := f.pool.Query(t.Context(), "SELECT "+versionCols+" FROM catalog_versions WHERE category=$1 AND entry_key=$2 ORDER BY version",
		f.d.Dir, key)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var result []versionRow
	for rows.Next() {
		v, err := scanVersion(rows)
		if err != nil {
			t.Fatal(err)
		}
		result = append(result, v)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return result
}

func (f *fixture) auditCount(t *testing.T, key, actor, action string) int {
	t.Helper()
	count := 0
	err := f.pool.QueryRow(t.Context(), "SELECT count(*) FROM audit_log WHERE target=$1 AND actor=$2 AND ($3='' OR action=$3)",
		target(f.d.Dir, key), actor, action).Scan(&count)
	if err != nil {
		t.Fatal(err)
	}
	return count
}

func TestCatalogEditService(t *testing.T) {
	pool := catalogTestDB(t)
	t.Run("write history", func(t *testing.T) { testWriteHistory(t, newFixture(t, pool, "history")) })
	t.Run("atomicity", func(t *testing.T) { testAtomicity(t, newFixture(t, pool, "atomicity")) })
	t.Run("batch", func(t *testing.T) { testBatch(t, newFixture(t, pool, "batch")) })
	t.Run("scan and heal", func(t *testing.T) { testScanAndHeal(t, newFixture(t, pool, "sync")) })
}

func testWriteHistory(t *testing.T, f *fixture) {
	first := f.mutate(t, "cpu", "put", changeInput{
		payload: payload{Value: json.RawMessage(`{"id":"cpu","threshold":3}`)},
	})
	path := uiPath("cpu")
	const original = "id: cpu\nthreshold: 3\n"
	if first.Version != 1 || first.Op != "create" || f.value("cpu") != 3 || f.file(t, path) != original ||
		f.auditCount(t, "cpu", "tester", "catalog.create") != 1 {
		t.Fatalf("first write = %+v, live threshold = %d", first, f.value("cpu"))
	}
	base := 1
	in := yamlInput("id: cpu\nthreshold: 7\n")
	in.BaseVersion = &base
	if result := f.mutate(t, "cpu", "put", in); result.Version != 2 || result.Op != "update" || f.value("cpu") != 7 {
		t.Fatalf("update = %+v, live threshold = %d", result, f.value("cpu"))
	}
	if _, err := f.commit(t.Context(), f.d, "cpu", "put", "tester", in); err == nil {
		t.Fatal("stale base version was accepted")
	} else {
		var refused *apiError
		if !errors.As(err, &refused) || refused.status != http.StatusConflict || refused.code != "catalog.conflict" || refused.params["latest"] != 2 {
			t.Fatalf("conflict = %v", err)
		}
	}
	if result := f.mutate(t, "cpu", "restore", changeInput{}); result.Version != 3 || result.Op != "delete" || result.Entry.EffectiveYAML != "" || f.value("cpu") != 0 {
		t.Fatalf("delete = %+v, live threshold = %d", result, f.value("cpu"))
	}
	if _, err := os.Stat(filepath.Join(f.root, f.d.Dir, path)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("file was not removed: %v", err)
	}

	versions := f.history(t, "cpu")
	if len(versions) != 3 || versions[2].After != nil {
		t.Fatalf("history after delete = %+v", versions)
	}
	id := versions[0].ID
	if result := f.mutate(t, "cpu", "rollback", changeInput{VersionID: id}); result.Version != 4 || result.Op != "rollback" ||
		f.file(t, path) != original || f.value("cpu") != 3 {
		t.Fatalf("rollback = %+v, live threshold = %d", result, f.value("cpu"))
	}
	versions = f.history(t, "cpu")
	if len(versions) != 4 || versions[3].RollbackOf == nil || *versions[3].RollbackOf != id {
		t.Fatalf("history after rollback = %+v", versions)
	}

	f.write(t, "manual.yml", "id: disk\nthreshold: 5\n")
	update := f.mutate(t, "disk", "put", yamlInput("id: disk\nthreshold: 8\n"))
	if update.Op != "update" || update.Entry.BelowValue.(map[string]any)["threshold"] != 5 {
		t.Fatalf("manual layer update = %+v", update)
	}
	restore := f.mutate(t, "disk", "restore", changeInput{})
	if restore.Op != "restore" || restore.Entry.Source != "file" || f.value("disk") != 5 ||
		f.file(t, "manual.yml") != "id: disk\nthreshold: 5\n" {
		t.Fatalf("manual layer restore = %+v, live threshold = %d", restore, f.value("disk"))
	}

	f.write(t, "ui/disk.yml", "id: disk\nthreshold: 7\n")
	if n, err := f.Scan(t.Context(), f.d.Dir); err != nil || n != 2 {
		t.Fatalf("scan manual files = %d, %v", n, err)
	}
	f.mutate(t, "disk", "put", yamlInput("id: disk\nthreshold: 9\n"))
	if _, err := os.Stat(filepath.Join(f.root, f.d.Dir, "ui/disk.yml")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("old alias was kept: %v", err)
	}
	if f.file(t, uiPath("disk")) != "id: disk\nthreshold: 9\n" || f.value("disk") != 9 {
		t.Fatal("canonical file and active value disagree")
	}
	if n, err := f.Scan(t.Context(), f.d.Dir); err != nil || n != 0 {
		t.Fatalf("a managed alias replacement was scanned again: %d, %v", n, err)
	}
}

func testAtomicity(t *testing.T, f *fixture) {
	path := filepath.Join(f.root, f.d.Dir, uiPath("cpu"))
	const original = "id: cpu\nthreshold: 3\n"
	request := httptest.NewRequest(http.MethodPut, "/", strings.NewReader(`{"value":{"id":"cpu","threshold":0}}`))
	request.Header.Set("Content-Type", "application/json")
	request.SetPathValue("dir", f.d.Dir)
	request.SetPathValue("key", "cpu")
	response := httptest.NewRecorder()
	f.change("put")(response, request, auth.User{Username: "tester"})
	var body struct {
		Code   string `json:"code"`
		Params struct {
			Errors []Issue `json:"errors"`
		} `json:"params"`
	}
	if err := json.Unmarshal(response.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	issues := body.Params.Errors
	if response.Code != http.StatusUnprocessableEntity || body.Code != "catalog.invalid" ||
		len(issues) != 1 || issues[0].File != f.d.Dir+"/ui/cpu.yaml" || issues[0].Path != "$.threshold" {
		t.Fatalf("validation reply = %d %s", response.Code, response.Body.String())
	}
	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) || len(f.history(t, "cpu")) != 0 || f.value("cpu") != 0 {
		t.Fatalf("validation changed state: file err = %v, value = %d", err, f.value("cpu"))
	}
	f.mutate(t, "cpu", "put", yamlInput(original))
	before := catalog.Status(f.d.Dir)
	activations := f.activations

	check := func(t *testing.T, in changeInput, code string) {
		t.Helper()
		_, err := f.commit(t.Context(), f.d, "cpu", "put", "tester", in)
		if err == nil {
			t.Fatal("write succeeded despite failure")
		}
		var refused *apiError
		var published *catalog.PublishError
		actualCode := ""
		if errors.As(err, &refused) {
			actualCode = refused.code
		} else if errors.As(err, &published) {
			actualCode = published.Code
		}
		if actualCode != code {
			t.Fatalf("write error = %v, code = %q, want %q", err, actualCode, code)
		}
		if code == "" && !strings.Contains(err.Error(), "catalog deferred test failure") {
			t.Fatalf("commit error = %v", err)
		}
		var hash string
		if err := f.pool.QueryRow(t.Context(), "SELECT sha256 FROM catalog_files WHERE category=$1 AND path=$2", f.d.Dir, uiPath("cpu")).Scan(&hash); err != nil {
			t.Fatal(err)
		}
		if f.file(t, uiPath("cpu")) != original || f.value("cpu") != 3 || len(f.history(t, "cpu")) != 1 ||
			f.auditCount(t, "cpu", "tester", "") != 1 || hash != sha([]byte(original)) || f.activations != activations ||
			!catalog.Status(f.d.Dir).LoadedAt.Equal(before.LoadedAt) {
			t.Fatalf("write changed state despite failure: %v", err)
		}
	}
	replacement := yamlInput("id: cpu\nthreshold: 9\n")
	t.Run("real build", func(t *testing.T) {
		f.failBuild = true
		defer func() { f.failBuild = false }()
		check(t, replacement, "catalog.invalid")
	})
	t.Run("publish", func(t *testing.T) {
		f.failPublish = true
		defer func() { f.failPublish = false }()
		check(t, replacement, "alertrules.reload_failed")
	})
	t.Run("database commit", func(t *testing.T) {
		for _, stmt := range []string{
			`CREATE FUNCTION catalog_test_reject_commit() RETURNS trigger LANGUAGE plpgsql AS $$
			BEGIN
				IF NEW.note = 'reject-commit-for-test' THEN
					RAISE EXCEPTION 'catalog deferred test failure';
				END IF;
				RETURN NEW;
			END;
			$$`,
			`CREATE CONSTRAINT TRIGGER catalog_test_commit_error AFTER INSERT ON catalog_versions
				DEFERRABLE INITIALLY DEFERRED FOR EACH ROW EXECUTE FUNCTION catalog_test_reject_commit()`,
		} {
			if _, err := f.pool.Exec(t.Context(), stmt); err != nil {
				t.Fatal(err)
			}
		}
		in := replacement
		in.Note = "reject-commit-for-test"
		check(t, in, "")
	})
}

func testBatch(t *testing.T, f *fixture) {
	const manual = "id: revert\nthreshold: 2\n"
	f.write(t, "site.yaml", manual)
	f.write(t, "untouched.yaml", "id: untouched\nthreshold: 4\n")
	f.mutate(t, "revert", "put", yamlInput("id: revert\nthreshold: 3\n"))

	post := func(data string) *httptest.ResponseRecorder {
		t.Helper()
		request := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(data))
		request.Header.Set("Content-Type", "application/json")
		request.SetPathValue("dir", f.d.Dir)
		response := httptest.NewRecorder()
		f.batch(response, request, auth.User{Username: "tester"})
		return response
	}
	publishes, draftBuilds, liveBuilds := f.publishes, f.draftBuilds, f.liveBuilds
	response := post(`{"items":[{"key":"cpu","value":{"id":"cpu","threshold":5}},{"key":"disk","yaml":"id: disk\nthreshold: 7\n"},{"key":"revert","restore":true},{"key":"missing","restore":true}],"note":"batch fixture","base_versions":{"cpu":0,"disk":0,"revert":1,"missing":0}}`)
	var result batchResult
	err := json.Unmarshal(response.Body.Bytes(), &result)
	want := []batchItem{{Key: "cpu", Version: 1, Op: "create"}, {Key: "disk", Version: 1, Op: "create"}, {Key: "revert", Version: 2, Op: "restore"}}
	if err != nil || response.Code != http.StatusOK || !slices.Equal(result.Items, want) ||
		result.Apply != catalog.Hot || result.Warnings == nil || f.publishes != publishes+1 ||
		f.draftBuilds != draftBuilds+1 || f.liveBuilds != liveBuilds+1 {
		t.Fatalf("batch response: %d %s, build/publish calls = %d/%d/%d, err = %v", response.Code, response.Body.String(),
			f.draftBuilds-draftBuilds, f.liveBuilds-liveBuilds, f.publishes-publishes, err)
	}
	files := map[string]string{
		"cpu":  "id: cpu\nthreshold: 5\n",
		"disk": "id: disk\nthreshold: 7\n",
	}
	for _, item := range want {
		history := f.history(t, item.Key)
		if len(history) != item.Version || history[item.Version-1].Op != item.Op ||
			history[item.Version-1].Note != "batch fixture" || f.auditCount(t, item.Key, "tester", "catalog."+item.Op) != 1 {
			t.Fatalf("batch history for %s = %+v", item.Key, history)
		}
	}
	for key, want := range files {
		if got := f.file(t, uiPath(key)); got != want {
			t.Errorf("batch file %s = %q, want %q", key, got, want)
		}
	}
	absent := func(key string) {
		t.Helper()
		if _, err := os.Stat(filepath.Join(f.root, f.d.Dir, uiPath(key))); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("UI file for %s: %v", key, err)
		}
	}
	absent("revert")
	absent("missing")
	if f.value("cpu") != 5 || f.value("disk") != 7 || f.value("revert") != 2 || f.file(t, "site.yaml") != manual ||
		len(f.history(t, "missing")) != 0 || f.auditCount(t, "missing", "tester", "") != 0 {
		t.Fatal("batch did not leave the expected active values and files")
	}

	checkRestored := func() {
		t.Helper()
		absent("memory")
		if len(f.history(t, "memory")) != 0 || f.auditCount(t, "memory", "tester", "") != 0 ||
			f.value("cpu") != 5 || f.value("disk") != 7 || f.value("memory") != 0 {
			t.Fatal("failed batch changed history, audit or active values")
		}
		for key, want := range files {
			if f.file(t, uiPath(key)) != want || len(f.history(t, key)) != 1 || f.auditCount(t, key, "tester", "") != 1 {
				t.Fatalf("failed batch changed %s", key)
			}
		}
	}

	response = post(`{"items":[{"key":"memory","value":{"id":"memory","threshold":6}},{"key":"disk","value":{"id":"disk","threshold":0}}]}`)
	var invalidBody struct {
		Code   string `json:"code"`
		Params struct {
			Errors []Issue `json:"errors"`
		} `json:"params"`
	}
	err = json.Unmarshal(response.Body.Bytes(), &invalidBody)
	issues := invalidBody.Params.Errors
	if err != nil || response.Code != http.StatusUnprocessableEntity || invalidBody.Code != "catalog.invalid" ||
		len(issues) != 1 || issues[0].File != f.d.Dir+"/ui/disk.yaml" || issues[0].Path != "$.threshold" {
		t.Fatalf("invalid batch: %d %s, err = %v", response.Code, response.Body.String(), err)
	}
	checkRestored()

	response = post(`{"items":[{"key":"memory","value":{"id":"memory","threshold":6}},{"key":"cpu","value":{"id":"cpu","threshold":10}}],"base_versions":{"memory":0,"cpu":0}}`)
	var conflict struct {
		Code   string `json:"code"`
		Params struct {
			Key    string `json:"key"`
			Latest int    `json:"latest"`
		} `json:"params"`
	}
	err = json.Unmarshal(response.Body.Bytes(), &conflict)
	if err != nil || response.Code != http.StatusConflict || conflict.Code != "catalog.conflict" ||
		conflict.Params.Key != "cpu" || conflict.Params.Latest != 1 {
		t.Fatalf("batch conflict: %d %s, err = %v", response.Code, response.Body.String(), err)
	}
	checkRestored()

	f.failPublish = true
	activations := f.activations
	response = post(`{"items":[{"key":"cpu","value":{"id":"cpu","threshold":9}},{"key":"disk","value":{"id":"disk","threshold":8}},{"key":"memory","value":{"id":"memory","threshold":6}}]}`)
	var publication struct {
		Code   string            `json:"code"`
		Error  string            `json:"error"`
		Params map[string]string `json:"params"`
	}
	err = json.Unmarshal(response.Body.Bytes(), &publication)
	if err != nil || response.Code != http.StatusServiceUnavailable || publication.Code != "alertrules.reload_failed" ||
		publication.Error != "外部发布失败" || publication.Params["rule"] != "cpu" || f.activations != activations {
		t.Fatalf("batch publish failure: %d %s, err = %v", response.Code, response.Body.String(), err)
	}
	checkRestored()

	request := httptest.NewRequest(http.MethodGet, "/api/v1/catalog/"+f.d.Dir+"/entries", nil)
	request = request.WithContext(httpapi.WithUser(request.Context(), auth.User{Role: "viewer"}))
	response = httptest.NewRecorder()
	httpapi.ReadOnly(f.Service).ServeHTTP(response, request)
	var listing struct {
		Items []map[string]json.RawMessage `json:"items"`
	}
	if err := json.Unmarshal(response.Body.Bytes(), &listing); err != nil || response.Code != http.StatusOK {
		t.Fatalf("listing: %d %s, err = %v", response.Code, response.Body.String(), err)
	}
	byKey := make(map[string]map[string]json.RawMessage)
	for _, row := range listing.Items {
		byKey[string(row["key"])] = row
	}
	untouched, cpu := byKey[`"untouched"`], byKey[`"cpu"`]
	var updatedAt time.Time
	if string(untouched["version"]) != "0" || string(untouched["updated_at"]) != "null" || string(untouched["updated_by"]) != "null" ||
		string(cpu["version"]) != "1" || string(cpu["updated_by"]) != `"tester"` ||
		json.Unmarshal(cpu["updated_at"], &updatedAt) != nil || !updatedAt.Equal(f.history(t, "cpu")[0].CreatedAt) {
		t.Fatalf("entry version metadata = %s", response.Body.String())
	}
}

func testScanAndHeal(t *testing.T, f *fixture) {
	ctx := t.Context()
	ui := uiPath("cpu")
	f.write(t, "manual.yml", "- id: cpu\n  threshold: 2\n")
	f.write(t, ui, "id: cpu\nthreshold: 3\n")
	if n, err := f.Scan(ctx, f.d.Dir); err != nil || n != 2 {
		t.Fatalf("initial scan: %d, %v", n, err)
	}
	f.write(t, "manual.yml", "- id: cpu\n  threshold: 4\n")
	f.write(t, ui, "id: cpu\nthreshold: 5\n")
	if n, err := f.Scan(ctx, f.d.Dir); err != nil || n != 2 {
		t.Fatalf("changed scan: %d, %v", n, err)
	}
	if n, err := f.Scan(ctx, f.d.Dir); err != nil || n != 0 {
		t.Fatalf("repeated scan: %d, %v", n, err)
	}
	versions := f.history(t, "cpu")
	if len(versions) != 4 || versions[0].Before != nil || versions[1].Before != nil ||
		versions[2].Layer != "file" || versions[3].Layer != "ui" {
		t.Fatalf("file history = %+v", versions)
	}
	for i, v := range versions {
		if v.Op != "file_change" || v.Source != "file" || v.Actor != nil || v.Version != i+1 {
			t.Fatalf("file version = %+v", v)
		}
	}
	f.write(t, "manual.yml", "[malformed")
	if n, err := f.Scan(ctx, f.d.Dir); err != nil || n != 0 {
		t.Fatalf("malformed scan: %d, %v", n, err)
	}
	f.write(t, "manual.yml", "- id: cpu\n  threshold: 6\n")
	if n, err := f.Scan(ctx, f.d.Dir); err != nil || n != 1 {
		t.Fatalf("corrected scan: %d, %v", n, err)
	}
	if err := os.Remove(filepath.Join(f.root, f.d.Dir, ui)); err != nil {
		t.Fatal(err)
	}
	if n, err := f.Heal(ctx, f.d.Dir); err != nil || n != 1 || f.auditCount(t, "cpu", "system", "catalog.self_heal") != 1 ||
		f.file(t, ui) != *versions[3].After {
		t.Fatalf("self-heal: %d, %v", n, err)
	}

	const invalidImport = `{"threshold":0,"id":"bad-import"}`
	for _, v := range []struct{ key, op, source, after string }{
		{"imported", "import", "upgrade", `{"threshold":8,"id":"imported"}`},
		{"bad-import", "import", "upgrade", invalidImport},
		{"bad-heal", "update", "ui", "id: bad-heal\nthreshold: 0\n"},
	} {
		_, err := f.pool.Exec(ctx, `INSERT INTO catalog_versions (category, entry_key, version, op, source, layer, after_yaml)
			VALUES ($1,$2,1,$3,$4,'ui',$5)`, f.d.Dir, v.key, v.op, v.source, v.after)
		if err != nil {
			t.Fatal(err)
		}
	}
	if n, err := f.Heal(ctx, f.d.Dir); err != nil || n != 1 {
		t.Fatalf("import: %d, %v", n, err)
	}
	const imported = "id: imported\nthreshold: 8\n"
	rows := f.history(t, "imported")
	if len(rows) != 1 || rows[0].After == nil || *rows[0].After != imported ||
		f.file(t, uiPath("imported")) != imported || f.auditCount(t, "imported", "system", "catalog.import") != 1 {
		t.Fatalf("imported history = %+v", rows)
	}
	for _, key := range []string{"bad-import", "bad-heal"} {
		if _, err := os.Stat(filepath.Join(f.root, f.d.Dir, uiPath(key))); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("invalid recovery wrote a UI file for %s: %v", key, err)
		}
	}
	skipped := f.history(t, "bad-import")
	var reason string
	err := f.pool.QueryRow(ctx, "SELECT detail->>'error' FROM audit_log WHERE target=$1 AND action='catalog.import_skipped' AND actor='system'",
		target(f.d.Dir, "bad-import")).Scan(&reason)
	if len(skipped) != 1 || skipped[0].After == nil || *skipped[0].After != invalidImport || err != nil ||
		!strings.Contains(reason, "阈值必须大于零") || f.auditCount(t, "bad-import", "system", "catalog.import_skipped") != 1 {
		t.Fatalf("skipped import: history = %+v, reason = %q, err = %v", skipped, reason, err)
	}
	if n, err := f.Scan(ctx, f.d.Dir); err != nil || n != 0 {
		t.Fatalf("scan after heal: %d, %v", n, err)
	}
}
