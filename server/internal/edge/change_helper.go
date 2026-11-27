package edge

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"maps"
	"net"
	"os"
	"slices"
	"strings"
	"time"

	"picus/internal/actioncatalog"
	"picus/internal/edgeproto"
)

// The change helper: the only root process a change action uses. The installer (install.sh
// --change-grants) sets up picus-edge-change.socket (Accept=yes, SocketUser=root,
// SocketGroup=picus-edge, SocketMode=0660) and picus-edge-change@.service, which systemd starts as
// root per connection with the connection as stdin/stdout:
//
//	picus-edge change-helper --action-packages "<list>" --action-package-dir <dir> \
//	    --action-config "<grants>" --action-backup-dir <dir> --action-backup-max-mb <n>
//
// Those flags live in the root-owned unit: the Edge cannot widen them. The helper validates
// changes with actioncatalog.ChangeSteps and its own Scope (Actions forced true: the Edge's
// --allow-actions is the switch, the helper's grants are the limit). Binary probes use only fixed
// path and argument pairs from binaryProbes.
//
// Protocol: one JSON request line (at most changeHelperRequestMax bytes), one JSON response, EOF.
//
//	{"op":"package.switch","op_id":"op-...","args":{...}}  -> changeHelperResponse
//	ops: package.switch, package.preview, config.digest, config.backup, config.apply,
//	     config.restore, config.sweep, probe.binary, check (grants or write lock)
//	anything else -> {"denied":true}
//
// Unit: NoNewPrivileges=yes, ProtectHome=read-only, PrivateTmp=yes, ReadWritePaths= the granted
// config files' directories, the backup dir and the package manager's state (/var/lib/rpm,
// /var/lib/dnf, /var/cache/{dnf,yum}, /var/lib/dpkg, /var/cache/apt, /usr, /etc, /opt as the
// grants need: install.sh derives the list); a RuntimeMaxSec of 15 minutes.
const ChangeHelperCommand = "change-helper"

const changeHelperRequestMax = 16 << 10
const changeHelperResponseMax = maxActionOutput + (64 << 10)
const changeExitRefused = -2
const changeHelperBinaryProbe = "probe.binary"

type changeHelperRequest struct {
	Op   string            `json:"op"`
	OpID string            `json:"op_id,omitempty"`
	Args map[string]string `json:"args"`
}

type changeHelperResponse struct {
	Denied    bool   `json:"denied,omitempty"`
	Reason    string `json:"reason,omitempty"` // refusal code, same set as change.run
	ExitCode  int    `json:"exit_code"`
	Output    string `json:"output,omitempty"` // capped at maxActionOutput
	TimedOut  bool   `json:"timed_out,omitempty"`
	Truncated bool   `json:"truncated,omitempty"`
	// Result is the op's typed result: BackupReceipt, PackageReceipt, map of digests.
	Result []byte `json:"result,omitempty"`
}

// RunChangeHelper serves one request read from in and answers on out, as root, within scope. It
// returns the process exit code: 0 when it answered.
func RunChangeHelper(in io.Reader, out io.Writer, scope actioncatalog.Scope) int {
	reader := bufio.NewReader(in)
	line, err := readLine(reader, changeHelperRequestMax)
	var req *changeHelperRequest
	dec := json.NewDecoder(bytes.NewReader(line))
	dec.DisallowUnknownFields()
	response := changeHelperDenied("invalid_request")
	if err == nil && dec.Decode(&req) == nil && req != nil && dec.Decode(new(any)) == io.EOF {
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		// When the peer disappears, cancel a package transaction still using this socket.
		if socket, ok := in.(*os.File); ok {
			if info, err := socket.Stat(); err == nil && info.Mode()&os.ModeSocket != 0 {
				_ = socket.SetReadDeadline(time.Time{})
				go func() { _, _ = reader.ReadByte(); cancel() }()
			}
		}
		response = executeChangeHelper(ctx, scope, *req)
	}
	raw, err := json.Marshal(response)
	if err != nil {
		return 1
	}
	if len(raw) >= changeHelperResponseMax {
		response.Output = ""
		response.Truncated = true
		raw, err = json.Marshal(response)
		if err != nil || len(raw) >= changeHelperResponseMax {
			return 1
		}
	}
	if _, err := out.Write(append(raw, '\n')); err != nil {
		return 1
	}
	return 0
}

