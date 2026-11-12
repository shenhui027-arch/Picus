package llm

import (
	"bytes"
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
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/fstest"

	"github.com/jackc/pgx/v5/pgxpool"
	"golang.org/x/crypto/bcrypt"

	"picus/internal/auth"
	"picus/internal/config"
	"picus/internal/httpapi"
	"picus/internal/secrets"
	"picus/internal/store"
)

var (
	testPool    *pgxpool.Pool
	testService *Service
	testHandler http.Handler
	testCookies map[string]*http.Cookie // role -> session
	nameSeq     atomic.Int64
)

func TestMain(m *testing.M) { os.Exit(run(m)) }

// run gives this package its own database so packages can test in parallel.
func run(m *testing.M) int {
	base := os.Getenv("PICUS_TEST_DATABASE_URL")
	if base == "" {
		return m.Run() // the database tests skip themselves
	}
	ctx := context.Background()
	admin, err := pgxpool.New(ctx, base)
	if err != nil {
		panic(err)
	}
	defer admin.Close()
	const name = "picus_test_llm"
	for _, statement := range []string{`DROP DATABASE IF EXISTS ` + name + ` WITH (FORCE)`, `CREATE DATABASE ` + name} {
		if _, err := admin.Exec(ctx, statement); err != nil {
			panic(err)
		}
	}
	parsed, err := url.Parse(base)
	if err != nil {
		panic(err)
	}
	parsed.Path = "/" + name
	if testPool, err = store.Open(ctx, parsed.String()); err != nil {
		panic(err)
	}
	defer testPool.Close()

	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	authService := auth.NewService(testPool)
	box, err := secrets.New("test-master-key-test-master-key-00")
	if err != nil {
		panic(err)
	}
	testService = New(testPool, authService, box, log)
	testHandler = httpapi.New(authService, config.Config{SiteTimezone: "Asia/Shanghai"}, "test", fstest.MapFS{}, log, testPool.Ping, testService)
	testCookies = map[string]*http.Cookie{}
	hash, _ := bcrypt.GenerateFromPassword([]byte("pw"), bcrypt.MinCost)
	for _, role := range []string{"admin", "operator", "viewer"} {
		if _, err := testPool.Exec(ctx, `INSERT INTO users (username, password_hash, role) VALUES ($1, $2, $1)`, role, string(hash)); err != nil {
			panic(err)
		}
		recorder := httptest.NewRecorder()
		login := httptest.NewRequest(http.MethodPost, "/api/v1/auth/login", strings.NewReader(fmt.Sprintf(`{"username":%q,"password":"pw"}`, role)))
		login.Header.Set("Content-Type", "application/json")
		testHandler.ServeHTTP(recorder, login)
		testCookies[role] = recorder.Result().Cookies()[0]
	}
	return m.Run()
}

func setup(t *testing.T) {
	t.Helper()
	if testPool == nil {
		t.Skip("PICUS_TEST_DATABASE_URL is not set")
	}
	if _, err := testPool.Exec(context.Background(), `TRUNCATE llm_models, llm_defaults, audit_log CASCADE`); err != nil {
		t.Fatal(err)
	}
}

// api calls the HTTP API as the given role ("" for nobody) and returns the status and body.
func api(t *testing.T, role, method, path string, body any) (int, []byte) {
	t.Helper()
	var reader io.Reader
	if body != nil {
		payload, _ := json.Marshal(body)
		reader = bytes.NewReader(payload)
	}
	request := httptest.NewRequest(method, path, reader)
	request.Header.Set("Content-Type", "application/json")
	if role != "" {
		request.AddCookie(testCookies[role])
	}
	recorder := httptest.NewRecorder()
	testHandler.ServeHTTP(recorder, request)
	return recorder.Code, recorder.Body.Bytes()
}

