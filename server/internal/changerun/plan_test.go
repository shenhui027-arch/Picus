package changerun

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
	"slices"
	"strings"
	"testing"
	"time"

	"picus/internal/actioncatalog"
	"picus/internal/changes"
	"picus/internal/changeskill"
	"picus/internal/devices"
	"picus/internal/edgeproto"
)

// Unit tests without a database.

func TestProbeFindingMatchesDeclaredVersion(t *testing.T) {
	for _, tc := range []struct {
		kind, actual, declared string
		ok                     bool
	}{
		{changeskill.ProbePackage, "1:1.24.0-1.el7.ngx", "1.24.0", true},
		{changeskill.ProbePackage, "1:1.24.0-1.el7.ngx", "1:1.24.0-2.el7.ngx", false},
		{changeskill.ProbeBinary, "1.24.0", "1.24.0", true},
		{changeskill.ProbeBinary, "1.24.0", "1:1.24.0-1.el7.ngx", false},
	} {
		finding := edgeproto.ChangeProbeResult{Key: "version", OK: true, Version: tc.actual}
		got := checkProbeVersion(finding, tc.declared)
		if got.OK != tc.ok || got.Version != tc.actual {
			t.Errorf("%s probe declared %q, read %q: result=%+v, want OK=%t", tc.kind, tc.declared, tc.actual, got, tc.ok)
		}
	}
}

func TestVerifyUsesHostBaseline(t *testing.T) {
	entry, _ := changeskill.Current().Component("nginx")
	verify, err := resolvePlanStep(changeskill.PlanStep{Phase: changeskill.PhaseVerify, Probes: []string{"nginx.status"}},
		entry, nil, nil, nil, beforeVersion, afterVersion)
	if err != nil {
		t.Fatal(err)
	}
	verify.Seq, verify.DeviceID = 1, canaryID
	for _, tc := range []struct {
		name            string
		before, after   int
		ok, unavailable bool
	}{
		{name: "recovers", before: 1, ok: true},
		{name: "unavailable on this host", before: 1, after: 1, ok: true, unavailable: true},
		{name: "regression", after: 1},
		// -1: the skill op gets no answer (probe_result_missing), as on a host without the connection.
		{name: "no answer before or after", before: -1, after: -1, ok: true, unavailable: true},
		{name: "answered before, silent now", before: 1, after: -1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := t.Context()
			edge := &changeTestEdge{now: time.Now, stubStatusExit: map[int64]int{canaryID: tc.before}}
			m := &Module{devs: edge, now: time.Now}
			device := devices.Device{ID: canaryID, Status: "online", EdgeLink: &devices.Link{Features: []string{edgeproto.FeatureChange}},
				Facts: edgeproto.HostFacts{Scope: &actioncatalog.Scope{Actions: true}}}
			run := Run{Component: "nginx", Status: RunPrechecking, FromVersion: beforeVersion, ToVersion: afterVersion,
				Plan: RunPlan{Steps: []PlannedStep{verify}}}
			target := BoundDevice{ID: device.ID, ScopeDigest: devicePlanScope(run, device)}
			baseline := m.checkHost(ctx, run, target, device, run.Plan.Steps)
			if !baseline.OK || len(baseline.VerifyBaseline) != 1 || baseline.VerifyBaseline[0].OK != (tc.before == 0) {
				t.Fatalf("before change: %+v", baseline)
			}
			run.Precheck = []HostPrecheck{baseline}
			edge.stubStatusExit[canaryID] = tc.after
			findings, ok := m.evalProbes(ctx, run, verify)
			if ok != tc.ok || len(findings) != 1 || findings[0].OK != (tc.after == 0) || findings[0].Unavailable != tc.unavailable ||
				tc.after > 0 && findings[0].Reason != ReasonProbeFailed || tc.after < 0 && findings[0].Reason != reasonProbeResultMissing {
				t.Fatalf("after change: ok=%t, findings=%+v", ok, findings)
			}
			if tc.unavailable {
				run.Precheck[0].DeviceID = followerID
				if _, ok := m.evalProbes(ctx, run, verify); ok {
					t.Fatal("another host's baseline exempted a failed probe")
				}
			}
		})
	}
}

