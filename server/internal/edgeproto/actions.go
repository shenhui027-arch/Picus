package edgeproto

// MethodActionRun runs one action of package actioncatalog on the host. The Edge validates the
// action id and its parameters against its own copy of the catalog and builds the commands itself;
// the commands the server sends are only what the approver saw, and an Edge whose catalog builds
// something else (a different version) refuses to run. An Edge answers this method only when
// started with --allow-actions.
const MethodActionRun = "action.run"

type ActionRunParams struct {
	Action string            `json:"action"`
	Params map[string]string `json:"params"`
	// Commands is the argv list shown to the approver. The Edge never runs it: it compares.
	Commands [][]string `json:"commands"`
}

type ActionResult struct {
	ExitCode   int    `json:"exit_code"`   // of the command that ended the run; 0 when all succeeded
	Output     string `json:"output"`      // combined stdout+stderr of all commands, each preceded by a "$ argv..." line; capped
	Truncated  bool   `json:"truncated"`   // Output was cut at the cap
	TimedOut   bool   `json:"timed_out"`   // the run hit the action's timeout
	DurationMS int64  `json:"duration_ms"` // of the whole run
}
