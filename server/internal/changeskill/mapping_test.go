package changeskill

import (
	"slices"
	"testing"
	"time"

	"picus/internal/actioncatalog"
)

// restartPlan is an NGINX restart skill that only uses a registered action: executable as is.
func restartPlan() Plan {
	return Plan{
		Name: "nginx-restart", Title: "NGINX 重启", Component: "nginx", Kind: "config_change",
		Description: "按金丝雀顺序重启 NGINX 并验证配置与服务状态；改完配置需要生效时使用。",
		Summary:     "先金丝雀后其余节点。",
		Roles:       []PlanRole{{Name: "canary", MinNodes: 1, Order: 1}, {Name: "follower", MinNodes: 0, Order: 2}},
		Params: []PlanParam{
			{Name: "unit", Kind: ParamUnit, Values: []string{"nginx.service"}, Required: true},
		},
		VersionPairs: []VersionPair{{From: "1.26.2", To: "1.26.3"}},
		Steps: []PlanStep{
			{ID: "s1", Phase: PhasePrecheck, Role: "canary", Title: "检查配置", Probes: []string{"nginx.config_test"}, Evidence: []int64{4}},
			{ID: "s2", Phase: PhaseVersionCheck, Role: "canary", Title: "确认版本", Probes: []string{"nginx.binary"}, Evidence: []int64{3}},
			{ID: "s3", Phase: PhaseChange, Role: "canary", Title: "重启", Action: "service.restart",
				Params: map[string]string{"unit": "{{unit}}"}, Evidence: []int64{10}, DependsOn: []string{"s1", "s2"}},
			{ID: "s4", Phase: PhaseVerify, Role: "canary", Title: "验证", Probes: []string{"nginx.unit_active"}, Evidence: []int64{11}, DependsOn: []string{"s3"}},
		},
		Rollback: []RollbackStep{{ForStep: "s3", Manual: "重启没有可撤销的状态，查看日志后人工处置。"}},
	}
}

func validateInput(t *testing.T, plan Plan) ValidateInput {
	t.Helper()
	entry, ok := Current().Component("nginx")
	if !ok {
		t.Fatal("no nginx entry")
	}
	evidence := DenoiseResult{Steps: []CandidateStep{
		{Index: 1, Ref: EvidenceRef{EventID: 3}}, {Index: 2, Ref: EvidenceRef{EventID: 4}},
		{Index: 3, Ref: EvidenceRef{EventID: 10}}, {Index: 4, Ref: EvidenceRef{EventID: 11}},
	}}
	return ValidateInput{Plan: plan, Entry: entry, Evidence: evidence, SourceOutcome: "success", FromVersion: "1.26.2", ToVersion: "1.26.3"}
}

func rulesOf(findings []Finding, level string) []string {
	var out []string
	for _, f := range findings {
		if f.Level == level {
			out = append(out, f.Rule)
		}
	}
	return out
}

func TestValidatePlanExecutable(t *testing.T) {
	got := ValidatePlan(validateInput(t, restartPlan()))
	if !got.Executable || len(rulesOf(got.Findings, LevelError)) != 0 {
		t.Fatalf("executable = %v, findings = %+v", got.Executable, got.Findings)
	}
	for _, s := range got.Plan.Steps {
		if !s.Executable {
			t.Errorf("step %s not executable", s.ID)
		}
	}
}

