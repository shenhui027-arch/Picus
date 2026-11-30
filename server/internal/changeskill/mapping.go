package changeskill

import (
	"bytes"
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"reflect"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"picus/internal/actioncatalog"
	"picus/internal/changes"
)

// ValidateInput is what ValidatePlan checks a plan against.
type ValidateInput struct {
	Plan  Plan
	Entry Entry // the component's merged catalog entry
	// Evidence is the draft's evidence map: step evidence ids must be events in it.
	Evidence DenoiseResult
	// Source is the change the draft came from: its outcome and expected versions.
	SourceOutcome string
	FromVersion   string
	ToVersion     string
}

// Validation is the result of ValidatePlan.
type Validation struct {
	// Plan is the input with every PlanStep.Executable set.
	Plan     Plan
	Findings []Finding
	// Executable: no finding of LevelError. Only then can a published revision be run (PR 3).
	Executable bool
}

// scriptKeys are field and parameter names that would carry a script or a command line. A plan
// has no such field; one appearing anywhere is RuleScript.
var scriptKeys = []string{"exec", "script", "scripts", "command", "commands", "shell", "args", "argv", "interpreter", "run", "cmd"}

// lookupAction is the action catalog; a variable so a test can register a fake future action.
var lookupAction = actioncatalog.Lookup

// stepsFor validates literal action parameters exactly as the Edge will (actioncatalog.Steps).
var stepsFor = actioncatalog.Steps

var (
	skillNamePattern = regexp.MustCompile(`^[a-z0-9]+(-[a-z0-9]+)*$`)
	versionPattern   = regexp.MustCompile(`^[0-9][0-9A-Za-z.+~:-]{0,63}$`)
	paramNamePattern = regexp.MustCompile(`^[a-z][a-z0-9_]{0,31}$`)
	stepIDPattern    = regexp.MustCompile(`^s[0-9]{1,3}$`)
	paramRefPattern  = regexp.MustCompile(`^\{\{([a-z][a-z0-9_]{0,31})\}\}$`)
)

func validSkillName(name string) bool { return len(name) <= 64 && skillNamePattern.MatchString(name) }

