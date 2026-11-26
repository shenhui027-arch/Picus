package edge

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"net"
	"strconv"
	"strings"
	"time"

	"picus/internal/actioncatalog"
)

// The restart helper: how the Edge restarts a unit where polkit cannot be told which unit is meant.
//
// systemd before 226 passes no "unit" or "verb" detail to polkit, so a rule limited to the allowed
// units never matches there and the Edge, which runs as its own user with NoNewPrivileges (sudo
// cannot help), is refused. On such a machine the installer sets up picus-edge-restart.socket
// (Accept=yes, a socket only the picus-edge user may open) and picus-edge-restart@.service, which
// systemd starts as root once per connection with the connection as stdin and stdout:
//
//	picus-edge restart-helper --action-units "<the allowlist>"
//
// The allowlist is in that root-owned unit, not in anything the Edge can change. The helper serves
// one request per connection, one line each way:
//
//	"restart <unit>\n" -> "exit <code>\n", then systemctl's output (at most helperOutputMax bytes), then EOF;
//	                      a unit it may not restart -> "denied\n" and EOF, nothing run
//	"check <unit>\n"   -> "ok\n" or "denied\n" (whether it would restart it; nothing run)
//	"reload <unit>\n"  -> like restart, with systemctl reload (service.reload of a change run).
//	                      TODO(codex): accept the verb in RunRestartHelper, send it from restartViaHelper.
//	anything else      -> "denied\n"
const RestartHelperCommand = "restart-helper"

const (
	// HelperRequestWait bounds how long a client that connects without sending a request may
	// occupy one connection instance.
	HelperRequestWait = 10 * time.Second
	// helperRequestMax bounds the request line the helper reads.
	helperRequestMax = 512
	// helperOutputMax bounds the systemctl output the helper sends back.
	helperOutputMax = maxActionOutput
	// helperRestartTimeout bounds the systemctl restart the helper runs.
	helperRestartTimeout = 90 * time.Second
	// exitNotAuthorized is the exit code a step gets when the machine refused to let the Edge
	// restart the unit (the helper said "denied").
	exitNotAuthorized = 77
)

// RunRestartHelper serves one request read from in and answers on out, as root, allowing exactly
// the units scope allows (scope.AllowsUnit). It returns the process exit code: 0 when it answered.
func RunRestartHelper(in io.Reader, out io.Writer, scope actioncatalog.Scope) int {
	line, err := readLine(bufio.NewReader(in), helperRequestMax)
	verb, raw, parsed := strings.Cut(string(line), " ")
	unit, valid := actioncatalog.NormalizeUnit(raw)
	if err != nil || !parsed || (verb != "restart" && verb != "check") || !valid || !scope.AllowsUnit(unit) {
		if _, err := io.WriteString(out, "denied\n"); err != nil {
			return 1
		}
		return 0
	}
	if verb == "check" {
		if _, err := io.WriteString(out, "ok\n"); err != nil {
			return 1
		}
		return 0
	}
	ctx, cancel := context.WithTimeout(context.Background(), helperRestartTimeout)
	defer cancel()
	output := &cappedBuffer{limit: helperOutputMax}
	code, _ := runOne(ctx, []string{"systemctl", "restart", "--", unit}, output)
	if _, err := fmt.Fprintf(out, "exit %d\n%s", code, output.buf); err != nil {
		return 1
	}
	return 0
}

// restartViaHelper asks the helper listening at socket to restart unit and copies systemctl's
// output to out. It returns systemctl's exit code, or exitNotAuthorized when the helper denied it;
// err is set (and code -1) when the helper could not be asked or its answer is malformed.
func restartViaHelper(ctx context.Context, socket, unit string, out io.Writer) (code int, err error) {
	conn, err := (&net.Dialer{}).DialContext(ctx, "unix", socket)
	if err != nil {
		return -1, err
	}
	defer conn.Close()
	if deadline, ok := ctx.Deadline(); ok {
		if err := conn.SetDeadline(deadline); err != nil {
			return -1, err
		}
	}
	stop := context.AfterFunc(ctx, func() { conn.Close() })
	defer stop()
	if _, err := fmt.Fprintf(conn, "restart %s\n", unit); err != nil {
		return -1, err
	}
	br := bufio.NewReader(conn)
	line, err := readLine(br, helperRequestMax)
	if err != nil {
		return -1, err
	}
	if string(line) == "denied" {
		return exitNotAuthorized, nil
	}
	value, ok := strings.CutPrefix(string(line), "exit ")
	code, err = strconv.Atoi(value)
	if !ok || err != nil {
		return -1, fmt.Errorf("invalid restart helper response: %q", line)
	}
	if _, err := io.Copy(out, io.LimitReader(br, helperOutputMax)); err != nil {
		return -1, err
	}
	return code, nil
}

// checkViaHelper asks the helper listening at socket whether it would restart unit.
func checkViaHelper(ctx context.Context, socket, unit string) (bool, error) {
	conn, err := (&net.Dialer{}).DialContext(ctx, "unix", socket)
	if err != nil {
		return false, err
	}
	defer conn.Close()
	if deadline, ok := ctx.Deadline(); ok {
		if err := conn.SetDeadline(deadline); err != nil {
			return false, err
		}
	}
	stop := context.AfterFunc(ctx, func() { conn.Close() })
	defer stop()
	if _, err := fmt.Fprintf(conn, "check %s\n", unit); err != nil {
		return false, err
	}
	line, err := readLine(bufio.NewReader(conn), helperRequestMax)
	if err != nil {
		return false, err
	}
	switch string(line) {
	case "ok":
		return true, nil
	case "denied":
		return false, nil
	default:
		return false, fmt.Errorf("invalid restart helper response: %q", line)
	}
}

// notAuthorized says whether systemctl's output reports that the caller may not manage the unit:
// polkit's refusal ("Interactive authentication required", "Access denied").
func notAuthorized(output string) bool {
	output = strings.ToLower(output)
	return strings.Contains(output, "interactive authentication required") || strings.Contains(output, "access denied")
}

// CheckActionsCommand is the hidden "picus-edge check-actions" command the installer runs as the
// picus-edge user when a restart helper is configured: it tells, for every unit the scope names
// exactly, whether the helper will let the Edge restart it, without restarting anything.
const CheckActionsCommand = "check-actions"

// CheckActionUnits asks the restart helper and writes one line per unit of scope.Units to out:
// "ok <unit>", "denied <unit>", or "unknown <unit>: <why>" (a wildcard pattern cannot be checked
// ahead: "unknown <pattern>: wildcard"). It returns 0 when none is denied, 1 otherwise.
// With no helper it writes nothing and returns 0: the installer checks polkit as root against the
// Edge process because only trusted callers may supply details.
func CheckActionUnits(ctx context.Context, scope actioncatalog.Scope, helper string, out io.Writer) int {
	if helper == "" {
		return 0
	}
	result := 0
	for _, unit := range scope.Units {
		if strings.HasSuffix(unit, "*") {
			fmt.Fprintf(out, "unknown %s: wildcard\n", unit)
			continue
		}
		checkCtx, cancel := context.WithTimeout(ctx, probeTimeout)
		allowed, err := checkViaHelper(checkCtx, helper, unit)
		cancel()
		switch {
		case err != nil:
			fmt.Fprintf(out, "unknown %s: %v\n", unit, err)
		case allowed:
			fmt.Fprintf(out, "ok %s\n", unit)
		default:
			fmt.Fprintf(out, "denied %s\n", unit)
			result = 1
		}
	}
	return result
}
