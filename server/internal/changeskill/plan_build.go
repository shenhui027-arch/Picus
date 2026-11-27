package changeskill

// BuildPlan derives the executable part of a skill plan from the denoised evidence and the
// component's catalog entry, without the model. Everything the validator checks — roles, typed
// parameters with bounded values, the step for each mapped write with its action and params, the
// prechecks and verifications, phase order and one rollback per change step — comes from the
// catalog (Entry.Actions, Entry.Plans) and the recorded steps, so a successful change always
// yields a plan ValidatePlan accepts (apart from what only a reviewer may supply, such as the
// fields of a config.apply step). The model only writes the prose (PlanText).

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

// BuildPlan returns the plan skeleton. The text fields (Name, Title, Description, Summary, Risks,
// Manual, OpenQuestions) hold plain defaults derived from the catalog and the change, so the
// draft is complete even when the model call fails.
func BuildPlan(in BuildPlanInput) Plan {
	// TODO(codex): implement per the brief (docs in the task): roles from the handling plan with
	// SourceDevices from the evidence; params (unit/package/version/path_key) declared from the
	// mapped actions' Arg sources, Values bounded by Entry and the version pair, never runtime
	// parameters such as artifact; per role in plan order: precheck steps (handling plan
	// prechecks + the mappings' prechecks, deduplicated, probes only), a version_check step, one
	// change step per mapped write in timeline order (Action + Params from the mapping, Evidence =
	// the event id), verify steps; Rollback in RollbackOrder from each mapping's Rollback
	// (swap_versions for package switches, manual text otherwise); unmapped writes become manual
	// steps with a warning-level open question.
	return Plan{}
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
	// TODO(codex): implement; clip lengths to the limits in planSchema.
	return plan
}