func ValidatePlan(in ValidateInput) Validation {
	p := in.Plan
	p.Steps, p.Rollback, p.Params = slices.Clone(p.Steps), slices.Clone(p.Rollback), slices.Clone(p.Params)
	p.ConfigEdits = maps.Clone(p.ConfigEdits)
	out := Validation{Plan: p, Executable: true, Findings: []Finding{}}
	add := func(level, rule, step, field, message string) {
		out.Findings = append(out.Findings, Finding{Rule: rule, Level: level, Step: step, Field: field, Message: message})
		if level == LevelError {
			out.Executable = false
		}
	}
	fail := func(rule, step, field, message string) { add(LevelError, rule, step, field, message) }
	if !validSkillName(p.Name) {
		fail(RuleSchema, "", "name", "技能名称无效")
	}
	if strings.TrimSpace(p.Description) == "" || utf8.RuneCountInString(p.Description) > 1024 {
		fail(RuleSchema, "", "description", "技能描述须为 1 到 1024 个字符")
	}
	if p.Component != in.Entry.Name {
		fail(RuleSchema, "", "component", "计划组件与目录条目不一致")
	}
	template := slices.IndexFunc(in.Entry.Plans, func(t HandlingPlan) bool { return t.Kind == p.Kind })
	if template < 0 {
		fail(RuleSchema, "", "kind", "处置计划类型未登记")
	}

	switchesVersion := p.SwitchesVersion()
	hasPair := !switchesVersion && in.FromVersion == "" && in.ToVersion == ""
	for _, pair := range p.VersionPairs {
		if !switchesVersion {
			pair.From, pair.To = cmp.Or(pair.From, pair.To), cmp.Or(pair.To, pair.From)
		}
		if !versionPattern.MatchString(pair.From) || !versionPattern.MatchString(pair.To) {
			fail(RuleVersionPair, "", "version_pairs", "版本号格式无效")
		}
		if (in.FromVersion == "" || pair.From == in.FromVersion) && (in.ToVersion == "" || pair.To == in.ToVersion) {
			hasPair = true
		}
	}
	if !hasPair {
		fail(RuleVersionPair, "", "version_pairs", "须包含来源变更的版本对")
	}
	roles, orders := map[string]bool{}, map[int]bool{}
	for _, role := range p.Roles {
		valid := roleNamePattern.MatchString(role.Name) && !roles[role.Name] && !orders[role.Order] &&
			role.Order >= 1 && role.Order <= 8 && role.MinNodes >= 0 && role.MinNodes <= 64
		if template >= 0 {
			valid = valid && slices.ContainsFunc(in.Entry.Plans[template].Roles, func(r PlanRole) bool {
				return r.Name == role.Name && role.MinNodes >= r.MinNodes
			})
		}
		if !valid {
			fail(RuleRoleUnknown, "", "roles", "角色、最少节点数或顺序无效")
		}
		roles[role.Name], orders[role.Order] = true, true
	}
	if len(roles) == 0 || template >= 0 && slices.ContainsFunc(in.Entry.Plans[template].Roles, func(r PlanRole) bool { return !roles[r.Name] }) {
		fail(RuleRoleUnknown, "", "roles", "缺少处置计划要求的角色")
	}

	params := map[string]PlanParam{}
	for i, param := range p.Params {
		field := "params." + param.Name
		if _, exists := params[param.Name]; exists || !paramNamePattern.MatchString(param.Name) {
			fail(RuleSchema, "", field, "参数名无效或重复")
		}
		if shellParam := slices.Contains(scriptKeys, strings.ToLower(param.Name)); shellParam || shellMeta(param.Default) || slices.ContainsFunc(param.Values, shellMeta) {
			fail(RuleScript, "", field, "参数不能携带脚本或命令")
			param.Values = slices.DeleteFunc(slices.Clone(param.Values), shellMeta)
			if shellMeta(param.Default) {
				param.Default = ""
			}
			if shellParam {
				param.Name = ""
			}
			p.Params[i] = param
		}
		if param.Name != "" {
			if !validPlanParam(param, p.VersionPairs, in.Entry) {
				fail(RuleParamOutOfRange, "", field, "参数声明超出允许范围")
			}
			params[param.Name] = param
		}
	}
	p.Params = slices.DeleteFunc(p.Params, func(param PlanParam) bool { return param.Name == "" })
	if in.SourceOutcome != changes.OutcomeSuccess {
		fail(RuleSourceNotSuccess, "", "source_outcome", "来源变更未标记为成功")
	}
	for _, gap := range in.Evidence.Gaps {
		add(LevelWarning, RuleGap, "", "evidence", "采集有缺口："+gap.Gap)
	}

	evidence := map[int64]bool{}
	for _, s := range in.Evidence.Steps {
		evidence[s.Ref.EventID] = true
		for _, r := range s.Repeats {
			evidence[r.EventID] = true
		}
	}
	for _, f := range in.Evidence.Folded {
		evidence[f.Ref.EventID] = true
	}
	for _, s := range in.Evidence.Side {
		evidence[s.Ref.EventID] = true
	}

	stepOrder, lastPhase := map[string]int{}, map[string]int{}
	rollbacks := map[string]int{}
	for i, r := range p.Rollback {
		rollbacks[r.ForStep]++
		before := len(out.Findings)
		if !validRollback(r.Action, r.Manual, r.None) {
			fail(RuleSchema, r.ForStep, "rollback", "回滚须指定一个动作、人工说明或无需回滚的原因")
		}
		if r.None != "" && len(r.Params) != 0 {
			fail(RuleSchema, r.ForStep, "rollback", "无需回滚的步骤不能带回滚参数")
		}
		checkActionInput(&r.Action, &r.Params, func(rule, field, message string) {
			fail(rule, r.ForStep, field, message)
		}, params, in.Entry)
		if len(out.Findings) > before {
			rollbacks[r.ForStep] = -len(p.Rollback)
		}
		p.Rollback[i] = r
	}

	changesByID := map[string]bool{}
	if len(p.Steps) == 0 {
		fail(RuleSchema, "", "steps", "计划至少需要一个步骤")
	}
	for i := range p.Steps {
		s := &p.Steps[i]
		before := len(out.Findings)
		stepFail := func(rule, field, message string) { fail(rule, s.ID, field, message) }
		if !stepIDPattern.MatchString(s.ID) || stepOrder[s.ID] != 0 {
			stepFail(RuleSchema, "id", "步骤 ID 无效或重复")
		}
		for _, dep := range s.DependsOn {
			if stepOrder[dep] == 0 || dep == s.ID {
				stepFail(RuleSchema, "depends_on", "依赖必须引用前面的步骤")
			}
		}
		stepOrder[s.ID] = i + 1
		phase := slices.Index([]string{PhasePrecheck, PhaseVersionCheck, PhaseChange, PhaseVerify}, s.Phase)
		if phase < 0 || phase < lastPhase[s.Role] {
			stepFail(RuleSchema, "phase", "步骤阶段无效或未按角色排序")
		}
		lastPhase[s.Role] = phase
		if !roles[s.Role] {
			stepFail(RuleRoleUnknown, "role", "步骤角色未声明")
		}
		for _, id := range s.Evidence {
			if !evidence[id] {
				stepFail(RuleEvidenceUnknown, "evidence", "证据事件不在本次去噪结果中")
			}
		}
		hasAction := s.Action != ""
		edit, hasEdit := p.ConfigEdits[s.ID]
		if s.Action == "config.apply" && s.Phase == PhaseChange {
			if !hasEdit {
				stepFail(RuleParamUnknown, "config_edits", "配置变更须填写已审核的文件、格式和字段")
			} else {
				fields, err := actioncatalog.CanonicalFields(edit.Fields)
				if err != nil {
					stepFail(RuleParamOutOfRange, "config_edits.fields", "配置字段或值无效")
					delete(p.ConfigEdits, s.ID)
				} else {
					values, _ := actioncatalog.ParseFields(fields)
					for name := range values {
						if actioncatalog.DeniedConfigField(edit.Format, name) {
							stepFail(RuleParamOutOfRange, "config_edits.fields", "配置格式或字段超出允许范围")
							break
						}
					}
					edit.Fields = fields
					p.ConfigEdits[s.ID] = edit
					s.Params = maps.Clone(s.Params)
					if s.Params == nil {
						s.Params = map[string]string{}
					}
					s.Params["file"], s.Params["format"], s.Params["fields"] = edit.File, edit.Format, edit.Fields
				}
			}
		} else if hasEdit {
			stepFail(RuleParamUnknown, "config_edits", "配置编辑只适用于配置变更步骤")
		}
		checkActionInput(&s.Action, &s.Params, stepFail, params, in.Entry)
		if s.Phase == PhaseChange {
			changesByID[s.ID] = true
			manual := strings.TrimSpace(s.Manual) != ""
			if hasAction == manual || len(s.Probes) != 0 || !hasAction && len(s.Params) != 0 {
				stepFail(RuleSchema, "action", "变更步骤须指定一个动作或人工说明")
			} else if manual {
				add(LevelWarning, RuleManualStep, s.ID, "manual", "该步骤需要人工处置")
			}
			if len(s.Evidence) == 0 {
				stepFail(RuleEvidenceMissing, "evidence", "变更步骤缺少证据")
			}
			if hasAction && rollbacks[s.ID] != 1 {
				stepFail(RuleRollbackMissing, "rollback", "变更动作须有且仅有一项有效回滚")
			}
		} else {
			if hasAction || s.Manual != "" || len(s.Params) != 0 {
				stepFail(RuleSchema, "action", "检查步骤只允许只读探测")
			}
			if len(s.Probes) == 0 {
				stepFail(RuleProbeUnknown, "probes", "检查步骤须指定探测")
			}
			for _, id := range s.Probes {
				isProbe := func(p Probe) bool { return p.ID == id }
				if !slices.ContainsFunc(in.Entry.Versions, isProbe) &&
					(s.Phase == PhaseVersionCheck || !slices.ContainsFunc(in.Entry.Checks, isProbe)) {
					stepFail(RuleProbeUnknown, "probes", "探测未登记或不适用于该阶段")
				}
			}
		}
		s.Executable = len(out.Findings) == before
		if s.Phase == PhaseChange && !s.Executable {
			out.Executable = false
		}
	}
	for _, r := range p.Rollback {
		if !changesByID[r.ForStep] {
			fail(RuleSchema, r.ForStep, "rollback.for_step", "回滚须引用变更步骤")
		}
	}
	for _, id := range slices.Sorted(maps.Keys(p.ConfigEdits)) {
		if stepOrder[id] == 0 {
			fail(RuleSchema, id, "config_edits", "配置编辑必须引用计划中的步骤")
		}
	}
	slices.SortStableFunc(out.Findings, func(a, b Finding) int {
		if n := cmp.Compare(stepOrder[a.Step], stepOrder[b.Step]); n != 0 {
			return n
		}
		return cmp.Compare(a.Rule, b.Rule)
	})
	out.Plan = p
	return out
}

