package changeskill

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"picus/internal/changes"
	"picus/internal/llm"
	"picus/internal/llm/llmtest"
)

func snapshot() changes.Snapshot {
	in, _ := timeline()
	closed := time.Date(2026, 11, 20, 11, 0, 0, 0, time.UTC)
	return changes.Snapshot{
		Detail: changes.Detail{
			Record: changes.Record{ID: 7, Title: "双节点 NGINX 升级", Component: "nginx", FromVersion: "1.26.2", ToVersion: "1.26.3",
				Status: changes.StatusClosed, Outcome: changes.OutcomeSuccess, Note: "升级完成", ClosedAt: &closed},
			Events: in.Events,
			Windows: []changes.WindowRef{
				{WindowID: 1, DeviceID: 11, DeviceName: "web-alpha-01", Sessions: []int64{101}},
				{WindowID: 2, DeviceID: 12, DeviceName: "web-alpha-02", Sessions: []int64{201, 202}},
			},
		},
		SessionStarts: in.SessionStarts,
	}
}

// The model sees the denoised steps, aliases instead of device names, and the entry's actions.
func TestBuildProposeInput(t *testing.T) {
	src := snapshot()
	entry, _ := Current().Component("nginx")
	evidence := Denoise(DenoiseInput{Events: src.Events, SessionStarts: src.SessionStarts, Component: "nginx"}, Current())
	in := BuildProposeInput(src, "", evidence, entry)
	data, err := json.Marshal(in)
	if err != nil {
		t.Fatal(err)
	}
	text := string(data)
	for _, leak := range []string{"web-alpha-01", "web-alpha-02", "ls", "cd /etc/nginx"} {
		if strings.Contains(text, `"`+leak+`"`) {
			t.Errorf("model input contains %q", leak)
		}
	}
	if len(in.Hosts) != 2 || in.Hosts[0].Alias != "host-1" || in.Hosts[0].DeviceID != 11 {
		t.Errorf("hosts: %+v", in.Hosts)
	}
	if len(in.Steps) != len(evidence.Steps) || in.Steps[0].Host != "host-1" || in.Steps[0].EventID != 3 {
		t.Errorf("steps: %+v", in.Steps)
	}
	if in.FailedAttempts != 1 || len(in.Gaps) != 1 {
		t.Errorf("failed attempts %d, gaps %v", in.FailedAttempts, in.Gaps)
	}
	registered := map[string]bool{}
	for _, a := range in.Actions {
		registered[a.ID] = a.Registered
	}
	// PR 3 registered the change actions the built-in mappings name.
	if !registered["service.restart"] || !registered["package.switch_version"] || !registered["config.apply"] {
		t.Errorf("registered: %v", registered)
	}
	if in.FromVersion != "1.26.2" || in.ToVersion != "1.26.3" || in.Outcome != changes.OutcomeSuccess {
		t.Errorf("source: %+v", in)
	}
	if len(in.Bounds.ConfigRoots) == 0 || strings.Contains(strings.Join(in.Bounds.ConfigRoots, ","), "/") {
		t.Errorf("config roots must be keys, not paths: %v", in.Bounds.ConfigRoots)
	}
}

func TestPropose(t *testing.T) {
	plan, err := json.Marshal(restartPlan())
	if err != nil {
		t.Fatal(err)
	}
	client := llmtest.NewScripted(llmtest.Tools(llmtest.Call("", ProposeTool, string(plan))))
	got, findings, _, err := Propose(context.Background(), client, ProposeInput{Component: "nginx"})
	if err != nil || len(findings) != 0 || got.Name != "nginx-restart" || len(got.Steps) != 4 {
		t.Fatalf("plan %+v, findings %+v, err %v", got, findings, err)
	}
	reqs := client.Requests()
	if len(reqs) != 1 {
		t.Fatalf("%d requests", len(reqs))
	}
	req := reqs[0]
	if req.System != proposeSystem || len(req.Tools) != 1 || req.Tools[0].Name != ProposeTool ||
		string(req.Tools[0].Schema) != planSchema || req.MaxTokens != maxProposeOutput {
		t.Errorf("request: system=%v tools=%+v max=%d", req.System == proposeSystem, req.Tools, req.MaxTokens)
	}
	if len(req.Messages) != 1 || req.Messages[0].Role != llm.RoleUser || !json.Valid([]byte(req.Messages[0].Text)) {
		t.Errorf("messages: %+v", req.Messages)
	}
}

// A model that answers in text instead of calling the tool still works when the text holds the plan.
func TestProposeTextFallback(t *testing.T) {
	plan, _ := json.Marshal(restartPlan())
	client := llmtest.NewScripted(llmtest.Text("计划如下：\n```json\n", string(plan), "\n```"))
	got, _, _, err := Propose(context.Background(), client, ProposeInput{Component: "nginx"})
	if err != nil || got.Name != "nginx-restart" {
		t.Fatalf("%+v %v", got, err)
	}
}

func TestProposeRefusals(t *testing.T) {
	// Not a plan at all.
	_, _, _, err := Propose(context.Background(), llmtest.NewScripted(llmtest.Text("我无法完成")), ProposeInput{})
	if !errors.Is(err, ErrProposal) {
		t.Errorf("garbage: %v", err)
	}
	// The service failed.
	_, _, _, err = Propose(context.Background(), llmtest.NewScripted(llmtest.Fail(errors.New("boom"))), ProposeInput{})
	if err == nil {
		t.Error("service error swallowed")
	}
	// A plan that sneaks a script in decodes, with the script refused by name.
	sneaky := `{"name":"nginx-restart","component":"nginx","steps":[{"id":"s1","phase":"change","role":"canary","title":"t","script":"systemctl restart nginx","evidence":[10]}]}`
	plan, findings, _, err := Propose(context.Background(), llmtest.NewScripted(llmtest.Tools(llmtest.Call("", ProposeTool, sneaky))), ProposeInput{})
	if err != nil || plan.Name != "nginx-restart" || !slices.Contains(rulesOf(findings, LevelError), RuleScript) {
		t.Errorf("sneaky: %+v %+v %v", plan, findings, err)
	}
	// The model only ever gets the one tool: no tool reads or writes anything.
	client := llmtest.NewScripted(llmtest.Tools(llmtest.Call("", "run_skill_tool", `{}`)))
	if _, _, _, err := Propose(context.Background(), client, ProposeInput{}); !errors.Is(err, ErrProposal) {
		t.Errorf("other tool call: %v", err)
	}
}

func TestPlanSchemaIsClosed(t *testing.T) {
	var schema map[string]any
	if err := json.Unmarshal(PlanSchema(), &schema); err != nil {
		t.Fatal(err)
	}
	// Every object in the schema forbids extra properties, so no script field can be expressed.
	var walk func(path string, node any)
	walk = func(path string, node any) {
		m, ok := node.(map[string]any)
		if !ok {
			return
		}
		if m["type"] == "object" {
			if _, isMap := m["additionalProperties"].(map[string]any); !isMap && m["additionalProperties"] != false {
				t.Errorf("%s: additionalProperties not false", path)
			}
			if props, ok := m["properties"].(map[string]any); ok {
				for name := range props {
					if slices.Contains(scriptKeys, name) {
						t.Errorf("%s.%s is a script channel", path, name)
					}
				}
			}
		}
		for key, child := range m {
			walk(path+"."+key, child)
		}
	}
	walk("$", schema)
}
