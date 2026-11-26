package edge

import (
	"context"
	"errors"
	"io"

	"picus/internal/actioncatalog"
)

// The change helper: the only root process a change action uses. The installer (install.sh
// --change-grants) sets up picus-edge-change.socket (Accept=yes, SocketUser=root,
// SocketGroup=picus-edge, SocketMode=0660) and picus-edge-change@.service, which systemd starts as
// root per connection with the connection as stdin/stdout:
//
//	picus-edge change-helper --action-packages "<list>" --action-package-dir <dir> \
//	    --action-config "<grants>" --action-backup-dir <dir> --action-backup-max-mb <n>
//
// Those flags live in the root-owned unit: the Edge cannot widen them. The helper never accepts a
// program, a path outside its grants, or an option; it re-validates everything with
// actioncatalog.ChangeSteps and its own Scope (Actions forced true: the Edge's --allow-actions is
// the switch, the helper's grants are the limit).
//
// Protocol: one JSON request line (at most changeHelperRequestMax bytes), one JSON response, EOF.
//
//	{"op":"package.switch","op_id":"op-...","args":{...}}  -> changeHelperResponse
//	ops: package.switch, package.preview, config.digest, config.backup, config.apply,
//	     config.restore, config.sweep, check (which grants are set; nothing run)
//	anything else -> {"denied":true}
//
// Unit: NoNewPrivileges=yes, ProtectHome=read-only, PrivateTmp=yes, ReadWritePaths= the granted
// config files' directories, the backup dir and the package manager's state (/var/lib/rpm,
// /var/lib/dnf, /var/cache/{dnf,yum}, /var/lib/dpkg, /var/cache/apt, /usr, /etc, /opt as the
// grants need: install.sh derives the list); a RuntimeMaxSec of 15 minutes.
const ChangeHelperCommand = "change-helper"

const changeHelperRequestMax = 16 << 10

type changeHelperRequest struct {
	Op   string            `json:"op"`
	OpID string            `json:"op_id,omitempty"`
	Args map[string]string `json:"args"`
}

type changeHelperResponse struct {
	Denied   bool   `json:"denied,omitempty"`
	Reason   string `json:"reason,omitempty"` // refusal code, same set as change.run
	ExitCode int    `json:"exit_code"`
	Output   string `json:"output,omitempty"` // capped at maxActionOutput
	// Result is the op's typed result: BackupReceipt, PackageReceipt, map of digests.
	Result []byte `json:"result,omitempty"`
}

// RunChangeHelper serves one request read from in and answers on out, as root, within scope. It
// returns the process exit code: 0 when it answered.
func RunChangeHelper(in io.Reader, out io.Writer, scope actioncatalog.Scope) int {
	// TODO(codex): readLine (restarthelper.go) with changeHelperRequestMax; json decode with
	// DisallowUnknownFields; per op: rebuild the action params, ChangeSteps + scope.Check (reason ->
	// {denied, reason}); run the op's privileged part (change_package.go / change_config.go hold the
	// shared code, called with a helperMode flag so they do the work in-process instead of calling
	// the helper again). Timeout per op: the action's Timeout. Log nothing to stdout but the answer.
	return 1
}

// callChangeHelper sends one request to the helper (or runs it in-process when x.Helper is "" and
// the Edge runs as root) and copies its output to out.
func callChangeHelper(ctx context.Context, x *ChangeExecutor, req changeHelperRequest, out io.Writer) (changeHelperResponse, error) {
	// TODO(codex): net.Dialer{}.DialContext("unix", x.Helper), deadline from ctx, write the line,
	// read at most maxActionOutput+64 KiB; Denied -> response with Reason; no helper and not root ->
	// errors.New("helper_unavailable").
	return changeHelperResponse{}, errors.New("helper_unavailable")
}

// CheckChangeHelper asks the helper which grants it holds, for the capability report: "" when it
// answers and its grants cover the Edge's (packages, config files, backup dir), else what is wrong.
func CheckChangeHelper(ctx context.Context, socket string, scope actioncatalog.Scope) string {
	// TODO(codex): op "check"; compare; reported as CapChange degraded with this Detail.
	return ""
}
