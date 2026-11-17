package terminal

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/pressly/goose/v3"

	"picus/internal/devices"
	"picus/internal/edgeproto"
)

// startDownload asks for a download and returns once the headers are in.
func (e *env) startDownload(cookie string, id int64, path string) *http.Response {
	e.t.Helper()
	resp := e.send("GET", fmt.Sprintf("/api/v1/terminal/windows/%d/download?path=%s", id, path), nil, cookie, nil)
	if resp.StatusCode != http.StatusOK {
		raw, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		e.t.Fatalf("download: %d %s", resp.StatusCode, raw)
	}
	return resp
}

// upload sends body as an upload and returns the status and the answer.
func (e *env) upload(cookie string, id int64, path string, body io.Reader, size int64, header map[string]string) (int, map[string]any) {
	e.t.Helper()
	req, err := http.NewRequest("POST", e.srv.URL+fmt.Sprintf("/api/v1/terminal/windows/%d/upload?path=%s", id, path), body)
	if err != nil {
		e.t.Fatal(err)
	}
	req.ContentLength = size
	req.Header.Set("Cookie", cookie)
	req.Header.Set("Origin", e.srv.URL)
	for k, v := range header {
		if v == "" {
			req.Header.Del(k)
		} else {
			req.Header.Set(k, v)
		}
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return 0, nil
	}
	defer resp.Body.Close()
	var out map[string]any
	_ = json.NewDecoder(resp.Body).Decode(&out)
	return resp.StatusCode, out
}

func (e *env) transfers(id int64) []Transfer {
	e.t.Helper()
	list, err := windowTransfers(context.Background(), testPool, id)
	if err != nil {
		e.t.Fatal(err)
	}
	return list
}

func (e *env) lastTransfer(id int64) Transfer {
	e.t.Helper()
	list := e.transfers(id)
	if len(list) == 0 {
		e.t.Fatal("no transfer recorded")
	}
	return list[len(list)-1]
}