func allowedUnit(raw string, entry Entry) bool {
	unit, ok := actioncatalog.NormalizeUnit(raw)
	return ok && slices.ContainsFunc(entry.Units, func(pattern string) bool {
		prefix, wildcard := strings.CutSuffix(pattern, "*")
		return unit == pattern || wildcard && strings.HasPrefix(unit, prefix)
	})
}

func validPlanParam(p PlanParam, pairs []VersionPair, entry Entry) bool {
	if p.Kind == ParamInt {
		if p.Min == nil || p.Max == nil || *p.Min > *p.Max {
			return false
		}
		if p.Default != "" {
			n, err := strconv.Atoi(p.Default)
			return err == nil && strconv.Itoa(n) == p.Default && n >= *p.Min && n <= *p.Max
		}
		return true
	}
	if len(p.Values) == 0 || p.Default != "" && !slices.Contains(p.Values, p.Default) {
		return false
	}
	for _, value := range p.Values {
		var valid bool
		switch p.Kind {
		case ParamUnit:
			valid = allowedUnit(value, entry)
		case ParamPackage:
			valid = slices.Contains(entry.Packages, value)
		case ParamVersion:
			valid = slices.ContainsFunc(pairs, func(pair VersionPair) bool { return pair.From == value || pair.To == value })
		case ParamPathKey:
			valid = slices.Contains(entry.InstallRoots, value) ||
				slices.ContainsFunc(entry.ConfigRoots, func(r ConfigRoot) bool { return r.Key == value })
		case ParamEnum:
			valid = value != ""
		}
		if !valid {
			return false
		}
	}
	return true
}

