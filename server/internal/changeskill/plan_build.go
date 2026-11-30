package changeskill

import (
	"cmp"
	"fmt"
	"maps"
	"path"
	"slices"
	"strings"

	"picus/internal/actioncatalog"
)

// BuildPlanInput is what BuildPlan works from.
type BuildPlanInput struct {
	Evidence DenoiseResult
	Entry    Entry
	// Kind is the requested HandlingPlan kind; "" infers it: upgrade when a mapped write switches
	// the package version, config_change otherwise.
	Kind string
	// FromVersion and ToVersion are the change record's version pair (may be empty).
	FromVersion, ToVersion string
	// Component is the catalog component name (Entry.Name).
	Component string
	// ChangeID names the fallback skill ("change-<id>") until the model or the reviewer names it.
	ChangeID int64
}

// BuildPlan derives the plan from the catalog and the captured evidence. Configuration edits
// still need review before ValidatePlan will accept them.
func BuildPlan(in BuildPlanInput) Plan {
	entry := in.Entry
	plan := Plan{
		Component: cmp.Or(in.Component, entry.Name), Kind: in.Kind,
		Risks: []string{}, Manual: []string{}, OpenQuestions: []string{}, Roles: []PlanRole{},
		Params: []PlanParam{}, VersionPairs: []VersionPair{}, Steps: []PlanStep{}, Rollback: []RollbackStep{},
	}
	type write struct {
		event   int64
		mapping ActionMapping
		backup  int // position of the preceding backup in writes, plus one
	}
	var writes []write
	firstWrite := map[int64]int{}
	// All writes currently target the first role. The runner needs a backup for each root
	// on every device in that role.
	backupForRoot := map[string]int{}
	backupMapping := slices.IndexFunc(entry.Actions, func(m ActionMapping) bool {
		return m.Name == "backup-config" && m.Action == "config.backup" && m.Params["root"].Param != ""
	})
	hasPackageSwitch := false
	for i, step := range in.Evidence.Steps {
		if step.Kind != CandidateWrite && step.Class != ClassWrite {
			continue
		}
		w := write{event: step.Ref.EventID}
		if step.Kind == CandidateWrite && step.Mapping != "" {
			if n := slices.IndexFunc(entry.Actions, func(m ActionMapping) bool { return m.Name == step.Mapping && m.Action == step.Action }); n >= 0 {
				w.mapping = entry.Actions[n]
			}
		}
		root := w.mapping.Params["root"]
		if root.Param != "" {
			switch w.mapping.Action {
			case "config.backup":
				backupForRoot[root.Param] = len(writes) + 1
			case "config.apply":
				if backupForRoot[root.Param] == 0 && backupMapping >= 0 {
					backup := entry.Actions[backupMapping]
					backup.Params = maps.Clone(backup.Params)
					backup.Params["root"] = root
					writes = append(writes, write{event: w.event, mapping: backup})
					backupForRoot[root.Param] = len(writes)
				}
				w.backup = backupForRoot[root.Param]
			}
		}
		writes = append(writes, w)
		if _, seen := firstWrite[step.Ref.DeviceID]; !seen {
			firstWrite[step.Ref.DeviceID] = i
		}
		hasPackageSwitch = hasPackageSwitch || w.mapping.Action == "package.switch_version"
	}
	if plan.Kind == "" {
		plan.Kind = "config_change"
		if hasPackageSwitch {
			plan.Kind = "upgrade"
		}
	}
	plan.Name = plan.Component + "-" + strings.ReplaceAll(plan.Kind, "_", "-")
	if !validSkillName(plan.Name) {
		plan.Name = fmt.Sprintf("change-%d", in.ChangeID)
	}
	kindTitle := "配置变更"
	if plan.Kind == "upgrade" {
		kindTitle = "升级"
	}
	plan.Title = clipPlanText(cmp.Or(entry.Title, plan.Component), 74) + " " + kindTitle
	plan.Description = "用于执行并验证 " + plan.Title + "。"
	plan.Summary = "按处置计划完成 " + plan.Title + "的检查、变更和验证。"
	pair := VersionPair{From: in.FromVersion, To: in.ToVersion}
	if !hasPackageSwitch {
		pair.From, pair.To = cmp.Or(pair.From, pair.To), cmp.Or(pair.To, pair.From)
	}
	if pair.From != "" && pair.To != "" {
		plan.VersionPairs = append(plan.VersionPairs, pair)
	} else if hasPackageSwitch {
		plan.OpenQuestions = append(plan.OpenQuestions, "来源变更缺少完整版本对，请核实并补齐。")
	}

	index := slices.IndexFunc(entry.Plans, func(p HandlingPlan) bool { return p.Kind == plan.Kind })
	if index < 0 || len(entry.Plans[index].Roles) == 0 {
		return plan
	}
	handling := entry.Plans[index]
	plan.Roles = append(plan.Roles, handling.Roles...)
	firstRole := map[string]string{"canary_first": "canary", "replicas_first": "replica"}[handling.Order]
	if i := slices.IndexFunc(plan.Roles, func(r PlanRole) bool { return r.Name == firstRole }); i > 0 {
		role := plan.Roles[i]
		copy(plan.Roles[1:i+1], plan.Roles[:i])
		plan.Roles[0] = role
	}
	for i := range plan.Roles {
		plan.Roles[i].Order, plan.Roles[i].SourceDevices = i+1, nil
	}
	devices := map[int64]bool{}
	addDevice := func(ref EvidenceRef) {
		if ref.DeviceID > 0 {
			devices[ref.DeviceID] = true
		}
	}
	for _, s := range in.Evidence.Steps {
		addDevice(s.Ref)
	}
	for _, s := range in.Evidence.Folded {
		addDevice(s.Ref)
	}
	for _, s := range in.Evidence.Side {
		addDevice(s.Ref)
	}
	for _, s := range in.Evidence.Gaps {
		addDevice(s.Ref)
	}
	plan.Roles[0].SourceDevices = slices.Sorted(maps.Keys(devices))
	if handling.Manual != "" {
		plan.Manual = append(plan.Manual, handling.Manual)
	}

	units := slices.DeleteFunc(slices.Clone(entry.Units), func(unit string) bool { return !allowedUnit(unit, entry) })
	for _, step := range in.Evidence.Steps {
		if unit, ok := actioncatalog.NormalizeUnit(serviceOperand(step, observedArgs(step))); ok && allowedUnit(unit, entry) {
			units = append(units, unit)
		}
	}
	slices.Sort(units)
	bounds := map[string]PlanParam{
		"unit": {Kind: ParamUnit, Values: slices.Compact(units)},
		// The component's own package (nginx for nginx) is the usual choice; the runner may pick another listed one.
		"package": {Kind: ParamPackage, Values: slices.Clone(entry.Packages), Default: defaultPackage(entry)},
	}
	for _, key := range entry.InstallRoots {
		bounds[key] = PlanParam{Kind: ParamPathKey, Values: []string{key}}
	}
	for _, root := range entry.ConfigRoots {
		bounds[root.Key] = PlanParam{Kind: ParamPathKey, Values: []string{root.Key}}
	}
	versions := slices.Compact(slices.DeleteFunc([]string{in.FromVersion, in.ToVersion}, func(v string) bool { return v == "" }))
	bounds["from_version"] = PlanParam{Kind: ParamVersion, Values: versions, Default: in.FromVersion}
	bounds["to_version"] = PlanParam{Kind: ParamVersion, Values: versions, Default: in.ToVersion}
	declared := map[string]PlanParam{}
	declare := func(name string) {
		if param, ok := bounds[name]; ok {
			param.Name, param.Required = name, true
			if len(param.Values) == 1 && param.Kind != ParamVersion {
				param.Default = param.Values[0]
			}
			declared[name] = param
		}
	}
	bind := func(action string, args map[string]Arg) map[string]string {
		spec, _ := lookupAction(action)
		params := map[string]string{}
		for _, param := range spec.Params {
			if arg, ok := args[param.Name]; ok && !param.Runtime {
				declare(arg.Param)
				params[param.Name] = "{{" + arg.Param + "}}"
			}
		}
		return params
	}

	var checks []string
	appendStep := func(s PlanStep) string {
		s.ID, s.Role = fmt.Sprintf("s%d", len(plan.Steps)+1), plan.Roles[0].Name
		plan.Steps = append(plan.Steps, s)
		return s.ID
	}
	probes := map[string]Probe{}
	var versionProbes []string
	for _, p := range entry.Versions {
		versionProbes = append(versionProbes, p.ID)
		probes[p.ID] = p
	}
	for _, p := range entry.Checks {
		probes[p.ID] = p
	}
	addCheck := func(phase, title string, ids, depends []string) {
		ids = slices.Compact(slices.Sorted(slices.Values(ids)))
		if len(ids) == 0 {
			return
		}
		for _, id := range ids {
			p := probes[id]
			// Some fixed probes need a target even when no captured action uses that parameter.
			for _, name := range []string{p.PackageParam, p.UnitParam, p.RootParam} {
				declare(name)
			}
		}
		evidence := []int64{}
		for i, step := range in.Evidence.Steps {
			at, seen := firstWrite[step.Ref.DeviceID]
			afterWrite := seen && i > at
			if step.Kind != CandidateCheck || afterWrite != (phase == PhaseVerify) {
				continue
			}
			args := observedArgs(step)
			if slices.ContainsFunc(ids, func(id string) bool { return observesProbe(step, args, probes[id], entry) }) {
				evidence = append(evidence, step.Ref.EventID)
			}
		}
		checks = append(checks, appendStep(PlanStep{Phase: phase, Title: title, Probes: ids, Evidence: evidence, DependsOn: depends}))
	}
	prechecks, verify := slices.Clone(handling.Prechecks), slices.Clone(handling.Verify)
	for _, w := range writes {
		prechecks = append(prechecks, w.mapping.Prechecks...)
		verify = append(verify, w.mapping.Verify...)
	}
	addCheck(PhasePrecheck, "检查变更前置条件", prechecks, nil)
	if hasPackageSwitch || len(plan.VersionPairs) > 0 {
		addCheck(PhaseVersionCheck, "确认来源版本", versionProbes, nil)
	}

	depends := slices.Clone(checks)
	writeStepIDs := make([]string, 0, len(writes))
	rollbackRank := map[string]int{}
	for _, w := range writes {
		m := w.mapping
		step := PlanStep{Phase: PhaseChange, Action: m.Action, Title: cmp.Or(m.Title, m.Action),
			Evidence: []int64{w.event}, DependsOn: depends}
		if w.backup > 0 {
			if id := writeStepIDs[w.backup-1]; !slices.Contains(step.DependsOn, id) {
				step.DependsOn = append(step.DependsOn, id)
			}
		}
		undo := RollbackStep{Action: m.Rollback.Action, Manual: m.Rollback.Manual, None: m.Rollback.None}
		switch {
		case m.Action == "":
			step.Title, step.Manual = "人工处置", "请核对来源操作并按审核结果人工处置。"
			undo.Manual = "请按审核确认的方案人工回退。"
			plan.OpenQuestions = append(plan.OpenQuestions, fmt.Sprintf("事件 %d 的写操作未映射到目录动作，请确认处置和回滚方式。", w.event))
		default:
			step.Params = bind(m.Action, m.Params)
			if undo.Action == m.Action {
				undo.Params = maps.Clone(step.Params)
				if m.Rollback.SwapVersions {
					undo.Params["from_version"], undo.Params["to_version"] = undo.Params["to_version"], undo.Params["from_version"]
				}
			} else if undo.Action != "" {
				if n := slices.IndexFunc(entry.Actions, func(a ActionMapping) bool { return a.Action == undo.Action }); n >= 0 {
					args := maps.Clone(entry.Actions[n].Params)
					for name := range args {
						if arg, ok := m.Params[name]; ok {
							args[name] = arg
						}
					}
					undo.Params = bind(undo.Action, args)
				}
			}
		}
		undo.ForStep = appendStep(step)
		writeStepIDs = append(writeStepIDs, undo.ForStep)
		depends = []string{undo.ForStep}
		rank := slices.Index(handling.RollbackOrder, cmp.Or(undo.Action, step.Action))
		if rank < 0 {
			rank = len(handling.RollbackOrder)
		}
		rollbackRank[undo.ForStep] = rank
		plan.Rollback = append(plan.Rollback, undo)
	}
	addCheck(PhaseVerify, "验证变更结果", verify, depends)
	slices.Reverse(plan.Rollback)
	slices.SortStableFunc(plan.Rollback, func(a, b RollbackStep) int { return cmp.Compare(rollbackRank[a.ForStep], rollbackRank[b.ForStep]) })
	// Every role runs the same steps in role order: the hosts of a later role start only after the
	// earlier role passed its checks. The recorded steps are written once for the first role and
	// repeated here, with their own ids, dependencies and rollback entries.
	first, firstRollback := slices.Clone(plan.Steps), slices.Clone(plan.Rollback)
	for _, role := range plan.Roles[1:] {
		ids := make(map[string]string, len(first))
		for i, step := range first {
			ids[step.ID] = fmt.Sprintf("s%d", len(plan.Steps)+i+1)
		}
		for _, step := range first {
			step.ID, step.Role = ids[step.ID], role.Name
			step.Params, step.Probes, step.Evidence = maps.Clone(step.Params), slices.Clone(step.Probes), slices.Clone(step.Evidence)
			depends := make([]string, 0, len(step.DependsOn))
			for _, id := range step.DependsOn {
				depends = append(depends, ids[id])
			}
			step.DependsOn = depends
			plan.Steps = append(plan.Steps, step)
		}
		for _, undo := range firstRollback {
			undo.ForStep, undo.Params = ids[undo.ForStep], maps.Clone(undo.Params)
			plan.Rollback = append(plan.Rollback, undo)
		}
	}
	for _, name := range slices.Sorted(maps.Keys(declared)) {
		plan.Params = append(plan.Params, declared[name])
	}
	return plan
}