// callChangeHelper sends one request to the helper (or runs it in-process when x.Helper is "" and
// the Edge runs as root) and copies its output to out.
func callChangeHelper(ctx context.Context, x *ChangeExecutor, req changeHelperRequest, out io.Writer) (changeHelperResponse, error) {
	var response changeHelperResponse
	if x.Helper == "" {
		if os.Geteuid() != 0 {
			return response, errors.New("helper_unavailable")
		}
		response = executeChangeHelper(ctx, x.Scope, req)
	} else {
		raw, err := json.Marshal(req)
		if err != nil || len(raw) >= changeHelperRequestMax {
			return response, errors.New("invalid_request")
		}
		conn, err := (&net.Dialer{}).DialContext(ctx, "unix", x.Helper)
		if err != nil {
			return response, errors.New("helper_unavailable")
		}
		defer conn.Close()
		if deadline, ok := ctx.Deadline(); ok {
			if err := conn.SetDeadline(deadline); err != nil {
				return response, errors.New("helper_unavailable")
			}
		}
		stop := context.AfterFunc(ctx, func() { conn.Close() })
		defer stop()
		if _, err := conn.Write(append(raw, '\n')); err != nil {
			return response, errors.New("helper_result_unknown")
		}
		body, err := readLine(bufio.NewReader(conn), changeHelperResponseMax)
		if err != nil || json.Unmarshal(body, &response) != nil {
			return response, errors.New("helper_result_unknown")
		}
	}
	if out != nil {
		_, _ = io.WriteString(out, response.Output)
	}
	return response, nil
}

// CheckChangeHelper asks the helper which grants it holds, for the capability report: "" when it
// answers and its grants cover the Edge's (packages, config files, backup dir), else what is wrong.
func CheckChangeHelper(ctx context.Context, socket string, scope actioncatalog.Scope) string {
	// Service changes use systemctl or the separate restart helper.
	if !scope.Actions || len(scope.Packages) == 0 && len(scope.ConfigFiles) == 0 {
		return ""
	}
	ctx, cancel := context.WithTimeout(ctx, HelperRequestWait)
	defer cancel()
	x := &ChangeExecutor{Executor: &Executor{Scope: scope}, Helper: socket}
	response, err := callChangeHelper(ctx, x, changeHelperRequest{Op: "check"}, nil)
	var granted actioncatalog.Scope
	if err != nil || response.Denied || json.Unmarshal(response.Result, &granted) != nil {
		return "helper_unavailable: " + socket
	}
	if granted.PackageDir != scope.PackageDir || granted.BackupDir != scope.BackupDir ||
		granted.BackupMaxMB != scope.BackupMaxMB || !sameChangeScopeGrants(granted, scope) {
		return "helper_scope_mismatch: " + socket
	}
	return ""
}

func sameChangeScopeGrants(a, b actioncatalog.Scope) bool {
	if len(a.Packages) != len(b.Packages) || len(a.ConfigFiles) != len(b.ConfigFiles) || len(a.Units) != len(b.Units) {
		return false
	}
	for _, unit := range a.Units {
		if !slices.Contains(b.Units, unit) {
			return false
		}
	}
	for _, pkg := range a.Packages {
		if !slices.Contains(b.Packages, pkg) {
			return false
		}
	}
	for _, grant := range a.ConfigFiles {
		found := false
		for _, other := range b.ConfigFiles {
			if grant.Path != other.Path || grant.Format != other.Format || len(grant.Fields) != len(other.Fields) {
				continue
			}
			found = true
			for _, field := range grant.Fields {
				found = found && slices.Contains(other.Fields, field)
			}
			if found {
				break
			}
		}
		if !found {
			return false
		}
	}
	return true
}

func executeChangeHelper(ctx context.Context, scope actioncatalog.Scope, req changeHelperRequest) changeHelperResponse {
	scope.Actions = true
	params := maps.Clone(req.Args)
	if params == nil {
		params = make(map[string]string)
	}
	var actionID string
	switch req.Op {
	case changeHelperBinaryProbe:
		path, rawArgs := params["path"], params["args"]
		var args []string
		if req.OpID != "" || len(params) != 2 || path == "" || json.Unmarshal([]byte(rawArgs), &args) != nil {
			return changeHelperDenied("invalid_request")
		}
		ctx, cancel := context.WithTimeout(ctx, changeProbeTimeout)
		defer cancel()
		out := &cappedBuffer{limit: changeProbeOutputLimit}
		code, supported := runChangeBinary(ctx, path, args, out)
		if !supported {
			return changeHelperDenied("unsupported")
		}
		output, truncated := out.result()
		return changeHelperResponse{ExitCode: code, Output: output, Truncated: truncated, TimedOut: ctx.Err() != nil}
	case "check":
		if len(params) == 1 && params["action"] != "" {
			return checkChangeHelperBusy(scope, params["action"])
		}
		if len(params) != 0 {
			return changeHelperDenied("invalid_request")
		}
		return changeHelperValue(scope)
	case "config.sweep":
		if len(params) != 0 || scope.BackupDir == "" {
			return changeHelperDenied(actioncatalog.ReasonBackupNotAllowed)
		}
		count, err := sweepBackups(scope.BackupDir, time.Now().UTC())
		if err != nil {
			return changeHelperDenied("backup_unavailable")
		}
		return changeHelperValue(count)
	case "package.preview", actioncatalog.BuiltinPackageSwitch:
		actionID = "package.switch_version"
	case "config.digest":
		actionID = params["action"]
		delete(params, "action")
		if actionID != actioncatalog.BuiltinConfigBackup && actionID != actioncatalog.BuiltinConfigApply && actionID != actioncatalog.BuiltinConfigRestore {
			return changeHelperDenied("invalid_request")
		}
	case actioncatalog.BuiltinConfigBackup, actioncatalog.BuiltinConfigApply, actioncatalog.BuiltinConfigRestore:
		actionID = req.Op
	default:
		return changeHelperDenied("invalid_request")
	}

	retention, err := changeBackupRetention(params["retention_days"])
	if err != nil {
		return changeHelperDenied("invalid_request")
	}
	if actionID == actioncatalog.BuiltinConfigBackup {
		delete(params, "retention_days")
	}
	digestOnly := req.Op == "config.digest" && actionID == actioncatalog.BuiltinConfigBackup && params["check_space"] == "false"
	if digestOnly {
		delete(params, "check_space")
	}
	var expected map[string]string
	if isConfigChange(actionID) {
		if raw, ok := params["config_expect"]; ok {
			if json.Unmarshal([]byte(raw), &expected) != nil || len(expected) > configGrantLimit {
				return changeHelperDenied("invalid_request")
			}
			delete(params, "config_expect")
		}
	}
	a, _ := actioncatalog.Lookup(actionID)
	write := req.Op != "package.preview" && req.Op != "config.digest"
	if write && !changeOpID.MatchString(req.OpID) {
		return changeHelperDenied("op_invalid")
	}
	var validateErr error
	if write || req.Op == "package.preview" && params["artifact"] != "" ||
		req.Op == "config.digest" && (params["baseline"] != "" || params["expect"] != "") {
		_, validateErr = actioncatalog.ChangeSteps(actionID, params)
	} else {
		_, validateErr = actioncatalog.Steps(actionID, params)
	}
	if validateErr != nil {
		return changeHelperDenied(changeParamReason(validateErr))
	}
	if reason := scope.Check(actionID, params); reason != "" {
		return changeHelperDenied(reason)
	}
	ctx, cancel := context.WithTimeout(ctx, a.Timeout)
	defer cancel()
	if actionID == "package.switch_version" {
		return executePackageChange(ctx, scope, params, write)
	}
	if digestOnly {
		params["check_space"] = "false"
	}
	return executeConfigChange(ctx, scope, actionID, params, expected, write, retention)
}

