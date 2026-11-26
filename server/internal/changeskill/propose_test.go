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

func TestBuildProposeInputRetryEvidence(t *testing.T) {
	for _, tc := range []struct {
		name, failed, succeeded string
		changeContext           func(*changes.Event)
		fold                    bool
	}{
		{name: "different package version", succeeded: "yum install -y nginx-1.26.2"},
		{name: "same package version", fold: true},
		{name: "same package with shell quoting", succeeded: "yum install -y 'nginx-1.26.3'", fold: true},
		{name: "different package", succeeded: "yum install -y nginx-core-1.26.3"},
		{name: "different package option", succeeded: "yum install -y --downloadonly nginx-1.26.3"},
		{name: "implicit package version", failed: "yum install -y nginx"},
		{name: "unverified package artifact", failed: "yum localinstall -y nginx-1.26.3.rpm"},
		{name: "expanded package", failed: "yum install -y nginx-$VERSION"},
		{name: "different service unit", failed: "systemctl restart nginx", succeeded: "systemctl restart nginx-canary"},
		{name: "same service unit", failed: "systemctl restart nginx", fold: true},
		{name: "implicit service unit", failed: "nginx -s reload"},
		{name: "different backup destination", failed: "cp nginx.conf nginx.conf.bak", succeeded: "cp nginx.conf nginx.conf.old"},
		{name: "same backup destination", failed: "cp nginx.conf nginx.conf.bak", fold: true},
		{name: "different config file", failed: "sed -i 's/worker_processes 1/worker_processes 2/' nginx.conf", succeeded: "sed -i 's/worker_processes 1/worker_processes 2/' site.conf"},
		{name: "different config value", failed: "sed -i 's/worker_processes 1/worker_processes 2/' nginx.conf", succeeded: "sed -i 's/worker_processes 1/worker_processes 4/' nginx.conf"},
		{name: "same config edit", failed: "sed -i 's/worker_processes 1/worker_processes 2/' nginx.conf", fold: true},
		{name: "different session", changeContext: func(e *changes.Event) { e.SessionID++ }},
		{name: "different cwd", changeContext: func(e *changes.Event) { e.Cwd = "/etc/nginx/conf.d" }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			src := snapshot()
			failed, succeeded := &src.Events[5], &src.Events[6]
			if tc.failed != "" {
				failed.Command = tc.failed
			}
			succeeded.Command = failed.Command
			if tc.succeeded != "" {
				succeeded.Command = tc.succeeded
			}
			if tc.changeContext != nil {
				tc.changeContext(succeeded)
			}
			rules := Current()
			entry, _ := rules.Component("nginx")
			evidence := Denoise(DenoiseInput{Events: src.Events, SessionStarts: src.SessionStarts, Component: "nginx"}, rules)
			in := BuildProposeInput(src, "", evidence, entry)
			failure := slices.IndexFunc(in.Steps, func(s ProposeStep) bool { return s.EventID == failed.ID })
			success := slices.IndexFunc(in.Steps, func(s ProposeStep) bool { return s.EventID == succeeded.ID })
			side := slices.IndexFunc(evidence.Side, func(s SideEvidence) bool { return s.Ref.EventID == failed.ID })
			if success < 0 {
				t.Fatal("successful command missing from proposal input")
			}
			if retried := slices.Contains(in.Steps[success].Reasons, ReasonRetried); retried != tc.fold {
				t.Errorf("event %d marked as retried = %v, want %v", succeeded.ID, retried, tc.fold)
			}
			if tc.fold {
				if failure >= 0 || in.FailedAttempts != 1 || side < 0 || evidence.Side[side].Reason != SideFailedAttempt ||
					evidence.Side[side].RetriedBy != success+1 {
					t.Fatalf("folded failure: proposal step %d, failed attempts %d, side %+v", failure, in.FailedAttempts, evidence.Side)
				}
				return
			}
			if failure < 0 || failure >= success || in.FailedAttempts != 0 || side >= 0 {
				t.Fatalf("independent failure: proposal step %d, success step %d, failed attempts %d, side %+v", failure, success, in.FailedAttempts, evidence.Side)
			}
			step := in.Steps[failure]
			if step.Kind != CandidateWrite || step.Command != failed.Command || step.ExitCode == nil || *step.ExitCode != *failed.ExitCode {
				t.Errorf("failed event %d in proposal input: %+v", failed.ID, step)
			}
		})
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