func TestValidatePlanBindsReviewedConfigEdits(t *testing.T) {
	plan := restartPlan()
	plan.Steps[2].Action = "config.apply"
	plan.Steps[2].Params = map[string]string{"root": "/etc/example"}
	plan.ConfigEdits = map[string]ConfigEdit{"s3": {
		File: "example.conf", Format: actioncatalog.FormatNginx, Fields: ` { "worker_processes":"4", "worker_rlimit_nofile":"1024" }`,
	}}
	got := ValidatePlan(validateInput(t, plan))
	if !got.Executable {
		t.Fatalf("reviewed edit rejected: %+v", got.Findings)
	}
	params := got.Plan.Steps[2].Params
	if params["file"] != "example.conf" || params["format"] != actioncatalog.FormatNginx ||
		params["fields"] != `{"worker_processes":"4","worker_rlimit_nofile":"1024"}` ||
		got.Plan.ConfigEdits["s3"].Fields != params["fields"] {
		t.Fatalf("edit was not frozen in the action: %+v", params)
	}
	for _, tc := range []struct {
		name string
		edit ConfigEdit
	}{
		{"traversal", ConfigEdit{File: "../example.conf", Format: actioncatalog.FormatNginx, Fields: `{"worker_processes":"4"}`}},
		{"denied field", ConfigEdit{File: "example.conf", Format: actioncatalog.FormatNginx, Fields: `{"include":"extra.conf"}`}},
		{"unrecognized format", ConfigEdit{File: "example.conf", Format: "raw", Fields: `{"worker_processes":"4"}`}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			plan.ConfigEdits["s3"] = tc.edit
			bad := ValidatePlan(validateInput(t, plan))
			if bad.Executable || !slices.Contains(rulesOf(bad.Findings, LevelError), RuleParamOutOfRange) {
				t.Fatalf("executable edit: %+v", bad)
			}
		})
	}
	// Changing a value in an otherwise valid review changes the published content digest.
	files, err := Render(got.Plan, Provenance{})
	if err != nil {
		t.Fatal(err)
	}
	plan.ConfigEdits["s3"] = ConfigEdit{File: "example.conf", Format: actioncatalog.FormatNginx, Fields: `{"worker_processes":"8","worker_rlimit_nofile":"1024"}`}
	next := ValidatePlan(validateInput(t, plan))
	if !next.Executable {
		t.Fatalf("updated edit rejected: %+v", next.Findings)
	}
	updated, err := Render(next.Plan, Provenance{})
	if err != nil || Digest(files) == Digest(updated) {
		t.Fatalf("reviewed value did not change the digest: %v", err)
	}
}

func TestValidatePlanRefusesRuntimeParameter(t *testing.T) {
	plan := restartPlan()
	plan.Steps[2].Action = "package.switch_version"
	plan.Steps[2].Params = map[string]string{
		"package": plan.Component, "from_version": "1.26.2", "to_version": "1.26.3",
		"artifact": "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
	}
	got := ValidatePlan(validateInput(t, plan))
	if got.Executable || !slices.ContainsFunc(got.Findings, func(f Finding) bool {
		return f.Rule == RuleParamUnknown && f.Field == "params.artifact" && f.Step == "s3"
	}) {
		t.Fatalf("runtime parameter was accepted: %+v", got.Findings)
	}
}