func changeHelperDenied(reason string) changeHelperResponse {
	return changeHelperResponse{Denied: true, Reason: reason, ExitCode: changeExitRefused}
}

func changeHelperValue(value any) changeHelperResponse {
	result, err := json.Marshal(value)
	if err != nil {
		return changeHelperResponse{Reason: "helper_result_unknown", ExitCode: exitCannotRun}
	}
	return changeHelperResponse{Result: result}
}

func helperActionResult(response changeHelperResponse, err error) edgeproto.ActionResult {
	if err != nil {
		reason := err.Error()
		if reason == "helper_result_unknown" {
			return edgeproto.ActionResult{ExitCode: exitCannotRun, Reason: reason}
		}
		return edgeproto.ActionResult{ExitCode: changeExitRefused, Reason: reason}
	}
	if response.Denied {
		return edgeproto.ActionResult{ExitCode: changeExitRefused, Reason: response.Reason}
	}
	return edgeproto.ActionResult{ExitCode: response.ExitCode, Reason: response.Reason, TimedOut: response.TimedOut, Truncated: response.Truncated}
}

func (x *ChangeExecutor) sweep(ctx context.Context) {
	ticker := time.NewTicker(time.Hour)
	defer ticker.Stop()
	for {
		if err := x.Ledger.Sweep(); err != nil {
			x.Log.Warn("sweeping change ledger failed", "error", err)
		}
		if x.Scope.BackupDir != "" {
			sweepCtx, cancel := context.WithTimeout(ctx, time.Minute)
			response, err := callChangeHelper(sweepCtx, x, changeHelperRequest{Op: "config.sweep"}, nil)
			cancel()
			if err == nil && response.Denied {
				err = errors.New(response.Reason)
			}
			if err != nil && ctx.Err() == nil {
				x.Log.Warn("sweeping change backups failed", "error", err)
			}
		}
		select {
		case <-ticker.C:
		case <-ctx.Done():
			return
		}
	}
}

func helperReadRefusal(response changeHelperResponse, err error) string {
	if err != nil {
		if strings.HasPrefix(err.Error(), "helper_") {
			return "helper_unavailable"
		}
		return err.Error()
	}
	if response.Denied {
		return response.Reason
	}
	return ""
}

func checkChangeHelperBusy(scope actioncatalog.Scope, action string) changeHelperResponse {
	var dir *os.File
	var err error
	switch {
	case action == "package.switch_version" && scope.PackageDir != "" && len(scope.Packages) != 0:
		dir, err = openChangeDir(scope.PackageDir, true)
		if err == nil {
			defer dir.Close()
			err = lockChangeDir(dir)
		}
	case isConfigChange(action) && scope.BackupDir != "" && len(scope.ConfigFiles) != 0:
		dir, err = openBackupDir(scope.BackupDir)
		if err == nil {
			defer dir.Close()
		}
	default:
		return changeHelperDenied("invalid_request")
	}
	if isChangeLockBusy(err) {
		return changeHelperValue(true)
	}
	if err != nil {
		return changeHelperDenied("helper_unavailable")
	}
	return changeHelperValue(false)
}