func checkActionInput(action *string, values *map[string]string, fail func(string, string, string), params map[string]PlanParam, entry Entry) {
	safe := maps.Clone(*values)
	invalid := shellMeta(*action)
	if invalid {
		fail(RuleScript, "action", "动作不能携带脚本或命令")
		*action = ""
	} else if *action != "" && !actionIDPattern.MatchString(*action) {
		fail(RuleActionUnregistered, "action", "动作 ID 格式无效")
		*action = ""
		invalid = true
	}
	for _, key := range slices.Sorted(maps.Keys(safe)) {
		if slices.Contains(scriptKeys, strings.ToLower(key)) || shellMeta(key) || shellMeta(safe[key]) {
			fail(RuleScript, "params."+key, "参数不能携带脚本或命令")
			delete(safe, key)
			invalid = true
		}
	}
	*values = safe
	if invalid || *action == "" {
		return
	}
	a, ok := lookupAction(*action)
	if !ok {
		fail(RuleActionUnregistered, "action", "动作未登记")
		return
	}
	if !slices.ContainsFunc(entry.Actions, func(mapping ActionMapping) bool { return mapping.Action == *action }) {
		fail(RuleActionNotMapped, "action", "动作不属于该组件")
		return
	}
	for _, key := range slices.Sorted(maps.Keys(safe)) {
		if !slices.ContainsFunc(a.Params, func(p actioncatalog.Param) bool { return p.Name == key }) {
			fail(RuleParamUnknown, "params."+key, "动作没有此参数")
			invalid = true
		}
	}
	sample := maps.Clone(safe)
	if sample == nil {
		sample = map[string]string{}
	}
	enums := map[string][]string{}
	for _, spec := range a.Params {
		field := "params." + spec.Name
		value := safe[spec.Name]
		if spec.Runtime && value != "" {
			fail(RuleParamUnknown, field, "运行时参数由技能运行绑定，计划不能填写")
			invalid = true
			continue
		}
		if value == "" {
			if spec.Required {
				fail(RuleParamUnknown, field, "缺少动作必填参数")
				invalid = true
			}
			continue
		}
		match := paramRefPattern.FindStringSubmatch(value)
		if match == nil {
			if spec.Kind == actioncatalog.KindUnit && !allowedUnit(value, entry) ||
				spec.Kind == ParamPackage && !slices.Contains(entry.Packages, value) {
				fail(RuleParamOutOfRange, field, "字面参数超出组件允许范围")
			}
			continue
		}
		param, ok := params[match[1]]
		if !ok {
			fail(RuleParamUnknown, field, "引用的参数未声明")
			invalid = true
			continue
		}
		kind := spec.Kind
		if kind == actioncatalog.KindPath {
			kind = ParamPathKey
		}
		switch {
		case param.Kind != kind:
			invalid = true
			fail(RuleParamOutOfRange, field, "参数类型与动作不匹配")
		case kind == ParamInt && (param.Min == nil || param.Max == nil || *param.Min < spec.Min || *param.Max > spec.Max || *param.Min > *param.Max):
			invalid = true
			fail(RuleParamOutOfRange, field, "整数范围超出动作限制")
		case kind == ParamInt:
			sample[spec.Name] = strconv.Itoa(*param.Min)
		case kind == ParamPathKey:
			// Edge resolves the reviewed key on the target. Use a syntactically valid path
			// to let Steps validate any other literal parameters of the same action.
			sample[spec.Name] = "/change-skill-validation"
		case len(param.Values) == 0:
			invalid = true
			fail(RuleParamOutOfRange, field, "引用的参数必须限制取值")
		default:
			sample[spec.Name], enums[spec.Name] = param.Values[0], param.Values[1:]
		}
	}
	if invalid {
		return
	}
	check := func() {
		_, err := stepsFor(*action, sample)
		if err != nil {
			var param *actioncatalog.ParamError
			field := "params"
			if errors.As(err, &param) {
				field += "." + param.Param
			}
			fail(RuleParamOutOfRange, field, "参数未通过 Edge 动作校验")
		}
	}
	check()
	for _, name := range slices.Sorted(maps.Keys(enums)) {
		first := sample[name]
		for _, value := range enums[name] {
			sample[name] = value
			check()
		}
		sample[name] = first
	}
}