func TestVerifyOnlyVersionProbeRequiresSourceBaseline(t *testing.T) {
	entry, _ := changeskill.Current().Component("nginx")
	verify, err := resolvePlanStep(changeskill.PlanStep{Phase: changeskill.PhaseVerify, Probes: []string{"nginx.binary"}},
		entry, nil, nil, nil, beforeVersion, afterVersion)
	if err != nil {
		t.Fatal(err)
	}
	verify.Seq, verify.DeviceID = 1, canaryID
	device := devices.Device{ID: canaryID, Status: "online", EdgeLink: &devices.Link{Features: []string{edgeproto.FeatureChange}},
		Facts: edgeproto.HostFacts{Scope: &actioncatalog.Scope{Actions: true}}}
	run := Run{Component: "nginx", Status: RunPrechecking, FromVersion: beforeVersion, ToVersion: afterVersion,
		Plan: RunPlan{Steps: []PlannedStep{verify}}}
	target := BoundDevice{ID: device.ID, ScopeDigest: devicePlanScope(run, device)}
	edge := &changeTestEdge{now: time.Now, versions: map[int64]string{canaryID: beforeVersion}}
	m := &Module{devs: edge, now: time.Now}
	if got := m.checkHost(t.Context(), run, target, device, run.Plan.Steps); !got.OK {
		t.Fatalf("source version failed the baseline: %+v", got)
	}
	for _, tc := range []struct{ version, reason string }{{"", ReasonProbeFailed}, {afterVersion, ReasonSourceVersion}} {
		edge.versions[canaryID] = tc.version
		got := m.checkHost(t.Context(), run, target, device, run.Plan.Steps)
		if got.OK || len(got.VerifyBaseline) != 1 || got.VerifyBaseline[0].OK || len(got.Reasons) != 1 ||
			got.Reasons[0].Reason != tc.reason || got.Reasons[0].Detail != "nginx.binary" {
			t.Fatalf("baseline for version %q: %+v", tc.version, got)
		}
		run.Precheck = []HostPrecheck{got}
		edge.versions[canaryID] = beforeVersion
		if findings, ok := m.evalProbes(t.Context(), run, verify); ok || len(findings) != 1 || findings[0].Unavailable {
			t.Fatalf("version failure was exempted: %+v", findings)
		}
	}
}

func buildInput() BuildInput {
	const root = "/etc/example"
	min, max := 1, 4
	entry := changeskill.Entry{Name: "nginx", ConfigRoots: []changeskill.ConfigRoot{{Key: "config_root", Paths: []string{root + "/"}}},
		Versions: []changeskill.Probe{{ID: "version", Kind: changeskill.ProbePackage, PackageParam: "package"}},
		Checks:   []changeskill.Probe{{ID: "unit", Kind: changeskill.ProbeUnitActive, UnitParam: "unit"}},
		Plans:    []changeskill.HandlingPlan{{Kind: "upgrade", ObserveSeconds: 50}}}
	p := changeskill.Plan{Kind: "upgrade", Roles: []changeskill.PlanRole{{Name: "follower", Order: 2, MinNodes: 1}, {Name: "canary", Order: 1, MinNodes: 1}},
		VersionPairs: []changeskill.VersionPair{{From: "1.0", To: "2.0"}},
		Params: []changeskill.PlanParam{
			{Name: "from_version", Kind: changeskill.ParamVersion, Values: []string{"1.0", "2.0"}, Required: true},
			{Name: "to_version", Kind: changeskill.ParamVersion, Values: []string{"1.0", "2.0"}, Required: true},
			{Name: "package", Kind: changeskill.ParamPackage, Values: []string{"example-pkg"}, Default: "example-pkg"},
			{Name: "unit", Kind: changeskill.ParamUnit, Values: []string{"example-app.service"}, Default: "example-app.service"},
			{Name: "config_root", Kind: changeskill.ParamPathKey, Values: []string{"config_root"}, Default: "config_root"},
			{Name: "count", Kind: changeskill.ParamInt, Min: &min, Max: &max, Default: "2"},
		},
		Steps: []changeskill.PlanStep{
			{ID: "s1", Role: "canary", Phase: changeskill.PhaseVersionCheck, Probes: []string{"version"}, Executable: true},
			{ID: "s2", Role: "canary", Phase: changeskill.PhaseChange, Action: "package.switch_version", Executable: true,
				Params: map[string]string{"package": "{{package}}", "from_version": "{{from_version}}", "to_version": "{{to_version}}"}},
			{ID: "s3", Role: "canary", Phase: changeskill.PhaseChange, Action: "config.backup", Executable: true, DependsOn: []string{"s1"},
				Params: map[string]string{"root": "{{config_root}}"}},
			{ID: "s4", Role: "canary", Phase: changeskill.PhaseVerify, Probes: []string{"version", "unit"}, Executable: true},
			{ID: "s5", Role: "follower", Phase: changeskill.PhaseVersionCheck, Probes: []string{"version"}, Executable: true},
			{ID: "s6", Role: "follower", Phase: changeskill.PhaseChange, Action: "service.reload", Executable: true,
				Params: map[string]string{"unit": "{{unit}}"}},
			{ID: "s7", Role: "follower", Phase: changeskill.PhaseVerify, Probes: []string{"version", "unit"}, Executable: true},
		},
		Rollback: []changeskill.RollbackStep{{ForStep: "s2", Action: "package.switch_version"}},
	}
	scope := &actioncatalog.Scope{Actions: true, Units: []string{"example-app.service"}, Packages: []string{"example-pkg"},
		PackageDir: "/var/lib/example/packages", BackupDir: "/var/lib/example/backups", ConfigFiles: []actioncatalog.ConfigGrant{{
			Format: actioncatalog.FormatNginx, Path: root + "/main.conf", Fields: []string{"worker_processes", "worker_connections"},
		}}}
	return BuildInput{Published: changeskill.Published{Executable: true, SkillName: "example", Revision: 2, Component: entry.Name, Digest: "example-digest", Plan: p},
		Entry: entry, Request: StartRequest{FromVersion: "1.0", ToVersion: "2.0", Bindings: map[string][]int64{"canary": {10}, "follower": {20}}},
		Devices: []devices.Device{{ID: 20, Facts: edgeproto.HostFacts{Scope: scope}}, {ID: 10, Facts: edgeproto.HostFacts{Scope: scope}}}}
}