// Each case breaks the restart plan one way; the plan must not be executable, with that rule.
func TestValidatePlanRefuses(t *testing.T) {
	for _, tc := range []struct {
		name  string
		edit  func(*ValidateInput)
		rule  string
		step  string
		level string
	}{
		{"unregistered action", func(in *ValidateInput) {
			in.Plan.Steps[2].Action, in.Plan.Steps[2].Params = "package.hold", map[string]string{"package": "nginx"}
		}, RuleActionUnregistered, "s3", LevelError},
		{"made-up action", func(in *ValidateInput) { in.Plan.Steps[2].Action = "shell.run" }, RuleActionUnregistered, "s3", LevelError},
		{"registered but not this component's", func(in *ValidateInput) {
			in.Plan.Steps[2].Action, in.Plan.Steps[2].Params = "files.cleanup", map[string]string{"dir": "/var/log/nginx", "older_than_days": "7"}
		}, RuleActionNotMapped, "s3", LevelError},
		{"unknown action parameter", func(in *ValidateInput) { in.Plan.Steps[2].Params["force"] = "true" }, RuleParamUnknown, "s3", LevelError},
		{"undeclared parameter reference", func(in *ValidateInput) { in.Plan.Steps[2].Params["unit"] = "{{service}}" }, RuleParamUnknown, "s3", LevelError},
		{"literal unit the Edge refuses", func(in *ValidateInput) { in.Plan.Steps[2].Params["unit"] = "systemd-journald" }, RuleParamOutOfRange, "s3", LevelError},
		{"unit outside the component", func(in *ValidateInput) { in.Plan.Params[0].Values = []string{"sshd.service"} }, RuleParamOutOfRange, "", LevelError},
		{"denied unit in the enum", func(in *ValidateInput) { in.Plan.Params[0].Values = []string{"nginx.service", "picus-edge.service"} }, RuleParamOutOfRange, "", LevelError},
		{"wrong parameter kind", func(in *ValidateInput) { in.Plan.Params[0].Kind = ParamInt }, RuleParamOutOfRange, "s3", LevelError},
		{"shell in a value", func(in *ValidateInput) { in.Plan.Steps[2].Params["unit"] = "nginx; rm -rf /" }, RuleScript, "s3", LevelError},
		{"command substitution", func(in *ValidateInput) { in.Plan.Steps[2].Params["unit"] = "$(curl x)" }, RuleScript, "s3", LevelError},
		{"script parameter", func(in *ValidateInput) { in.Plan.Steps[2].Params["script"] = "restart.sh" }, RuleScript, "s3", LevelError},
		{"no rollback", func(in *ValidateInput) { in.Plan.Rollback = nil }, RuleRollbackMissing, "s3", LevelError},
		{"rollback manual and none", func(in *ValidateInput) { in.Plan.Rollback[0].None = "无需回滚" }, RuleSchema, "s3", LevelError},
		{"no evidence", func(in *ValidateInput) { in.Plan.Steps[2].Evidence = nil }, RuleEvidenceMissing, "s3", LevelError},
		{"evidence not in the map", func(in *ValidateInput) { in.Plan.Steps[2].Evidence = []int64{999} }, RuleEvidenceUnknown, "s3", LevelError},
		{"unknown probe", func(in *ValidateInput) { in.Plan.Steps[0].Probes = []string{"nginx.whatever"} }, RuleProbeUnknown, "s1", LevelError},
		{"check probe as version check", func(in *ValidateInput) { in.Plan.Steps[1].Probes = []string{"nginx.unit_active"} }, RuleProbeUnknown, "s2", LevelError},
		{"other component's probe", func(in *ValidateInput) { in.Plan.Steps[0].Probes = []string{"redis.role"} }, RuleProbeUnknown, "s1", LevelError},
		{"undeclared role", func(in *ValidateInput) { in.Plan.Steps[2].Role = "primary" }, RuleRoleUnknown, "s3", LevelError},
		{"no version pair", func(in *ValidateInput) { in.Plan.VersionPairs = nil }, RuleVersionPair, "", LevelError},
		{"pair unlike the change", func(in *ValidateInput) { in.Plan.VersionPairs = []VersionPair{{From: "1.20.0", To: "1.22.0"}} }, RuleVersionPair, "", LevelError},
		{"failed change", func(in *ValidateInput) { in.SourceOutcome = "failed" }, RuleSourceNotSuccess, "", LevelError},
		{"bad skill name", func(in *ValidateInput) { in.Plan.Name = "Nginx_Restart" }, RuleSchema, "", LevelError},
		{"other component", func(in *ValidateInput) { in.Plan.Component = "redis" }, RuleSchema, "", LevelError},
		{"action and manual", func(in *ValidateInput) { in.Plan.Steps[2].Manual = "人工重启" }, RuleSchema, "s3", LevelError},
		{"dependency on a later step", func(in *ValidateInput) { in.Plan.Steps[2].DependsOn = []string{"s4"} }, RuleSchema, "s3", LevelError},
		// A manual change step is allowed and reviewable, but never executable.
		{"manual change step", func(in *ValidateInput) {
			in.Plan.Steps[2].Action, in.Plan.Steps[2].Params, in.Plan.Steps[2].Manual = "", nil, "人工重启 nginx"
		}, RuleManualStep, "s3", LevelWarning},
	} {
		t.Run(tc.name, func(t *testing.T) {
			in := validateInput(t, restartPlan())
			tc.edit(&in)
			got := ValidatePlan(in)
			if got.Executable {
				t.Fatalf("executable; findings %+v", got.Findings)
			}
			found := false
			for _, f := range got.Findings {
				if f.Rule == tc.rule && f.Step == tc.step && f.Level == tc.level {
					found = true
				}
			}
			if !found {
				t.Fatalf("no %s %s finding on %q: %+v", tc.level, tc.rule, tc.step, got.Findings)
			}
			if tc.step != "" {
				for _, s := range got.Plan.Steps {
					if s.ID == tc.step && s.Executable && tc.rule != RuleRoleUnknown {
						t.Errorf("step %s still executable", s.ID)
					}
				}
			}
		})
	}
}

