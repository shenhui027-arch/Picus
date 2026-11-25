package terminal

import (
	"context"
	"encoding/base64"
	"fmt"
	"net/http"
	"testing"

	"github.com/coder/websocket"
)

func TestTerminalChangeLinkAndCapture(t *testing.T) {
	e := newEnv(t, Options{})
	owner := e.login("owner", "operator")
	approver := e.login("approver", "operator")
	create := func() int64 {
		out := e.expect(http.StatusCreated, "POST", "/api/v1/changes", `{"title":"upgrade nginx"}`, owner)
		return int64(out["id"].(float64))
	}
	closeChange := func(id int64) {
		e.expect(http.StatusOK, "POST", fmt.Sprintf("/api/v1/changes/%d/close", id), `{"outcome":"success"}`, owner)
	}

	id := create()
	pending := e.requested(owner, fmt.Sprintf(`"change_id":%d`, id))
	closeChange(id)
	refused := e.expect(http.StatusConflict, "POST", fmt.Sprintf("/api/v1/approvals/%d/approve", pending), `{}`, approver)
	if refused["code"] != "actions.change_unavailable" {
		t.Fatalf("approval refusal: %v", refused)
	}
	for _, c := range []struct {
		id     int64
		status int
		code   string
	}{
		{0, http.StatusBadRequest, "change.invalid_id"},
		{90001, http.StatusNotFound, "change.not_found"},
		{id, http.StatusConflict, "change.closed"},
	} {
		body := fmt.Sprintf(`{"device_id":3,"reason":"upgrade","change_id":%d}`, c.id)
		if out := e.expect(c.status, "POST", "/api/v1/terminal/requests", body, owner); out["code"] != c.code {
			t.Fatalf("request refusal: %v", out)
		}
	}

	plainWindow := e.approved(owner, approver)
	e.ranSession(owner, plainWindow, "ordinary output")
	e.devs.mu.Lock()
	plainNonce := e.devs.opens[0].CaptureNonce
	e.devs.mu.Unlock()
	if plainNonce != "" {
		t.Fatal("unlinked window got a capture nonce")
	}

	id = create()
	windowID := e.requested(owner, fmt.Sprintf(`"change_id":%d`, id))
	ctx := context.Background()
	var auditID string
	if err := testPool.QueryRow(ctx, `SELECT detail->'params'->>'change_id'
		FROM audit_log WHERE target = $1 AND action = 'action.request'`, fmt.Sprintf("action_request:%d", windowID)).
		Scan(&auditID); err != nil || auditID != fmt.Sprint(id) {
		t.Fatalf("request audit change id %q: %v", auditID, err)
	}
	e.expect(http.StatusOK, "POST", fmt.Sprintf("/api/v1/approvals/%d/approve", windowID), `{}`, approver)
	conn, sessionID := e.open(owner, windowID)
	defer conn.CloseNow()
	e.devs.mu.Lock()
	nonce := e.devs.opens[len(e.devs.opens)-1].CaptureNonce
	e.devs.mu.Unlock()
	if nonce == "" {
		t.Fatal("linked window did not get a nonce")
	}
	wire := fmt.Sprintf("]6973;%s;C;%sa]6973;%s;D;1;%sa",
		nonce, base64.StdEncoding.EncodeToString([]byte("false")), nonce, base64.StdEncoding.EncodeToString([]byte("/tmp")))
	e.devs.stream(t).feed(wire)
	if typ, data := readFrame(t, conn); typ != websocket.MessageBinary || string(data) != wire {
		t.Fatalf("terminal did not forward the original OSC bytes: %v %q", typ, data)
	}
	eventually(t, func() bool {
		var command string
		err := testPool.QueryRow(ctx, `SELECT command FROM change_events WHERE change_id = $1 AND session_id = $2 AND exit_code = 1`,
			id, sessionID).Scan(&command)
		return err == nil && command == "false"
	})
}