func TestBuildPlanBindsRolesInOrder(t *testing.T) {
	in := buildInput()
	p, err := BuildPlan(in)
	if err != nil {
		t.Fatal(err)
	}
	if p.ObserveSeconds != 50 || len(p.Roles) != 2 || p.Roles[0].Role != "canary" || p.Roles[1].Role != "follower" {
		t.Fatalf("roles and observation = %+v / %d", p.Roles, p.ObserveSeconds)
	}
	if len(p.Steps) != 8 {
		t.Fatalf("steps = %+v", p.Steps)
	}
	for i, step := range p.Steps {
		wantID := int64(10)
		switch {
		case i == 4:
			wantID = 0
		case i > 4:
			wantID = 20
		}
		if step.Seq != i+1 || step.DeviceID != wantID {
			t.Fatalf("step %d = %+v", i, step)
		}
		if step.Action == "" && step.Approval != ApprovalNone || step.Action != "" && (step.Approval != ApprovalPerStep || len(step.Classes) == 0) {
			t.Fatalf("unexpected approval for %s: %+v", step.Action, step)
		}
	}
	if p.Steps[4].Phase != PhaseObserve || !slices.Equal(p.Steps[4].DependsOn, []int{4}) || !slices.Equal(p.Steps[5].DependsOn, []int{4, 5}) {
		t.Fatalf("observation and follower gate = %+v / %+v", p.Steps[4], p.Steps[5])
	}
	if p.Steps[1].Params["package"] != "example-pkg" || p.Steps[1].Params["from_version"] != "1.0" ||
		p.Steps[2].Params["root"] != "/etc/example" || !slices.Equal(p.Steps[2].DependsOn, []int{1, 2}) ||
		p.Steps[6].Params["unit"] != "example-app.service" {
		t.Fatalf("resolved params and dependencies: %+v", p.Steps)
	}
	if p.Steps[0].Probes[0].ExpectVersion != "1.0" || p.Steps[3].Probes[0].ExpectVersion != "2.0" || p.Steps[3].Probes[1].ExpectVersion != "" {
		t.Fatalf("resolved probes = %+v and %+v", p.Steps[0].Probes, p.Steps[3].Probes)
	}
	if len(p.Rollback) != 1 || p.Rollback[0].ForSeq != 2 || p.Rollback[0].Params["from_version"] != "2.0" || p.Rollback[0].Params["to_version"] != "1.0" {
		t.Fatalf("rollback = %+v", p.Rollback)
	}
	if p.Roles[0].Devices[0].ScopeDigest == "" || p.Roles[0].Devices[0].ConfigRoots["config_root"] != "/etc/example" {
		t.Fatalf("bound canary = %+v", p.Roles[0].Devices[0])
	}
	for _, ambiguous := range []bool{false, true} {
		changed := buildInput()
		scope := changed.Devices[1].Facts.Scope
		if ambiguous {
			changed.Entry.ConfigRoots[0].Paths = append(changed.Entry.ConfigRoots[0].Paths, "/etc/other")
			scope.ConfigFiles = append(scope.ConfigFiles, actioncatalog.ConfigGrant{Path: "/etc/other/main.conf"})
		} else {
			scope.ConfigFiles = nil
		}
		p, err := BuildPlan(changed)
		if err != nil || p.Steps[2].Params["root"] != "config_root" {
			t.Fatalf("unresolved root (ambiguous=%t): %+v, %v", ambiguous, p.Steps, err)
		}
	}
}

func TestReleaseProbeUsesGrantedInstallDirectory(t *testing.T) {
	entry, ok := changeskill.Current().Component("kafka")
	if !ok {
		t.Fatal("missing built-in Kafka catalogue")
	}
	step, err := resolvePlanStep(changeskill.PlanStep{Phase: changeskill.PhaseVersionCheck, Probes: []string{"kafka.release"}},
		entry, nil, nil, map[string]string{"config_root": "/opt/example/config"}, "1.0.0", "2.0.0")
	if err != nil || len(step.Probes) != 1 {
		t.Fatalf("release probe: %+v, %v", step.Probes, err)
	}
	p := step.Probes[0]
	if p.Probe.Root != "/opt/example/libs" || p.Probe.Glob != "kafka-clients-*.jar" || p.ExpectVersion != "1.0.0" {
		t.Fatalf("release probe is not bound to the installation: %+v", p)
	}
}

