package edge

import (
	"fmt"
	"io"
	"net"
	"os"
	"strings"
	"time"
)

// The picus restart hook. The owner may install it into chosen units (install.sh --restart-hooks):
// a drop-in /etc/systemd/system/<unit>.d/picus-restart-hook.conf (on systemd 244+ with "all", one
// /etc/systemd/system/service.d/picus-restart-hook.conf for every service) adds
//
//	ExecStartPost=-/usr/local/bin/picus-edge restart-hook start %n
//	ExecStopPost=-/usr/local/bin/picus-edge restart-hook stop %n
//
// ExecStopPost= runs after every stop, a crash included; the leading "-" keeps a failing hook from
// failing the service. The hook sends its line directly to journald's native socket, which records
// the sender's trusted _EXE and _SYSTEMD_UNIT independently of the unit's output settings. It stays
// alive briefly after sending so journald can read those fields; only a failed send falls back to
// standard output. The line is kept even while the Edge is not running. systemd 232+ gives
// ExecStopPost= the result in SERVICE_RESULT, EXIT_CODE and EXIT_STATUS; a stop line without any
// result fields is ignored by the watcher.

// RestartHookCommand is the first argument that makes picus-edge the restart hook.
const RestartHookCommand = "restart-hook"

// restartHookPrefix starts every hook line.
const restartHookPrefix = "picus-restart-hook "

var journalSocket = "/run/systemd/journal/socket"
var restartHookLinger = 200 * time.Millisecond
var parentPID = os.Getppid

// RunRestartHook sends the hook line for args (phase "start" or "stop", then the unit name) to
// journald, falling back to out on a failed send. It returns 0, or 2 for bad arguments or a caller
// not directly spawned by systemd (nothing sent or printed). The line is
//
//	picus-restart-hook phase=stop unit=nginx.service result=signal code=killed status=KILL
//
// with result, code and status only when getenv gives SERVICE_RESULT, EXIT_CODE, EXIT_STATUS; a
// value that is not made of letters, digits, '-' and '_' is left out.
func RunRestartHook(args []string, getenv func(string) string, out io.Writer) int {
	// ExecStartPost and ExecStopPost are spawned directly by systemd. This blocks programs inside
	// a unit from directly calling the hook to forge records. They can already crash and restart their own
	// unit; any forgery's impact is limited to that unit.
	if parentPID() != 1 {
		return 2
	}
	if len(args) != 2 || (args[0] != "start" && args[0] != "stop") || !restartUnitName(args[1]) {
		return 2
	}
	line := restartHookPrefix + "phase=" + args[0] + " unit=" + args[1]
	for _, field := range []struct{ key, env string }{{"result", "SERVICE_RESULT"}, {"code", "EXIT_CODE"}, {"status", "EXIT_STATUS"}} {
		if value := getenv(field.env); restartHookValue(value) {
			line += " " + field.key + "=" + value
		}
	}
	if conn, err := net.Dial("unixgram", journalSocket); err == nil {
		_, err = conn.Write([]byte("MESSAGE=" + line + "\nSYSLOG_IDENTIFIER=picus-restart-hook\nPRIORITY=6\n"))
		_ = conn.Close()
		if err == nil {
			time.Sleep(restartHookLinger)
			return 0
		}
	}
	fmt.Fprintln(out, line)
	return 0
}

// restartHookLine is a parsed hook line.
type restartHookLine struct {
	phase, unit, result, code, status string
}

// parseRestartHookLine reads a line RunRestartHook emitted; ok is false for anything else.
func parseRestartHookLine(text string) (restartHookLine, bool) {
	var line restartHookLine
	if !strings.HasPrefix(text, restartHookPrefix) {
		return line, false
	}
	seen := map[string]bool{}
	for _, field := range strings.Fields(strings.TrimPrefix(text, restartHookPrefix)) {
		key, value, ok := strings.Cut(field, "=")
		if !ok || seen[key] {
			return restartHookLine{}, false
		}
		seen[key] = true
		switch key {
		case "phase":
			if value != "start" && value != "stop" {
				return restartHookLine{}, false
			}
			line.phase = value
		case "unit":
			if !restartUnitName(value) {
				return restartHookLine{}, false
			}
			line.unit = value
		case "result", "code", "status":
			if !restartHookValue(value) {
				return restartHookLine{}, false
			}
			switch key {
			case "result":
				line.result = value
			case "code":
				line.code = value
			case "status":
				line.status = value
			}
		default:
			return restartHookLine{}, false
		}
	}
	return line, line.phase != "" && line.unit != ""
}

func restartUnitName(unit string) bool {
	if !strings.HasSuffix(unit, ".service") || len(unit) == len(".service") {
		return false
	}
	for _, c := range unit {
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || strings.ContainsRune("@_.:-\\", c)) {
			return false
		}
	}
	return true
}

func restartHookValue(value string) bool {
	if value == "" {
		return false
	}
	for _, c := range value {
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '-' || c == '_') {
			return false
		}
	}
	return true
}
