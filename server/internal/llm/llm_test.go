package llm

import (
	"bytes"
	"context"
	"database/sql"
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
	"github.com/pressly/goose/v3"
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
	testBase    string                  // the database server, for tests that need a database of their own
	nameSeq     atomic.Int64
)

func TestMain(m *testing.M) { os.Exit(run(m)) }

// createDatabase gives a test its own database so packages can test in parallel.
func createDatabase(ctx context.Context, base, name string) string {
	admin, err := pgxpool.New(ctx, base)
	if err != nil {
		panic(err)
	}
	defer admin.Close()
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
	return parsed.String()
}

func run(m *testing.M) int {
	testBase = os.Getenv("PICUS_TEST_DATABASE_URL")
	if testBase == "" {
		return m.Run() // the database tests skip themselves
	}
	ctx := context.Background()
	var err error
	if testPool, err = store.Open(ctx, createDatabase(ctx, testBase, "picus_test_llm")); err != nil {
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
	testHandler = httpapi.New(authService, config.Config{Server: config.Server{Timezone: "Asia/Shanghai"}}, "test", fstest.MapFS{}, log, testPool.Ping, testService)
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
	if _, err := testPool.Exec(context.Background(), `TRUNCATE llm_providers, llm_models, llm_defaults, llm_backfills, audit_log CASCADE`); err != nil {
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

// fakeProvider is an OpenAI-compatible endpoint: it answers chat with "ok", lists models, and
// records the Authorization header it gets. A failure echoes that header, as some services do.
type fakeProvider struct {
	*httptest.Server
	mu     sync.Mutex
	auth   string
	status int    // 0 answers normally
	list   string // the body of the model list
}

func newFakeProvider(t *testing.T) *fakeProvider {
	f := &fakeProvider{list: `{"object":"list","data":[{"id":"deepseek-flash"},{"id":"some-new-model"}]}`}
	f.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		f.auth = r.Header.Get("Authorization")
		status, list := f.status, f.list
		f.mu.Unlock()
		if status != 0 {
			w.WriteHeader(status)
			_, _ = fmt.Fprintf(w, `{"error":{"message":"denied: %s"}}`, r.Header.Get("Authorization"))
			return
		}
		if strings.HasSuffix(r.URL.Path, "/models") {
			_, _ = w.Write([]byte(list))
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

func newProvider(t *testing.T, provider *fakeProvider, extra map[string]any) Provider {
	t.Helper()
	body := map[string]any{
		"kind": "openai", "name": fmt.Sprintf("provider-%d", nameSeq.Add(1)), "base_url": provider.URL + "/v1",
		"api_key": "sk-original-key", "enabled": true,
	}
	for k, v := range extra {
		body[k] = v
	}
	status, raw := api(t, "admin", "POST", "/api/v1/llm/providers", body)
	mustStatus(t, 201, status, raw)
	return decode[Provider](t, raw)
}

// newModel adds one model to the provider.
func newModel(t *testing.T, p Provider, extra map[string]any) Model {
	t.Helper()
	body := map[string]any{"model": fmt.Sprintf("model-%d", nameSeq.Add(1))}
	for k, v := range extra {
		body[k] = v
	}
	status, raw := api(t, "admin", "POST", fmt.Sprintf("/api/v1/llm/providers/%d/models", p.ID), body)
	mustStatus(t, 201, status, raw)
	return decode[struct{ Items []Model }](t, raw).Items[0]
}

type listing struct {
	Items    []Provider        `json:"items"`
	Defaults map[string]*int64 `json:"defaults"`
}

func list(t *testing.T) listing {
	t.Helper()
	status, raw := api(t, "admin", "GET", "/api/v1/llm/providers", nil)
	mustStatus(t, 200, status, raw)
	return decode[listing](t, raw)
}

func setDefaults(t *testing.T, chat, investigation any) (int, []byte) {
	t.Helper()
	return api(t, "admin", "PUT", "/api/v1/llm/defaults", map[string]any{"chat": chat, "investigation": investigation})
}

func TestRolesViewerChoosesAdminChanges(t *testing.T) {
	setup(t)
	provider := newFakeProvider(t)
	p := newProvider(t, provider, nil)
	m := newModel(t, p, nil)
	pid, mid := fmt.Sprint(p.ID), fmt.Sprint(m.ID)

	for _, c := range []struct {
		method, path string
		body         any
	}{
		{"GET", "/api/v1/llm/providers", nil},
		{"POST", "/api/v1/llm/providers", map[string]any{"kind": "anthropic", "name": "x"}},
		{"PUT", "/api/v1/llm/providers/" + pid, map[string]any{"kind": "anthropic", "name": "x"}},
		{"DELETE", "/api/v1/llm/providers/" + pid, nil},
		{"POST", "/api/v1/llm/providers/" + pid + "/test", nil},
		{"POST", "/api/v1/llm/providers/" + pid + "/discover", nil},
		{"POST", "/api/v1/llm/providers/" + pid + "/models", map[string]any{"model": "x"}},
		{"PUT", "/api/v1/llm/models/" + mid, map[string]any{"enabled": false}},
		{"DELETE", "/api/v1/llm/models/" + mid, nil},
		{"PUT", "/api/v1/llm/defaults", map[string]any{"chat": nil, "investigation": nil}},
	} {
		for _, role := range []string{"viewer", "operator"} {
			if status, body := api(t, role, c.method, c.path, c.body); status != 403 {
				t.Errorf("%s %s %s: status %d: %s", role, c.method, c.path, status, body)
			}
		}
	}
	for _, path := range []string{"/api/v1/llm/models", "/api/v1/llm/presets"} {
		if status, body := api(t, "viewer", "GET", path, nil); status != 200 {
			t.Errorf("viewer GET %s: %d: %s", path, status, body)
		}
		if status, _ := api(t, "", "GET", path, nil); status != 401 {
			t.Errorf("anonymous GET %s: %d", path, status)
		}
	}
	if got := list(t); len(got.Items) != 1 || len(got.Items[0].Models) != 1 {
		t.Fatalf("the provider and model must survive the refused calls: %+v", got)
	}
}

// Creating, changing and deleting providers and models.
func TestProviderAndModelLifecycle(t *testing.T) {
	setup(t)
	provider := newFakeProvider(t)
	p := newProvider(t, provider, map[string]any{"name": "DeepSeek"})
	pid := fmt.Sprintf("/api/v1/llm/providers/%d", p.ID)

	if status, raw := api(t, "admin", "POST", "/api/v1/llm/providers", map[string]any{"kind": "openai", "name": "x"}); status != 400 {
		t.Errorf("openai without address: status %d: %s", status, raw)
	}
	if status, _ := api(t, "admin", "POST", "/api/v1/llm/providers", map[string]any{"kind": "anthropic", "name": "DeepSeek"}); status != 409 {
		t.Errorf("a provider name is unique: %d", status)
	}
	if status, raw := api(t, "admin", "POST", "/api/v1/llm/providers", map[string]any{"kind": "anthropic", "name": "Anthropic"}); status != 201 {
		t.Errorf("anthropic needs no address: %d %s", status, raw)
	}

	// Models: the name defaults to the model, known models bring their window, what is sent wins.
	known := newModel(t, p, map[string]any{"model": "deepseek-flash"})
	if known.Name != "deepseek-flash" || known.ContextWindow != 1048576 || !known.Reasoning || known.Provider != "DeepSeek" || !known.Enabled {
		t.Fatalf("a known model: %+v", known)
	}
	custom := newModel(t, p, map[string]any{"model": "deepseek-reasoner", "name": "推理", "context_window": 64000, "reasoning": true, "enabled": false})
	if custom.Name != "推理" || custom.ContextWindow != 64000 || !custom.Reasoning || custom.Enabled {
		t.Fatalf("a custom model: %+v", custom)
	}
	status, raw := api(t, "admin", "POST", pid+"/models", map[string]any{"model": "deepseek-flash"})
	mustStatus(t, 409, status, raw)
	// A batch is all or none.
	status, raw = api(t, "admin", "POST", pid+"/models", map[string]any{"models": []map[string]any{{"model": "fresh-a"}, {"model": "deepseek-flash"}}})
	mustStatus(t, 409, status, raw)
	status, raw = api(t, "admin", "POST", pid+"/models", map[string]any{"models": []map[string]any{{"model": "fresh-a"}, {"model": "fresh-b"}}})
	mustStatus(t, 201, status, raw)
	if added := decode[struct{ Items []Model }](t, raw).Items; len(added) != 2 {
		t.Fatalf("batch: %s", raw)
	}
	if status, raw := api(t, "admin", "POST", pid+"/models", map[string]any{"model": "m", "context_window": -1}); status != 400 {
		t.Errorf("a negative window: status %d: %s", status, raw)
	}
	if status, _ := api(t, "admin", "POST", "/api/v1/llm/providers/99999/models", map[string]any{"model": "m"}); status != 404 {
		t.Errorf("a missing provider: %d", status)
	}

	mpath := fmt.Sprintf("/api/v1/llm/models/%d", known.ID)
	status, raw = api(t, "admin", "PUT", mpath, map[string]any{"name": "快速", "context_window": 32000, "reasoning": true})
	mustStatus(t, 200, status, raw)
	if m := decode[Model](t, raw); m.Name != "快速" || m.ContextWindow != 32000 || !m.Reasoning || m.ModelID != "deepseek-flash" || !m.Enabled {
		t.Fatalf("a change leaves what it does not mention: %+v", m)
	}
	if status, _ := api(t, "admin", "PUT", "/api/v1/llm/models/99999", map[string]any{"enabled": false}); status != 404 {
		t.Errorf("a missing model: %d", status)
	}

	// The prefix check follows the catalog until the administrator sets it, and again after "catalog".
	for _, step := range []struct {
		set  string
		want *bool
	}{{"on", ptr(true)}, {"off", ptr(false)}, {"catalog", nil}} {
		status, raw = api(t, "admin", "PUT", mpath, map[string]any{"prefix_check": step.set})
		mustStatus(t, 200, status, raw)
		m := decode[Model](t, raw)
		if (m.PrefixCheck == nil) != (step.want == nil) || (m.PrefixCheck != nil && *m.PrefixCheck != *step.want) || m.CatalogPrefixCheck || m.Name != "快速" {
			t.Fatalf("prefix_check %q: %+v", step.set, m)
		}
	}
	if status, _ := api(t, "admin", "PUT", mpath, map[string]any{"prefix_check": "maybe"}); status != 400 {
		t.Errorf("an unknown prefix_check: %d", status)
	}

	status, raw = api(t, "admin", "PUT", pid, map[string]any{"kind": "openai", "name": "DeepSeek 官方", "base_url": p.BaseURL, "enabled": false})
	mustStatus(t, 200, status, raw)
	if got := decode[Provider](t, raw); got.Name != "DeepSeek 官方" || got.Enabled || len(got.Models) != 4 {
		t.Fatalf("an update: %+v", got)
	}
	if status, _ := api(t, "admin", "DELETE", mpath, nil); status != 204 {
		t.Fatalf("delete model: %d", status)
	}
	if status, _ := api(t, "admin", "DELETE", mpath, nil); status != 404 {
		t.Fatalf("delete model twice: %d", status)
	}
	// Deleting a provider takes its models along.
	if status, _ := api(t, "admin", "DELETE", pid, nil); status != 204 {
		t.Fatalf("delete provider: %d", status)
	}
	var models int
	if err := testPool.QueryRow(context.Background(), `SELECT count(*) FROM llm_models`).Scan(&models); err != nil || models != 0 {
		t.Fatalf("models left after their provider went: %d %v", models, err)
	}

	// Every change was audited in its own transaction.
	var audited int
	if err := testPool.QueryRow(context.Background(), `SELECT count(*) FROM audit_log WHERE action LIKE 'llm.%' AND actor = 'admin'`).Scan(&audited); err != nil || audited < 10 {
		t.Fatalf("audit rows: %d %v", audited, err)
	}
}

func TestKeyNeverLeavesTheServer(t *testing.T) {
	setup(t)
	provider := newFakeProvider(t)
	const secret = "sk-very-secret-value"
	p := newProvider(t, provider, map[string]any{"api_key": secret})
	if !p.HasKey {
		t.Fatal("has_key must be true")
	}
	m := newModel(t, p, nil)
	var bodies [][]byte
	for _, c := range [][2]string{{"admin", "/api/v1/llm/providers"}, {"admin", "/api/v1/llm/models"}, {"viewer", "/api/v1/llm/models"}} {
		_, raw := api(t, c[0], "GET", c[1], nil)
		bodies = append(bodies, raw)
	}
	_, raw := api(t, "admin", "PUT", fmt.Sprintf("/api/v1/llm/providers/%d", p.ID), map[string]any{"kind": "openai", "name": p.Name, "base_url": p.BaseURL})
	bodies = append(bodies, raw)
	_, raw = api(t, "admin", "POST", fmt.Sprintf("/api/v1/llm/providers/%d/test", p.ID), nil)
	bodies = append(bodies, raw)
	_, raw = api(t, "admin", "POST", fmt.Sprintf("/api/v1/llm/providers/%d/discover", p.ID), nil)
	bodies = append(bodies, raw)
	_, raw = setDefaults(t, m.ID, nil)
	bodies = append(bodies, raw)
	for i, b := range bodies {
		if strings.Contains(string(b), secret) || strings.Contains(string(b), "api_key") {
			t.Errorf("response %d exposes the key: %s", i, b)
		}
	}

	var stored []byte
	if err := testPool.QueryRow(context.Background(), `SELECT api_key FROM llm_providers WHERE id = $1`, p.ID).Scan(&stored); err != nil {
		t.Fatal(err)
	}
	if len(stored) == 0 || bytes.Contains(stored, []byte(secret)) {
		t.Fatal("the key must be stored encrypted")
	}
}

// A provider that echoes the key in its error has it masked before the message is shown or stored.
func TestEchoedKeyIsMasked(t *testing.T) {
	setup(t)
	provider := newFakeProvider(t)
	const secret = "sk-echoed-secret-value"
	p := newProvider(t, provider, map[string]any{"api_key": secret})
	newModel(t, p, nil)
	provider.failWith(401)

	_, err := newOpenAI(provider.URL+"/v1", "m", secret, plainProfile(), nil).Chat(context.Background(), Request{Messages: []Message{{Role: RoleUser, Text: "hi"}}}, nil)
	var apiErr *Error
	if !errors.As(err, &apiErr) || strings.Contains(apiErr.Detail, secret) || !strings.Contains(apiErr.Detail, "***") {
		t.Fatalf("detail: %v", err)
	}
	status, raw := api(t, "admin", "POST", fmt.Sprintf("/api/v1/llm/providers/%d/test", p.ID), nil)
	mustStatus(t, 200, status, raw)
	if strings.Contains(string(raw), secret) || !strings.Contains(string(raw), "***") {
		t.Fatalf("test answer: %s", raw)
	}
	var stored string
	if err := testPool.QueryRow(context.Background(), `SELECT test_detail || test_reason::text FROM llm_providers WHERE id = $1`, p.ID).Scan(&stored); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(stored, secret) {
		t.Fatalf("stored result: %s", stored)
	}
}

// The fake provider shows which key a call carried, which is how the key handling is observed.
func TestUpdateKeepsReplacesAndClearsTheKey(t *testing.T) {
	setup(t)
	provider := newFakeProvider(t)
	p := newProvider(t, provider, nil)
	newModel(t, p, nil)
	path := fmt.Sprintf("/api/v1/llm/providers/%d", p.ID)
	update := func(extra map[string]any) Provider {
		body := map[string]any{"kind": "openai", "name": p.Name, "base_url": p.BaseURL}
		for k, v := range extra {
			body[k] = v
		}
		status, raw := api(t, "admin", "PUT", path, body)
		mustStatus(t, 200, status, raw)
		return decode[Provider](t, raw)
	}
	probe := func() string {
		status, raw := api(t, "admin", "POST", path+"/test", nil)
		mustStatus(t, 200, status, raw)
		return provider.lastAuth()
	}

	if got := probe(); got != "Bearer sk-original-key" {
		t.Fatalf("initial key: %q", got)
	}
	if got := update(map[string]any{"name": "renamed"}); !got.HasKey || got.Name != "renamed" || got.TestedAt == nil {
		t.Fatalf("omitting api_key must keep the key, and a rename the test result: %+v", got)
	}
	if got := update(map[string]any{"api_key": ""}); !got.HasKey {
		t.Fatalf("an empty api_key must keep the key: %+v", got)
	}
	if got := update(map[string]any{"api_key": "sk-new-key"}); !got.HasKey || got.TestedAt != nil {
		t.Fatalf("a new key invalidates the test: %+v", got)
	}
	if got := probe(); got != "Bearer sk-new-key" {
		t.Fatalf("replaced key: %q", got)
	}
	if got := update(map[string]any{"clear_key": true}); got.HasKey {
		t.Fatalf("clear_key must drop the key: %+v", got)
	}
	if got := probe(); got != "" {
		t.Fatalf("no key must mean no Authorization header, got %q", got)
	}
}

// A key belongs to the address it was given for: moving the provider elsewhere without a new key drops it.
func TestChangingTheAddressDropsTheKey(t *testing.T) {
	setup(t)
	provider := newFakeProvider(t)
	p := newProvider(t, provider, nil)
	path := fmt.Sprintf("/api/v1/llm/providers/%d", p.ID)
	update := func(baseURL string, extra map[string]any) Provider {
		body := map[string]any{"kind": "openai", "name": p.Name, "base_url": baseURL}
		for k, v := range extra {
			body[k] = v
		}
		status, raw := api(t, "admin", "PUT", path, body)
		mustStatus(t, 200, status, raw)
		return decode[Provider](t, raw)
	}
	if got := update(provider.URL+"/v2", map[string]any{"api_key": "sk-for-v2"}); !got.HasKey {
		t.Fatalf("a new address with a new key keeps that key: %+v", got)
	}
	if got := update(provider.URL+"/v3", nil); got.HasKey {
		t.Fatalf("a new address without a key must drop the old one: %+v", got)
	}
	status, raw := api(t, "admin", "PUT", path, map[string]any{"kind": "anthropic", "name": p.Name, "api_key": "sk-ant"})
	mustStatus(t, 200, status, raw)
	status, raw = api(t, "admin", "PUT", path, map[string]any{"kind": "openai", "name": p.Name, "base_url": provider.URL + "/v3"})
	mustStatus(t, 200, status, raw)
	if decode[Provider](t, raw).HasKey {
		t.Fatal("changing the kind must drop the key too")
	}
}

func TestChoicesShowViewersOnlyUsableModelsWithoutAddressOrKey(t *testing.T) {
	setup(t)
	provider := newFakeProvider(t)
	p := newProvider(t, provider, map[string]any{"name": "DeepSeek"})
	m := newModel(t, p, map[string]any{"model": "deepseek-flash", "reasoning": true})
	newModel(t, p, map[string]any{"enabled": false})
	off := newProvider(t, provider, map[string]any{"enabled": false})
	newModel(t, off, nil)

	status, raw := api(t, "viewer", "GET", "/api/v1/llm/models", nil)
	mustStatus(t, 200, status, raw)
	got := decode[struct {
		Items    []map[string]any  `json:"items"`
		Defaults map[string]*int64 `json:"defaults"`
	}](t, raw)
	if len(got.Items) != 1 {
		t.Fatalf("only an enabled model of an enabled provider is offered: %s", raw)
	}
	item := got.Items[0]
	if len(item) != 8 || item["reasoning_default"] != "high" || fmt.Sprint(item["reasoning_levels"]) != "[low high max]" || item["id"] != float64(m.ID) || item["name"] != "deepseek-flash" || item["enabled"] != true ||
		item["context_window"] != float64(1048576) || item["reasoning"] != true || item["provider"] != "DeepSeek" {
		t.Fatalf("viewer item = %v", item)
	}
	if _, ok := got.Defaults["chat"]; !ok {
		t.Fatalf("defaults: %v", got.Defaults)
	}
}

func TestDefaultsReplaceAsAWholeAndDriveDefaultAndHasDefault(t *testing.T) {
	setup(t)
	ctx := context.Background()
	provider := newFakeProvider(t)
	p := newProvider(t, provider, nil)
	a, b := newModel(t, p, nil), newModel(t, p, nil)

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
	client, model, err := testService.Default(ctx, PurposeInvestigation)
	if err != nil || model.ID != b.ID || client == nil || model.Provider != p.Name {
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

// A model is usable when it and its provider are enabled. Switching either off hides it from the
// defaults until it is switched on again; deleting it clears them. A disabled one cannot be made the default.
func TestSwitchingOffHidesTheDefaultsDeletingClearsThem(t *testing.T) {
	setup(t)
	ctx := context.Background()
	provider := newFakeProvider(t)
	off := newModel(t, newProvider(t, provider, nil), map[string]any{"enabled": false})
	if status, raw := setDefaults(t, off.ID, nil); status != 400 {
		t.Fatalf("a disabled model as default: %d %s", status, raw)
	}
	if _, _, err := testService.Client(ctx, off.ID); !errors.Is(err, ErrNoModel) {
		t.Fatalf("a disabled model has no client: %v", err)
	}

	switchModel := func(p Provider, m Model, on bool) {
		status, raw := api(t, "admin", "PUT", fmt.Sprintf("/api/v1/llm/models/%d", m.ID), map[string]any{"enabled": on})
		mustStatus(t, 200, status, raw)
	}
	switchProvider := func(p Provider, m Model, on bool) {
		status, raw := api(t, "admin", "PUT", fmt.Sprintf("/api/v1/llm/providers/%d", p.ID),
			map[string]any{"kind": "openai", "name": p.Name, "base_url": p.BaseURL, "enabled": on})
		mustStatus(t, 200, status, raw)
	}
	deleteModel := func(p Provider, m Model, _ bool) {
		status, raw := api(t, "admin", "DELETE", fmt.Sprintf("/api/v1/llm/models/%d", m.ID), nil)
		mustStatus(t, 204, status, raw)
	}
	deleteProvider := func(p Provider, m Model, _ bool) {
		status, raw := api(t, "admin", "DELETE", fmt.Sprintf("/api/v1/llm/providers/%d", p.ID), nil)
		mustStatus(t, 204, status, raw)
	}
	noDefault := func(name string) {
		t.Helper()
		if got := list(t).Defaults; got["chat"] != nil || got["investigation"] != nil {
			t.Fatalf("%s: defaults %v", name, got)
		}
		if ok, _ := testService.HasDefault(ctx, testPool, PurposeChat); ok {
			t.Fatalf("%s: HasDefault", name)
		}
		if _, _, err := testService.Default(ctx, PurposeChat); !errors.Is(err, ErrNoModel) {
			t.Fatalf("%s: Default %v", name, err)
		}
	}
	for _, c := range []struct {
		name       string
		change     func(p Provider, m Model, on bool)
		reversible bool
	}{
		{"model switched off", switchModel, true},
		{"provider switched off", switchProvider, true},
		{"model deleted", deleteModel, false},
		{"provider deleted", deleteProvider, false},
	} {
		p := newProvider(t, provider, nil)
		m := newModel(t, p, nil)
		if status, raw := setDefaults(t, m.ID, m.ID); status != 200 {
			t.Fatalf("%s: %d %s", c.name, status, raw)
		}
		c.change(p, m, false)
		noDefault(c.name)
		if !c.reversible {
			continue
		}
		c.change(p, m, true)
		if got := list(t).Defaults; got["chat"] == nil || *got["chat"] != m.ID || *got["investigation"] != m.ID {
			t.Fatalf("%s and on again: the defaults come back: %v", c.name, got)
		}
		if _, model, err := testService.Default(ctx, PurposeChat); err != nil || model.ID != m.ID {
			t.Fatalf("%s and on again: Default %+v %v", c.name, model, err)
		}
		if status, raw := setDefaults(t, nil, nil); status != 200 {
			t.Fatalf("%s: clear: %d %s", c.name, status, raw)
		}
	}
}

// The test result sits on the provider, whether it passes or fails; a provider without models is
// checked through its model list.
func TestConnectionTestIsStoredWhetherItPassesOrFails(t *testing.T) {
	setup(t)
	provider := newFakeProvider(t)
	p := newProvider(t, provider, nil)
	path := fmt.Sprintf("/api/v1/llm/providers/%d/test", p.ID)

	status, raw := api(t, "admin", "POST", path, nil)
	mustStatus(t, 200, status, raw)
	if viaList := decode[Provider](t, raw); !viaList.TestOK || viaList.TestedAt == nil {
		t.Fatalf("a passing test without models (through the list): %+v", viaList)
	}
	newModel(t, p, nil)
	status, raw = api(t, "admin", "POST", path, nil)
	mustStatus(t, 200, status, raw)
	tested := decode[Provider](t, raw)
	if !tested.TestOK || tested.TestedAt == nil || tested.TestDetail == "" {
		t.Fatalf("a passing test: %+v", tested)
	}

	provider.failWith(401)
	status, raw = api(t, "admin", "POST", path, nil)
	mustStatus(t, 200, status, raw) // a failed connection is an answer, not an error of this API
	failed := decode[Provider](t, raw)
	if failed.TestOK || failed.TestedAt == nil || !strings.Contains(failed.TestDetail, "密钥被拒绝") ||
		failed.TestReason == nil || failed.TestReason.Code != "key_rejected" || failed.TestReason.Params["status"] != float64(401) {
		t.Fatalf("a failing test: %+v", failed)
	}
	if !failed.TestedAt.After(*tested.TestedAt) {
		t.Fatal("tested_at must move on every test")
	}
	if got := list(t).Items[0]; got.TestOK || got.TestDetail != failed.TestDetail {
		t.Fatalf("the failure must be stored: %+v", got)
	}

	if status, _ := api(t, "admin", "POST", "/api/v1/llm/providers/99999/test", nil); status != 404 {
		t.Fatalf("a missing provider: %d", status)
	}
}

// Discover lists what the provider serves, marks what is already added and brings what is known
// of each model; it saves nothing. OpenAI-compatible services list names only, Anthropic also
// reports the window and thinking support.
func TestDiscoverListsTheModelsOfAProvider(t *testing.T) {
	setup(t)
	provider := newFakeProvider(t)
	p := newProvider(t, provider, nil)
	newModel(t, p, map[string]any{"model": "deepseek-flash"})

	type found struct {
		Model         string `json:"model"`
		Known         bool   `json:"known"`
		ContextWindow int    `json:"context_window"`
		Reasoning     bool   `json:"reasoning"`
		Described     bool   `json:"described"`
	}
	discover := func(p Provider) (int, []byte) {
		return api(t, "admin", "POST", fmt.Sprintf("/api/v1/llm/providers/%d/discover", p.ID), nil)
	}
	status, raw := discover(p)
	mustStatus(t, 200, status, raw)
	items := decode[struct{ Items []found }](t, raw).Items
	if len(items) != 2 || items[0] != (found{"deepseek-flash", true, 1048576, true, true}) || items[1] != (found{"some-new-model", false, 0, false, false}) {
		t.Fatalf("openai list: %s", raw)
	}
	// A service that describes its own models (DeepSeek's list does) is taken at its word; a model
	// nobody describes stays "not known".
	provider.mu.Lock()
	provider.list = `{"object":"list","data":[{"id":"deepseek-v4-pro","context_window":2000000,"effort":{"supported_levels":["low","high","max"]}},
		{"id":"plain","context_window":4096,"effort":{"supported_levels":[]}},{"id":"nameless-model"}]}`
	provider.mu.Unlock()
	status, raw = discover(p)
	mustStatus(t, 200, status, raw)
	if items := decode[struct{ Items []found }](t, raw).Items; len(items) != 3 || items[0] != (found{"deepseek-v4-pro", false, 2000000, true, true}) ||
		items[1] != (found{"plain", false, 4096, false, true}) || items[2] != (found{"nameless-model", false, 0, false, false}) {
		t.Fatalf("a self-describing list: %s", raw)
	}
	if got := list(t).Items[0]; len(got.Models) != 1 {
		t.Fatalf("discover must not save anything: %+v", got)
	}

	// A model typed by hand is looked up before it is added: in the catalog, OpenAI-compatible
	// services first unless the kind is given.
	for _, c := range [][2]string{
		{"deepseek-flash", `{"context_window":1048576,"described":true,"max_output":393216,"reasoning":true}`},
		// The vendor states no cap for it: the catalog's fallback.
		{"claude-opus-5-5", `{"context_window":1000000,"described":true,"max_output":128000,"reasoning":true}`},
		{"claude-opus-5-5&kind=openai", `{"context_window":0,"described":false,"max_output":0,"reasoning":false}`},
		{"gpt-4o&kind=openai&base_url=x:y", `{"context_window":128000,"described":true,"max_output":16384,"reasoning":false}`},
		{"nameless-model", `{"context_window":0,"described":false,"max_output":0,"reasoning":false}`},
	} {
		model, want := c[0], c[1]
		status, raw := api(t, "admin", "GET", "/api/v1/llm/known-model?model="+model, nil)
		if status != 200 || strings.TrimSpace(string(raw)) != want {
			t.Fatalf("known %s: %d %s", model, status, raw)
		}
	}
	if status, _ := api(t, "viewer", "GET", "/api/v1/llm/known-model?model=x", nil); status != 403 {
		t.Fatalf("a viewer looked up a model: %d", status)
	}

	anthropicAPI := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path != "/v1/models" || r.Header.Get("X-Api-Key") != "sk-ant" {
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte(`{"type":"error","error":{"type":"authentication_error","message":"invalid x-api-key"}}`))
			return
		}
		_, _ = w.Write([]byte(`{"data":[{"type":"model","id":"claude-test","display_name":"Claude Test","created_at":"2025-01-01T00:00:00Z",
			"max_input_tokens":200000,"max_tokens":64000,"capabilities":{"thinking":{"supported":true}}}],"has_more":false,"first_id":"claude-test","last_id":"claude-test"}`))
	}))
	defer anthropicAPI.Close()
	ant := newProvider(t, provider, map[string]any{"kind": "anthropic", "base_url": anthropicAPI.URL, "api_key": "sk-ant"})
	status, raw = discover(ant)
	mustStatus(t, 200, status, raw)
	if items := decode[struct{ Items []found }](t, raw).Items; len(items) != 1 || items[0] != (found{"claude-test", false, 200000, true, true}) {
		t.Fatalf("anthropic list: %s", raw)
	}

	// Failures are explained to the person, with the likely cause.
	provider.failWith(401)
	status, raw = discover(p)
	if status != 502 || !strings.Contains(string(raw), "密钥被拒绝") || !strings.Contains(string(raw), `"code":"llm.discover_failed"`) ||
		!strings.Contains(string(raw), `"reason":"key_rejected"`) {
		t.Fatalf("a refused key: %d %s", status, raw)
	}
	provider.failWith(0)
	provider.mu.Lock()
	provider.list = `<html>not an API</html>`
	provider.mu.Unlock()
	status, raw = discover(p)
	if status != 502 || !strings.Contains(string(raw), "不是模型列表") {
		t.Fatalf("an answer that is not a list: %d %s", status, raw)
	}
	if status, _ := api(t, "admin", "POST", "/api/v1/llm/providers/99999/discover", nil); status != 404 {
		t.Fatalf("a missing provider: %d", status)
	}
}

// The old one-row-per-model tables become providers with one model each, keeping ids, keys,
// test results and defaults.
func TestMigrationMovesOldModelsIntoProviders(t *testing.T) {
	if testBase == "" {
		t.Skip("PICUS_TEST_DATABASE_URL is not set")
	}
	ctx := context.Background()
	db, err := sql.Open("pgx", createDatabase(ctx, testBase, "picus_test_llm_migrate"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	migrations, err := goose.NewProvider(goose.DialectPostgres, db, os.DirFS("../store/migrations"), goose.WithAllowOutofOrder(true))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := migrations.UpTo(ctx, 20261113169999); err != nil { // everything before the migration under test
		t.Fatal(err)
	}
	for _, q := range []string{
		`INSERT INTO llm_models (name, provider, base_url, model, api_key, enabled, tested_at, test_ok, test_detail, test_reason)
		 VALUES ('DeepSeek 生产', 'openai', 'https://api.deepseek.com/v1', 'deepseek-chat', '\x0102', TRUE, now(), TRUE, '连接正常', '{"code": "ok"}')`,
		`INSERT INTO llm_models (name, provider, base_url, model, enabled) VALUES ('Claude', 'anthropic', '', 'claude-x', FALSE)`,
		// Two old entries of the same model under different names (two accounts, say).
		`INSERT INTO llm_models (name, provider, base_url, model, enabled) VALUES ('GPT 甲', 'openai', 'https://a.example/v1', 'gpt-4o', TRUE)`,
		`INSERT INTO llm_models (name, provider, base_url, model, enabled) VALUES ('GPT 乙', 'openai', 'https://b.example/v1', 'gpt-4o', TRUE)`,
		`INSERT INTO llm_defaults (purpose, model_id) SELECT 'chat', id FROM llm_models WHERE name = 'DeepSeek 生产'`,
	} {
		if _, err := db.ExecContext(ctx, q); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := migrations.Up(ctx); err != nil {
		t.Fatal(err)
	}

	type row struct {
		provider, kind, baseURL, model, name string
		key                                  []byte
		providerOn, modelOn, testOK          bool
		detail, reason                       string
		window                               int
		reasoning                            bool
		defaultOf                            sql.NullString
	}
	rows, err := db.QueryContext(ctx,
		`SELECT p.name, p.kind, p.base_url, m.model, m.name, p.api_key, p.enabled, m.enabled, p.test_ok, p.test_detail, COALESCE(p.test_reason->>'code', ''),
		        m.context_window, m.reasoning, (SELECT purpose FROM llm_defaults d WHERE d.model_id = m.id)
		   FROM llm_models m JOIN llm_providers p ON p.id = m.provider_id ORDER BY m.id`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var got []row
	for rows.Next() {
		var r row
		if err := rows.Scan(&r.provider, &r.kind, &r.baseURL, &r.model, &r.name, &r.key, &r.providerOn, &r.modelOn, &r.testOK, &r.detail, &r.reason, &r.window, &r.reasoning, &r.defaultOf); err != nil {
			t.Fatal(err)
		}
		got = append(got, r)
	}
	if len(got) != 4 {
		t.Fatalf("rows: %+v", got)
	}
	a, b := got[0], got[1]
	for i, want := range []string{"GPT 甲", "GPT 乙"} {
		if r := got[2+i]; r.provider != want || r.model != "gpt-4o" || r.name != "gpt-4o" {
			t.Fatalf("same model under another name, %d: %+v", i, r)
		}
	}
	if a.provider != "DeepSeek 生产" || a.kind != "openai" || a.baseURL != "https://api.deepseek.com/v1" || a.model != "deepseek-chat" ||
		a.name != "deepseek-chat" || !bytes.Equal(a.key, []byte{1, 2}) || !a.providerOn || !a.modelOn || !a.testOK || a.detail != "连接正常" || a.reason != "ok" ||
		a.window != 0 || a.reasoning || a.defaultOf.String != "chat" {
		t.Fatalf("first model: %+v", a)
	}
	if b.provider != "Claude" || b.kind != "anthropic" || b.model != "claude-x" || b.key != nil || b.providerOn || b.modelOn || b.defaultOf.Valid {
		t.Fatalf("second model: %+v", b)
	}
}

// A model that thinks first may use the test's small cap on thinking alone; that still shows the
// model answers, and the test passes.
func TestConnectionTestPassesAModelThatOnlyThought(t *testing.T) {
	setup(t)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		if !strings.Contains(string(raw), `"max_tokens":1024`) {
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"error":{"message":"unexpected cap"}}`))
			return
		}
		sse(w, chunk(`{"reasoning_content":"用户要我回复 ok"}`, "length", ""), ev("", "[DONE]"))
	}))
	defer server.Close()
	p := newProvider(t, &fakeProvider{Server: server}, nil)
	newModel(t, p, map[string]any{"model": "thinker"})
	status, raw := api(t, "admin", "POST", fmt.Sprintf("/api/v1/llm/providers/%d/test", p.ID), nil)
	mustStatus(t, 200, status, raw)
	if got := decode[Provider](t, raw); !got.TestOK {
		t.Fatalf("a model that only thought failed the test: %s", raw)
	}
}

// The fill from the table of known models runs once: what it found empty it fills, and a value
// the administrator clears afterwards stays cleared across restarts.
func TestBackfillRunsOnce(t *testing.T) {
	setup(t)
	ctx := context.Background()
	p := newProvider(t, newFakeProvider(t), nil)
	m := newModel(t, p, map[string]any{"model": "deepseek-flash"})
	if _, err := testPool.Exec(ctx, `UPDATE llm_models SET context_window = 0, max_output = 0, reasoning = false WHERE id = $1`, m.ID); err != nil {
		t.Fatal(err)
	}
	if err := testService.Backfill(ctx); err != nil {
		t.Fatal(err)
	}
	var window, output int
	if err := testPool.QueryRow(ctx, `SELECT context_window, max_output FROM llm_models WHERE id = $1`, m.ID).Scan(&window, &output); err != nil || window != 1048576 || output != 393216 {
		t.Fatalf("first start: %d %d %v", window, output, err)
	}
	if _, err := testPool.Exec(ctx, `UPDATE llm_models SET context_window = 0 WHERE id = $1`, m.ID); err != nil {
		t.Fatal(err)
	}
	if err := testService.Backfill(ctx); err != nil {
		t.Fatal(err)
	}
	if err := testPool.QueryRow(ctx, `SELECT context_window FROM llm_models WHERE id = $1`, m.ID).Scan(&window); err != nil || window != 0 {
		t.Fatalf("a cleared window came back: %d %v", window, err)
	}
}

func ptr[T any](v T) *T { return &v }