func TestBuildPlanKeepsServiceRestartPerStep(t *testing.T) {
	in := buildInput()
	in.Published.Plan.Steps[5].Action = "service.restart"
	in.Published.Plan.Rollback = append(in.Published.Plan.Rollback, changeskill.RollbackStep{ForStep: "s6", None: "重启无需回滚"})
	plan, err := BuildPlan(in)
	if err != nil {
		t.Fatal(err)
	}
	step := plan.Steps[6]
	if step.Action != "service.restart" || step.Approval != ApprovalPerStep ||
		!slices.Equal(step.Classes, []string{actioncatalog.ClassRestart}) {
		t.Fatalf("restart approval: %+v", step)
	}
	if undo := plan.Rollback[1]; undo.ForSeq != step.Seq || undo.None != "重启无需回滚" || undo.Manual != "" || undo.Action != "" {
		t.Fatalf("restart undo: %+v", undo)
	}
	params, expect, reason := BindRuntime(step, HostPrecheck{}, nil)
	if reason != "" || !maps.Equal(params, step.Params) || expect.Unit != "example-app.service" {
		t.Fatalf("restart binding = %v, %+v, %q", params, expect, reason)
	}
	if groupableStep(StepRecord{Action: step.Action, Approval: ApprovalGroupable, Direction: DirectionForward}) {
		t.Fatal("restart accepted for group approval")
	}
}

func TestBuildConfigPlanVersionChecks(t *testing.T) {
	for _, tc := range []struct {
		name, version, probeKind, packageName string
		wantSkip                              bool
	}{
		{name: "no version declared", probeKind: changeskill.ProbePackage, packageName: "example-pkg"},
		{name: "usable probe", version: "1.0", probeKind: changeskill.ProbePackage, packageName: "example-pkg"},
		{name: "missing probe parameter", version: "1.0", probeKind: changeskill.ProbePackage, wantSkip: true},
		{name: "non-comparable probe", version: "1.0", probeKind: changeskill.ProbeSkillOp, wantSkip: true},
		{name: "probe removed from catalog", version: "1.0", wantSkip: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			version := tc.version
			in := buildInput()
			if tc.probeKind == "" {
				in.Entry.Versions = nil
			} else {
				in.Entry.Versions[0].Kind = tc.probeKind
			}
			plan := &in.Published.Plan
			plan.Steps = slices.DeleteFunc(plan.Steps, func(step changeskill.PlanStep) bool {
				return step.Action == "package.switch_version" || step.ID == "s1" && tc.probeKind != ""
			})
			plan.Rollback = nil
			plan.Params = slices.DeleteFunc(plan.Params, func(param changeskill.PlanParam) bool { return param.Kind == changeskill.ParamVersion })
			for i := range plan.Params {
				if plan.Params[i].Name == "package" {
					plan.Params[i].Default = tc.packageName
				}
			}
			plan.VersionPairs = nil
			if version != "" {
				plan.VersionPairs = []changeskill.VersionPair{{From: version, To: version}}
			}
			in.Request.FromVersion, in.Request.ToVersion = "", ""
			run, err := BuildPlan(in)
			if err != nil || run.FromVersion != version || run.ToVersion != version {
				t.Fatalf("config run for version %q: %+v, %v", version, run, err)
			}
			assertions := make(map[int64]bool)
			skips := make(map[int64]bool)
			for _, step := range run.Steps {
				if step.Phase == changeskill.PhaseVersionCheck && step.SkipReason == ReasonVersionUnchecked {
					skips[step.DeviceID] = true
				}
				for _, probe := range step.Probes {
					if !probe.VersionProbe {
						continue
					}
					if version == "" || tc.wantSkip || probe.ExpectVersion != version {
						t.Fatalf("unexpected version probe for %q: %+v", version, probe)
					}
					if step.Phase == changeskill.PhaseVersionCheck {
						assertions[step.DeviceID] = true
					}
				}
			}
			if tc.wantSkip && len(skips) != 2 || !tc.wantSkip && version != "" && len(assertions) != 2 {
				t.Fatalf("version status per device: assertions=%v skips=%v", assertions, skips)
			}
		})
	}
}

func TestBuildPlanRefuses(t *testing.T) {
	for _, tc := range []struct {
		name   string
		mutate func(*BuildInput)
		want   error
	}{
		{"revision", func(in *BuildInput) { in.Published.Executable = false }, ErrNotExecutable},
		{"step", func(in *BuildInput) { in.Published.Plan.Steps[1].Executable = false }, ErrNotExecutable},
		{"version", func(in *BuildInput) { in.Request.ToVersion = "3.0" }, ErrBadVersionPair},
		{"same switch version", func(in *BuildInput) {
			in.Request.ToVersion = in.Request.FromVersion
			in.Published.Plan.VersionPairs[0].To = in.Request.FromVersion
		}, ErrBadVersionPair},
		{"missing role", func(in *BuildInput) { delete(in.Request.Bindings, "follower") }, ErrBadBinding},
		{"extra role", func(in *BuildInput) { in.Request.Bindings["other"] = []int64{30} }, ErrBadBinding},
		{"min nodes", func(in *BuildInput) { in.Published.Plan.Roles[0].MinNodes = 2 }, ErrBadBinding},
		{"duplicated device", func(in *BuildInput) { in.Request.Bindings["follower"] = []int64{10} }, ErrBadBinding},
		{"unknown device", func(in *BuildInput) { in.Request.Bindings["follower"] = []int64{30} }, ErrBadBinding},
		{"enum", func(in *BuildInput) { in.Request.Params = map[string]string{"unit": "out-of-scope.service"} }, ErrBadParams},
		{"integer", func(in *BuildInput) { in.Request.Params = map[string]string{"count": "5"} }, ErrBadParams},
		{"unknown param", func(in *BuildInput) { in.Request.Params = map[string]string{"other": "2"} }, ErrBadParams},
		{"override version", func(in *BuildInput) { in.Request.Params = map[string]string{"to_version": "1.0"} }, ErrBadParams},
		{"runtime in plan", func(in *BuildInput) { in.Published.Plan.Steps[1].Params["artifact"] = strings.Repeat("a", 64) }, ErrBadParams},
	} {
		t.Run(tc.name, func(t *testing.T) {
			in := buildInput()
			tc.mutate(&in)
			if p, err := BuildPlan(in); !errors.Is(err, tc.want) || len(p.Steps) != 0 {
				t.Fatalf("BuildPlan = %+v, %v, want %v", p, err, tc.want)
			}
		})
	}
}