func digest(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

func TestTransfersThatWork(t *testing.T) {
	e := newEnv(t, Options{})
	alice := e.login("alice", "operator")
	bob := e.login("bob", "operator")
	id := e.approved(alice, bob)
	content := make([]byte, 3*edgeproto.FileMaxChunk+123)
	_, _ = rand.Read(content)
	e.devs.set(func(f *fakeDevices) {
		f.content = content
		f.listing = []edgeproto.FileEntry{{Name: "app.log", Kind: "file", Size: 10, Mode: "-rw-r--r--"}, {Name: "conf", Kind: "dir"}}
	})

	listing := e.expect(http.StatusOK, "GET", fmt.Sprintf("/api/v1/terminal/windows/%d/files", id), ``, alice)
	if listing["path"] != "/home/ops" || len(listing["entries"].([]any)) != 2 || listing["truncated"] != false {
		t.Fatalf("listing %v", listing)
	}

	resp := e.startDownload(alice, id, "/var/log/app%20one.log")
	got, err := io.ReadAll(resp.Body)
	resp.Body.Close()
	if err != nil || !bytes.Equal(got, content) {
		t.Fatalf("downloaded %d bytes, %v", len(got), err)
	}
	if resp.Header.Get("Content-Type") != "application/octet-stream" || resp.Header.Get("Cache-Control") != "no-store" ||
		resp.Header.Get("Content-Disposition") != `attachment; filename="app one.log"` || resp.Header.Get("X-Picus-Transfer-Id") == "" {
		t.Fatalf("headers %v", resp.Header)
	}
	// The row is running from the start and finished once the last byte is out, just after the
	// response is complete.
	eventually(t, func() bool { list := e.transfers(id); return len(list) == 1 && list[0].Result != resultRunning })
	down := e.lastTransfer(id)
	if down.Result != resultDone || down.Bytes != int64(len(content)) || down.SHA256 != digest(content) || down.Direction != directionDownload ||
		fmt.Sprint(down.ID) != resp.Header.Get("X-Picus-Transfer-Id") || down.Path != "/var/log/app one.log" {
		t.Fatalf("download %+v", down)
	}

	upload := bytes.Repeat([]byte("upload-"), 10000)
	status, answer := e.upload(alice, id, "/tmp/new.bin", bytes.NewReader(upload), int64(len(upload)), map[string]string{"Content-Type": "application/octet-stream"})
	if status != http.StatusCreated || answer["result"] != resultDone || answer["sha256"] != digest(upload) || answer["bytes"] != float64(len(upload)) {
		t.Fatalf("upload %d %v", status, answer)
	}
	file := e.devs.lastFile(t)
	if !bytes.Equal(file.received(), upload) || file.open.Size != int64(len(upload)) || file.open.Overwrite {
		t.Fatalf("the Edge got %d bytes, %+v", len(file.received()), file.open)
	}
	e.upload(alice, id, "/tmp/new.bin", bytes.NewReader(upload), int64(len(upload)), map[string]string{})
	_ = e.devs.lastFile(t)

	rows := e.audit("terminal.transfer")
	if len(rows) != 3 || rows[0].actor != "alice" || rows[0].detail["direction"] != "download" || rows[0].detail["sha256"] != digest(content) ||
		rows[0].detail["result"] != "done" || rows[1].detail["bytes"] != float64(len(upload)) {
		t.Fatalf("audit %+v", rows)
	}
	w := e.expect(http.StatusOK, "GET", fmt.Sprintf("/api/v1/terminal/windows/%d", id), ``, alice)
	if w["transfer_count"] != float64(3) || w["transferred_bytes"] != float64(len(content)+2*len(upload)) || len(w["transfers"].([]any)) != 3 {
		t.Fatalf("window %v", w)
	}
	// Listing is not a transfer.
	if n := e.count(`SELECT count(*) FROM terminal_transfers`); n != 3 {
		t.Fatalf("%d transfers", n)
	}
}

// A path that is not UTF-8 (GBK here) reaches the Edge byte for byte, and is recorded and audited
// in its readable rendering; a listing hands raw names on as they came.
func TestTransfersOfRawPaths(t *testing.T) {
	e := newEnv(t, Options{})
	alice := e.login("alice", "operator")
	bob := e.login("bob", "operator")
	id := e.approved(alice, bob)
	e.devs.set(func(f *fakeDevices) {
		f.content = []byte("gbk")
		f.listing = []edgeproto.FileEntry{{Name: `\xD6\xD0.txt`, NameRaw: []byte("\xd6\xd0.txt"), Kind: "file", Size: 3, Mode: "-rw-r--r--"}}
	})

	listing := e.expect(http.StatusOK, "GET", fmt.Sprintf("/api/v1/terminal/windows/%d/files?path=/data/%%FF", id), ``, alice)
	entry := listing["entries"].([]any)[0].(map[string]any)
	if listing["path"] != `/data/\xFF` || listing["path_raw"] != "L2RhdGEv/w==" || entry["name_raw"] != "1tAudHh0" {
		t.Fatalf("listing %v", listing)
	}
	if open := e.devs.lastFile(t).open; open.Path != `/data/\xFF` || string(open.PathRaw) != "/data/\xff" {
		t.Fatalf("list asked for %+v", open)
	}

	resp := e.startDownload(alice, id, "/data/%D6%D0.txt")
	got, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if string(got) != "gbk" {
		t.Fatalf("downloaded %q", got)
	}
	if open := e.devs.lastFile(t).open; string(edgeproto.RawPath(open.Path, open.PathRaw)) != "/data/\xd6\xd0.txt" {
		t.Fatalf("download asked for %+v", open)
	}
	eventually(t, func() bool { list := e.transfers(id); return len(list) == 1 && list[0].Result != resultRunning })
	if down := e.lastTransfer(id); down.Result != resultDone || down.Path != `/data/\xD6\xD0.txt` {
		t.Fatalf("download %+v", down)
	}

	status, _ := e.upload(alice, id, "/data/%80.bin", bytes.NewReader([]byte("x")), 1, map[string]string{})
	if status != http.StatusCreated {
		t.Fatalf("upload %d", status)
	}
	if open := e.devs.lastFile(t).open; string(open.PathRaw) != "/data/\x80.bin" {
		t.Fatalf("upload asked for %+v", open)
	}
	rows := e.audit("terminal.transfer")
	if len(rows) != 2 || rows[0].detail["path"] != `/data/\xD6\xD0.txt` || rows[1].detail["path"] != `/data/\x80.bin` || rows[1].detail["path_raw"] != "L2RhdGEvgC5iaW4=" {
		t.Fatalf("audit %+v", rows)
	}

	// An Edge from before raw paths would act on the readable form, maybe another file: it is not asked.
	old := fullScope
	old.RawPaths = false
	e.devs.setScope(&old)
	asked := len(e.devs.files)
	if got := e.expect(http.StatusBadGateway, "GET", fmt.Sprintf("/api/v1/terminal/windows/%d/files?path=/data/%%FF", id), ``, alice); got["code"] != "terminal.transfer_unsupported_platform" {
		t.Fatalf("listing on an old Edge: %v", got)
	}
	if status, _ := e.upload(alice, id, "/data/%80.bin", bytes.NewReader([]byte("x")), 1, map[string]string{}); status < 400 {
		t.Fatalf("upload on an old Edge: %d", status)
	}
	if len(e.devs.files) != asked {
		t.Error("an old Edge was asked about a path that is not UTF-8")
	}
}

func TestTransferRefusals(t *testing.T) {
	withoutWatcher(t) // a direction switched off would end the window before the refusal is seen
	e := newEnv(t, Options{})
	alice := e.login("alice", "operator")
	bob := e.login("bob", "operator")
	root := e.login("root", "admin")
	id := e.approved(alice, bob)
	small := []byte("hello")
	e.devs.set(func(f *fakeDevices) { f.content = small })
	path := fmt.Sprintf("/api/v1/terminal/windows/%d", id)

	// Only the requester, from a page of this server.
	for _, who := range []string{bob, root} {
		if got := e.expect(http.StatusForbidden, "GET", path+"/download?path=/etc/hosts", ``, who); got["code"] != "terminal.not_requester" {
			t.Fatalf("%v", got)
		}
		if status, got := e.upload(who, id, "/tmp/x", bytes.NewReader(small), 5, nil); status != http.StatusForbidden || got["code"] != "terminal.not_requester" {
			t.Fatalf("%d %v", status, got)
		}
	}
	if status, got := e.upload(alice, id, "/tmp/x", bytes.NewReader(small), 5, map[string]string{"Origin": ""}); status != http.StatusForbidden || got["code"] != "terminal.origin_rejected" {
		t.Fatalf("upload without origin: %d %v", status, got)
	}
	resp := e.send("GET", path+"/download?path=/etc/hosts", nil, alice, map[string]string{"Origin": "", "Sec-Fetch-Site": "cross-site"})
	resp.Body.Close()
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("cross-site download: %d", resp.StatusCode)
	}
	// Malformed requests are refused and not recorded.
	e.expect(http.StatusBadRequest, "GET", path+"/download?path=etc/hosts", ``, alice)
	e.expect(http.StatusBadRequest, "GET", path+"/download?path=/etc/../hosts", ``, alice)
	if n := e.count(`SELECT count(*) FROM terminal_transfers`); n != 0 {
		t.Fatalf("%d recorded", n)
	}

	expectRefusal := func(name string, status int, code, result string, try func() (int, map[string]any)) {
		t.Helper()
		before := len(e.transfers(id))
		got, answer := try()
		if got != status || answer["code"] != code {
			t.Fatalf("%s: %d %v", name, got, answer)
		}
		list := e.transfers(id)
		if len(list) != before+1 || list[len(list)-1].Result != result {
			t.Fatalf("%s: recorded %+v", name, list)
		}
	}
	download := func(p string) func() (int, map[string]any) {
		return func() (int, map[string]any) {
			status, out, _ := e.do("GET", path+"/download?path="+p, ``, alice)
			return status, out
		}
	}
	uploadOf := func(size int64) func() (int, map[string]any) {
		return func() (int, map[string]any) {
			return e.upload(alice, id, "/tmp/x", bytes.NewReader(make([]byte, size)), size, nil)
		}
	}

	// The device's limits: one file, and the window in all.
	expectRefusal("upload over the file limit", http.StatusRequestEntityTooLarge, "terminal.transfer_too_large", "too_large", uploadOf(fullScope.MaxFileBytes+1))
	e.devs.set(func(f *fakeDevices) { f.content = make([]byte, fullScope.MaxFileBytes+1) })
	expectRefusal("download over the file limit", http.StatusRequestEntityTooLarge, "terminal.transfer_too_large", "too_large", download("/big"))
	e.devs.set(func(f *fakeDevices) { f.content = small })
	e.exec(`INSERT INTO terminal_transfers (request_id, device_id, username, user_id, direction, path, bytes, result, started_at)
		VALUES ($1, 3, 'alice', $2, 'download', '/earlier', $3, 'done', now())`, id, e.userID("alice"), fullScope.MaxWindowBytes-3)
	expectRefusal("over the window's quota", http.StatusRequestEntityTooLarge, "terminal.transfer_window_quota", "window_quota", uploadOf(5))
	e.exec(`DELETE FROM terminal_transfers WHERE path = '/earlier'`)

	// Refusals of the Edge are recorded with its code, before the body is sent.
	e.devs.set(func(f *fakeDevices) { f.fileErr = &devices.FileClosed{Reason: edgeproto.FileReasonExists} })
	expectRefusal("exists", http.StatusConflict, "terminal.transfer_exists", "exists", uploadOf(5))
	e.devs.set(func(f *fakeDevices) { f.fileErr = &devices.FileClosed{Reason: edgeproto.FileReasonPermission} })
	expectRefusal("permission", http.StatusForbidden, "terminal.transfer_permission_denied", "permission_denied", download("/etc/shadow"))
	e.devs.set(func(f *fakeDevices) { f.fileErr = devices.ErrNotConnected })
	expectRefusal("offline", http.StatusBadGateway, "terminal.transfer_device_offline", "device_offline", download("/etc/hosts"))
	e.devs.set(func(f *fakeDevices) { f.fileErr = nil })

	// The bytes or their digest differ from the Edge's: the transfer is corrupt, and a download is broken off.
	e.devs.set(func(f *fakeDevices) { f.badSum = true })
	expectRefusal("corrupt upload", http.StatusBadGateway, "terminal.transfer_corrupt", "corrupt", uploadOf(5))
	resp = e.startDownload(alice, id, "/etc/hosts")
	if _, err := io.ReadAll(resp.Body); err == nil {
		t.Fatal("a corrupt download looked complete")
	}
	resp.Body.Close()
	eventually(t, func() bool { return e.lastTransfer(id).Result == resultCorrupt })
	e.devs.set(func(f *fakeDevices) { f.badSum = false })

	// Two at a time per window.
	e.devs.set(func(f *fakeDevices) { f.content, f.hold = bytes.Repeat([]byte("a"), 100<<10), true })
	first, second := e.startDownload(alice, id, "/a"), e.startDownload(alice, id, "/b")
	expectRefusal("a third", http.StatusTooManyRequests, "terminal.transfer_too_many", "too_many_transfers", download("/c"))
	// A client that goes away cancels its transfer.
	first.Body.Close()
	eventually(t, func() bool {
		return e.count(`SELECT count(*) FROM terminal_transfers WHERE result = 'cancelled' AND path = '/a'`) == 1
	})
	second.Body.Close()
	eventually(t, func() bool {
		return e.count(`SELECT count(*) FROM terminal_transfers WHERE result = 'cancelled' AND path = '/b'`) == 1
	})
	e.devs.set(func(f *fakeDevices) { f.hold = false })
	pr, pw := io.Pipe()
	go func() {
		_, _ = pw.Write(make([]byte, 1000))
		time.Sleep(100 * time.Millisecond)
		_ = pw.CloseWithError(fmt.Errorf("the browser went away"))
	}()
	e.upload(alice, id, "/tmp/partial", pr, 5000, nil)
	eventually(t, func() bool {
		return e.count(`SELECT count(*) FROM terminal_transfers WHERE result = 'cancelled' AND path = '/tmp/partial'`) == 1
	})

	// A direction the device no longer allows, and one the window was not approved for.
	scope := fullScope
	scope.Download = false
	e.devs.setScope(&scope)
	expectRefusal("switched off", http.StatusForbidden, "terminal.transfer_disabled", "transfer_disabled", download("/etc/hosts"))
	e.devs.setScope(&fullScope)
	onlyDown := e.requested(alice, `"download":true`)
	e.expect(http.StatusOK, "POST", fmt.Sprintf("/api/v1/approvals/%d/approve", onlyDown), `{}`, bob)
	if status, got := e.upload(alice, onlyDown, "/tmp/x", bytes.NewReader(small), 5, nil); status != http.StatusForbidden || got["code"] != "terminal.transfer_not_approved" {
		t.Fatalf("not approved: %d %v", status, got)
	}
	if e.lastTransfer(onlyDown).Result != resultNotApproved {
		t.Fatalf("not recorded: %+v", e.transfers(onlyDown))
	}
	noFiles := e.requested(alice, "")
	e.expect(http.StatusOK, "POST", fmt.Sprintf("/api/v1/approvals/%d/approve", noFiles), `{}`, bob)
	e.expect(http.StatusForbidden, "GET", fmt.Sprintf("/api/v1/terminal/windows/%d/files", noFiles), ``, alice)

	// Every recorded transfer is audited as it was recorded.
	if n, audited := e.count(`SELECT count(*) FROM terminal_transfers`), len(e.audit("terminal.transfer")); n != audited {
		t.Fatalf("%d transfers, %d audited", n, audited)
	}
}

