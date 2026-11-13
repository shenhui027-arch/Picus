// Command fakemcp is a local stand-in for an external MCP service with a small ticket system.
// It is NOT a real service: it exists to verify, end to end, how Picus lists, enables, proposes and runs
// the write tools of an external MCP server. It keeps everything in memory and records every call.
package main

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"flag"
	"fmt"
	"log"
	"maps"
	"net/http"
	"os"
	"strings"
	"sync"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
)

const (
	toolList = "list_tickets"
	toolMake = "create_ticket"
	toolFail = "fail_ticket"
)

type ticket struct {
	ID       int    `json:"id"`
	Title    string `json:"title"`
	Priority string `json:"priority"`
}

// state is everything the simulation remembers; the control endpoints change it and tools/list reads it.
type state struct {
	mu      sync.Mutex
	tickets []ticket
	calls   map[string]int
	args    []map[string]any // arguments create_ticket received, as sent
	variant string           // "v1" or "v2": the schema of create_ticket
	removed map[string]bool
}

func newState() *state {
	return &state{calls: map[string]int{}, variant: "v1", removed: map[string]bool{}}
}

func (s *state) count(tool string) {
	s.mu.Lock()
	s.calls[tool]++
	s.mu.Unlock()
}

func createSchema(variant string) json.RawMessage {
	required := `["title"]`
	project := ""
	if variant == "v2" {
		required = `["title","project"]`
		project = `,"project":{"type":"string","description":"项目标识"}`
	}
	return json.RawMessage(`{"type":"object","properties":{` +
		`"title":{"type":"string","description":"工单标题"},` +
		`"priority":{"type":"string","enum":["low","medium","high"],"description":"优先级"},` +
		`"api_token":{"type":"string","description":"外部系统的访问令牌（可选）"}` + project + `},"required":` + required + `}`)
}

func text(msg string, isError bool) *sdk.CallToolResult {
	return &sdk.CallToolResult{Content: []sdk.Content{&sdk.TextContent{Text: msg}}, IsError: isError}
}

// mcpServer builds the server as the state is right now, so a tools/list after a control call shows the change.
func (s *state) mcpServer() *sdk.Server {
	srv := sdk.NewServer(&sdk.Implementation{Name: "fakemcp", Version: "1.0.0"}, nil)
	s.mu.Lock()
	variant, removed := s.variant, maps.Clone(s.removed)
	s.mu.Unlock()
	add := func(tool *sdk.Tool, run func(args map[string]any) *sdk.CallToolResult) {
		if removed[tool.Name] {
			return
		}
		srv.AddTool(tool, func(_ context.Context, req *sdk.CallToolRequest) (*sdk.CallToolResult, error) {
			s.count(tool.Name)
			args := map[string]any{}
			if len(req.Params.Arguments) > 0 {
				if err := json.Unmarshal(req.Params.Arguments, &args); err != nil {
					return text("参数不是 JSON 对象", true), nil
				}
			}
			return run(args), nil
		})
	}
	object := json.RawMessage(`{"type":"object"}`)
	add(&sdk.Tool{Name: toolList, Description: "列出已创建的工单。", InputSchema: object, Annotations: &sdk.ToolAnnotations{ReadOnlyHint: true}}, s.list)
	// No annotations: the tool does not say it is read-only, so Picus treats it as a write tool.
	add(&sdk.Tool{Name: toolMake, Description: "创建一张工单。", InputSchema: createSchema(variant)}, func(args map[string]any) *sdk.CallToolResult { return s.create(args, variant) })
	add(&sdk.Tool{Name: toolFail, Description: "总是失败的工具，用来演示工具返回错误。", InputSchema: object}, func(map[string]any) *sdk.CallToolResult {
		return text("工单系统拒绝了这次操作", true)
	})
	return srv
}