func decode[T any](t *testing.T, raw []byte) T {
	t.Helper()
	var value T
	if err := json.Unmarshal(raw, &value); err != nil {
		t.Fatalf("not JSON: %v: %s", err, raw)
	}
	return value
}

func mustStatus(t *testing.T, want, status int, body []byte) {
	t.Helper()
	if status != want {
		t.Fatalf("status %d, want %d: %s", status, want, body)
	}
}

// fakeProvider is an OpenAI-compatible endpoint that records the Authorization header it gets.
type fakeProvider struct {
	*httptest.Server
	mu     sync.Mutex
	auth   string
	status int // 0 answers normally
}

func newFakeProvider(t *testing.T) *fakeProvider {
	f := &fakeProvider{}
	f.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		f.auth = r.Header.Get("Authorization")
		status := f.status
		f.mu.Unlock()
		if status != 0 {
			w.WriteHeader(status)
			_, _ = w.Write([]byte(`{"error":{"message":"denied"}}`))
			return
		}
		sse(w, chunk(`{"content":"ok"}`, "stop", ""), ev("", "[DONE]"))
	}))
	t.Cleanup(f.Close)
	return f
}

func (f *fakeProvider) lastAuth() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.auth
}

func (f *fakeProvider) failWith(status int) {
	f.mu.Lock()
	f.status = status
	f.mu.Unlock()
}

func newModel(t *testing.T, provider *fakeProvider, extra map[string]any) Model {
	t.Helper()
	body := map[string]any{
		"name": fmt.Sprintf("model-%d", nameSeq.Add(1)), "provider": "openai", "base_url": provider.URL + "/v1", "model": "deepseek-chat",
		"api_key": "sk-original-key", "enabled": true,
	}
	for k, v := range extra {
		body[k] = v
	}
	status, raw := api(t, "admin", "POST", "/api/v1/llm/models", body)
	mustStatus(t, 201, status, raw)
	return decode[Model](t, raw)
}

type listing struct {
	Items    []Model           `json:"items"`
	Total    int               `json:"total"`
	Defaults map[string]*int64 `json:"defaults"`
}

func list(t *testing.T) listing {
	t.Helper()
	status, raw := api(t, "viewer", "GET", "/api/v1/llm/models", nil)
	mustStatus(t, 200, status, raw)
	return decode[listing](t, raw)
}

func setDefaults(t *testing.T, chat, investigation any) (int, []byte) {
	t.Helper()
	return api(t, "admin", "PUT", "/api/v1/llm/defaults", map[string]any{"chat": chat, "investigation": investigation})
}

func auditActions(t *testing.T) []string {
	t.Helper()
	rows, err := testPool.Query(context.Background(), `SELECT action FROM audit_log WHERE action LIKE 'llm.%' ORDER BY id`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var a string
		if err := rows.Scan(&a); err != nil {
			t.Fatal(err)
		}
		out = append(out, a)
	}
	return out
}

func TestRolesViewerReadsAdminChanges(t *testing.T) {
	setup(t)
	provider := newFakeProvider(t)
	model := newModel(t, provider, nil)
	id := fmt.Sprint(model.ID)

	for _, c := range []struct {
		method, path string
		body         any
	}{
		{"POST", "/api/v1/llm/models", map[string]any{"name": "x", "provider": "anthropic", "model": "m"}},
		{"PUT", "/api/v1/llm/models/" + id, map[string]any{"name": "x", "provider": "anthropic", "model": "m"}},
		{"DELETE", "/api/v1/llm/models/" + id, nil},
		{"POST", "/api/v1/llm/models/" + id + "/test", nil},
		{"PUT", "/api/v1/llm/defaults", map[string]any{"chat": nil, "investigation": nil}},
	} {
		for _, role := range []string{"viewer", "operator"} {
			if status, body := api(t, role, c.method, c.path, c.body); status != 403 {
				t.Errorf("%s %s %s: status %d: %s", role, c.method, c.path, status, body)
			}
		}
	}
	if status, _ := api(t, "", "GET", "/api/v1/llm/models", nil); status != 401 {
		t.Errorf("anonymous read: %d", status)
	}
	if got := list(t); got.Total != 1 {
		t.Fatalf("the model must survive the refused calls: %+v", got)
	}
}