// The migration carries one-session terminals over: a window per session, and one per approved
// request that was never opened.
func TestMigrationBackfill(t *testing.T) {
	if testBase == "" {
		t.Skip("PICUS_TEST_DATABASE_URL is not set")
	}
	ctx := context.Background()
	dbURL, err := freshDatabase(ctx, "picus_test_terminal_migrate")
	if err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("pgx", dbURL)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	provider, err := goose.NewProvider(goose.DialectPostgres, db, os.DirFS("../store/migrations"), goose.WithAllowOutofOrder(true))
	if err != nil {
		t.Fatal(err)
	}
	const before, windows = 20261114110000, 20261115100000
	if _, err := provider.UpTo(ctx, before); err != nil {
		t.Fatal(err)
	}
	pool, err := pgxpool.New(ctx, dbURL)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	exec := func(sql string, args ...any) {
		t.Helper()
		if _, err := pool.Exec(ctx, sql, args...); err != nil {
			t.Fatal(err)
		}
	}
	request := func(status string, decidedAgo string) int64 {
		var id int64
		if err := pool.QueryRow(ctx, `INSERT INTO action_requests (action, params, steps, risk, device_id, device_name, reason, source,
			requested_by, requested_by_id, status, decided_by, decided_by_id, decided_at, expires_at, execute_by)
			VALUES ('terminal.open', '{"minutes":"30","user":"ops","shell":"/bin/bash","privileged":"true"}', '[]', 'high', 3, 'edge', 'why', 'manual',
			'alice', 7, $1, 'bob', 8, now() - $2::interval, now() + interval '1 day', now()) RETURNING id`, status, decidedAgo).Scan(&id); err != nil {
			t.Fatal(err)
		}
		return id
	}
	session := func(requestID int64, status string) {
		exec(`INSERT INTO terminal_sessions (request_id, device_id, device_name, username, user_id, approved_by, approved_by_id, login_user, shell,
			cols, rows, max_seconds, status, started_at, ended_at, end_reason, ended_by)
			VALUES ($1, 3, 'edge', 'alice', 7, 'bob', 8, 'ops', '/bin/bash', 80, 24, 1800, $2, now() - interval '5 minutes',
			CASE WHEN $2 = 'ended' THEN now() END, CASE WHEN $2 = 'ended' THEN 'exit' ELSE '' END, CASE WHEN $2 = 'ended' THEN 'alice' ELSE '' END)`,
			requestID, status)
	}
	done := request("succeeded", "1 hour")
	session(done, "ended")
	running := request("running", "10 minutes")
	session(running, "active")
	unopened := request("approved", "2 minutes")
	request("pending", "0 seconds")

	if _, err := provider.UpTo(ctx, windows); err != nil {
		t.Fatal(err)
	}
	type row struct {
		ended      bool
		reason     string
		privileged bool
		length     time.Duration
		status     string
		executeBy  bool
	}
	read := func(id int64) row {
		t.Helper()
		var r row
		var seconds float64
		if err := pool.QueryRow(ctx, `SELECT w.ended_at IS NOT NULL, w.end_reason, w.privileged, extract(epoch FROM w.expires_at - w.starts_at),
			r.status, r.execute_by = w.expires_at FROM terminal_windows w JOIN action_requests r ON r.id = w.request_id WHERE w.request_id = $1`, id).
			Scan(&r.ended, &r.reason, &r.privileged, &seconds, &r.status, &r.executeBy); err != nil {
			t.Fatalf("window of %d: %v", id, err)
		}
		r.length = time.Duration(seconds) * time.Second
		return r
	}
	if r := read(done); !r.ended || r.reason != "exit" || r.status != "succeeded" || !r.privileged {
		t.Fatalf("ended session %+v", r)
	}
	if r := read(running); r.ended || r.status != "approved" || !r.executeBy || r.length != 30*time.Minute {
		t.Fatalf("running session %+v", r)
	}
	if r := read(unopened); r.ended || r.status != "approved" || !r.executeBy || r.length != 30*time.Minute {
		t.Fatalf("unopened %+v", r)
	}
	var count int
	// Carried-over windows were approved before limits and recording choices: unlimited and recorded.
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM terminal_windows w JOIN action_requests r ON r.id = w.request_id
		WHERE w.max_transfers IS NULL AND r.terminal_max_transfers IS NULL AND w.recorded AND r.terminal_record`).Scan(&count); err != nil || count != 3 {
		t.Fatalf("%d windows %v", count, err)
	}
	// A window takes more than one session now, and a session can be opening.
	session(running, "ended")
	session(done, "opening")

	// Down undoes what it can: the running one runs again, and the tables are gone.
	if _, err := provider.DownTo(ctx, before); err != nil {
		t.Fatal(err)
	}
	var status string
	if err := pool.QueryRow(ctx, `SELECT status FROM action_requests WHERE id = $1`, running).Scan(&status); err != nil || status != "running" {
		t.Fatalf("after down %s %v", status, err)
	}
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM terminal_sessions WHERE request_id = $1 AND status = 'ended' AND end_reason = 'server_stopped'`, done).Scan(&count); err != nil || count != 1 {
		t.Fatalf("opening row after down: %d %v", count, err)
	}
	if _, err := provider.UpTo(ctx, windows); err != nil {
		t.Fatalf("up again: %v", err)
	}
}

