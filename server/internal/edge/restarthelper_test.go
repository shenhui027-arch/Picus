package edge

import (
	"context"
	"net"
	"path/filepath"
	"testing"
	"time"

	"picus/internal/actioncatalog"
	"picus/internal/edgeproto"
)

// helperSocket serves the restart helper on a socket of its own, one connection at a time, as
// systemd does with Accept=yes, allowing units.
func helperSocket(t *testing.T, units string) string {
	t.Helper()
	scope, err := actioncatalog.ParseScope(true, units, "", "")
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "restart.sock")
	l, err := net.Listen("unix", path)
	if err != nil {
		t.Skip(err)
	}
	t.Cleanup(func() { l.Close() })
	go func() {
		for {
			conn, err := l.Accept()
			if err != nil {
				return
			}
			RunRestartHelper(conn, conn, scope)
			conn.Close()
		}
	}()
	return path
}

// The helper answers only for the units its own allowlist names; anything else is denied and runs
// nothing, and a step it denies is reported as not authorized.
func TestRestartHelper(t *testing.T) {
	socket := helperSocket(t, "app.service,web-*")
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	for unit, want := range map[string]bool{"app.service": true, "app": true, "web-1.service": true, "db.service": false, "picus-edge.service": false, "../x": false, "app.service.service": false} {
		if ok, err := checkViaHelper(ctx, socket, unit); err != nil || ok != want {
			t.Errorf("check %s: %v %v, want %v", unit, ok, err, want)
		}
	}
	conn, err := net.Dial("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = conn.Write([]byte("reboot now\n"))
	buf := make([]byte, 16)
	n, _ := conn.Read(buf)
	conn.Close()
	if string(buf[:n]) != "denied\n" {
		t.Errorf("an unknown request: %q", buf[:n])
	}

	e := &Executor{RestartHelper: socket}
	res := e.runSteps(ctx, []actioncatalog.Step{{Exec: []string{"systemctl", "restart", "--", "db.service"}}}, 10*time.Second)
	if res.ExitCode != exitNotAuthorized || res.Reason != edgeproto.ActionReasonUnitNotAuthorized {
		t.Errorf("a denied restart: %+v", res)
	}
	if !notAuthorized("Failed to restart app.service: Interactive authentication required.") || notAuthorized("Job for app.service failed.") {
		t.Error("polkit's refusal is not told from other failures")
	}
}
