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

// The model sees the denoised steps, aliases instead of device names, and built step titles.
func TestBuildProposeInput(t *testing.T) {
	src := snapshot()
	evidence := Denoise(DenoiseInput{Events: src.Events, SessionStarts: src.SessionStarts, Component: "nginx"}, Current())
	plan := restartPlan()
	in := BuildProposeInput(src, evidence, plan)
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
	if len(in.PlanSteps) != len(plan.Steps) ||
		in.PlanSteps[2] != (ProposePlanStep{ID: "s3", Title: "重启", Action: "service.restart"}) {
		t.Errorf("built steps: %+v", in.PlanSteps)
	}
	if in.FromVersion != "1.26.2" || in.ToVersion != "1.26.3" || in.Outcome != changes.OutcomeSuccess || in.Kind != plan.Kind {
		t.Errorf("source: %+v", in)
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
			evidence := Denoise(DenoiseInput{Events: src.Events, SessionStarts: src.SessionStarts, Component: "nginx"}, rules)
			in := BuildProposeInput(src, evidence, restartPlan())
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
	client := llmtest.NewScripted(llmtest.Tools(llmtest.Call("", ProposeTool, `{"name":"nginx-restart","step_titles":{"s3":"重启 NGINX"}}`)))
	got, _, err := Propose(context.Background(), client, ProposeInput{Component: "nginx"})
	if err != nil || got.Name != "nginx-restart" || got.StepTitles["s3"] != "重启 NGINX" {
		t.Fatalf("text %+v, err %v", got, err)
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

func TestProposeTriLingualPrompts(t *testing.T) {
	for _, tc := range []struct {
		lang      string
		wantSub   string
		forbidSub string
	}{
		{"", "简体中文", "Output language:"},
		{"zh-CN", "简体中文", "繁體中文"},
		{"zh-TW", "繁體中文", "简体中文"},
		{"en", "in English", "简体中文"},
		{"en-GB", "in English", "简体中文"},
	} {
		client := llmtest.NewScripted(llmtest.Tools(llmtest.Call("", ProposeTool, `{"name":"nginx-restart","title":"Restart NGINX"}`)))
		_, _, err := Propose(context.Background(), client, ProposeInput{Language: tc.lang, Component: "nginx"})
		if err != nil {
			t.Fatalf("lang %q: %v", tc.lang, err)
		}
		sys := client.Requests()[0].System
		if !strings.Contains(sys, tc.wantSub) {
			t.Errorf("lang %q: system missing %q: %s", tc.lang, tc.wantSub, sys)
		}
		if strings.Contains(sys, tc.forbidSub) {
			t.Errorf("lang %q: system unexpectedly contains %q", tc.lang, tc.forbidSub)
		}
		if strings.Contains(sys, "写中文说明") {
			t.Errorf("lang %q: hardcoded Chinese prompt still present", tc.lang)
		}
	}
}

// A model that answers in text instead of calling the tool can still supply prose.
func TestProposeTextFallback(t *testing.T) {
	client := llmtest.NewScripted(llmtest.Text("说明如下：\n```json\n", `{"name":"nginx-restart"}`, "\n```"))
	got, _, err := Propose(context.Background(), client, ProposeInput{Component: "nginx"})
	if err != nil || got.Name != "nginx-restart" {
		t.Fatalf("%+v %v", got, err)
	}
}

func TestProposeRefusals(t *testing.T) {
	call := func(body string) llmtest.Step { return llmtest.Tools(llmtest.Call("", ProposeTool, body)) }
	for name, step := range map[string]llmtest.Step{
		"garbage":          llmtest.Text("我无法完成"),
		"service failure":  llmtest.Fail(errors.New("boom")),
		"executable field": call(`{"title":"重启","steps":[{"action":"service.restart"}]}`),
		"malformed field":  call(`{"step_titles":{"s3":{"action":"service.restart"}}}`),
		"null object":      call(`null`),
		"NUL":              call(`{"title":"重启\u0000"}`),
		"other tool":       llmtest.Tools(llmtest.Call("", "run_skill_tool", `{}`)),
	} {
		t.Run(name, func(t *testing.T) {
			if _, _, err := Propose(context.Background(), llmtest.NewScripted(step), ProposeInput{}); !errors.Is(err, ErrProposal) {
				t.Errorf("proposal error = %v", err)
			}
		})
	}
}

func TestPlanSchemaContainsOnlyText(t *testing.T) {
	var schema struct {
		AdditionalProperties *bool                      `json:"additionalProperties"`
		Properties           map[string]json.RawMessage `json:"properties"`
	}
	if err := json.Unmarshal(PlanSchema(), &schema); err != nil {
		t.Fatal(err)
	}
	if schema.AdditionalProperties == nil || *schema.AdditionalProperties || len(schema.Properties) != 8 {
		t.Fatalf("schema: %s", PlanSchema())
	}
	for _, name := range []string{"name", "title", "description", "summary", "risks", "manual", "open_questions", "step_titles"} {
		if _, ok := schema.Properties[name]; !ok {
			t.Errorf("missing schema field %q", name)
		}
	}
}