func observedArgs(step CandidateStep) []string {
	segments, _, _, _, _ := commandWords(step.Command)
	if len(segments) > 0 {
		words := unwrap(segments[0], builtin().Common.Wrappers)
		if len(words) > 0 && path.Base(words[0]) == step.Program {
			return words[1:]
		}
	}
	return nil
}

func serviceOperand(step CandidateStep, args []string) string {
	i := slices.Index(args, step.Subcommand)
	switch {
	case step.Program == "systemctl" && i >= 0:
		for _, arg := range args[i+1:] {
			if !strings.HasPrefix(arg, "-") {
				return arg
			}
		}
	case step.Program == "service" && i == 1:
		return args[0]
	}
	return ""
}

func observesProbe(step CandidateStep, args []string, probe Probe, entry Entry) bool {
	switch probe.Kind {
	case ProbeBinary:
		return step.Program == path.Base(probe.Path) && args != nil && slices.Equal(args, probe.Args)
	case ProbePackage:
		return step.Evidence == EvidenceVersion && slices.Contains([]string{"rpm", "dpkg", "dpkg-query"}, step.Program) &&
			slices.ContainsFunc(args, func(arg string) bool { return slices.Contains(entry.Packages, arg) })
	case ProbeUnitActive:
		return slices.Contains([]string{"status", "is-active"}, step.Subcommand) && allowedUnit(serviceOperand(step, args), entry)
	}
	return false
}