func TestBindRuntime(t *testing.T) {
	artifact, baseline, backupID := strings.Repeat("a", 64), strings.Repeat("b", 64), "bk-"+strings.Repeat("c", 32)
	file := "/etc/example/main.conf"
	precheck := HostPrecheck{DeviceID: 1, OK: true, Result: &edgeproto.ChangePrecheckResult{Actions: []edgeproto.ChangeActionFinding{
		{Key: "1", OK: true, Artifact: &edgeproto.PackageReceipt{SHA256: artifact}},
		{Key: "9", OK: true, Config: map[string]string{file: baseline}},
	}}}
	packageStep := PlannedStep{DeviceID: 1, Seq: 1, Action: "package.switch_version",
		Params: map[string]string{"package": "example-pkg", "from_version": "1.0", "to_version": "2.0"}}
	params, expect, reason := BindRuntime(packageStep, precheck, nil)
	if reason != "" || params["artifact"] != artifact || expect.Package != "example-pkg" || expect.FromVersion != "1.0" || len(packageStep.Params) != 3 {
		t.Fatalf("package params = %v, expect = %+v, reason = %s", params, expect, reason)
	}
	applyStep := PlannedStep{DeviceID: 1, Seq: 9, Action: "config.apply",
		Params: map[string]string{"root": "/etc/example", "file": "main.conf", "fields": `{"worker_processes":"2"}`}}
	backup := StepRecord{DeviceID: 1, Seq: 4, Action: "config.backup", Status: StepSucceeded,
		Params: map[string]string{"root": "/etc/example"}, Backup: &edgeproto.BackupReceipt{ID: backupID}}
	wrongDevice, wrongRoot, later := backup, backup, backup
	wrongDevice.DeviceID, wrongDevice.Seq, later.Seq = 2, 6, 10
	wrongDevice.Backup, wrongRoot.Backup, later.Backup = &edgeproto.BackupReceipt{ID: "wrong"}, &edgeproto.BackupReceipt{ID: "wrong"}, &edgeproto.BackupReceipt{ID: "wrong"}
	wrongRoot.Seq, wrongRoot.Params = 8, map[string]string{"root": "/etc/other"}
	params, expect, reason = BindRuntime(applyStep, precheck, []StepRecord{later, wrongDevice, backup, wrongRoot})
	if reason != "" || params["baseline"] != baseline || params["backup_id"] != backupID || expect.Config[file] != baseline {
		t.Fatalf("apply params = %v, expect = %+v, reason = %s", params, expect, reason)
	}
	for name, value := range applyStep.Params {
		if params[name] != value {
			t.Fatalf("non-runtime parameter %s changed", name)
		}
	}
	if len(applyStep.Params) != 3 {
		t.Fatalf("frozen params changed: %v", applyStep.Params)
	}
	if _, _, reason := BindRuntime(applyStep, precheck, []StepRecord{wrongRoot, wrongDevice, later}); reason != ReasonNotAllowed {
		t.Fatalf("missing backup reason = %q", reason)
	}
	backup.Status, backup.Reason = StepRefused, ReasonBackupSpace
	if _, _, reason := BindRuntime(applyStep, precheck, []StepRecord{backup}); reason != ReasonBackupSpace {
		t.Fatalf("backup space reason = %q", reason)
	}
	precheck.Result.Actions[0].Artifact = nil
	if _, _, reason := BindRuntime(packageStep, precheck, nil); reason != ReasonPrecheckStale {
		t.Fatalf("missing artifact reason = %q", reason)
	}
	secondFile := "/etc/example/secondary.conf"
	after := strings.Repeat("d", 64)
	apply := StepRecord{DeviceID: 1, Seq: 9, Action: "config.apply", Status: StepSucceeded, Params: maps.Clone(applyStep.Params),
		Receipt: &edgeproto.ChangeReceipt{After: &edgeproto.ChangeState{Config: map[string]string{file: after, secondFile: baseline}},
			Backup: &edgeproto.BackupReceipt{ID: backupID, Root: "/etc/example", Files: []edgeproto.BackupFile{{Path: file}, {Path: secondFile}}}}}
	apply.Params["backup_id"] = backupID
	restore := PlannedStep{DeviceID: 1, Action: "config.restore",
		Params: map[string]string{"root": "/etc/example", "file": "main.conf", "backup_id": backupID, "expect": after}}
	params, expect, reason = BindRuntime(restore, precheck, []StepRecord{wrongDevice, apply})
	if reason != "" || params["backup_id"] != backupID || params["file"] != "" ||
		!maps.Equal(expect.Config, map[string]string{file: after, secondFile: baseline}) {
		t.Fatalf("restore params = %v, expect = %+v, reason = %s", params, expect, reason)
	}
	delete(apply.Receipt.After.Config, secondFile)
	if _, _, reason = BindRuntime(restore, precheck, []StepRecord{apply}); reason != ReasonRollbackManual {
		t.Fatalf("restore without sibling digest = %q", reason)
	}
}

