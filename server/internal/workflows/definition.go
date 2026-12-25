// Package workflows runs fixed procedures: a trigger (by hand, an incident, a schedule) and a
// directed acyclic graph of steps. A step reads through the agent's read-only tools, branches on a
// condition, asks the agent for an analysis (a candidate, never a conclusion), sends a notification,
// waits, or files an action request and waits for the people who approve it. There is no script
// step, no free HTTP request and no loop; a workflow cannot change a managed host except through
// the approval gate of package actions. This engine supports a single process only: concurrency
// slots, run cancellation functions and drivers live in memory.
package workflows

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"picus/internal/actioncatalog"
	"picus/internal/actions"
	"picus/internal/pages"
)

// Trigger types.
const (
	TriggerManual   = "manual"
	TriggerIncident = "incident"
	TriggerSchedule = "schedule"
)

// Step types.
const (
	StepQuery     = "query"     // one read-only tool of agenttools.Builtin
	StepPage      = "page"      // publish a dashboard from upstream query results
	StepCondition = "condition" // compares two values; its outgoing edges carry branch "true" or "false"
	StepAI        = "ai"        // one agent run; the output is a candidate
	StepNotify    = "notify"    // a message to a notify channel
	StepPropose   = "propose"   // files an action request and waits for its outcome
	StepWait      = "wait"      // sleeps
)

// TriggerNode is the id edges use for the trigger; no step may take it.
const TriggerNode = "trigger"

// Limits of a definition.
const (
	maxSteps           = 40
	maxDefinitionBytes = 256 << 10
	maxDefinitionDepth = 32
	minInterval        = 5         // minutes
	maxInterval        = 30 * 1440 // minutes; a monthly report runs every 30 days (same limit as inspection tasks)
	maxWaitSeconds     = 24 * 3600 // a wait step, and the longest any step may take
	defaultConcurrent  = 1
	maxConcurrent      = 5
	defaultDedupe      = 10 // minutes
	maxDedupe          = 1440
	maxInputs          = 10
	maxRetryAttempts   = 3
	maxRetryBackoff    = 60
	maxNotes           = 50
	maxNoteTitleRunes  = 120
	maxNoteTextRunes   = 2000
)

// OnError policies for a step.
const (
	OnErrorFail     = "fail"
	OnErrorContinue = "continue"
)

// JoinMode policies for a step with multiple incoming edges.
const (
	JoinModeAll = "all"
	JoinModeAny = "any"
)

// RetryPolicy configures bounded automatic retries for a non-propose, non-wait step.
type RetryPolicy struct {
	MaxAttempts    int `json:"max_attempts"`              // 1..3
	BackoffSeconds int `json:"backoff_seconds,omitempty"` // 1..60
}

// CanvasNote is a visual annotation placed on the workflow canvas.
// Notes do not affect execution and changing them does not bump workflow version.
type CanvasNote struct {
	ID     string  `json:"id"`
	Title  string  `json:"title,omitempty"`
	Text   string  `json:"text,omitempty"`
	X      float64 `json:"x"`
	Y      float64 `json:"y"`
	Width  float64 `json:"width"`
	Height float64 `json:"height"`
	Color  string  `json:"color,omitempty"`
}

// Position is where a node sits on the canvas. The server only stores it.
type Position struct {
	X float64 `json:"x"`
	Y float64 `json:"y"`
}

// Trigger says what starts a run. Only the fields of its Type are read.
type Trigger struct {
	Type string `json:"type"`
	// manual: the names of the values asked for when someone runs it; referenced as trigger.inputs.<name>.
	// Each matches inputNamePattern.
	Inputs []string `json:"inputs,omitempty"`
	// incident: which changes start a run ("created", "reopened", "resolved"; at least one), and the
	// filters: an empty list matches everything.
	Events     []string `json:"events,omitempty"`
	Severities []string `json:"severities,omitempty"` // "P1".."P4"
	Services   []string `json:"services,omitempty"`
	// schedule: either every IntervalMinutes (5..43200) or a standard 5-field Cron expression
	// evaluated in Timezone (defaults to site timezone or UTC).
	IntervalMinutes int      `json:"interval_minutes,omitempty"`
	Cron            string   `json:"cron,omitempty"`
	Timezone        string   `json:"timezone,omitempty"`
	Position        Position `json:"position"`
}