func TestTransferLimit(t *testing.T) {
	e := newEnv(t, Options{})
	alice := e.login("alice", "operator")
	bob := e.login("bob", "operator")
	e.devs.set(func(f *fakeDevices) { f.content = []byte("hello") })
	approve := func(body string) int64 {
		id := e.requested(alice, `"upload":true,"download":true`)
		e.expect(http.StatusOK, "POST", fmt.Sprintf("/api/v1/approvals/%d/approve", id), body, bob)
		return id
	}
	get := func(cookie string, id int64, p string) (int, map[string]any) {
		resp := e.send("GET", fmt.Sprintf("/api/v1/terminal/windows/%d/download?path=%s", id, p), nil, cookie, nil)
		defer resp.Body.Close()
		raw, _ := io.ReadAll(resp.Body)
		var out map[string]any
		_ = json.Unmarshal(raw, &out)
		return resp.StatusCode, out
	}

	// By default there is no limit.
	free := approve(`{}`)
	if w := e.expect(http.StatusOK, "GET", fmt.Sprintf("/api/v1/terminal/windows/%d", free), ``, alice); w["max_transfers"] != nil || w["transfers_used"] != float64(0) {
		t.Fatalf("window %v", w)
	}
	for range 3 {
		if status, _ := get(alice, free, "/etc/hosts"); status != http.StatusOK {
			t.Fatalf("unlimited download %d", status)
		}
	}

	// A limit of 2: refusals, failures and listings do not use it up; two done transfers do.
	id := approve(`{"max_transfers":2}`)
	e.devs.set(func(f *fakeDevices) { f.fileErr = &devices.FileClosed{Reason: edgeproto.FileReasonNotFound} })
	get(alice, id, "/missing")
	e.devs.set(func(f *fakeDevices) { f.fileErr = nil })
	e.expect(http.StatusOK, "GET", fmt.Sprintf("/api/v1/terminal/windows/%d/files", id), ``, alice)
	e.upload(alice, id, "/tmp/x", bytes.NewReader(make([]byte, fullScope.MaxFileBytes+1)), fullScope.MaxFileBytes+1, nil)
	if status, _ := get(alice, id, "/etc/hosts"); status != http.StatusOK {
		t.Fatalf("first %d", status)
	}
	if status, got := e.upload(alice, id, "/tmp/y", bytes.NewReader([]byte("abc")), 3, nil); status != http.StatusCreated {
		t.Fatalf("second %d %v", status, got)
	}
	eventually(t, func() bool {
		return e.count(`SELECT count(*) FROM terminal_transfers WHERE request_id = $1 AND result = 'done'`, id) == 2
	})
	if status, got := get(alice, id, "/etc/hosts"); status != http.StatusForbidden || got["code"] != "terminal.transfer_limit_reached" {
		t.Fatalf("third %d %v", status, got)
	}
	if status, got := e.upload(alice, id, "/tmp/z", bytes.NewReader([]byte("abc")), 3, nil); status != http.StatusForbidden || got["code"] != "terminal.transfer_limit_reached" {
		t.Fatalf("third upload %d %v", status, got)
	}
	if e.lastTransfer(id).Result != resultLimitReached || len(e.audit("terminal.transfer")) != e.count(`SELECT count(*) FROM terminal_transfers`) {
		t.Fatalf("refusal not recorded: %+v", e.transfers(id))
	}
	if w := e.expect(http.StatusOK, "GET", fmt.Sprintf("/api/v1/terminal/windows/%d", id), ``, alice); w["max_transfers"] != float64(2) || w["transfers_used"] != float64(2) {
		t.Fatalf("window %v", w)
	}
	// Listing still works with the allowance used up.
	e.expect(http.StatusOK, "GET", fmt.Sprintf("/api/v1/terminal/windows/%d/files", id), ``, alice)

	// The last place goes to one of two requests at once; a running transfer holds it, a
	// cancelled one gives it back.
	last := approve(`{"max_transfers":1}`)
	e.devs.set(func(f *fakeDevices) { f.hold = true })
	type answer struct {
		resp *http.Response
	}
	answers := make(chan answer, 2)
	for _, p := range []string{"/a", "/b"} {
		go func() {
			answers <- answer{e.send("GET", fmt.Sprintf("/api/v1/terminal/windows/%d/download?path=%s", last, p), nil, alice, nil)}
		}()
	}
	a, b := <-answers, <-answers
	if a.resp.StatusCode == b.resp.StatusCode || (a.resp.StatusCode != http.StatusOK && b.resp.StatusCode != http.StatusOK) {
		t.Fatalf("statuses %d and %d", a.resp.StatusCode, b.resp.StatusCode)
	}
	running, refused := a.resp, b.resp
	if b.resp.StatusCode == http.StatusOK {
		running, refused = b.resp, a.resp
	}
	refused.Body.Close()
	if w := e.expect(http.StatusOK, "GET", fmt.Sprintf("/api/v1/terminal/windows/%d", last), ``, alice); w["transfers_used"] != float64(1) {
		t.Fatalf("running not counted: %v", w)
	}
	// While it runs, its row says so.
	var result string
	var endedAt *time.Time
	if err := testPool.QueryRow(context.Background(), `SELECT result, ended_at FROM terminal_transfers WHERE request_id = $1 AND path IN ('/a', '/b')`, last).
		Scan(&result, &endedAt); err != nil || result != resultRunning || endedAt != nil {
		t.Fatalf("running row %s %v %v", result, endedAt, err)
	}
	// Broken off after bytes moved, it still used up the allowance: aborting cannot be a way around it.
	running.Body.Close()
	eventually(t, func() bool {
		return e.count(`SELECT count(*) FROM terminal_transfers WHERE request_id = $1 AND result = 'cancelled' AND bytes > 0`, last) == 1
	})
	e.devs.set(func(f *fakeDevices) { f.hold = false })
	eventually(t, func() bool { return e.m.runningTransfers(last) == 0 })
	if status, got := get(alice, last, "/c"); status != http.StatusForbidden || got["code"] != "terminal.transfer_limit_reached" {
		t.Fatalf("after the aborted download %d %v", status, got)
	}
}