// Input can never mark itself executable.
func TestValidatePlanIgnoresExecutableInput(t *testing.T) {
	in := validateInput(t, restartPlan())
	in.Plan.Steps[2].Action = "package.switch_version"
	in.Plan.Steps[2].Executable = true
	if got := ValidatePlan(in); got.Executable || got.Plan.Steps[2].Executable {
		t.Fatal("trusted Executable from input")
	}
}

// Once the action catalog registers a mapped action (PR 3), the same plan becomes executable
// without any change here.
func TestValidatePlanFollowsActionCatalog(t *testing.T) {
	future := actioncatalog.Action{ID: "package.switch_version", Risk: actioncatalog.RiskHigh, Timeout: time.Minute,
		Params: []actioncatalog.Param{{Name: "package", Kind: "package", Required: true}}}
	saved, savedSteps := lookupAction, stepsFor
	defer func() { lookupAction, stepsFor = saved, savedSteps }()
	lookupAction = func(id string) (actioncatalog.Action, bool) {
		if id == future.ID {
			return future, true
		}
		return saved(id)
	}
	stepsFor = func(id string, params map[string]string) ([]actioncatalog.Step, error) {
		if id == future.ID {
			return []actioncatalog.Step{{Builtin: "test"}}, nil
		}
		return savedSteps(id, params)
	}
	in := validateInput(t, restartPlan())
	in.Plan.Params = append(in.Plan.Params, PlanParam{Name: "package", Kind: ParamPackage, Values: []string{"nginx"}, Required: true})
	in.Plan.Steps[2].Action, in.Plan.Steps[2].Params = future.ID, map[string]string{"package": "{{package}}"}
	in.Plan.Rollback = []RollbackStep{{ForStep: "s3", Action: future.ID, Params: map[string]string{"package": "{{package}}"}}}
	got := ValidatePlan(in)
	if slices.Contains(rulesOf(got.Findings, LevelError), RuleActionUnregistered) {
		t.Fatalf("still unregistered: %+v", got.Findings)
	}
}

// A plan has no field that could carry a script; a decoded one that tries is refused by name.
func TestDecodePlanRejectsScriptChannels(t *testing.T) {
	for body, rule := range map[string]string{
		`{"name":"x","steps":[{"id":"s1","phase":"change","script":"#!/bin/sh\nrm -rf /"}]}`:      RuleScript,
		`{"name":"x","steps":[{"id":"s1","phase":"change","exec":["bash","-c","id"]}]}`:           RuleScript,
		`{"name":"x","steps":[{"id":"s1","phase":"change","command":"systemctl restart nginx"}]}`: RuleScript,
		`{"name":"x","scripts":{"preflight.sh":"id"}}`:                                            RuleScript,
		`{"name":"x","rollback":[{"for_step":"s1","shell":"mv a b"}]}`:                            RuleScript,
		`{"name":"x","steps":[{"id":"s1","phase":"change","colour":"red"}]}`:                      RuleSchema,
		`not json`: RuleSchema,
	} {
		_, findings := DecodePlan([]byte(body))
		if !slices.Contains(rulesOf(findings, LevelError), rule) {
			t.Errorf("%s: %+v, want %s", body, findings, rule)
		}
	}
	plan, findings := DecodePlan([]byte(`{"name":"nginx-restart","component":"nginx","steps":[{"id":"s1","phase":"precheck","role":"canary","title":"t","probes":["nginx.config_test"],"evidence":[4]}]}`))
	if len(findings) != 0 || plan.Name != "nginx-restart" || len(plan.Steps) != 1 {
		t.Errorf("valid plan: %+v %+v", plan, findings)
	}
}