// Step is one node. Config holds the fields of its type (QueryConfig, ...); string values in it
// may hold references (see template.go).
type Step struct {
	ID   string `json:"id"` // matches stepIDPattern, unique, not "trigger"
	Type string `json:"type"`
	Name string `json:"name"`
	// TimeoutSeconds is how long the step may take; 0 means the default of its type (stepDefaults).
	TimeoutSeconds int             `json:"timeout_seconds,omitempty"`
	Retry          *RetryPolicy    `json:"retry,omitempty"`
	OnError        string          `json:"on_error,omitempty"`  // "" | "fail" | "continue"
	JoinMode       string          `json:"join_mode,omitempty"` // "" | "all" | "any"
	Position       Position        `json:"position"`
	Config         json.RawMessage `json:"config"`
}

// Edge says To runs after From. Branch is "true" or "false" when From is a condition, "" otherwise.
type Edge struct {
	From   string `json:"from"`
	To     string `json:"to"`
	Branch string `json:"branch,omitempty"`
}

// Definition is one version of a workflow.
type Definition struct {
	Trigger Trigger      `json:"trigger"`
	Steps   []Step       `json:"steps"`
	Edges   []Edge       `json:"edges"`
	Notes   []CanvasNote `json:"notes,omitempty"`
	// MaxConcurrent caps the runs of this workflow that have not ended; 0 means defaultConcurrent.
	MaxConcurrent int `json:"max_concurrent,omitempty"`
	// DedupeMinutes: an incident change that already started a run of this workflow within this
	// many minutes (or whose run has not ended) does not start another; 0 means defaultDedupe.
	DedupeMinutes int `json:"dedupe_minutes,omitempty"`
}

// QueryConfig calls one read-only tool. Args is the tool's argument object.
type QueryConfig struct {
	Tool string         `json:"tool"`
	Args map[string]any `json:"args"`
}

// Condition operators.
const (
	OpEq          = "eq"
	OpNe          = "ne"
	OpContains    = "contains"
	OpNotContains = "not_contains"
	OpGt          = "gt" // numbers only
	OpLt          = "lt"
	OpEmpty       = "empty" // unary: Left is missing, null, "", 0, false, or an empty list or object
	OpNotEmpty    = "not_empty"
)

// ConditionConfig compares Left with Right. Left is usually a single reference.
type ConditionConfig struct {
	Left  string `json:"left"`
	Op    string `json:"op"`
	Right string `json:"right"`
}

// AIConfig is one agent run. Skill, when set, is the name of a skill whose text is given to the agent.
type AIConfig struct {
	Prompt string        `json:"prompt"`
	Skill  string        `json:"skill,omitempty"`
	Page   *AIPageConfig `json:"page,omitempty"`
}

type AIPageConfig struct {
	TemplateKey string `json:"template_key,omitempty"`
}

type PageConfig struct {
	TemplateKey string                           `json:"template_key"`
	Bindings    map[string]pages.TemplateBinding `json:"bindings"`
}

// NotifyConfig sends Title and Text to one known channel; ChannelID must be positive.
type NotifyConfig struct {
	ChannelID int64  `json:"channel_id"`
	Title     string `json:"title"`
	Text      string `json:"text"`
}

// ProposeConfig files one action of the catalog, or an external MCP write tool call
// (action == "mcp.call"), for approval. For catalog actions, DeviceID is a number or a string
// holding a single reference that resolves to one. For "mcp.call", MCPTool names the enabled
// external MCP write tool and MCPArguments holds its JSON argument object.
type ProposeConfig struct {
	Action       string            `json:"action"`
	DeviceID     json.RawMessage   `json:"device_id,omitempty"`
	Params       map[string]string `json:"params,omitempty"`
	Reason       string            `json:"reason"`
	MCPTool      string            `json:"mcp_tool,omitempty"`
	MCPArguments map[string]any    `json:"mcp_arguments,omitempty"`
}

