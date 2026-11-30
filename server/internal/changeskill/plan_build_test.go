package changeskill

import (
	"fmt"
	"maps"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"
	"unicode/utf8"

	"picus/internal/changes"
)

func recordedPlanInput(t *testing.T, component string, commands ...string) BuildPlanInput {
	t.Helper()
	rules := Current()
	entry, ok := rules.Component(component)
	if !ok {
		t.Fatal("component missing from catalog")
	}
	zero := 0
	var events []changes.Event
	for i, command := range commands {
		events = append(events, changes.Event{ID: int64(i + 1), DeviceID: 7, Kind: changes.KindCommand, Command: command, ExitCode: &zero})
	}
	return BuildPlanInput{Evidence: Denoise(DenoiseInput{Events: events, Component: component}, rules),
		Entry: entry, FromVersion: "1.24.0", ToVersion: "1.26.1", ChangeID: 42}
}

func validateBuiltPlan(in BuildPlanInput, p Plan) Validation {
	return ValidatePlan(ValidateInput{Plan: p, Entry: in.Entry, Evidence: in.Evidence,
		SourceOutcome: changes.OutcomeSuccess, FromVersion: in.FromVersion, ToVersion: in.ToVersion})
}

func TestBuildPlanRecordedNginxUpgrade(t *testing.T) {
	in := recordedPlanInput(t, "nginx",
		"yum localinstall -y --disablerepo='*' /var/lib/picus-edge/packages/nginx-1.26.1-2.el7.ngx.x86_64.rpm",
		"sed -i 's/^worker_processes .*/worker_processes  2;/' /etc/nginx/nginx.conf",
		"nginx -t",
		"systemctl restart nginx",
		"curl -f http://127.0.0.1/",
		"nginx -v",
		"rpm -q nginx",
	)
	p := BuildPlan(in)
	if p.Kind != "upgrade" || p.Name != "nginx-upgrade" || len(p.Manual) != 1 {
		t.Fatalf("defaults: %s, %s, %v", p.Name, p.Kind, p.Manual)
	}
	if len(p.Roles) != 2 || p.Roles[0].Name != "canary" || p.Roles[0].Order != 1 ||
		!slices.Equal(p.Roles[0].SourceDevices, []int64{7}) || p.Roles[1].Name != "follower" ||
		p.Roles[1].Order != 2 || len(p.Roles[1].SourceDevices) != 0 {
		t.Fatalf("roles: %+v", p.Roles)
	}
	// The follower repeats the canary's seven steps with its own ids and dependencies.
	if len(p.Steps) != 14 || len(p.Rollback)%2 != 0 {
		t.Fatalf("steps: %+v", p.Steps)
	}
	for i, follower := range p.Steps[7:] {
		canary := p.Steps[i]
		if follower.Role != "follower" || canary.Role != "canary" || follower.ID != fmt.Sprintf("s%d", i+8) ||
			follower.Phase != canary.Phase || follower.Action != canary.Action || len(follower.DependsOn) != len(canary.DependsOn) {
			t.Fatalf("follower step %d: %+v, canary %+v", i, follower, canary)
		}
		for _, id := range follower.DependsOn {
			if n, err := strconv.Atoi(strings.TrimPrefix(id, "s")); err != nil || n < 8 {
				t.Fatalf("follower step %s depends on %s outside its role", follower.ID, id)
			}
		}
	}
	if i := slices.IndexFunc(p.Params, func(param PlanParam) bool { return param.Name == "package" }); i < 0 || p.Params[i].Default != "nginx" {
		t.Fatalf("package parameter should default to nginx: %+v", p.Params)
	}
	pre, version, verify := p.Steps[0], p.Steps[1], p.Steps[6]
	if pre.Phase != PhasePrecheck || version.Phase != PhaseVersionCheck || verify.Phase != PhaseVerify ||
		len(pre.Evidence)+len(version.Evidence) != 0 ||
		!slices.Equal(verify.Evidence, []int64{3, 6, 7}) || !slices.Contains(verify.Probes, "nginx.config_test") ||
		len(pre.Probes) != 4 || len(version.Probes) != 2 || len(verify.Probes) != 5 {
		t.Fatalf("checks: %+v, %+v, %+v", pre, version, verify)
	}
	for i, want := range []struct {
		action string
		event  int64
	}{{"package.switch_version", 1}, {"config.backup", 2}, {"config.apply", 2}, {"service.restart", 4}} {
		step := p.Steps[i+2]
		if step.Phase != PhaseChange || step.Action != want.action || !slices.Equal(step.Evidence, []int64{want.event}) ||
			step.Role != "canary" || len(step.DependsOn) == 0 {
			t.Errorf("change %d: %+v", i, step)
		}
	}
	pkg, backup, edit, restart := p.Steps[2], p.Steps[3], p.Steps[4], p.Steps[5]
	wantPkg := map[string]string{"package": "{{package}}", "from_version": "{{from_version}}", "to_version": "{{to_version}}"}
	if !maps.Equal(pkg.Params, wantPkg) || !maps.Equal(edit.Params, map[string]string{"root": "{{config_root}}"}) ||
		!maps.Equal(backup.Params, edit.Params) || len(p.Params) != 5 {
		t.Fatalf("params: %+v, %+v, %+v, %+v", p.Params, pkg.Params, backup.Params, edit.Params)
	}
	if !slices.Contains(edit.DependsOn, backup.ID) {
		t.Fatalf("config.apply does not depend on the backup: %+v", edit)
	}
	if len(p.Rollback) != 8 || p.Rollback[0].ForStep != edit.ID || p.Rollback[0].Action != "config.restore" ||
		p.Rollback[0].Params["root"] != "{{config_root}}" ||
		p.Rollback[1].ForStep != pkg.ID || p.Rollback[1].Action != pkg.Action ||
		!maps.Equal(p.Rollback[1].Params, map[string]string{
			"package": "{{package}}", "from_version": "{{to_version}}", "to_version": "{{from_version}}",
		}) || p.Rollback[2].ForStep != restart.ID || p.Rollback[2].None == "" || p.Rollback[2].Manual != "" ||
		p.Rollback[3].ForStep != backup.ID || p.Rollback[3].None == "" || p.Rollback[3].Manual != "" {
		t.Fatalf("rollback: %+v", p.Rollback)
	}
	for i, undo := range p.Rollback[4:] {
		canary := p.Rollback[i]
		n, _ := strconv.Atoi(strings.TrimPrefix(canary.ForStep, "s"))
		if undo.ForStep != fmt.Sprintf("s%d", n+7) || undo.Action != canary.Action || undo.None != canary.None {
			t.Fatalf("follower rollback %d: %+v, canary %+v", i, undo, canary)
		}
	}
	followerEdit := fmt.Sprintf("s%d", mustAtoi(t, strings.TrimPrefix(edit.ID, "s"))+7)
	got := validateBuiltPlan(in, p)
	var fields []string
	for _, f := range got.Findings {
		if f.Level == LevelError {
			if f.Step != edit.ID && f.Step != followerEdit || f.Rule != RuleParamUnknown {
				t.Errorf("unrelated error: %+v", f)
			}
			fields = append(fields, f.Field)
		}
	}
	slices.Sort(fields)
	if got.Executable || !slices.Equal(fields, []string{"config_edits", "config_edits", "params.fields", "params.fields", "params.file", "params.file"}) {
		t.Fatalf("unreviewed configuration findings: %+v", got.Findings)
	}
	reviewedEdit := ConfigEdit{File: "nginx.conf", Format: "nginx", Fields: `{"worker_processes":"2"}`}
	p.ConfigEdits = map[string]ConfigEdit{edit.ID: reviewedEdit, followerEdit: reviewedEdit}
	if reviewed := validateBuiltPlan(in, p); !reviewed.Executable {
		t.Fatalf("reviewed plan: %+v", reviewed.Findings)
	}
	files, err := Render(p, Provenance{})
	if err != nil {
		t.Fatal(err)
	}
	for _, undo := range p.Rollback[2:4] {
		if !strings.Contains(string(files[FileChange]), "none: "+undo.None) {
			t.Errorf("change.yaml does not explain the rollback for %s", undo.ForStep)
		}
	}
}