func TestKeyNeverLeavesTheServer(t *testing.T) {
	setup(t)
	provider := newFakeProvider(t)
	const secret = "sk-very-secret-value"
	model := newModel(t, provider, map[string]any{"api_key": secret})
	if !model.HasKey {
		t.Fatal("has_key must be true")
	}
	var bodies [][]byte
	_, raw := api(t, "admin", "GET", "/api/v1/llm/models", nil)
	bodies = append(bodies, raw)
	_, raw = api(t, "viewer", "GET", "/api/v1/llm/models", nil)
	bodies = append(bodies, raw)
	_, raw = api(t, "admin", "PUT", fmt.Sprintf("/api/v1/llm/models/%d", model.ID),
		map[string]any{"name": model.Name, "provider": "openai", "base_url": model.BaseURL, "model": "m2"})
	bodies = append(bodies, raw)
	_, raw = api(t, "admin", "POST", fmt.Sprintf("/api/v1/llm/models/%d/test", model.ID), nil)
	bodies = append(bodies, raw)
	_, raw = setDefaults(t, model.ID, nil)
	bodies = append(bodies, raw)
	for i, b := range bodies {
		if strings.Contains(string(b), secret) || strings.Contains(string(b), "api_key") {
			t.Errorf("response %d exposes the key: %s", i, b)
		}
	}

	var stored []byte
	if err := testPool.QueryRow(context.Background(), `SELECT api_key FROM llm_models WHERE id = $1`, model.ID).Scan(&stored); err != nil {
		t.Fatal(err)
	}
	if len(stored) == 0 || bytes.Contains(stored, []byte(secret)) {
		t.Fatal("the key must be stored encrypted")
	}
}

func TestInputIsValidatedAtTheEdge(t *testing.T) {
	setup(t)
	provider := newFakeProvider(t)
	existing := newModel(t, provider, nil)
	valid := func(over map[string]any) map[string]any {
		body := map[string]any{"name": "fresh", "provider": "openai", "base_url": "https://api.example.com/v1", "model": "m"}
		for k, v := range over {
			body[k] = v
		}
		return body
	}
	for name, c := range map[string]struct {
		body map[string]any
		want int
	}{
		"no name":                 {valid(map[string]any{"name": "  "}), 400},
		"long name":               {valid(map[string]any{"name": strings.Repeat("名", 101)}), 400},
		"unknown provider":        {valid(map[string]any{"provider": "gemini"}), 400},
		"no model":                {valid(map[string]any{"model": ""}), 400},
		"openai without base url": {valid(map[string]any{"base_url": ""}), 400},
		"base url not http":       {valid(map[string]any{"base_url": "ftp://x.example.com"}), 400},
		"base url without host":   {valid(map[string]any{"base_url": "http://"}), 400},
		"base url not a url":      {valid(map[string]any{"base_url": "not a url"}), 400},
		"huge key":                {valid(map[string]any{"api_key": strings.Repeat("k", 5000)}), 400},
		"duplicate name":          {valid(map[string]any{"name": existing.Name}), 409},
		"fine":                    {valid(nil), 201},
		"anthropic default url":   {valid(map[string]any{"name": "claude", "provider": "anthropic", "base_url": ""}), 201},
	} {
		status, raw := api(t, "admin", "POST", "/api/v1/llm/models", c.body)
		if status != c.want {
			t.Errorf("%s: status %d, want %d: %s", name, status, c.want, raw)
		}
		if c.want >= 400 && !strings.Contains(string(raw), `"error"`) {
			t.Errorf("%s: no error message: %s", name, raw)
		}
	}
	if status, _ := api(t, "admin", "PUT", "/api/v1/llm/models/99999", valid(nil)); status != 404 {
		t.Errorf("update of a missing model: %d", status)
	}
	status, raw := api(t, "admin", "PUT", fmt.Sprintf("/api/v1/llm/models/%d", existing.ID), valid(map[string]any{"name": "claude"}))
	if status != 409 {
		t.Errorf("renaming onto another model: %d %s", status, raw)
	}
}