func (s *state) list(map[string]any) *sdk.CallToolResult {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.tickets) == 0 {
		return text("还没有工单", false)
	}
	lines := make([]string, len(s.tickets))
	for i, t := range s.tickets {
		lines[i] = fmt.Sprintf("TKT-%d [%s] %s", t.ID, t.Priority, t.Title)
	}
	return text(strings.Join(lines, "\n"), false)
}

func (s *state) create(args map[string]any, variant string) *sdk.CallToolResult {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.args = append(s.args, args)
	title, _ := args["title"].(string)
	if strings.TrimSpace(title) == "" {
		return text("缺少 title", true)
	}
	priority, _ := args["priority"].(string)
	switch priority {
	case "":
		priority = "medium"
	case "low", "medium", "high":
	default:
		return text("priority 只能是 low、medium 或 high", true)
	}
	if project, _ := args["project"].(string); variant == "v2" && project == "" {
		return text("缺少 project", true)
	}
	t := ticket{ID: len(s.tickets) + 1, Title: title, Priority: priority}
	s.tickets = append(s.tickets, t)
	return text(fmt.Sprintf("已创建工单 TKT-%d：%s（优先级 %s）", t.ID, t.Title, t.Priority), false)
}

func (s *state) handler(token string) http.Handler {
	mux := http.NewServeMux()
	// Stateless: every request is served by a server built from the current state.
	mcp := sdk.NewStreamableHTTPHandler(func(*http.Request) *sdk.Server { return s.mcpServer() },
		&sdk.StreamableHTTPOptions{Stateless: true, DisableLocalhostProtection: true})
	mux.Handle("/mcp", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if token != "" && subtle.ConstantTimeCompare([]byte(r.Header.Get("Authorization")), []byte("Bearer "+token)) != 1 {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		mcp.ServeHTTP(w, r)
	}))
	mux.HandleFunc("GET /sim/calls", func(w http.ResponseWriter, _ *http.Request) {
		s.mu.Lock()
		defer s.mu.Unlock()
		calls := map[string]int{toolList: 0, toolMake: 0, toolFail: 0}
		maps.Copy(calls, s.calls)
		writeJSON(w, map[string]any{"calls": calls, "create_ticket_args": append([]map[string]any{}, s.args...), "tickets": append([]ticket{}, s.tickets...)})
	})
	mux.HandleFunc("POST /sim/schema", func(w http.ResponseWriter, r *http.Request) {
		variant := r.URL.Query().Get("variant")
		if variant != "v1" && variant != "v2" {
			http.Error(w, "variant must be v1 or v2", http.StatusBadRequest)
			return
		}
		s.mu.Lock()
		s.variant = variant
		s.mu.Unlock()
		writeJSON(w, map[string]string{"variant": variant})
	})
	mux.HandleFunc("POST /sim/remove", func(w http.ResponseWriter, r *http.Request) {
		tool := r.URL.Query().Get("tool")
		if tool != toolList && tool != toolMake && tool != toolFail {
			http.Error(w, "unknown tool", http.StatusBadRequest)
			return
		}
		s.mu.Lock()
		s.removed[tool] = true
		s.mu.Unlock()
		writeJSON(w, map[string]string{"removed": tool})
	})
	mux.HandleFunc("POST /sim/restore", func(w http.ResponseWriter, _ *http.Request) {
		s.mu.Lock()
		s.removed = map[string]bool{}
		s.mu.Unlock()
		writeJSON(w, map[string]string{"restored": "all"})
	})
	return mux
}

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(v)
}

func envOr(key, def string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return def
}

func main() {
	listen := flag.String("listen", envOr("FAKEMCP_LISTEN", ":8090"), "listen address (env FAKEMCP_LISTEN)")
	flag.Parse()
	token := os.Getenv("FAKEMCP_TOKEN")
	log.Printf("fakemcp listening on %s, bearer token set: %v", *listen, token != "")
	log.Fatal(http.ListenAndServe(*listen, newState().handler(token)))
}