func TestBuildPlanReusesRecordedBackup(t *testing.T) {
	in := recordedPlanInput(t, "nginx",
		"cp /etc/nginx/nginx.conf /etc/nginx/nginx.conf.bak",
		"systemctl restart nginx",
		"sed -i 's/worker_processes 1/worker_processes 2/' /etc/nginx/nginx.conf",
		"sed -i 's/worker_connections 512/worker_connections 1024/' /etc/nginx/nginx.conf",
	)
	p := BuildPlan(in)
	var backupID string
	var edits int
	for _, s := range p.Steps {
		if s.Role != "canary" { // the follower repeats the same steps
			continue
		}
		switch s.Action {
		case "config.backup":
			if backupID != "" || !slices.Equal(s.Evidence, []int64{1}) {
				t.Fatalf("unexpected backup: %+v", s)
			}
			backupID = s.ID
		case "config.apply":
			if backupID == "" || !slices.Contains(s.DependsOn, backupID) {
				t.Fatalf("config.apply does not depend on the recorded backup: %+v", s)
			}
			edits++
		}
	}
	if backupID == "" || edits != 2 {
		t.Fatalf("backup or edits missing: %+v", p.Steps)
	}
}

func TestBuildPlanMappedChanges(t *testing.T) {
	for _, tc := range []struct {
		component, check, command, unit, firstRole string
	}{
		{"nginx", "nginx -v", "systemctl reload nginx-canary", "nginx-canary.service", "canary"},
		{"redis", "redis-server --version", "service redis@cache restart", "redis@cache.service", "replica"},
		{"kafka", "", "systemctl restart kafka-canary", "kafka-canary.service", "canary"},
	} {
		t.Run(tc.component, func(t *testing.T) {
			in := recordedPlanInput(t, tc.component, tc.check, tc.command)
			p := BuildPlan(in)
			got := validateBuiltPlan(in, p)
			if !got.Executable || p.Kind != "config_change" || p.Roles[0].Name != tc.firstRole {
				t.Fatalf("plan = %s, roles %+v, findings %+v", p.Kind, p.Roles, got.Findings)
			}
			i := slices.IndexFunc(p.Params, func(param PlanParam) bool { return param.Name == "unit" })
			if i < 0 || !slices.Contains(p.Params[i].Values, tc.unit) || slices.ContainsFunc(p.Params[i].Values, func(unit string) bool {
				return strings.Contains(unit, "*")
			}) {
				t.Fatalf("unit bounds: %+v", p.Params)
			}
			if tc.check != "" && !slices.Equal(p.Steps[1].Evidence, []int64{1}) {
				t.Fatalf("source version evidence: %+v", p.Steps[1])
			}
		})
	}
}

