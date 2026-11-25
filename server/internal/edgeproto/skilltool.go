package edgeproto

import "picus/internal/skilltool"

// A skill's read-only tool rides on request / response: the server sends the declaration and the
// arguments the model gave, never a command line. The Edge checks both against its own copy of
// package skilltool and renders the arguments itself. Native clients, container commands and
// isolated host scripts all run within the tool's timeout and output cap.
//
//	skilltool.run   SkillToolRunParams -> SkillToolResult
//
// An Edge started with --no-skill-tools refuses every call. Shipped scripts are hash-pinned by the
// Edge; other scripts need --allow-skill-scripts. Host addresses and credentials come from the owner's connections file or
// local defaults. Container commands do not use host connections.
//
// A refusal comes back as the response's error with a Reason in Response.Code:
//
//	not_granted         skill_tools_disabled, skill_scripts_disabled, containers_disabled
//	missing_dependency  program_not_found: <names>, program_not_trusted: <name>, interpreter_not_found: <name>, runtime_not_found
//	not_applicable      container_not_found, container_ambiguous, scripts_run_on_host_only, unsupported_platform
//	permission_denied   connections_unreadable: <why>, cannot_switch_user
//
// and without a code: invalid_request, hash_mismatch, invalid_args:<param>, not_readonly,
// unknown_connection, ambiguous_connection, connection_required, queue_timeout.
const MethodSkillToolRun = "skilltool.run"

// Limits of one run, whatever the declaration says.
const (
	SkillToolMaxOutput     = 256 << 10 // bytes of output kept
	SkillToolMaxConcurrent = 2         // maximum weighted capacity on one Edge
)

type SkillToolRunParams struct {
	Skill string         `json:"skill"`
	Tool  skilltool.Tool `json:"tool"`
	// Hash is skilltool.Tool.Hash of Tool and Script as the server enabled it; the Edge computes
	// it again and refuses a difference.
	Hash string `json:"hash"`
	// Args are the arguments as the model gave them, by parameter name.
	Args map[string]any `json:"args,omitempty"`
	// Script is the content of a script tool's file.
	Script string `json:"script,omitempty"`
	// Connection names one of the Edge's connections; "" takes the only one of the tool's
	// component, or the component's default local address when there is none.
	Connection string `json:"connection,omitempty"`
	// Container runs a command inside one of this machine's containers. It accepts a name,
	// Pod/name, namespace/Pod/name, a full ID, or an ID prefix of at least 12 characters.
	// Connection must be empty.
	Container string `json:"container,omitempty"`
}

type SkillToolResult struct {
	ExitCode    int               `json:"exit_code"`
	Output      string            `json:"output"`    // standard output and error together; passwords of at least 6 bytes replaced by ***
	Truncated   bool              `json:"truncated"` // Output was cut at the cap
	TimedOut    bool              `json:"timed_out"` // the run hit the tool's timeout
	DurationMS  int64             `json:"duration_ms"`
	Program     string            `json:"program,omitempty"`    // command or interpreter name, with " (native)" for native commands, empty for builtins
	Connection  string            `json:"connection,omitempty"` // the connection used, "" for none
	Address     string            `json:"address,omitempty"`    // the address supplied to the tool, "" for container defaults
	Component   string            `json:"component,omitempty"`
	Version     string            `json:"version,omitempty"`
	Traits      map[string]string `json:"traits,omitempty"`
	Unavailable string            `json:"unavailable,omitempty"`
	Variant     string            `json:"variant,omitempty"`
	Attempts    int               `json:"attempts,omitempty"`
}

// SkillToolScope is the owner's switches for skill tools and the connections the Edge has, as it
// sends them with facts. The scope is nil when unreported.
type SkillToolScope struct {
	Enabled bool `json:"enabled"` // false only with --no-skill-tools
	Scripts bool `json:"scripts"` // custom scripts (--allow-skill-scripts)
	// BuiltinScriptHashes lists runnable shipped tools by skill name and Tool.Hash (declaration and bytes).
	BuiltinScriptHashes map[string][]string `json:"builtin_script_hashes,omitempty"`
	// Connections reports the configured endpoints without credentials.
	Connections []SkillConnection `json:"connections,omitempty"`
	// LocalComponents reports supported local drivers and their versions when known.
	LocalComponents []SkillConnection `json:"local_components,omitempty"`
	// ConnectionsError says why the connections file was not loaded ("" when it was, or when there
	// is none): its owner or mode is wrong, or it does not parse.
	ConnectionsError string `json:"connections_error,omitempty"`
}

// SkillConnection is one component the Edge can reach, as the server may know it.
type SkillConnection struct {
	Name      string            `json:"name"`
	Component string            `json:"component"`
	Address   string            `json:"address"` // registered host:port list or the fixed path of a local endpoint
	Version   string            `json:"version,omitempty"`
	Traits    map[string]string `json:"traits,omitempty"`
}