// WaitConfig sleeps for Seconds (1..maxWaitSeconds).
type WaitConfig struct {
	Seconds int `json:"seconds"`
}

// Issue is one thing wrong with a definition. Step is "" for the trigger and the graph as a whole;
// Field names the config field when there is one. Codes (the console translates them):
//
//	bad_trigger, bad_interval, bad_input_name, no_steps, too_many_steps, bad_id, duplicate_id,
//	unknown_type, bad_config, required, unknown_tool, unknown_action, bad_param, unknown_channel,
//	bad_op, bad_timeout, bad_seconds, bad_edge, branch_required, branch_unexpected, cycle,
//	unreachable, bad_ref, unknown_ref, too_large, too_deep
type Issue struct {
	Step  string `json:"step"`
	Field string `json:"field,omitempty"`
	Code  string `json:"code"`
	Hint  string `json:"hint,omitempty"`
}

// Catalog is what a definition may refer to, as known when it is checked.
type Catalog struct {
	Tools                  map[string]bool // names of the read-only tools
	MCPWriteTools          map[string]bool // names of enabled external MCP write tools
	Channels               map[int64]bool  // existing notify channel ids and their enabled states
	PersonalTemplates      map[string]pages.PageTemplate
	requireEnabledChannels bool
}

// Validate checks a definition and returns everything wrong with it; nil means it can be saved.
//
// Checked: JSON size and depth; the trigger (type, events, severities, interval range, input names); 1..maxSteps steps
// with unique valid ids, known types, a config that decodes strictly into the struct of its type
// with its required fields (query: tool known; condition: left and a known op, right unless the op
// is unary; ai: prompt; notify: title, text, positive known channel, enabled when required; propose: action in
// actioncatalog, every params value non-empty and named by the action (references are allowed, so
// values are not range-checked here), device_id a positive number or a single reference, reason;
// wait: seconds in range); timeout_seconds 0 or 1..maxWaitSeconds (ai at most 900); edges between existing nodes,
// none into the trigger, no duplicates, no self edge; branch "true"/"false" exactly on edges that
// leave a condition; no cycle; every step reachable from the trigger; every reference well formed
// (parseRefs) and, when it names a step, naming one that is an ancestor of the step holding it;
// max_concurrent and dedupe_minutes in range.
func Validate(def Definition, cat Catalog) []Issue {
	var issues []Issue
	add := func(step, field, code string) { issues = append(issues, Issue{Step: step, Field: field, Code: code}) }
	raw, err := json.Marshal(def)
	if err != nil {
		add("", "", "bad_config")
		return issues
	} else if len(raw) > maxDefinitionBytes {
		add("", "", "too_large")
		return issues
	}
	if jsonDepth(raw) > maxDefinitionDepth {
		add("", "", "too_deep")
		return issues
	}
	validateTrigger(def.Trigger, add)
	validateNotes(def.Notes, add)
	if def.MaxConcurrent < 0 || def.MaxConcurrent > maxConcurrent {
		add("", "max_concurrent", "bad_config")
	}
	if def.DedupeMinutes < 0 || def.DedupeMinutes > maxDedupe {
		add("", "dedupe_minutes", "bad_config")
	}
	if len(def.Steps) == 0 {
		add("", "", "no_steps")
	}
	if len(def.Steps) > maxSteps {
		add("", "", "too_many_steps")
	}
	byID := map[string]Step{}
	for _, s := range def.Steps {
		if !stepIDPattern.MatchString(s.ID) || s.ID == TriggerNode {
			add(s.ID, "id", "bad_id")
		}
		if _, exists := byID[s.ID]; exists {
			add(s.ID, "id", "duplicate_id")
		}
		byID[s.ID] = s
		if s.TimeoutSeconds < 0 || s.TimeoutSeconds > maxWaitSeconds || (s.Type == StepAI && s.TimeoutSeconds > 900) {
			add(s.ID, "timeout_seconds", "bad_timeout")
		}
		validateStepPolicies(s, add)
		var cfg any
		switch s.Type {
		case StepQuery:
			cfg = &QueryConfig{}
		case StepPage:
			cfg = &PageConfig{}
		case StepCondition:
			cfg = &ConditionConfig{}
		case StepAI:
			cfg = &AIConfig{}
		case StepNotify:
			cfg = &NotifyConfig{}
		case StepPropose:
			cfg = &ProposeConfig{}
		case StepWait:
			cfg = &WaitConfig{}
		default:
			add(s.ID, "type", "unknown_type")
			continue
		}
		if err := decodeConfig(s.Config, cfg); err != nil {
			add(s.ID, "config", "bad_config")
			continue
		}
		required := func(field, value string) {
			if strings.TrimSpace(value) == "" {
				add(s.ID, field, "required")
			}
		}
		switch c := cfg.(type) {
		case *QueryConfig:
			required("tool", c.Tool)
			if c.Tool != "" && !cat.Tools[c.Tool] {
				add(s.ID, "tool", "unknown_tool")
			}
		case *ConditionConfig:
			required("left", c.Left)
			if !slices.Contains([]string{OpEq, OpNe, OpContains, OpNotContains, OpGt, OpLt, OpEmpty, OpNotEmpty}, c.Op) {
				add(s.ID, "op", "bad_op")
			}
			if c.Op != OpEmpty && c.Op != OpNotEmpty {
				required("right", c.Right)
			}
		case *AIConfig:
			required("prompt", c.Prompt)
		case *NotifyConfig:
			required("title", c.Title)
			required("text", c.Text)
			enabled, exists := cat.Channels[c.ChannelID]
			if c.ChannelID == 0 {
				add(s.ID, "channel_id", "required")
			} else if c.ChannelID < 0 || !exists {
				add(s.ID, "channel_id", "unknown_channel")
			} else if cat.requireEnabledChannels && !enabled {
				add(s.ID, "channel_id", "disabled_channel")
			}
		case *ProposeConfig:
			validateProposeStep(s.ID, c, cat, add)
		case *WaitConfig:
			if c.Seconds < 1 || c.Seconds > maxWaitSeconds {
				add(s.ID, "seconds", "bad_seconds")
			}
		}
	}
	// Build the graph only from valid endpoints; invalid edges still get their own issues.
	next := map[string][]string{}
	indegree := map[string]int{TriggerNode: 0}
	for id := range byID {
		indegree[id] = 0
	}
	seenEdges := map[Edge]bool{}
	for _, edge := range def.Edges {
		_, fromStep := byID[edge.From]
		_, toStep := byID[edge.To]
		if (!fromStep && edge.From != TriggerNode) || !toStep || edge.To == TriggerNode || edge.From == edge.To || seenEdges[edge] {
			add(edge.To, "edges", "bad_edge")
			continue
		}
		seenEdges[edge] = true
		if byID[edge.From].Type == StepCondition {
			if edge.Branch != "true" && edge.Branch != "false" {
				add(edge.To, "edges", "branch_required")
			}
		} else if edge.Branch != "" {
			add(edge.To, "edges", "branch_unexpected")
		}
		next[edge.From] = append(next[edge.From], edge.To)
		indegree[edge.To]++
	}
	var roots []string
	for id, count := range indegree {
		if count == 0 {
			roots = append(roots, id)
		}
	}
	visited := 0
	for len(roots) > 0 {
		id := roots[0]
		roots = roots[1:]
		visited++
		for _, child := range next[id] {
			indegree[child]--
			if indegree[child] == 0 {
				roots = append(roots, child)
			}
		}
	}
	if visited != len(indegree) {
		add("", "edges", "cycle")
	}
	reachable := map[string]bool{TriggerNode: true}
	queue := []string{TriggerNode}
	for len(queue) > 0 {
		id := queue[0]
		queue = queue[1:]
		for _, child := range next[id] {
			if !reachable[child] {
				reachable[child] = true
				queue = append(queue, child)
			}
		}
	}
	before := ancestors(def)
	for _, s := range def.Steps {
		if !reachable[s.ID] {
			add(s.ID, "edges", "unreachable")
		}
		switch s.Type {
		case StepPage:
			var cfg PageConfig
			if decodeConfig(s.Config, &cfg) == nil {
				for _, issue := range validatePage(cfg, byID, before[s.ID], cat) {
					issues = append(issues, Issue{Step: s.ID, Field: issue.At, Code: issue.Code, Hint: issue.Hint})
				}
			}
			continue
		case StepAI:
			var cfg AIConfig
			if decodeConfig(s.Config, &cfg) == nil && cfg.Page != nil && cfg.Page.TemplateKey != "" {
				if _, ok := catalogTemplate(cat, cfg.Page.TemplateKey); !ok {
					add(s.ID, "page.template_key", "template_not_found")
				}
			}
		}
		var cfg any
		if decodeJSON(s.Config, &cfg) != nil {
			continue
		}
		walkStrings(cfg, nil, func(path []string, text string) {
			refs, ok := parseRefs(text)
			if !ok {
				add(s.ID, strings.Join(path, "."), "bad_ref")
				return
			}
			for _, r := range refs {
				if !knownReference(r.Path, before[s.ID]) {
					add(s.ID, strings.Join(path, "."), "unknown_ref")
				}
			}
		})
	}
	return issues
}