func TestBuildConfigPlanVersions(t *testing.T) {
	for _, version := range []string{"", "1.26.1"} {
		in := recordedPlanInput(t, "nginx", "systemctl restart nginx")
		in.FromVersion, in.ToVersion = "", version
		plan := BuildPlan(in)
		got := validateBuiltPlan(in, plan)
		if !got.Executable || plan.SwitchesVersion() {
			t.Fatalf("config plan for version %q did not validate: %+v", version, got.Findings)
		}
		hasVersionCheck := slices.ContainsFunc(plan.Steps, func(step PlanStep) bool { return step.Phase == PhaseVersionCheck })
		if version == "" && (hasVersionCheck || len(plan.VersionPairs) != 0) ||
			version != "" && (!hasVersionCheck || !slices.Equal(plan.VersionPairs, []VersionPair{{From: version, To: version}})) {
			t.Fatalf("wrong version declaration for %q: %+v", version, plan)
		}
	}
}

func TestBuildPlanUnmappedWrite(t *testing.T) {
	in := recordedPlanInput(t, "redis", "redis-cli CONFIG SET maxmemory 1gb")
	p := BuildPlan(in)
	i := slices.IndexFunc(p.Steps, func(s PlanStep) bool { return s.Phase == PhaseChange })
	if i < 0 || p.Steps[i].Action != "" || p.Steps[i].Manual == "" ||
		!slices.Equal(p.Steps[i].Evidence, []int64{1}) || len(p.OpenQuestions) == 0 {
		t.Fatalf("manual step missing: %+v", p)
	}
	got := validateBuiltPlan(in, p)
	if got.Executable || len(rulesOf(got.Findings, LevelError)) > 0 ||
		!slices.Contains(rulesOf(got.Findings, LevelWarning), RuleManualStep) {
		t.Fatalf("manual validation: %+v", got)
	}
}

func TestApplyTextOnlyChangesProse(t *testing.T) {
	base := restartPlan()
	base.Manual = []string{"按目录处置"}
	base.OpenQuestions = []string{"核实来源"}
	text := PlanText{
		Name: "nginx-checked-restart", Title: strings.Repeat("重", 81), Description: " ", Summary: "新说明",
		Manual: []string{"补充说明"}, Risks: []string{"", strings.Repeat("险", 501)},
		OpenQuestions: []string{"新增问题"}, StepTitles: map[string]string{"s3": "重启服务", "s999": "无对应步骤"},
	}
	got := ApplyText(base, text)
	if got.Name != text.Name || utf8.RuneCountInString(got.Title) != 80 || got.Description != base.Description ||
		got.Summary != text.Summary || len(got.Risks) != 1 || utf8.RuneCountInString(got.Risks[0]) != 500 ||
		!slices.Equal(got.Manual, []string{"按目录处置", "补充说明"}) ||
		!slices.Equal(got.OpenQuestions, []string{"核实来源", "新增问题"}) ||
		got.Steps[2].Title != "重启服务" || base.Steps[2].Title != "重启" {
		t.Fatalf("prose: %+v", got)
	}
	got.Name, got.Title, got.Summary = base.Name, base.Title, base.Summary
	got.Manual, got.Risks, got.OpenQuestions = base.Manual, base.Risks, base.OpenQuestions
	got.Steps[2].Title = base.Steps[2].Title
	if !reflect.DeepEqual(got, base) {
		t.Fatalf("structural plan changed: %+v", got)
	}
	if got := ApplyText(base, PlanText{Name: "Bad_Name"}); got.Name != base.Name {
		t.Errorf("invalid name accepted: %q", got.Name)
	}
}

func mustAtoi(t *testing.T, text string) int {
	t.Helper()
	n, err := strconv.Atoi(text)
	if err != nil {
		t.Fatal(err)
	}
	return n
}