// DecodePlan reports fields outside Plan and drops them from the decoded value.
func DecodePlan(data []byte) (Plan, []Finding) {
	schemaError := func(message string) (Plan, []Finding) {
		return Plan{}, []Finding{{Rule: RuleSchema, Level: LevelError, Field: "$", Message: message}}
	}
	if len(data) > 256<<10 {
		return schemaError("计划超过 256 KiB")
	}
	var raw map[string]any
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.UseNumber()
	if !json.Valid(data) || decoder.Decode(&raw) != nil || raw == nil {
		return schemaError("计划须为 JSON 对象")
	}
	var findings []Finding
	walkPlanJSON(raw, reflect.TypeFor[Plan](), "", "", &findings)
	var plan Plan
	data, _ = json.Marshal(raw)
	if err := json.Unmarshal(data, &plan); err != nil {
		_, fatal := schemaError("计划字段的数据类型无效")
		return Plan{}, append(findings, fatal...)
	}
	return plan, findings
}

func walkPlanJSON(value any, shape reflect.Type, field, step string, findings *[]Finding) {
	switch node := value.(type) {
	case map[string]any:
		if shape == reflect.TypeFor[PlanStep]() {
			step, _ = node["id"].(string)
		}
		if shape == reflect.TypeFor[RollbackStep]() {
			step, _ = node["for_step"].(string)
		}
		for _, key := range slices.Sorted(maps.Keys(node)) {
			next := key
			if field != "" {
				next = field + "." + key
			}
			var child reflect.Type
			switch {
			case shape != nil && shape.Kind() == reflect.Map:
				child = shape.Elem()
			case shape != nil && shape.Kind() == reflect.Struct:
				for i := range shape.NumField() {
					member := shape.Field(i)
					name, _, _ := strings.Cut(member.Tag.Get("json"), ",")
					if key == name {
						child = member.Type
						break
					}
				}
			}
			walkPlanJSON(node[key], child, next, step, findings)
			switch {
			case slices.Contains(scriptKeys, strings.ToLower(key)):
				*findings = append(*findings, Finding{Rule: RuleScript, Level: LevelError, Step: step, Field: next, Message: "计划不能携带脚本或命令"})
				delete(node, key)
			case child == nil && shape != nil && shape.Kind() == reflect.Struct:
				*findings = append(*findings, Finding{Rule: RuleSchema, Level: LevelError, Step: step, Field: next, Message: "计划包含未定义的字段"})
				delete(node, key)
			}
		}
	case []any:
		var elem reflect.Type
		if shape != nil && shape.Kind() == reflect.Slice {
			elem = shape.Elem()
		}
		for i, child := range node {
			walkPlanJSON(child, elem, fmt.Sprintf("%s[%d]", field, i), step, findings)
		}
	}
}