func validateTrigger(t Trigger, add func(step, field, code string)) {
	switch t.Type {
	case TriggerManual:
		seen := map[string]bool{}
		if len(t.Inputs) > maxInputs {
			add("", "inputs", "bad_input_name")
		}
		for _, name := range t.Inputs {
			if !inputNamePattern.MatchString(name) || seen[name] {
				add("", "inputs", "bad_input_name")
			}
			seen[name] = true
		}
	case TriggerIncident:
		if len(t.Events) == 0 {
			add("", "events", "bad_trigger")
		}
		for _, event := range t.Events {
			if !slices.Contains([]string{"created", "reopened", "resolved"}, event) {
				add("", "events", "bad_trigger")
			}
		}
		for _, severity := range t.Severities {
			if !slices.Contains([]string{"P1", "P2", "P3", "P4"}, severity) {
				add("", "severities", "bad_trigger")
			}
		}
	case TriggerSchedule:
		cronExpr := strings.TrimSpace(t.Cron)
		if cronExpr != "" {
			if t.IntervalMinutes != 0 {
				add("", "interval_minutes", "bad_interval")
			}
			if _, err := ParseCron(cronExpr); err != nil {
				add("", "cron", "bad_cron")
			}
		} else if t.IntervalMinutes < minInterval || t.IntervalMinutes > maxInterval {
			add("", "interval_minutes", "bad_interval")
		}
		if tz := strings.TrimSpace(t.Timezone); tz != "" {
			if _, err := time.LoadLocation(tz); err != nil {
				add("", "timezone", "bad_timezone")
			}
		}
	default:
		add("", "type", "bad_trigger")
	}
}