func TestScopeKey(t *testing.T) {
	const environment, form = "test", "host"
	p := RunPlan{Digest: "one", FromVersion: "1.0", ToVersion: "2.0", Roles: []RoleBinding{
		{Role: "canary", Order: 1, Devices: []BoundDevice{{ID: 1, ScopeDigest: "a"}, {ID: 2, ScopeDigest: "b"}}},
		{Role: "follower", Order: 2, Devices: []BoundDevice{{ID: 3, ScopeDigest: "c"}}},
	}}
	clone := func() RunPlan {
		q := p
		q.Roles = slices.Clone(p.Roles)
		for i := range q.Roles {
			q.Roles[i].Devices = slices.Clone(q.Roles[i].Devices)
		}
		return q
	}
	want := ScopeKey(p, environment, form)
	q := clone()
	q.Roles[0].Devices[0].ID, q.Roles[0].Devices[1].ID = 4, 5
	slices.Reverse(q.Roles[0].Devices)
	if got := ScopeKey(q, environment, form); got != want || len(want) != 64 {
		t.Fatalf("equivalent topology = %q, want %q", got, want)
	}
	for name, mutate := range map[string]func(*RunPlan){
		"digest": func(q *RunPlan) { q.Digest = "new" }, "source": func(q *RunPlan) { q.FromVersion = "0.5" },
		"target": func(q *RunPlan) { q.ToVersion = "3.0" }, "grant": func(q *RunPlan) { q.Roles[0].Devices[0].ScopeDigest = "d" },
		"role": func(q *RunPlan) { q.Roles[1].Role = "other" }, "order": func(q *RunPlan) { q.Roles[1].Order = 3 },
		"host count": func(q *RunPlan) {
			q.Roles[0].Devices = append(q.Roles[0].Devices, BoundDevice{ID: 4, ScopeDigest: "a"})
		},
	} {
		t.Run(name, func(t *testing.T) {
			q := clone()
			mutate(&q)
			if ScopeKey(q, environment, form) == want {
				t.Fatalf("changed %s did not change scope", name)
			}
		})
	}
	if ScopeKey(p, "stage", form) == want || ScopeKey(p, environment, "container") == want {
		t.Fatal("environment or deploy form did not change scope")
	}
	in := buildInput()
	plan, err := BuildPlan(in)
	if err != nil {
		t.Fatal(err)
	}
	scope := in.Devices[1].Facts.Scope
	steps := plan.Steps[:4]
	before := ScopeDigest(scope, steps)
	slices.Reverse(scope.ConfigFiles[0].Fields)
	if ScopeDigest(scope, steps) != before {
		t.Fatal("grant field order changed the digest")
	}
	scope.ConfigFiles[0].Fields = []string{"worker_processes"}
	if ScopeDigest(scope, steps) == before {
		t.Fatal("grant change did not change the digest")
	}
	params := plan.Steps[1].Params
	if ParamsDigest(steps[1].Action, params) != ParamsDigest(steps[1].Action, maps.Clone(params)) ||
		ParamsDigest(steps[1].Action, params) == ParamsDigest(steps[1].Action, map[string]string{}) || PlanDigest(plan) == PlanDigest(RunPlan{}) {
		t.Fatal("plan or params digest does not bind its input")
	}
}