// The fake provider shows which key a call carried, which is how the key handling is observed.
func TestUpdateKeepsReplacesAndClearsTheKey(t *testing.T) {
	setup(t)
	provider := newFakeProvider(t)
	model := newModel(t, provider, nil)
	path := fmt.Sprintf("/api/v1/llm/models/%d", model.ID)
	update := func(extra map[string]any) Model {
		body := map[string]any{"name": model.Name, "provider": "openai", "base_url": model.BaseURL, "model": "deepseek-chat"}
		for k, v := range extra {
			body[k] = v
		}
		status, raw := api(t, "admin", "PUT", path, body)
		mustStatus(t, 200, status, raw)
		return decode[Model](t, raw)
	}
	probe := func() string {
		status, raw := api(t, "admin", "POST", path+"/test", nil)
		mustStatus(t, 200, status, raw)
		return provider.lastAuth()
	}

	if got := probe(); got != "Bearer sk-original-key" {
		t.Fatalf("initial key: %q", got)
	}
	if m := update(map[string]any{"model": "renamed"}); !m.HasKey || m.ModelID != "renamed" {
		t.Fatalf("omitting api_key must keep the key: %+v", m)
	}
	if got := probe(); got != "Bearer sk-original-key" {
		t.Fatalf("key after update without api_key: %q", got)
	}
	if m := update(map[string]any{"api_key": ""}); !m.HasKey {
		t.Fatalf("an empty api_key must keep the key: %+v", m)
	}
	if m := update(map[string]any{"api_key": "sk-new-key"}); !m.HasKey {
		t.Fatal("has_key")
	}
	if got := probe(); got != "Bearer sk-new-key" {
		t.Fatalf("replaced key: %q", got)
	}
	if m := update(map[string]any{"clear_key": true}); m.HasKey {
		t.Fatalf("clear_key must drop the key: %+v", m)
	}
	if got := probe(); got != "" {
		t.Fatalf("no key must mean no Authorization header, got %q", got)
	}
}

func TestDefaultsReplaceAsAWholeAndDriveDefaultAndHasDefault(t *testing.T) {
	setup(t)
	ctx := context.Background()
	provider := newFakeProvider(t)
	a, b := newModel(t, provider, nil), newModel(t, provider, nil)

	if _, _, err := testService.Default(ctx, PurposeChat); !errors.Is(err, ErrNoModel) {
		t.Fatalf("no default yet: %v", err)
	}
	if ok, err := testService.HasDefault(ctx, testPool, PurposeChat); err != nil || ok {
		t.Fatalf("HasDefault before: %v %v", ok, err)
	}

	// Both keys are always sent; an id sets, null clears.
	status, raw := setDefaults(t, a.ID, b.ID)
	mustStatus(t, 200, status, raw)
	if got := list(t).Defaults; *got["chat"] != a.ID || *got["investigation"] != b.ID {
		t.Fatalf("defaults %v", got)
	}
	_, model, err := testService.Default(ctx, PurposeInvestigation)
	if err != nil || model.ID != b.ID {
		t.Fatalf("Default(investigation): %+v %v", model, err)
	}
	tx, err := testPool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if ok, err := testService.HasDefault(ctx, tx, PurposeChat); err != nil || !ok {
		t.Fatalf("HasDefault in a transaction: %v %v", ok, err)
	}
	_ = tx.Rollback(ctx)

	status, raw = setDefaults(t, b.ID, nil)
	mustStatus(t, 200, status, raw)
	got := list(t).Defaults
	if *got["chat"] != b.ID || got["investigation"] != nil {
		t.Fatalf("null must clear that purpose only: %v", got)
	}
	if _, _, err := testService.Default(ctx, PurposeInvestigation); !errors.Is(err, ErrNoModel) {
		t.Fatalf("cleared default: %v", err)
	}

	// A request that leaves a purpose out is refused instead of guessing what it meant.
	status, raw = api(t, "admin", "PUT", "/api/v1/llm/defaults", map[string]any{"chat": a.ID})
	mustStatus(t, 400, status, raw)
	if status, _ := setDefaults(t, 99999, nil); status != 400 {
		t.Fatalf("an unknown model id: %d", status)
	}
	if got := list(t).Defaults; *got["chat"] != b.ID {
		t.Fatalf("a refused request must change nothing: %v", got)
	}
}