func validateStepPolicies(s Step, add func(step, field, code string)) {
	if s.Retry != nil {
		// Security rule: approval-gated write proposals and sleep timers must never auto-retry.
		if s.Type == StepPropose || s.Type == StepWait {
			add(s.ID, "retry", "bad_retry")
		} else {
			if s.Retry.MaxAttempts < 1 || s.Retry.MaxAttempts > maxRetryAttempts {
				add(s.ID, "retry.max_attempts", "bad_retry")
			}
			if s.Retry.BackoffSeconds < 1 || s.Retry.BackoffSeconds > maxRetryBackoff {
				add(s.ID, "retry.backoff_seconds", "bad_retry")
			}
		}
	}
	switch s.OnError {
	case "", OnErrorFail, OnErrorContinue:
	default:
		add(s.ID, "on_error", "bad_on_error")
	}
	switch s.JoinMode {
	case "", JoinModeAll, JoinModeAny:
	default:
		add(s.ID, "join_mode", "bad_join_mode")
	}
}

func validateNotes(notes []CanvasNote, add func(step, field, code string)) {
	if len(notes) > maxNotes {
		add("", "notes", "bad_notes")
		return
	}
	seen := make(map[string]bool, len(notes))
	for _, n := range notes {
		id := strings.TrimSpace(n.ID)
		if id == "" || len(id) > 64 || seen[id] {
			add("", "notes", "bad_notes")
			return
		}
		seen[id] = true
		if utf8.RuneCountInString(n.Title) > maxNoteTitleRunes ||
			utf8.RuneCountInString(n.Text) > maxNoteTextRunes ||
			len(n.Color) > 32 || n.Width < 0 || n.Height < 0 {
			add("", "notes", "bad_notes")
			return
		}
	}
}