func TestRollbackPlanUsesRestorePointRetention(t *testing.T) {
	createdAt := time.Date(2026, time.November, 27, 0, 0, 0, 0, time.UTC)
	point := &edgeproto.BackupReceipt{
		ID: backupID, Root: testRoot, CreatedAt: createdAt.Add(2 * time.Hour),
		ExpiresAt: createdAt.Add(170 * time.Hour),
		Files:     []edgeproto.BackupFile{{Path: testRoot + "/" + testFile, SHA256: beforeDigest}},
	}
	apply := StepRecord{
		ID: 1, Seq: 1, DeviceID: canaryID, Direction: DirectionForward, Action: "config.apply", Status: StepSucceeded,
		Params:  map[string]string{"root": testRoot, "file": testFile, "backup_id": point.ID},
		Backup:  point,
		Receipt: &edgeproto.ChangeReceipt{After: &edgeproto.ChangeState{Config: map[string]string{testRoot + "/" + testFile: afterDigest}}},
	}
	run := Run{Status: RunExpired, ExpiresAt: createdAt.Add(24 * time.Hour), Steps: []StepRecord{apply},
		Plan: RunPlan{Rollback: []PlannedRollback{{ForSeq: apply.Seq, Action: "config.restore"}}}}
	steps, _, _, reason := planRollback(run, createdAt.Add(36*time.Hour))
	if !canPlanRollback(run) || reason != "" || len(steps) != 1 ||
		steps[0].Params["backup_id"] != point.ID || steps[0].Params["expect"] != afterDigest {
		t.Fatalf("next-day rollback: steps=%+v reason=%q", steps, reason)
	}
	if _, _, blocked, reason := planRollback(run, point.ExpiresAt); blocked.ID != apply.ID || reason != ReasonBackupExpired {
		t.Fatalf("rollback at point expiry: step=%d reason=%q", blocked.ID, reason)
	}
	run.Steps[0].Backup = nil
	if _, _, _, reason := planRollback(run, createdAt.Add(36*time.Hour)); reason != ReasonBackupMissing {
		t.Fatalf("rollback without point evidence: reason=%q", reason)
	}
}

func TestRecordedNginxUpgradeCanPlanRollback(t *testing.T) {
	const source, target = "1.24.0", "1.26.1"
	rules := changeskill.Current()
	entry, _ := rules.Component("nginx")
	var events []changes.Event
	exit := 0
	for i, command := range []string{
		"yum localinstall -y --disablerepo='*' /var/lib/picus-edge/packages/nginx-1.26.1-2.el7.ngx.x86_64.rpm",
		"sed -i 's/^worker_processes .*/worker_processes  2;/' /etc/nginx/nginx.conf",
		"systemctl restart nginx",
	} {
		events = append(events, changes.Event{ID: int64(i + 1), DeviceID: canaryID, Kind: changes.KindCommand,
			Command: command, ExitCode: &exit})
	}
	evidence := changeskill.Denoise(changeskill.DenoiseInput{Events: events, Component: "nginx"}, rules)
	draft := changeskill.BuildPlan(changeskill.BuildPlanInput{Entry: entry, Evidence: evidence, FromVersion: source, ToVersion: target})
	draft.ConfigEdits = map[string]changeskill.ConfigEdit{}
	for _, step := range draft.Steps {
		if step.Action == "config.apply" {
			draft.ConfigEdits[step.ID] = changeskill.ConfigEdit{File: testFile, Format: actioncatalog.FormatNginx, Fields: `{"worker_processes":"2"}`}
		}
	}
	checked := changeskill.ValidatePlan(changeskill.ValidateInput{Plan: draft, Entry: entry, Evidence: evidence,
		SourceOutcome: changes.OutcomeSuccess, FromVersion: source, ToVersion: target})
	if !checked.Executable {
		t.Fatalf("skill is not executable: %+v", checked.Findings)
	}
	scope := &actioncatalog.Scope{Actions: true, Units: []string{testUnit}, Packages: []string{"nginx"},
		ConfigFiles: []actioncatalog.ConfigGrant{{Path: testRoot + "/" + testFile, Format: actioncatalog.FormatNginx, Fields: []string{"worker_processes"}}}}
	frozen, err := BuildPlan(BuildInput{Entry: entry, Published: changeskill.Published{Executable: true, Component: "nginx", Plan: checked.Plan},
		Request: StartRequest{FromVersion: source, ToVersion: target, Bindings: map[string][]int64{"canary": {canaryID}, "follower": nil},
			Params: map[string]string{"unit": testUnit}}, Devices: []devices.Device{{ID: canaryID, Facts: edgeproto.HostFacts{Scope: scope}}}})
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	run := Run{Status: RunSucceeded, Plan: frozen, FromVersion: source, ToVersion: target}
	var restartSeq int
	for _, step := range frozen.Steps {
		if step.Action == "" {
			continue
		}
		record := StepRecord{ID: int64(step.Seq), Seq: step.Seq, DeviceID: step.DeviceID, PlanStep: step.PlanStep,
			Action: step.Action, Params: maps.Clone(step.Params), Direction: DirectionForward, Status: StepSucceeded}
		switch step.Action {
		case "config.backup":
			record.Backup = &edgeproto.BackupReceipt{ID: backupID, Root: testRoot, ExpiresAt: now.Add(time.Hour),
				Files: []edgeproto.BackupFile{{Path: testRoot + "/" + testFile, SHA256: beforeDigest}}}
		case "config.apply":
			record.Params["backup_id"] = backupID
			record.Receipt = &edgeproto.ChangeReceipt{After: &edgeproto.ChangeState{Config: map[string]string{testRoot + "/" + testFile: afterDigest}}}
		case "service.restart":
			restartSeq = step.Seq
		}
		run.Steps = append(run.Steps, record)
	}
	steps, hosts, _, reason := planRollback(run, now)
	if reason != "" || !slices.Equal(hosts, []int64{canaryID}) || len(steps) != 3 ||
		steps[0].Action != "config.restore" || steps[0].Params["backup_id"] != backupID ||
		steps[1].Action != "package.switch_version" || steps[1].Params["to_version"] != source ||
		steps[2].Phase != changeskill.PhaseVerify {
		t.Fatalf("guided rollback: steps=%+v, hosts=%v, reason=%q", steps, hosts, reason)
	}
	index := slices.IndexFunc(frozen.Rollback, func(undo PlannedRollback) bool { return undo.ForSeq == restartSeq })
	run.Plan.Rollback[index] = PlannedRollback{ForSeq: restartSeq, Manual: "人工处理服务"}
	if _, _, blocked, reason := planRollback(run, now); reason != ReasonRollbackManual || blocked.Seq != restartSeq {
		t.Fatalf("manual rollback: blocked=%+v, reason=%q", blocked, reason)
	}
}

