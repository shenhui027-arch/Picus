package changeskill

import (
	"picus/internal/actioncatalog"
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

// ValidatePlan checks a plan deterministically. It never fails: problems are findings, and a plan
// with any error finding is saved as a draft that is not executable. Pure: no database, no model.
//
// Plan level:
//   - RuleSchema: Name matches the skill name pattern (<= 64), Description 1..1024 runes, Component
//     equals Entry.Name, Kind is one of the entry's HandlingPlan kinds, step ids unique ("s<n>"),
//     every DependsOn names an earlier step, phases in order precheck -> version_check -> change ->
//     verify per role.
//   - RuleVersionPair: at least one pair; each From/To matches ^[0-9][0-9A-Za-z.+~:-]{0,63}$; when
//     the source change has FromVersion/ToVersion, one pair equals them.
//   - RuleRoleUnknown: every step's Role is in Roles; Roles match the HandlingPlan's role names
//     and MinNodes >= the plan's; role orders unique.
//   - Params: names ^[a-z][a-z0-9_]{0,31}$, unique; Kind is a Param* constant. unit -> Values all
//     match Entry.Units patterns and are actioncatalog.NormalizeUnit-valid; package -> Values within
//     Entry.Packages; version -> Values within the version pairs; path_key -> Values within the
//     ConfigRoots/InstallRoots keys; int -> Min <= Max. Out of bounds -> RuleParamOutOfRange.
//   - RuleSourceNotSuccess (error) when SourceOutcome != success; RuleGap (warning) per gap.
//
// Steps:
//   - RuleScript (error, step not executable): an Action id or a Params value containing shell
//     metacharacters (; | & $ < > backtick, newline), or a Params key in scriptKeys. Manual text is
//     shown to a person only and never run, so it is not checked for metacharacters. Unknown JSON
//     fields were already reported by DecodePlan.
//   - Change step: exactly one of Action or Manual (both or neither: RuleSchema). Manual ->
//     RuleManualStep warning and the step is not executable; the plan then has no error from it but
//     is not executable either (Validation.Executable below).
//   - Action: lookupAction(id) false -> RuleActionUnregistered (error). Not the Action of any of the
//     entry's ActionMappings -> RuleActionNotMapped (error). Each Params key must be a Param of the
//     action (RuleParamUnknown) and every required action param present. A value "{{name}}" must
//     name a declared PlanParam whose Kind fits the action param Kind (KindUnit <- unit, KindPath <-
//     path_key, KindInt <- int with [Min,Max] inside the action's [Min,Max]; an action kind not
//     listed here fits a plan param of the same kind name, so PR 3's "package" and "version"
//     kinds need no change here) else RuleParamOutOfRange; a literal value goes through stepsFor(id, params) and a *ParamError is
//     RuleParamOutOfRange with Field "params.<name>". Each declared enum value is tried through
//     stepsFor too.
//   - Check steps (precheck, version_check, verify) name Probes of Entry.Versions or Entry.Checks
//     only (RuleProbeUnknown); version_check steps only Versions probes.
//   - RuleEvidenceMissing: a change step with no Evidence; RuleEvidenceUnknown: an id that is not an
//     event of the evidence map (any of Steps, Repeats, Folded, Side).
//   - RuleRollbackMissing: every change step with an Action has a RollbackStep (an Action that
//     passes the same checks, or Manual text).
//
// Executable is set per step (change step: registered, mapped, all params valid, has rollback;
// check step: probes valid) and for the plan: no LevelError finding and every change step
// executable.
func ValidatePlan(in ValidateInput) Validation {
	// TODO(codex): implement as documented above. Findings sorted by step order, then rule.
	return Validation{}
}

// DecodePlan reads a plan from JSON strictly: unknown fields are findings, not silently dropped.
// A field named in scriptKeys anywhere is RuleScript; any other unknown field RuleSchema. Returns the decoded plan
// (unknown fields dropped) and the findings.
func DecodePlan(data []byte) (Plan, []Finding) {
	// TODO(codex): json.Decoder with DisallowUnknownFields cannot name every field, so decode into
	// map[string]any first, walk it against the Plan shape (top level, roles[], params[],
	// version_pairs[], steps[], rollback[]), collect findings, then json.Unmarshal into Plan.
	// A body over 256 KiB is a RuleSchema error.
	return Plan{}, nil
}