func TestDisabledModelCannotBeDefaultAndDisablingClearsDefault(t *testing.T) {
	setup(t)
	ctx := context.Background()
	provider := newFakeProvider(t)
	disabled := newModel(t, provider, map[string]any{"enabled": false})

	status, raw := setDefaults(t, disabled.ID, nil)
	mustStatus(t, 400, status, raw)
	if !strings.Contains(string(raw), "启用") {
		t.Fatalf("the refusal must say to enable the model first: %s", raw)
	}
	if got := list(t).Defaults; got["chat"] != nil {
		t.Fatalf("defaults %v", got)
	}
	if _, _, err := testService.Client(ctx, disabled.ID); !errors.Is(err, ErrNoModel) {
		t.Fatalf("a disabled model has no client: %v", err)
	}

	model := newModel(t, provider, nil)
	if status, raw := setDefaults(t, model.ID, model.ID); status != 200 {
		t.Fatalf("%d %s", status, raw)
	}
	body := map[string]any{"name": model.Name, "provider": "openai", "base_url": model.BaseURL, "model": model.ModelID, "enabled": false}
	status, raw = api(t, "admin", "PUT", fmt.Sprintf("/api/v1/llm/models/%d", model.ID), body)
	mustStatus(t, 200, status, raw)
	got := list(t).Defaults
	if got["chat"] != nil || got["investigation"] != nil {
		t.Fatalf("disabling the default model must clear its defaults: %v", got)
	}
	if ok, _ := testService.HasDefault(ctx, testPool, PurposeChat); ok {
		t.Fatal("HasDefault after disabling")
	}
}

func TestDeleteClearsDefaults(t *testing.T) {
	setup(t)
	provider := newFakeProvider(t)
	model, other := newModel(t, provider, nil), newModel(t, provider, nil)
	setDefaults(t, model.ID, other.ID)

	status, raw := api(t, "admin", "DELETE", fmt.Sprintf("/api/v1/llm/models/%d", model.ID), nil)
	mustStatus(t, 204, status, raw)
	got := list(t)
	if got.Total != 1 || got.Defaults["chat"] != nil || *got.Defaults["investigation"] != other.ID {
		t.Fatalf("%+v", got)
	}
	if status, _ := api(t, "admin", "DELETE", fmt.Sprintf("/api/v1/llm/models/%d", model.ID), nil); status != 404 {
		t.Fatalf("deleting twice: %d", status)
	}
}

