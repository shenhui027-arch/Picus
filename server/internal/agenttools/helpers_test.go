package agenttools

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"picus/internal/agent"
	"picus/internal/auth"
	"picus/internal/httpapi"
)

var (
	testZone = time.FixedZone("CST", 8*3600)
	// testNow is the clock of every test: 2026-11-13 10:00:00 +08:00.
	testNow = time.Date(2026, 11, 13, 10, 0, 0, 0, testZone)
	viewer  = auth.User{ID: 7, Username: "vera", Role: "viewer"}
)

// reply is what a fake route answers.
type reply struct {
	status int
	body   string
}

type seenCall struct {
	method string
	path   string
	query  url.Values
	user   auth.User
}

// fakeModules stands in for the platform's modules. It is mounted through httpapi.ReadOnly, so
// the route table, the role check and the way the user reaches a handler are the real ones; only
// the answers are canned, in the JSON shapes the real modules produce.
type fakeModules struct {
	mu     sync.Mutex
	routes map[string]reply // "GET /path/{id}" -> answer
	calls  []seenCall
}

func newFake(routes map[string]reply) *fakeModules { return &fakeModules{routes: routes} }

func (f *fakeModules) Register(r *httpapi.Router) {
	for pattern, answer := range f.routes {
		r.Handle(pattern, "viewer", func(w http.ResponseWriter, req *http.Request, user auth.User) {
			f.mu.Lock()
			f.calls = append(f.calls, seenCall{req.Method, req.URL.Path, req.URL.Query(), user})
			f.mu.Unlock()
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(answer.status)
			_, _ = w.Write([]byte(answer.body))
		})
	}
}

// handler is the ReadOnly handler over the fake, wrapped to note every request that reaches it,
// the non-GET ones that the handler turns away included.
func (f *fakeModules) handler() http.Handler {
	inner := httpapi.ReadOnly(f)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			f.mu.Lock()
			f.calls = append(f.calls, seenCall{method: r.Method, path: r.URL.Path})
			f.mu.Unlock()
		}
		inner.ServeHTTP(w, r)
	})
}

func (f *fakeModules) only(t *testing.T) seenCall {
	t.Helper()
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.calls) != 1 {
		t.Fatalf("got %d calls to the modules, want 1: %+v", len(f.calls), f.calls)
	}
	return f.calls[0]
}

func (f *fakeModules) all() []seenCall {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]seenCall(nil), f.calls...)
}

func ok(body string) reply { return reply{http.StatusOK, body} }

func failure(status int, message string) reply {
	body, _ := json.Marshal(map[string]string{"error": message})
	return reply{status, string(body)}
}

func toolNamed(t *testing.T, tools []agent.Tool, name string) agent.Tool {
	t.Helper()
	for _, tool := range tools {
		if tool.Name == name {
			return tool
		}
	}
	t.Fatalf("no tool named %s", name)
	return agent.Tool{}
}

// run builds the tools over the fake and calls one of them as the viewer.
func run(t *testing.T, f *fakeModules, topology Topology, name, args string) (agent.ToolResult, error) {
	t.Helper()
	tool := toolNamed(t, Builtin(f.handler(), topology, func() time.Time { return testNow }), name)
	return tool.Run(context.Background(), viewer, json.RawMessage(args))
}

func mustRun(t *testing.T, f *fakeModules, name, args string) (agent.ToolResult, map[string]any) {
	t.Helper()
	res, err := run(t, f, nil, name, args)
	if err != nil {
		t.Fatalf("%s(%s): %v", name, args, err)
	}
	return res, content(t, res)
}

func content(t *testing.T, res agent.ToolResult) map[string]any {
	t.Helper()
	var out map[string]any
	if err := json.Unmarshal([]byte(res.Content), &out); err != nil {
		t.Fatalf("content is not a JSON object: %v\n%s", err, res.Content)
	}
	return out
}

// wantUserError checks the call failed with a *agent.UserError whose message contains text.
func wantUserError(t *testing.T, err error, text string) {
	t.Helper()
	var user *agent.UserError
	if !errors.As(err, &user) {
		t.Fatalf("error = %v (%T), want an *agent.UserError containing %q", err, err, text)
	}
	if !strings.Contains(user.Message, text) {
		t.Fatalf("message %q does not contain %q", user.Message, text)
	}
}

func asMap(t *testing.T, v any) map[string]any {
	t.Helper()
	m, ok := v.(map[string]any)
	if !ok {
		t.Fatalf("%v is not an object", v)
	}
	return m
}

func asList(t *testing.T, v any) []any {
	t.Helper()
	l, ok := v.([]any)
	if !ok {
		t.Fatalf("%v is not a list", v)
	}
	return l
}

// fixtureTime is how the canned answers' timestamp 1790000000 (Unix seconds) must come out.
var fixtureTime = time.Unix(1790000000, 0).In(testZone).Format(time.RFC3339)