func validateProposeStep(stepID string, c *ProposeConfig, cat Catalog, add func(step, field, code string)) {
	if strings.TrimSpace(c.Action) == "" {
		add(stepID, "action", "required")
	}
	if strings.TrimSpace(c.Reason) == "" {
		add(stepID, "reason", "required")
	}
	if c.Action == actions.ActionMCPCall {
		if strings.TrimSpace(c.MCPTool) == "" {
			add(stepID, "mcp_tool", "required")
		} else if !cat.MCPWriteTools[c.MCPTool] {
			add(stepID, "mcp_tool", "unknown_tool")
		}
		if trimmed := bytes.TrimSpace(c.DeviceID); len(trimmed) > 0 && string(trimmed) != "null" {
			add(stepID, "device_id", "bad_config")
		}
		for _, name := range sortedNames(c.Params) {
			add(stepID, "params."+name, "bad_param")
		}
		return
	}
	if strings.TrimSpace(c.MCPTool) != "" {
		add(stepID, "mcp_tool", "bad_config")
	}
	if len(c.MCPArguments) > 0 {
		add(stepID, "mcp_arguments", "bad_config")
	}
	a, exists := actioncatalog.Lookup(c.Action)
	if !exists || a.ChangeOnly {
		add(stepID, "action", "unknown_action")
	} else {
		allowed := map[string]bool{}
		for _, p := range a.Params {
			allowed[p.Name] = true
			if p.Required && strings.TrimSpace(c.Params[p.Name]) == "" {
				add(stepID, "params."+p.Name, "required")
			}
		}
		for _, name := range sortedNames(c.Params) {
			if !allowed[name] || strings.TrimSpace(c.Params[name]) == "" {
				add(stepID, "params."+name, "bad_param")
			}
		}
	}
	var value any
	if err := decodeJSON(c.DeviceID, &value); err != nil {
		add(stepID, "device_id", "bad_config")
	} else if text, ok := value.(string); ok {
		refs, valid := parseRefs(text)
		if !valid || len(refs) != 1 || !singleReference(text) {
			add(stepID, "device_id", "bad_config")
		}
	} else if _, ok := positiveID(value); !ok {
		add(stepID, "device_id", "bad_config")
	}
}

// stepDefaults returns the default timeout of a step type, in seconds: query 60, condition 5,
// ai 600, notify 180 (how long to wait for the deliveries to end), propose 86400 (how long to wait
// for a decision and the run that follows), wait: its seconds + 30.
func stepDefaults(stepType string) int {
	switch stepType {
	case StepQuery:
		return 60
	case StepCondition:
		return 5
	case StepAI:
		return 600
	case StepNotify:
		return 180
	case StepPropose:
		return 86400
	case StepWait:
		return 30 // The configured seconds are added by stepTimeout.
	default:
		return 60
	}
}

