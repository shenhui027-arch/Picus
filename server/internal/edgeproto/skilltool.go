package edgeproto

import "picus/internal/skilltool"

// A skill's read-only tool rides on request / response: the server sends the declaration and the
// arguments the model gave, never a command line. The Edge checks both against its own copy of
// package skilltool, builds the arguments itself and runs them without a shell, as an
// unprivileged process, within the tool's timeout and output cap.
//
//	skilltool.run   SkillToolRunParams -> SkillToolResult
//
// An Edge whose owner did not start it with --allow-skill-tools refuses every call; a host script
// also needs --allow-skill-scripts. Host addresses and credentials come from the owner's connections
// file or local defaults. Container commands do not use host connections.
//
// A refusal comes back as the response's error with a Reason in Response.Code:
//
//	not_granted         skill_tools_disabled, skill_scripts_disabled, containers_disabled
//	missing_dependency  program_not_found: <names>, program_not_trusted: <name>, interpreter_not_found: <name>, runtime_not_found
//	not_applicable      container_not_found, container_ambiguous, scripts_run_on_host_only, unsupported_platform
//	permission_denied   connections_unreadable: <why>, cannot_switch_user
//
// and without a code: invalid_request, hash_mismatch, invalid_args:<param>, not_readonly,
// unknown_connection, ambiguous_connection, busy.
const MethodSkillToolRun = "skilltool.run"

// Limits of one run, whatever the declaration says.
const (
	SkillToolMaxOutput     = 256 << 10 // bytes of output kept
	SkillToolMaxConcurrent = 2         // runs at once on one Edge; one more is refused with "busy"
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
	ExitCode   int    `json:"exit_code"`
	Output     string `json:"output"`    // standard output and error together; passwords of at least 6 bytes replaced by ***
	Truncated  bool   `json:"truncated"` // Output was cut at the cap
	TimedOut   bool   `json:"timed_out"` // the run hit the tool's timeout
	DurationMS int64  `json:"duration_ms"`
	Program    string `json:"program,omitempty"`    // the program that ran (a file name), "" for a builtin
	Connection string `json:"connection,omitempty"` // the connection used, "" for none
	Address    string `json:"address,omitempty"`    // the address supplied to the tool, "" for container defaults
}

// SkillToolScope is the owner's switches for skill tools and the connections the Edge has, as it
// sends them with facts; nil from an Edge too old to have skill tools.
type SkillToolScope struct {
	Enabled bool `json:"enabled"` // --allow-skill-tools
	Scripts bool `json:"scripts"` // --allow-skill-scripts
	// Connections are the entries of the connections file, without user names and secrets.
	Connections []SkillConnection `json:"connections,omitempty"`
	// ConnectionsError says why the connections file was not loaded ("" when it was, or when there
	// is none): its owner or mode is wrong, or it does not parse.
	ConnectionsError string `json:"connections_error,omitempty"`
}

// SkillConnection is one component the Edge can reach, as the server may know it.
type SkillConnection struct {
	Name      string `json:"name"`
	Component string `json:"component"`
	Address   string `json:"address"` // host:port; several, separated by commas, for a cluster's bootstrap list
}