func TestConnectionTestIsStoredWhetherItPassesOrFails(t *testing.T) {
	setup(t)
	provider := newFakeProvider(t)
	model := newModel(t, provider, nil)
	path := fmt.Sprintf("/api/v1/llm/models/%d/test", model.ID)

	status, raw := api(t, "admin", "POST", path, nil)
	mustStatus(t, 200, status, raw)
	tested := decode[Model](t, raw)
	if !tested.TestOK || tested.TestedAt == nil || tested.TestDetail == "" {
		t.Fatalf("a passing test: %+v", tested)
	}

	provider.failWith(401)
	status, raw = api(t, "admin", "POST", path, nil)
	mustStatus(t, 200, status, raw) // a failed connection is an answer, not an error of this API
	failed := decode[Model](t, raw)
	if failed.TestOK || failed.TestedAt == nil || !strings.Contains(failed.TestDetail, "密钥被拒绝") {
		t.Fatalf("a failing test: %+v", failed)
	}
	if !failed.TestedAt.After(*tested.TestedAt) {
		t.Fatal("tested_at must move on every test")
	}
	if got := list(t).Items[0]; got.TestOK || !strings.Contains(got.TestDetail, "密钥被拒绝") {
		t.Fatalf("the failure must be stored: %+v", got)
	}

	if status, _ := api(t, "admin", "POST", "/api/v1/llm/models/99999/test", nil); status != 404 {
		t.Fatalf("a missing model: %d", status)
	}

	// A model that cannot be reached at all is explained too, and a disabled one can still be tested.
	dead := httptest.NewServer(http.NotFoundHandler())
	address := dead.URL
	dead.Close()
	unreachable := newModel(t, provider, map[string]any{"base_url": address + "/v1", "enabled": false})
	status, raw = api(t, "admin", "POST", fmt.Sprintf("/api/v1/llm/models/%d/test", unreachable.ID), nil)
	mustStatus(t, 200, status, raw)
	if m := decode[Model](t, raw); m.TestOK || !strings.Contains(m.TestDetail, "连不上") {
		t.Fatalf("%+v", m)
	}
}

func TestChangesAreAudited(t *testing.T) {
	setup(t)
	provider := newFakeProvider(t)
	model := newModel(t, provider, nil)
	path := fmt.Sprintf("/api/v1/llm/models/%d", model.ID)
	api(t, "admin", "PUT", path, map[string]any{"name": model.Name, "provider": "openai", "base_url": model.BaseURL, "model": "m2"})
	setDefaults(t, model.ID, nil)
	api(t, "admin", "POST", path+"/test", nil)
	api(t, "admin", "DELETE", path, nil)

	want := []string{"llm.model.create", "llm.model.update", "llm.defaults.set", "llm.model.test", "llm.model.delete"}
	if got := auditActions(t); strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("audit actions %v, want %v", got, want)
	}
	var actor, target string
	if err := testPool.QueryRow(context.Background(), `SELECT actor, target FROM audit_log WHERE action = 'llm.model.create'`).Scan(&actor, &target); err != nil {
		t.Fatal(err)
	}
	if actor != "admin" || target != fmt.Sprintf("llm_model:%d", model.ID) {
		t.Fatalf("actor %q target %q", actor, target)
	}

	// A refused change leaves no audit row behind.
	before := len(auditActions(t))
	api(t, "admin", "POST", "/api/v1/llm/models", map[string]any{"name": "", "provider": "openai", "model": "m"})
	if after := len(auditActions(t)); after != before {
		t.Fatalf("audit rows %d -> %d", before, after)
	}
}

func TestClientFromServiceTalksToTheConfiguredModel(t *testing.T) {
	setup(t)
	provider := newFakeProvider(t)
	model := newModel(t, provider, nil)
	setDefaults(t, model.ID, nil)

	client, got, err := testService.Default(context.Background(), PurposeChat)
	if err != nil || got.ID != model.ID {
		t.Fatalf("%+v %v", got, err)
	}
	resp, err := client.Chat(context.Background(), Request{Messages: []Message{{Role: RoleUser, Text: "hi"}}}, nil)
	if err != nil || resp.Text != "ok" || provider.lastAuth() != "Bearer sk-original-key" {
		t.Fatalf("%+v %v auth %q", resp, err, provider.lastAuth())
	}
	if _, _, err := testService.Client(context.Background(), 99999); !errors.Is(err, ErrNoModel) {
		t.Fatalf("a missing model: %v", err)
	}
}