// An upload whose bytes all reached the Edge is recorded with the Edge's result even when the
// browser left; without a result it is uncertain. Both count.
func TestUploadEndsWithTheEdgesResult(t *testing.T) {
	saved := finishWait
	finishWait = 300 * time.Millisecond
	t.Cleanup(func() { finishWait = saved })
	e := newEnv(t, Options{})
	alice := e.login("alice", "operator")
	bob := e.login("bob", "operator")
	id := e.requested(alice, `"upload":true`)
	e.expect(http.StatusOK, "POST", fmt.Sprintf("/api/v1/approvals/%d/approve", id), `{"max_transfers":2}`, bob)
	gate, finishing := make(chan struct{}), make(chan struct{}, 1)
	e.devs.set(func(f *fakeDevices) { f.finishGate, f.finishing = gate, finishing })

	ctx, cancel := context.WithCancel(context.Background())
	req, _ := http.NewRequestWithContext(ctx, "POST", e.srv.URL+fmt.Sprintf("/api/v1/terminal/windows/%d/upload?path=/tmp/a", id), bytes.NewReader([]byte("whole")))
	req.Header.Set("Cookie", alice)
	req.Header.Set("Origin", e.srv.URL)
	go func() {
		if resp, err := http.DefaultClient.Do(req); err == nil {
			resp.Body.Close()
		}
	}()
	<-finishing // every byte is with the Edge
	cancel()    // the browser leaves
	time.Sleep(50 * time.Millisecond)
	close(gate) // the Edge puts the file in place
	eventually(t, func() bool { return len(e.transfers(id)) == 1 && e.transfers(id)[0].Result != resultRunning })
	if tr := e.transfers(id)[0]; tr.Result != resultDone || tr.Bytes != 5 {
		t.Fatalf("left after the body %+v", tr)
	}

	// The Edge never answers after the end of the data.
	e.devs.set(func(f *fakeDevices) { f.finishGate = make(chan struct{}) })
	if status, got := e.upload(alice, id, "/tmp/b", bytes.NewReader([]byte("abc")), 3, nil); status != http.StatusBadGateway || got["code"] != "terminal.transfer_uncertain" {
		t.Fatalf("silent Edge %d %v", status, got)
	}
	if tr := e.lastTransfer(id); tr.Result != resultUncertain || tr.Bytes != 3 {
		t.Fatalf("silent Edge %+v", tr)
	}
	if status, got := e.upload(alice, id, "/tmp/c", bytes.NewReader([]byte("abc")), 3, nil); status != http.StatusForbidden || got["code"] != "terminal.transfer_limit_reached" {
		t.Fatalf("both count: %d %v", status, got)
	}
}

