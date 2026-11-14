package main

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
)

type roundTrip func(*http.Request) (*http.Response, error)

func (f roundTrip) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func connect(ts *httptest.Server, header string) (*sdk.ClientSession, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	client := &http.Client{Transport: roundTrip(func(r *http.Request) (*http.Response, error) {
		if header != "" {
			r.Header.Set("Authorization", header)
		}
		return http.DefaultTransport.RoundTrip(r)
	})}
	return sdk.NewClient(&sdk.Implementation{Name: "test", Version: "1"}, nil).
		Connect(ctx, &sdk.StreamableClientTransport{Endpoint: ts.URL + "/mcp", HTTPClient: client, DisableStandaloneSSE: true}, nil)
}

func listed(t *testing.T, session *sdk.ClientSession) map[string]*sdk.Tool {
	t.Helper()
	res, err := session.ListTools(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]*sdk.Tool{}
	for _, tool := range res.Tools {
		out[tool.Name] = tool
	}
	return out
}

func control(t *testing.T, ts *httptest.Server, method, path string) string {
	t.Helper()
	req, _ := http.NewRequest(method, ts.URL+path, nil)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != 200 {
		t.Fatalf("%s %s: %d %s", method, path, resp.StatusCode, body)
	}
	return string(body)
}

func TestToolsCallsAndControl(t *testing.T) {
	ts := httptest.NewServer(newState().handler(""))
	defer ts.Close()
	session, err := connect(ts, "")
	if err != nil {
		t.Fatal(err)
	}
	defer session.Close()

	tools := listed(t, session)
	if len(tools) != 3 || tools[toolList].Annotations == nil || !tools[toolList].Annotations.ReadOnlyHint {
		t.Fatalf("tools %v", tools)
	}
	if a := tools[toolMake].Annotations; a != nil && a.ReadOnlyHint {
		t.Fatal("create_ticket must not be read-only")
	}

	res, err := session.CallTool(context.Background(), &sdk.CallToolParams{Name: toolMake, Arguments: map[string]any{"title": "磁盘告警", "priority": "high", "api_token": "tok-1"}})
	if err != nil || res.IsError {
		t.Fatalf("create: %v %+v", err, res)
	}
	if got := res.Content[0].(*sdk.TextContent).Text; got != "已创建工单 TKT-1：磁盘告警（优先级 high）" {
		t.Fatalf("created %q", got)
	}
	res, _ = session.CallTool(context.Background(), &sdk.CallToolParams{Name: toolFail})
	if !res.IsError {
		t.Fatal("fail_ticket must return an error result")
	}

	var calls struct {
		Calls map[string]int   `json:"calls"`
		Args  []map[string]any `json:"create_ticket_args"`
	}
	if err := json.Unmarshal([]byte(control(t, ts, "GET", "/sim/calls")), &calls); err != nil {
		t.Fatal(err)
	}
	if calls.Calls[toolMake] != 1 || calls.Calls[toolFail] != 1 || calls.Calls[toolList] != 0 || len(calls.Args) != 1 || calls.Args[0]["api_token"] != "tok-1" {
		t.Fatalf("calls %+v", calls)
	}

	// A new tools/list shows the changed schema, then the missing tool, then both undone.
	control(t, ts, "POST", "/sim/schema?variant=v2")
	if schema, _ := json.Marshal(listed(t, session)[toolMake].InputSchema); !strings.Contains(string(schema), `"project"`) {
		t.Fatalf("v2 schema %s", schema)
	}
	control(t, ts, "POST", "/sim/remove?tool=create_ticket")
	if _, ok := listed(t, session)[toolMake]; ok {
		t.Fatal("create_ticket should be gone")
	}
	control(t, ts, "POST", "/sim/restore")
	control(t, ts, "POST", "/sim/schema?variant=v1")
	if schema, _ := json.Marshal(listed(t, session)[toolMake].InputSchema); strings.Contains(string(schema), `"project"`) {
		t.Fatalf("v1 schema %s", schema)
	}
}

func TestBearerTokenIsCheckedWhenSet(t *testing.T) {
	ts := httptest.NewServer(newState().handler("secret"))
	defer ts.Close()
	if session, err := connect(ts, ""); err == nil {
		session.Close()
		t.Fatal("connected without the token")
	}
	session, err := connect(ts, "Bearer secret")
	if err != nil {
		t.Fatal(err)
	}
	session.Close()
}