func TestQualifies(t *testing.T) {
	p, err := BuildPlan(buildInput())
	if err != nil {
		t.Fatal(err)
	}
	run := Run{Mode: ModeStepwise, Status: RunSucceeded, Plan: p}
	for _, step := range p.Steps {
		run.Steps = append(run.Steps, StepRecord{Seq: step.Seq, DeviceID: step.DeviceID, Role: step.Role,
			Direction: DirectionForward, Attempt: 1, Phase: step.Phase, Action: step.Action, Status: StepSucceeded})
	}
	if ok, why := qualifies(run); !ok || why != "" {
		t.Fatalf("clean run should qualify: %t %q", ok, why)
	}
	for _, tc := range []struct {
		name   string
		mutate func(*Run)
		why    string
	}{
		{"group", func(r *Run) { r.Mode = ModeGroup }, "group_mode"},
		{"failed", func(r *Run) { r.Steps[1].Status = StepFailed }, ReasonStepFailed},
		{"unknown", func(r *Run) { r.Steps[1].Status = StepUnknown }, ReasonNoAnswer},
		{"refused after dispatch", func(r *Run) { r.Steps[1].Status, r.Steps[1].DispatchedAt = StepRefused, new(time.Time) }, ReasonEdgeRefused},
		{"resolved", func(r *Run) { r.Steps[1].ResolvedBy = "reviewer" }, "resolved"},
		{"retried", func(r *Run) { r.Steps[1].Attempt = 2 }, "retried"},
		{"rollback", func(r *Run) { r.Steps[1].Direction = DirectionRollback }, "rollback"},
		{"already at", func(r *Run) { r.Steps[1].AlreadyAt = true }, "already_target"},
		{"backup only", func(r *Run) {
			for i := range r.Steps {
				if r.Steps[i].Action != "" {
					r.Steps[i].Action = actioncatalog.BuiltinConfigBackup
				}
			}
		}, "host_not_verified"},
		{"verify missing", func(r *Run) { r.Steps[3].Phase = changeskill.PhasePrecheck }, "host_not_verified"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := run
			r.Steps = slices.Clone(run.Steps)
			tc.mutate(&r)
			if ok, why := qualifies(r); ok || why != tc.why {
				t.Fatalf("qualifies = %t %q, want false %q", ok, why, tc.why)
			}
		})
	}
}

func TestClassifyChange(t *testing.T) {
	opID := "op-" + strings.Repeat("a", 32)
	for _, tc := range []struct {
		name   string
		err    error
		status string
	}{
		{"disconnected before send", devices.ErrNotConnected, StepRefused},
		{"unsent", devices.ErrRequestNotSent, StepRefused},
		{"edge outdated", devices.ErrEdgeOutdated, StepRefused},
		{"server outdated", devices.ErrServerOutdated, StepRefused},
		{"edge refusal", &devices.EdgeError{Code: "backup_space", Message: "backup_space"}, StepRefused},
		{"timeout", context.DeadlineExceeded, StepUnknown},
		{"lost after send", devices.ErrDisconnected, StepUnknown},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, reason, detail, receipt := classifyChange(nil, tc.err)
			if s != tc.status || receipt != nil || s == StepUnknown && reason != ReasonNoAnswer || tc.name == "edge refusal" && detail != "backup_space" {
				t.Fatalf("classifyChange = %s %s %s %+v", s, reason, detail, receipt)
			}
		})
	}
	for _, status := range []string{edgeproto.ChangeSucceeded, edgeproto.ChangeFailed, edgeproto.ChangeRefused} {
		raw, err := json.Marshal(edgeproto.ChangeReceipt{OpID: opID, Status: status})
		if err != nil {
			t.Fatal(err)
		}
		if got, _, _, receipt := classifyChangeForOp(opID, raw, nil); got != status || receipt == nil || receipt.OpID != opID {
			t.Fatalf("receipt status %s yielded %s %+v", status, got, receipt)
		}
		other := "op-" + strings.Repeat("b", 32)
		if got, reason, _, _ := classifyChangeForOp(other, raw, nil); got != StepUnknown || reason != ReasonNoAnswer {
			t.Fatalf("wrong op yielded %s %s", got, reason)
		}
	}
}