// Rows whose end could not be written are ended by the watcher; listings take a place.
func TestStuckRowsAndListingPlaces(t *testing.T) {
	e := newEnv(t, Options{})
	alice := e.login("alice", "operator")
	bob := e.login("bob", "operator")
	id := e.approved(alice, bob)
	var sessionID, transferID int64
	if err := testPool.QueryRow(context.Background(), `INSERT INTO terminal_sessions (request_id, device_id, device_name, username, user_id, cols, rows, max_seconds, status)
		VALUES ($1, 3, 'edge-demo-01', 'alice', $2, 80, 24, 300, 'active') RETURNING id`, id, e.userID("alice")).Scan(&sessionID); err != nil {
		t.Fatal(err)
	}
	if err := testPool.QueryRow(context.Background(), `INSERT INTO terminal_transfers (request_id, device_id, username, user_id, direction, path, bytes, result, started_at)
		VALUES ($1, 3, 'alice', $2, 'download', '/lost', 0, 'running', now()) RETURNING id`, id, e.userID("alice")).Scan(&transferID); err != nil {
		t.Fatal(err)
	}
	if s := e.waitEnded(sessionID); s.EndReason != reasonServerStopped || s.EndedBy != "system" {
		t.Fatalf("stuck session %+v", s)
	}
	eventually(t, func() bool { return e.lastTransfer(id).Result == resultUncertain })
	if rows := e.audit("terminal.transfer"); len(rows) != 1 || rows[0].detail["result"] != resultUncertain {
		t.Fatalf("audit %+v", rows)
	}

	// Two transfers running: a listing has to wait its turn.
	e.devs.set(func(f *fakeDevices) { f.content, f.hold = bytes.Repeat([]byte("a"), 100<<10), true })
	first, second := e.startDownload(alice, id, "/a"), e.startDownload(alice, id, "/b")
	defer first.Body.Close()
	defer second.Body.Close()
	if got := e.expect(http.StatusTooManyRequests, "GET", fmt.Sprintf("/api/v1/terminal/windows/%d/files", id), ``, alice); got["code"] != "terminal.transfer_too_many" {
		t.Fatalf("listing %v", got)
	}
}

