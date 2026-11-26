package terminal

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"reflect"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"

	"picus/internal/changes"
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
	wire := fmt.Sprintf("\x1b]6973;%s;C;%s\a\x1b]6973;%s;D;1;%s\a",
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

func TestChangeCaptureWriteGaps(t *testing.T) {
	for _, scenario := range []struct {
		name        string
		failures    int
		nextBatch   bool
		flushExpiry bool
	}{
		{name: "middle batch fails", failures: 3, nextBatch: true},
		{name: "last batch fails", failures: 3},
		{name: "flush times out", flushExpiry: true},
		{name: "retry succeeds", failures: 1},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			type writeCall struct {
				events []changes.Event
				reply  chan error
			}
			calls := make(chan writeCall, 1)
			write := func(ctx context.Context, events []changes.Event) error {
				call := writeCall{slices.Clone(events), make(chan error, 1)}
				select {
				case calls <- call:
				case <-ctx.Done():
					return ctx.Err()
				case <-t.Context().Done():
					return t.Context().Err()
				}
				select {
				case err := <-call.reply:
					return err
				case <-ctx.Done():
					return ctx.Err()
				case <-t.Context().Done():
					return t.Context().Err()
				}
			}
			flushTimeout := endTimeout
			if scenario.flushExpiry {
				flushTimeout = 25 * time.Millisecond
			}
			changeID := int64(1)
			s := session{m: &Module{log: slog.New(slog.NewTextHandler(io.Discard, nil))}, win: Window{changeID: &changeID}}
			capture := s.captureChanges(t.Context(), "nonce", flushTimeout, write)
			done := make(chan struct{})
			finish := sync.OnceFunc(func() {
				capture(nil)
				s.m.wg.Wait()
				close(done)
			})
			t.Cleanup(finish)
			const commandStart = "\x1b]6973;nonce;C;ZWNobw==\a"
			const commandEnd = "\x1b]6973;nonce;D;0;L3RtcA==\a"
			command := []byte(commandStart + commandEnd)
			nextWrite := func(seqs ...int) writeCall {
				t.Helper()
				select {
				case call := <-calls:
					var got []int
					for _, event := range call.events {
						got = append(got, event.Seq)
					}
					if !slices.Equal(got, seqs) {
						t.Fatalf("write sequence = %v, want %v", got, seqs)
					}
					return call
				case <-time.After(2 * time.Second):
					t.Fatalf("no write for %v", seqs)
					return writeCall{}
				}
			}
			checkGap := func(event changes.Event, reason string, start, end time.Time) {
				t.Helper()
				if event.Kind != changes.KindGap || event.Gap != reason || !event.StartedAt.Equal(start) ||
					event.EndedAt == nil || !event.EndedAt.Equal(end) {
					t.Fatalf("gap = %+v, want %s spanning %s to %s", event, reason, start, end)
				}
			}

			capture([]byte(commandStart + commandEnd + commandStart))
			nextWrite(1).reply <- nil
			capture([]byte(commandEnd + commandStart + commandEnd))
			batch := nextWrite(2, 3)
			start, end := batch.events[0].StartedAt, *batch.events[1].EndedAt
			if scenario.flushExpiry {
				before := time.Now()
				capture(command) // This queues while the in-flight write is blocked.
				after := time.Now()
				go finish()
				final := nextWrite(2, 4)
				checkGap(final.events[0], changes.GapFlushTimeout, start, end)
				queued := final.events[1]
				if queued.StartedAt.Before(before) || queued.StartedAt.After(after) {
					t.Fatalf("queued gap outside capture time: %+v", queued)
				}
				checkGap(queued, changes.GapFlushTimeout, queued.StartedAt, queued.StartedAt)
				final.reply <- nil
			} else {
				call := batch
				for attempt := range scenario.failures {
					if attempt > 0 {
						call = nextWrite(2, 3)
					}
					if !reflect.DeepEqual(call.events, batch.events) {
						t.Fatalf("retry changed the batch: %+v", call.events)
					}
					call.reply <- errors.New("injected write failure")
				}
				switch {
				case scenario.nextBatch:
					capture(command)
					next := nextWrite(2, 4)
					checkGap(next.events[0], changes.GapWriteFailed, start, end)
					if next.events[1].Kind != changes.KindCommand {
						t.Fatalf("next command = %+v", next.events[1])
					}
					next.reply <- nil
					go finish()
				case scenario.failures == 3:
					go finish()
					final := nextWrite(2)
					checkGap(final.events[0], changes.GapWriteFailed, start, end)
					final.reply <- nil
				default:
					retry := nextWrite(2, 3)
					if !reflect.DeepEqual(retry.events, batch.events) {
						t.Fatalf("recovered write changed the batch: %+v", retry.events)
					}
					retry.reply <- nil
					go finish()
				}
			}
			select {
			case extra := <-calls:
				t.Fatalf("unexpected write: %+v", extra.events)
			case <-done:
			case <-time.After(2 * time.Second):
				t.Fatal("capture writer did not exit")
			}
		})
	}
}