// ancestors returns, for every step id, the ids of the steps it runs after, directly or not.
func ancestors(def Definition) map[string]map[string]bool {
	parents := map[string][]string{}
	known := map[string]bool{TriggerNode: true}
	for _, s := range def.Steps {
		known[s.ID] = true
	}
	for _, e := range def.Edges {
		if known[e.From] && known[e.To] && e.To != TriggerNode {
			parents[e.To] = append(parents[e.To], e.From)
		}
	}
	out := map[string]map[string]bool{}
	for _, s := range def.Steps {
		seen := map[string]bool{s.ID: true}
		pending := append([]string{}, parents[s.ID]...)
		out[s.ID] = map[string]bool{}
		for len(pending) > 0 {
			id := pending[0]
			pending = pending[1:]
			if seen[id] {
				continue
			}
			seen[id] = true
			if id != TriggerNode {
				out[s.ID][id] = true
			}
			pending = append(pending, parents[id]...)
		}
	}
	return out
}

var (
	stepIDPattern    = regexp.MustCompile(`^[A-Za-z0-9_-]+$`)
	inputNamePattern = regexp.MustCompile(`^[A-Za-z0-9_-]+$`)
)

// decodeConfig rejects null, non-objects, trailing JSON and unknown config fields.
func decodeConfig(raw []byte, into any) error {
	if trimmed := bytes.TrimSpace(raw); len(trimmed) == 0 || trimmed[0] != '{' {
		return fmt.Errorf("config must be an object")
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	dec.UseNumber()
	if err := dec.Decode(into); err != nil {
		return err
	}
	if err := dec.Decode(new(any)); err != io.EOF {
		return fmt.Errorf("config has trailing content")
	}
	return nil
}

func decodeJSON(raw []byte, into any) error {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	if err := dec.Decode(into); err != nil {
		return err
	}
	if err := dec.Decode(new(any)); err != io.EOF {
		return fmt.Errorf("JSON has trailing content")
	}
	return nil
}

func sortedNames[V any](values map[string]V) []string {
	names := make([]string, 0, len(values))
	for name := range values {
		names = append(names, name)
	}
	slices.Sort(names)
	return names
}

// jsonDepth scans valid JSON without decoding it.
func jsonDepth(raw []byte) int {
	depth, maximum := 0, 0
	inString, escaped := false, false
	for _, b := range raw {
		if inString {
			switch {
			case escaped:
				escaped = false
			case b == '\\':
				escaped = true
			case b == '"':
				inString = false
			}
			continue
		}
		switch b {
		case '"':
			inString = true
		case '{', '[':
			depth++
			maximum = max(maximum, depth)
		case '}', ']':
			depth--
		}
	}
	return maximum
}

func walkStrings(v any, path []string, visit func(path []string, text string)) {
	switch value := v.(type) {
	case string:
		visit(path, value)
	case map[string]any:
		for _, key := range sortedNames(value) {
			walkStrings(value[key], append(path, key), visit)
		}
	case []any:
		for i, child := range value {
			walkStrings(child, append(path, strconv.Itoa(i)), visit)
		}
	}
}

func singleReference(s string) bool {
	return strings.HasPrefix(s, "{{") && strings.HasSuffix(s, "}}") && strings.Count(s, "{{") == 1 && strings.Count(s, "}}") == 1
}

func knownReference(path []string, before map[string]bool) bool {
	if path[0] != "steps" {
		// Trigger data may be optional. Its presence is checked when the step actually runs.
		return true
	}
	return len(path) >= 3 && before[path[1]] && (path[2] == "output" || ((path[2] == "status" || path[2] == "error") && len(path) == 3))
}

func positiveID(value any) (int64, bool) {
	// Exact arithmetic avoids rounding a large device id while accepting numeric strings.
	r, ok := numericValue(value)
	if !ok || !r.IsInt() || !r.Num().IsInt64() || r.Sign() <= 0 {
		return 0, false
	}
	return r.Num().Int64(), true
}