// The Edge committed the upload and never learned how it ended: that is not a failure, the file
// may be in place, and it uses up the window's allowance.
func TestUploadTheEdgeCouldNotConfirm(t *testing.T) {
	e := newEnv(t, Options{})
	alice := e.login("alice", "operator")
	bob := e.login("bob", "operator")
	id := e.requested(alice, `"upload":true`)
	e.expect(http.StatusOK, "POST", fmt.Sprintf("/api/v1/approvals/%d/approve", id), `{"max_transfers":1}`, bob)
	e.devs.set(func(f *fakeDevices) { f.finishErr = &devices.FileClosed{Reason: edgeproto.FileReasonUncertain} })
	if status, got := e.upload(alice, id, "/tmp/a", bytes.NewReader([]byte("abc")), 3, nil); status != http.StatusBadGateway || got["code"] != "terminal.transfer_uncertain" {
		t.Fatalf("unconfirmed upload %d %v", status, got)
	}
	if tr := e.lastTransfer(id); tr.Result != resultUncertain || tr.Bytes != 3 {
		t.Fatalf("unconfirmed upload %+v", tr)
	}
	if rows := e.audit("terminal.transfer"); len(rows) != 1 || rows[0].detail["result"] != resultUncertain || rows[0].detail["file_in_place"] != "unknown" {
		t.Fatalf("audit %+v", rows)
	}
	if status, got := e.upload(alice, id, "/tmp/b", bytes.NewReader([]byte("abc")), 3, nil); status != http.StatusForbidden || got["code"] != "terminal.transfer_limit_reached" {
		t.Fatalf("it counts: %d %v", status, got)
	}
}

// A window ended after a listing passed its checks and before it took its place: the listing
// must not reach the Edge.
func TestListingOfAWindowEndedMeanwhile(t *testing.T) {
	withoutWatcher(t)
	e := newEnv(t, Options{})
	alice := e.login("alice", "operator")
	bob := e.login("bob", "operator")
	id := e.approved(alice, bob)
	e.devs.set(func(f *fakeDevices) {
		f.onDevices = func() {
			if _, ok, err := e.m.void(context.Background(), id, windowScopeChanged, actorSystem); err != nil || !ok {
				t.Errorf("void: %v %v", ok, err)
			}
		}
	})
	if got := e.expect(http.StatusConflict, "GET", fmt.Sprintf("/api/v1/terminal/windows/%d/files", id), ``, alice); got["code"] != "terminal.window_not_active" {
		t.Fatalf("listing %v", got)
	}
	e.devs.set(func(f *fakeDevices) {
		if len(f.files) != 0 {
			t.Errorf("the Edge was asked: %+v", f.files[0].open)
		}
	})
	if n := e.m.runningTransfers(id); n != 0 {
		t.Fatalf("%d places left taken", n)
	}
}