// PlanText is the prose the model writes for a built plan. Nothing in it can change what runs.
type PlanText struct {
	Name          string   `json:"name"`
	Title         string   `json:"title"`
	Description   string   `json:"description"`
	Summary       string   `json:"summary"`
	Risks         []string `json:"risks"`
	Manual        []string `json:"manual"`
	OpenQuestions []string `json:"open_questions"`
	// StepTitles maps a built step id to a clearer title; unknown ids are ignored.
	StepTitles map[string]string `json:"step_titles"`
}

// ApplyText copies the model's prose onto the built plan: non-empty fields replace the defaults,
// an invalid Name keeps the default, lists are appended after the plan's own items.
func ApplyText(plan Plan, text PlanText) Plan {
	if name := strings.TrimSpace(text.Name); validSkillName(name) {
		plan.Name = name
	}
	plan.Title = cmp.Or(clipPlanText(text.Title, 80), plan.Title)
	plan.Description = cmp.Or(clipPlanText(text.Description, 1024), plan.Description)
	plan.Summary = cmp.Or(clipPlanText(text.Summary, 4000), plan.Summary)
	appendText := func(base, added []string) []string {
		if len(added) > 0 {
			base = slices.Clone(base)
		}
		for _, s := range added {
			if len(base) >= 20 {
				break
			}
			if s = clipPlanText(s, 500); s != "" {
				base = append(base, s)
			}
		}
		return base
	}
	plan.Risks = appendText(plan.Risks, text.Risks)
	plan.Manual = appendText(plan.Manual, text.Manual)
	plan.OpenQuestions = appendText(plan.OpenQuestions, text.OpenQuestions)
	if len(text.StepTitles) > 0 {
		plan.Steps = slices.Clone(plan.Steps)
		for i, s := range plan.Steps {
			plan.Steps[i].Title = cmp.Or(clipPlanText(text.StepTitles[s.ID], 200), s.Title)
		}
	}
	return plan
}

func clipPlanText(s string, maxRunes int) string {
	s = strings.TrimSpace(strings.ReplaceAll(s, "\x00", ""))
	runes := []rune(s)
	return string(runes[:min(maxRunes, len(runes))])
}

// defaultPackage is the package named like the component, else the first one listed.
func defaultPackage(entry Entry) string {
	if slices.Contains(entry.Packages, entry.Name) {
		return entry.Name
	}
	if len(entry.Packages) > 0 {
		return entry.Packages[0]
	}
	return ""
}
