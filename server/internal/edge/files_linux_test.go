//go:build linux

package edge

import (
	"bufio"
	"bytes"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"golang.org/x/sys/unix"

	"picus/internal/edgeproto"
)

// pipeSpawner runs a helper body in this process over in-memory pipes; kill closes the pipes,
// which ends the body's reads and writes.
type pipeSpawner struct {
	body   func(in io.Reader, out io.Writer, stop <-chan struct{})
	spawns atomic.Int32
}

var errKilled = errors.New("killed")

func (p *pipeSpawner) spawn(cfg TerminalConfig) (*helperProcess, error) {
	p.spawns.Add(1)
	inR, inW := io.Pipe()
	outR, outW := io.Pipe()
	exited, stop := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(exited)
		p.body(inR, outW, stop)
		outW.Close()
		inR.CloseWithError(errKilled)
	}()
	var once sync.Once
	return &helperProcess{stdin: inW, stdout: outR, exited: exited, kill: func() {
		once.Do(func() {
			close(stop)
			inW.Close()
			inR.CloseWithError(errKilled)
			outW.CloseWithError(errKilled)
			outR.CloseWithError(errKilled)
			<-exited
		})
	}}, nil
}

// realHelper is the helper body the Edge's binary runs.
func realHelper() *pipeSpawner {
	return &pipeSpawner{body: func(in io.Reader, out io.Writer, _ <-chan struct{}) { RunFileHelper(in, out) }}
}

func fileTerminal(home string) TerminalConfig {
	cfg := testTerminal
	cfg.AllowUpload, cfg.AllowDownload = true, true
	cfg.MaxFileBytes, cfg.MaxWindowBytes = 1<<20, 4<<20
	cfg.home = home
	return cfg
}

func fileScript(t *testing.T, cfg TerminalConfig, sp helperSpawnFunc, script func(tt *termTunnel)) {
	t.Helper()
	tunnelScripts(t, func(a *Agent) { a.Terminal = cfg; a.spawn = (&fakeSpawner{}).spawn; a.fileSpawn = sp }, script)
}

func fopen(op, p string) edgeproto.FileOpen {
	return edgeproto.FileOpen{Window: "w1", RemainingSeconds: 60, User: testTerminal.User, Shell: testTerminal.Shell, Op: op, Path: p, Chunk: edgeproto.FileMaxChunk}
}

func fupload(p string, size int64, overwrite bool) edgeproto.FileOpen {
	o := fopen(edgeproto.FileOpUpload, p)
	o.Size, o.Overwrite = size, overwrite
	return o
}

func (tt *termTunnel) expectFileClose(id, reason string) edgeproto.FileClose {
	tt.t.Helper()
	env := tt.next()
	var closed edgeproto.FileClose
	_ = json.Unmarshal(env.Payload, &closed)
	if env.Type != edgeproto.TypeFileClose || env.ID != id || closed.Reason != reason {
		tt.t.Fatalf("got %s %s %s, want file.close %s %s", env.Type, env.ID, env.Payload, id, reason)
	}
	return closed
}

// fetch opens a download or list and reads it to its end, acknowledging every frame.
func (tt *termTunnel) fetch(id string, o edgeproto.FileOpen) (opened *edgeproto.FileOpened, data []byte, closed edgeproto.FileClose) {
	tt.t.Helper()
	tt.send(edgeproto.TypeFileOpen, id, o)
	for {
		env := tt.next()
		if env.ID != id {
			tt.t.Fatalf("frame %s of stream %s", env.Type, env.ID)
		}
		switch env.Type {
		case edgeproto.TypeFileOpened:
			opened = &edgeproto.FileOpened{}
			_ = json.Unmarshal(env.Payload, opened)
		case edgeproto.TypeFileData:
			var d edgeproto.FileData
			_ = json.Unmarshal(env.Payload, &d)
			if len(d.Data) > edgeproto.FileMaxChunk {
				tt.t.Fatalf("frame of %d bytes", len(d.Data))
			}
			data = append(data, d.Data...)
			tt.send(edgeproto.TypeFileAck, id, edgeproto.FileAck{Bytes: len(d.Data)})
		case edgeproto.TypeFileClose:
			_ = json.Unmarshal(env.Payload, &closed)
			return opened, data, closed
		default:
			tt.t.Fatalf("unexpected %s", env.Type)
		}
	}
}

// upload sends data in frames of chunk bytes, keeping within the window as a server must.
func (tt *termTunnel) upload(id string, o edgeproto.FileOpen, data []byte, chunk int) edgeproto.FileClose {
	tt.t.Helper()
	tt.send(edgeproto.TypeFileOpen, id, o)
	var closed edgeproto.FileClose
	env := tt.next()
	if env.Type == edgeproto.TypeFileClose {
		_ = json.Unmarshal(env.Payload, &closed)
		return closed
	}
	if env.Type != edgeproto.TypeFileOpened || env.ID != id {
		tt.t.Fatalf("got %s %s, want file.opened", env.Type, env.ID)
	}
	unacked, off, sentEOF := 0, 0, false
	for {
		for !sentEOF {
			n := min(chunk, len(data)-off)
			if n > 0 && unacked+n > edgeproto.FileWindow {
				break
			}
			last := off+n == len(data)
			tt.send(edgeproto.TypeFileData, id, edgeproto.FileData{Data: data[off : off+n], EOF: last})
			unacked, off, sentEOF = unacked+n, off+n, last
		}
		env := tt.next()
		switch env.Type {
		case edgeproto.TypeFileAck:
			var ack edgeproto.FileAck
			_ = json.Unmarshal(env.Payload, &ack)
			unacked -= ack.Bytes
		case edgeproto.TypeFileClose:
			_ = json.Unmarshal(env.Payload, &closed)
			return closed
		default:
			tt.t.Fatalf("unexpected %s", env.Type)
		}
	}
}

func sha(b []byte) string {
	s := sha256.Sum256(b)
	return hex.EncodeToString(s[:])
}

// leftovers lists the temporary upload files in dir.
func leftovers(t *testing.T, dir string) []string {
	t.Helper()
	names, _ := filepath.Glob(filepath.Join(dir, ".*.picus-part"))
	return names
}

func TestFileTransferSwitches(t *testing.T) {
	dir := t.TempDir()
	for name, c := range map[string]struct {
		cfg     TerminalConfig
		op      string
		path    string
		refusal string
	}{
		"terminal off":  {TerminalConfig{}, edgeproto.FileOpList, "", edgeproto.FileReasonDisabled},
		"upload off":    {func() TerminalConfig { c := fileTerminal(dir); c.AllowUpload = false; return c }(), edgeproto.FileOpUpload, dir + "/x", edgeproto.FileReasonTransferDisabled},
		"download off":  {func() TerminalConfig { c := fileTerminal(dir); c.AllowDownload = false; return c }(), edgeproto.FileOpDownload, dir + "/x", edgeproto.FileReasonTransferDisabled},
		"list both off": {func() TerminalConfig { c := fileTerminal(dir); c.AllowUpload, c.AllowDownload = false, false; return c }(), edgeproto.FileOpList, "", edgeproto.FileReasonTransferDisabled},
	} {
		t.Run(name, func(t *testing.T) {
			sp := realHelper()
			fileScript(t, c.cfg, sp.spawn, func(tt *termTunnel) {
				if s := tt.facts.Terminal; s.Upload != c.cfg.AllowUpload || s.Download != c.cfg.AllowDownload || s.MaxFileBytes != c.cfg.MaxFileBytes {
					t.Errorf("facts.terminal = %+v", s)
				}
				tt.send(edgeproto.TypeFileOpen, "f1", fopen(c.op, c.path))
				tt.expectFileClose("f1", c.refusal)
			})
			if sp.spawns.Load() != 0 {
				t.Fatal("a helper was started")
			}
		})
	}
	// One direction is enough to browse.
	cfg := fileTerminal(dir)
	cfg.AllowUpload = false
	fileScript(t, cfg, realHelper().spawn, func(tt *termTunnel) {
		if _, _, closed := tt.fetch("f1", fopen(edgeproto.FileOpList, "")); closed.Reason != edgeproto.FileReasonDone {
			t.Errorf("list with download only: %+v", closed)
		}
	})
}

func TestFileOpenRules(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "big"), make([]byte, 1<<20+1), 0o644); err != nil {
		t.Fatal(err)
	}
	cfg := fileTerminal(dir)
	cfg.MaxWindowBytes = 1<<20 + 1<<19
	sp := realHelper()
	fileScript(t, cfg, sp.spawn, func(tt *termTunnel) {
		for i, p := range []string{"relative", dir + "/a/../b", dir + "/", "/a\x00b", "/" + strings.Repeat("a", edgeproto.FileMaxPath), "", "/", dir + "//x"} {
			id := "p" + strconv.Itoa(i)
			tt.send(edgeproto.TypeFileOpen, id, fopen(edgeproto.FileOpDownload, p))
			tt.expectFileClose(id, edgeproto.FileReasonInvalidPath)
		}
		bad := fopen(edgeproto.FileOpList, "")
		bad.User = "bob"
		tt.send(edgeproto.TypeFileOpen, "scope", bad)
		tt.expectFileClose("scope", edgeproto.FileReasonScopeChanged)
		for i, o := range []edgeproto.FileOpen{
			{Chunk: edgeproto.FileMaxChunk, RemainingSeconds: 60, User: "alice", Shell: "/bin/sh", Op: "list"},
			{Chunk: edgeproto.FileMaxChunk, Window: "w1", User: "alice", Shell: "/bin/sh", Op: "list"},
			{Chunk: edgeproto.FileMaxChunk, Window: "w1", RemainingSeconds: 60, Shell: "/bin/sh", Op: "list"},
			{Chunk: edgeproto.FileMaxChunk, Window: "w1", RemainingSeconds: 60, User: "alice", Shell: "/bin/sh", Op: "delete", Path: dir},
			{Chunk: edgeproto.FileMaxChunk, Window: "w1", RemainingSeconds: 60, User: "alice", Shell: "/bin/sh", Op: "upload", Path: dir + "/n", Size: -1},
		} {
			id := "r" + strconv.Itoa(i)
			tt.send(edgeproto.TypeFileOpen, id, o)
			tt.expectFileClose(id, edgeproto.FileReasonBadRequest)
		}
		// Every peer of protocol 1 names its chunk; one that does not is not served with a guess.
		unnamed := fopen(edgeproto.FileOpList, dir)
		unnamed.Chunk = 0
		tt.send(edgeproto.TypeFileOpen, "no-chunk", unnamed)
		tt.expectFileClose("no-chunk", edgeproto.FileReasonProtocol)
		if sp.spawns.Load() != 0 {
			t.Fatal("a helper was started for a refused open")
		}
		tt.send(edgeproto.TypeFileOpen, "big-up", fupload(dir+"/up", 1<<20+1, false))
		tt.expectFileClose("big-up", edgeproto.FileReasonTooLarge)
		if _, data, closed := tt.fetch("big-down", fopen(edgeproto.FileOpDownload, dir+"/big")); closed.Reason != edgeproto.FileReasonTooLarge || len(data) != 0 {
			t.Errorf("download over the file limit: %+v, %d bytes", closed, len(data))
		}
		// The window's quota: 1 MiB moves, the next 1 MiB does not fit into 1.5 MiB.
		data := make([]byte, 1<<20)
		if closed := tt.upload("u1", fupload(dir+"/u1", int64(len(data)), false), data, edgeproto.FileMaxChunk); closed.Reason != edgeproto.FileReasonDone {
			t.Fatalf("first upload: %+v", closed)
		}
		tt.send(edgeproto.TypeFileOpen, "u2", fupload(dir+"/u2", int64(len(data)), false))
		tt.expectFileClose("u2", edgeproto.FileReasonWindowQuota)
		if _, _, closed := tt.fetch("d1", fopen(edgeproto.FileOpDownload, dir+"/u1")); closed.Reason != edgeproto.FileReasonWindowQuota {
			t.Errorf("download over the window quota: %+v", closed)
		}
		// Another window has its own quota.
		other := fupload(dir+"/u3", int64(len(data)), false)
		other.Window = "w2"
		if closed := tt.upload("u3", other, data, edgeproto.FileMaxChunk); closed.Reason != edgeproto.FileReasonDone {
			t.Errorf("upload in another window: %+v", closed)
		}
	})
}

func TestFileUploadAndDownload(t *testing.T) {
	dir := t.TempDir()
	data := make([]byte, 3*edgeproto.FileWindow+12345)
	_, _ = rand.Read(data)
	cfg := fileTerminal(dir)
	cfg.MaxFileBytes, cfg.MaxWindowBytes = 16<<20, 64<<20
	fileScript(t, cfg, realHelper().spawn, func(tt *termTunnel) {
		// Full-size frames: they must get through the tunnel's read limit.
		closed := tt.upload("u1", fupload(dir+"/f", int64(len(data)), false), data, edgeproto.FileMaxChunk)
		if closed.Reason != edgeproto.FileReasonDone || closed.Bytes != int64(len(data)) || closed.SHA256 != sha(data) {
			t.Fatalf("upload: %+v, want %d bytes %s", closed, len(data), sha(data))
		}
		got, err := os.ReadFile(dir + "/f")
		if err != nil || !bytes.Equal(got, data) {
			t.Fatalf("file on disk differs (%v)", err)
		}
		if l := leftovers(t, dir); len(l) != 0 {
			t.Errorf("left behind: %v", l)
		}
		opened, back, closed := tt.fetch("d1", fopen(edgeproto.FileOpDownload, dir+"/f"))
		if opened == nil || opened.Size != int64(len(data)) || closed.Reason != edgeproto.FileReasonDone ||
			closed.Bytes != int64(len(data)) || closed.SHA256 != sha(data) || !bytes.Equal(back, data) {
			t.Fatalf("download: opened %+v, close %+v, %d bytes", opened, closed, len(back))
		}
		// An empty file is one EOF frame.
		if closed := tt.upload("u2", fupload(dir+"/empty", 0, false), nil, 1); closed.Reason != edgeproto.FileReasonDone || closed.SHA256 != sha(nil) {
			t.Errorf("empty upload: %+v", closed)
		}
		// Too big a frame breaks the protocol.
		tt.send(edgeproto.TypeFileOpen, "u3", fupload(dir+"/g", 100, false))
		if env := tt.next(); env.Type != edgeproto.TypeFileOpened {
			t.Fatalf("got %s", env.Type)
		}
		tt.send(edgeproto.TypeFileData, "u3", edgeproto.FileData{Data: make([]byte, edgeproto.FileMaxChunk+1)})
		tt.expectFileClose("u3", edgeproto.FileReasonProtocol)
	})
	if l := leftovers(t, dir); len(l) != 0 {
		t.Errorf("left behind: %v", l)
	}
	if _, err := os.Stat(dir + "/g"); err == nil {
		t.Error("a broken upload was put in place")
	}
}

func TestFileUploadShortOrCancelledLeavesNothing(t *testing.T) {
	dir := t.TempDir()
	fileScript(t, fileTerminal(dir), realHelper().spawn, func(tt *termTunnel) {
		closed := tt.upload("u1", fupload(dir+"/short", 100, false), make([]byte, 50), 50)
		if closed.Reason != edgeproto.FileReasonSizeMismatch {
			t.Errorf("short upload: %+v", closed)
		}
		closed = tt.upload("u2", fupload(dir+"/long", 10, false), make([]byte, 20), 20)
		if closed.Reason != edgeproto.FileReasonSizeMismatch {
			t.Errorf("long upload: %+v", closed)
		}
		tt.send(edgeproto.TypeFileOpen, "u3", fupload(dir+"/cancelled", 100, false))
		if env := tt.next(); env.Type != edgeproto.TypeFileOpened {
			t.Fatalf("got %s", env.Type)
		}
		tt.send(edgeproto.TypeFileData, "u3", edgeproto.FileData{Data: make([]byte, 60)})
		tt.next() // its ack
		tt.send(edgeproto.TypeFileClose, "u3", edgeproto.FileClose{Reason: edgeproto.FileReasonCancelled})
		if !tt.quiet(300 * time.Millisecond) {
			t.Error("a cancel was answered")
		}
	})
	entries, _ := os.ReadDir(dir)
	if len(entries) != 0 {
		t.Errorf("left behind: %v", entries)
	}
}

func TestFileUploadOverwrite(t *testing.T) {
	dir := t.TempDir()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	must(os.WriteFile(dir+"/target", []byte("orig"), 0o644))
	must(os.Symlink(dir+"/target", dir+"/link"))
	must(os.WriteFile(dir+"/plain", []byte("old"), 0o600))
	must(os.Mkdir(dir+"/sub", 0o755))
	must(unix.Mkfifo(dir+"/fifo", 0o644))
	fileScript(t, fileTerminal(dir), realHelper().spawn, func(tt *termTunnel) {
		for _, p := range []string{"/plain", "/link", "/sub", "/fifo"} {
			tt.send(edgeproto.TypeFileOpen, "x"+p, fupload(dir+p, 3, false))
			tt.expectFileClose("x"+p, edgeproto.FileReasonExists)
		}
		for _, p := range []string{"/sub", "/fifo"} {
			tt.send(edgeproto.TypeFileOpen, "y"+p, fupload(dir+p, 3, true))
			tt.expectFileClose("y"+p, edgeproto.FileReasonNotRegular)
		}
		for _, p := range []string{"/plain", "/link"} {
			if closed := tt.upload("z"+p, fupload(dir+p, 3, true), []byte("new"), 3); closed.Reason != edgeproto.FileReasonDone {
				t.Errorf("overwrite %s: %+v", p, closed)
			}
		}
		tt.send(edgeproto.TypeFileOpen, "nodir", fupload(dir+"/missing/f", 3, false))
		tt.expectFileClose("nodir", edgeproto.FileReasonNotFound)
	})
	if got, _ := os.ReadFile(dir + "/plain"); string(got) != "new" {
		t.Errorf("plain = %q", got)
	}
	// A private file stays private when replaced.
	if info, err := os.Stat(dir + "/plain"); err != nil || info.Mode().Perm() != 0o600 {
		t.Errorf("plain is now %v (%v)", info.Mode(), err)
	}
	// The link itself was replaced; what it pointed at is untouched.
	if info, err := os.Lstat(dir + "/link"); err != nil || !info.Mode().IsRegular() {
		t.Errorf("link is still %v (%v)", info.Mode(), err)
	}
	if got, _ := os.ReadFile(dir + "/link"); string(got) != "new" {
		t.Errorf("link = %q", got)
	}
	if got, _ := os.ReadFile(dir + "/target"); string(got) != "orig" {
		t.Errorf("the link's target was written: %q", got)
	}
	if l := leftovers(t, dir); len(l) != 0 {
		t.Errorf("left behind: %v", l)
	}
}

func TestFileNonRegularRefusedWithoutBlocking(t *testing.T) {
	dir := t.TempDir()
	if err := unix.Mkfifo(dir+"/fifo", 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(dir+"/file", []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(dir+"/fifo", dir+"/to-fifo"); err != nil {
		t.Fatal(err)
	}
	fileScript(t, fileTerminal(dir), realHelper().spawn, func(tt *termTunnel) {
		start := time.Now()
		for i, c := range []struct{ op, path string }{
			{edgeproto.FileOpDownload, dir + "/fifo"},
			{edgeproto.FileOpDownload, dir + "/to-fifo"},
			{edgeproto.FileOpDownload, "/dev/null"},
			{edgeproto.FileOpDownload, dir},
			{edgeproto.FileOpList, dir + "/file"},
			{edgeproto.FileOpList, dir + "/fifo"},
		} {
			id := "n" + strconv.Itoa(i)
			tt.send(edgeproto.TypeFileOpen, id, fopen(c.op, c.path))
			tt.expectFileClose(id, edgeproto.FileReasonNotRegular)
		}
		if d := time.Since(start); d > 3*time.Second {
			t.Errorf("refusals took %v", d)
		}
		tt.send(edgeproto.TypeFileOpen, "missing", fopen(edgeproto.FileOpDownload, dir+"/nope"))
		tt.expectFileClose("missing", edgeproto.FileReasonNotFound)
	})
}

func TestFileList(t *testing.T) {
	dir := t.TempDir()
	_ = os.WriteFile(dir+"/a.txt", []byte("hello"), 0o640)
	_ = os.Mkdir(dir+"/sub", 0o755)
	_ = os.Symlink("sub", dir+"/to-sub")
	_ = os.Symlink("nothing", dir+"/broken")
	_ = unix.Mkfifo(dir+"/fifo", 0o600)
	fileScript(t, fileTerminal(dir), realHelper().spawn, func(tt *termTunnel) {
		opened, data, closed := tt.fetch("l1", fopen(edgeproto.FileOpList, ""))
		if opened == nil || opened.Path != dir || closed.Reason != edgeproto.FileReasonDone || closed.Truncated || closed.Bytes != int64(len(data)) {
			t.Fatalf("list: opened %+v close %+v", opened, closed)
		}
		got := map[string]edgeproto.FileEntry{}
		sc := bufio.NewScanner(bytes.NewReader(data))
		for sc.Scan() {
			var e edgeproto.FileEntry
			if err := json.Unmarshal(sc.Bytes(), &e); err != nil {
				t.Fatalf("line %q: %v", sc.Text(), err)
			}
			got[e.Name] = e
		}
		want := map[string][3]string{
			"a.txt": {"file", "", "-rw-r-----"}, "sub": {"dir", "", "drwxr-xr-x"},
			"to-sub": {"link", "dir", ""}, "broken": {"link", "", ""}, "fifo": {"other", "", "prw-------"},
		}
		if len(got) != len(want) {
			t.Errorf("entries %v", got)
		}
		for name, w := range want {
			e := got[name]
			if e.Kind != w[0] || e.LinkKind != w[1] || (w[2] != "" && e.Mode != w[2]) {
				t.Errorf("%s = %+v, want %v", name, e, w)
			}
		}
		if got["a.txt"].Size != 5 || got["a.txt"].MTime == 0 {
			t.Errorf("a.txt = %+v", got["a.txt"])
		}
	})
}

func TestFileListTruncated(t *testing.T) {
	dir := t.TempDir()
	for i := range edgeproto.FileListMax + 3 {
		if err := os.WriteFile(filepath.Join(dir, strconv.Itoa(i)), nil, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	fileScript(t, fileTerminal(dir), realHelper().spawn, func(tt *termTunnel) {
		_, data, closed := tt.fetch("l1", fopen(edgeproto.FileOpList, dir))
		if lines := bytes.Count(data, []byte("\n")); closed.Reason != edgeproto.FileReasonDone || !closed.Truncated || lines != edgeproto.FileListMax {
			t.Errorf("close %+v with %d entries", closed, lines)
		}
	})
}

// endless announces size and then writes zeros until the pipe breaks.
func endless(size int64) func(in io.Reader, out io.Writer, stop <-chan struct{}) {
	return func(in io.Reader, out io.Writer, _ <-chan struct{}) {
		_, _ = readLine(bufio.NewReader(in), 1<<16)
		_, _ = io.WriteString(out, `{"size":`+strconv.FormatInt(size, 10)+"}\n")
		buf := make([]byte, 8<<10)
		for {
			if _, err := out.Write(buf); err != nil {
				return
			}
		}
	}
}

// stuck reads its request and then nothing more, like a helper whose user stopped it.
func stuck(header string) func(in io.Reader, out io.Writer, stop <-chan struct{}) {
	return func(in io.Reader, out io.Writer, stop <-chan struct{}) {
		_, _ = readLine(bufio.NewReader(in), 1<<16)
		if header != "" {
			_, _ = io.WriteString(out, header+"\n")
		}
		<-stop
	}
}

func TestFileWindowExpiresShellsAndTransfers(t *testing.T) {
	cfg := fileTerminal(t.TempDir())
	cfg.MaxFileBytes, cfg.MaxWindowBytes = 64<<20, 64<<20
	sp := &pipeSpawner{body: endless(64 << 20)}
	fileScript(t, cfg, sp.spawn, func(tt *termTunnel) {
		start := time.Now()
		tt.send(edgeproto.TypeTermOpen, "t1", open(80, 24, 1))
		tt.expectOpened("t1")
		dl := fopen(edgeproto.FileOpDownload, "/x")
		dl.RemainingSeconds = 3600 // asks for more; the window keeps its earlier deadline
		tt.send(edgeproto.TypeFileOpen, "f1", dl)
		ended := map[string]string{}
		for len(ended) < 2 {
			env := tt.next()
			switch env.Type {
			case edgeproto.TypeTermClose, edgeproto.TypeFileClose:
				var c struct{ Reason string }
				_ = json.Unmarshal(env.Payload, &c)
				ended[env.ID] = c.Reason
			}
		}
		if ended["t1"] != edgeproto.TermReasonWindowExpired || ended["f1"] != edgeproto.FileReasonExpired {
			t.Errorf("ended %v", ended)
		}
		if d := time.Since(start); d > 3*time.Second {
			t.Errorf("ended after %v", d)
		}
		tt.send(edgeproto.TypeFileOpen, "f2", fopen(edgeproto.FileOpList, ""))
		tt.expectFileClose("f2", edgeproto.FileReasonExpired)
	})
}

// TestWindowSurvivesTunnel: a new tunnel cannot reset a window's clock.
func TestWindowSurvivesTunnel(t *testing.T) {
	sp := &fakeSpawner{}
	var start time.Time
	tunnelScripts(t, func(a *Agent) { a.Terminal = testTerminal; a.spawn = sp.spawn },
		func(tt *termTunnel) {
			start = time.Now()
			tt.send(edgeproto.TypeTermOpen, "t1", open(80, 24, 2))
			tt.expectOpened("t1")
		},
		func(tt *termTunnel) {
			tt.send(edgeproto.TypeTermOpen, "t2", open(80, 24, 3600))
			tt.expectOpened("t2")
			tt.expectClose("t2", edgeproto.TermReasonWindowExpired)
			if d := time.Since(start); d > 3*time.Second {
				t.Errorf("window lasted %v after a reconnect", d)
			}
		})
}

func TestFileStreamLimit(t *testing.T) {
	sp := &pipeSpawner{body: stuck(`{"size":10}`)}
	fileScript(t, fileTerminal(t.TempDir()), sp.spawn, func(tt *termTunnel) {
		for i := range edgeproto.FileMaxStreams {
			id := "f" + strconv.Itoa(i)
			o := fopen(edgeproto.FileOpDownload, "/x")
			o.Window = "w" + strconv.Itoa(i%2)
			tt.send(edgeproto.TypeFileOpen, id, o)
			if env := tt.next(); env.Type != edgeproto.TypeFileOpened {
				t.Fatalf("got %s %s", env.Type, env.Payload)
			}
		}
		tt.send(edgeproto.TypeFileOpen, "more", fopen(edgeproto.FileOpDownload, "/x"))
		tt.expectFileClose("more", edgeproto.FileReasonTooMany)
		tt.send(edgeproto.TypeFileClose, "f0", edgeproto.FileClose{Reason: edgeproto.FileReasonCancelled})
		deadline := time.Now().Add(5 * time.Second)
		for {
			tt.send(edgeproto.TypeFileOpen, "again", fopen(edgeproto.FileOpDownload, "/x"))
			if env := tt.next(); env.Type == edgeproto.TypeFileOpened {
				break
			}
			if time.Now().After(deadline) {
				t.Fatal("a cancelled stream did not free its place")
			}
			time.Sleep(20 * time.Millisecond)
		}
	})
}

// TestFileUploadOverrun: a helper that stops reading stops the acks; a server that keeps sending
// past the window breaks the protocol, and the tunnel's read loop never blocks on it.
func TestFileUploadOverrun(t *testing.T) {
	sp := &pipeSpawner{body: stuck(`{}`)}
	cfg := fileTerminal(t.TempDir())
	cfg.MaxFileBytes, cfg.MaxWindowBytes = 16<<20, 64<<20
	fileScript(t, cfg, sp.spawn, func(tt *termTunnel) {
		tt.send(edgeproto.TypeFileOpen, "u1", fupload("/x", 8<<20, false))
		if env := tt.next(); env.Type != edgeproto.TypeFileOpened {
			t.Fatalf("got %s", env.Type)
		}
		chunk := make([]byte, edgeproto.FileMaxChunk)
		for range edgeproto.FileWindow/edgeproto.FileMaxChunk + 2 {
			tt.send(edgeproto.TypeFileData, "u1", edgeproto.FileData{Data: chunk})
		}
		// The read loop still answers requests.
		tt.send(edgeproto.TypeRequest, "r1", edgeproto.Request{Method: edgeproto.MethodPing})
		got := map[string]bool{}
		for !got["r1"] || !got["u1"] {
			env := tt.next()
			if env.Type == edgeproto.TypeFileAck {
				t.Fatal("acknowledged bytes the helper never took")
			}
			if env.Type == edgeproto.TypeFileClose {
				var c edgeproto.FileClose
				_ = json.Unmarshal(env.Payload, &c)
				if c.Reason != edgeproto.FileReasonProtocol {
					t.Errorf("close %+v", c)
				}
			}
			got[env.ID] = true
		}
	})
}

func TestFileMisbehavingHelper(t *testing.T) {
	cfg := fileTerminal(t.TempDir())
	for name, c := range map[string]struct {
		op     string
		body   string // what the helper writes, whatever it is asked
		reason string
		bytes  int // relayed at most
	}{
		"more than announced": {"download", `{"size":10}` + "\n" + strings.Repeat("x", 5000), edgeproto.FileReasonIO, 10},
		"less than announced": {"download", `{"size":100}` + "\n" + "short", edgeproto.FileReasonSizeMismatch, 5},
		"over the file limit": {"download", `{"size":` + strconv.Itoa(1<<20+1) + "}\n" + strings.Repeat("x", 100), edgeproto.FileReasonTooLarge, 0},
		"negative size":       {"download", `{"size":-1}` + "\n", edgeproto.FileReasonIO, 0},
		"garbage header":      {"download", "\x00\x01garbage\n", edgeproto.FileReasonIO, 0},
		"no header":           {"download", "", edgeproto.FileReasonIO, 0},
		"huge header":         {"download", strings.Repeat("{", 100000), edgeproto.FileReasonIO, 0},
		"unknown reason":      {"download", `{"error":"all_good"}` + "\n", edgeproto.FileReasonIO, 0},
		"reported reason":     {"download", `{"error":"permission_denied"}` + "\n", edgeproto.FileReasonPermission, 0},
		"too many entries":    {"list", `{"count":` + strconv.Itoa(edgeproto.FileListMax+1) + "}\n", edgeproto.FileReasonIO, 0},
		"bad entry":           {"list", `{"count":1}` + "\n" + `{"name":"../etc","kind":"file","size":1,"mode":"-rw-r--r--","mtime":1}` + "\n{}\n", edgeproto.FileReasonIO, 0},
		"fewer entries":       {"list", `{"count":3}` + "\n" + `{"name":"a","kind":"file","size":1,"mode":"-rw-r--r--","mtime":1}` + "\n", edgeproto.FileReasonIO, 100},
		"done before commit":  {"upload", "{}\n{}\n", edgeproto.FileReasonIO, 0},
	} {
		t.Run(name, func(t *testing.T) {
			sp := &pipeSpawner{body: func(in io.Reader, out io.Writer, _ <-chan struct{}) {
				go io.Copy(io.Discard, in)
				_, _ = io.WriteString(out, c.body)
			}}
			fileScript(t, cfg, sp.spawn, func(tt *termTunnel) {
				o := fopen(c.op, "/x")
				if c.op == "upload" {
					o.Size = 3
				}
				_, data, closed := tt.fetch("f1", o)
				if closed.Reason != c.reason || len(data) > c.bytes {
					t.Errorf("close %+v after %d bytes, want %s and at most %d", closed, len(data), c.reason, c.bytes)
				}
			})
		})
	}
}

// TestFileDownloadDoesNotStarve: while a download streams as fast as the server acknowledges it,
// a request and a terminal's output still get through on the same tunnel.
func TestFileDownloadDoesNotStarve(t *testing.T) {
	cfg := fileTerminal(t.TempDir())
	cfg.MaxFileBytes, cfg.MaxWindowBytes = 1<<30, 1<<30
	sh := &fakeSpawner{}
	tunnelScripts(t, func(a *Agent) {
		a.Terminal = cfg
		a.spawn = sh.spawn
		a.fileSpawn = (&pipeSpawner{body: endless(1 << 30)}).spawn
	},
		func(tt *termTunnel) {
			tt.send(edgeproto.TypeTermOpen, "t1", open(80, 24, 60))
			tt.expectOpened("t1")
			tt.send(edgeproto.TypeFileOpen, "f1", fopen(edgeproto.FileOpDownload, "/x"))
			received, asked := 0, false
			got := map[string]bool{}
			for !got["r1"] || !got["t1"] {
				env := tt.next()
				switch {
				case env.Type == edgeproto.TypeFileData:
					var d edgeproto.FileData
					_ = json.Unmarshal(env.Payload, &d)
					received += len(d.Data)
					tt.send(edgeproto.TypeFileAck, "f1", edgeproto.FileAck{Bytes: len(d.Data)})
					if !asked && received > 2*edgeproto.FileWindow {
						asked = true
						tt.send(edgeproto.TypeRequest, "r1", edgeproto.Request{Method: edgeproto.MethodPing})
						sh.shell(0).out <- []byte("prompt$ ")
					}
				case env.Type == edgeproto.TypeResponse, env.Type == edgeproto.TypeTermData:
					got[env.ID] = true
				case env.Type == edgeproto.TypeFileClose:
					t.Fatalf("download ended: %s", env.Payload)
				}
				if received > 64<<20 {
					t.Fatalf("request %v and terminal %v starved during %d bytes", got["r1"], got["t1"], received)
				}
			}
			tt.send(edgeproto.TypeFileClose, "f1", edgeproto.FileClose{Reason: edgeproto.FileReasonCancelled})
		})
}

// commitGate passes a helper's stdin through, but holds back the commit line until released, so a
// test can act between the Edge's commit and the helper's answer.
type commitGate struct {
	in       io.Reader
	reached  chan struct{}
	release  chan struct{}
	signaled bool
}

func (g *commitGate) Read(b []byte) (int, error) {
	n, err := g.in.Read(b)
	if !g.signaled && bytes.Contains(b[:n], []byte(helperCommit)) {
		g.signaled = true
		close(g.reached)
		<-g.release
	}
	return n, err
}

// TestFileUploadCommittedIsReported: once the commit line went to the helper, a cancel, the end of
// the window or anything else no longer decides the outcome; the helper's answer does.
func TestFileUploadCommittedIsReported(t *testing.T) {
	for _, interrupt := range []string{"cancel", "expiry"} {
		t.Run(interrupt, func(t *testing.T) {
			dir := t.TempDir()
			gate := &commitGate{reached: make(chan struct{}), release: make(chan struct{})}
			sp := &pipeSpawner{body: func(in io.Reader, out io.Writer, _ <-chan struct{}) {
				gate.in = in
				RunFileHelper(gate, out)
			}}
			data := []byte("committed bytes")
			fileScript(t, fileTerminal(dir), sp.spawn, func(tt *termTunnel) {
				o := fupload(dir+"/f", int64(len(data)), false)
				o.RemainingSeconds = 1
				tt.send(edgeproto.TypeFileOpen, "u1", o)
				if env := tt.next(); env.Type != edgeproto.TypeFileOpened {
					t.Fatalf("got %s %s", env.Type, env.Payload)
				}
				tt.send(edgeproto.TypeFileData, "u1", edgeproto.FileData{Data: data, EOF: true})
				<-gate.reached
				if interrupt == "cancel" {
					tt.send(edgeproto.TypeFileClose, "u1", edgeproto.FileClose{Reason: edgeproto.FileReasonCancelled})
					time.Sleep(200 * time.Millisecond)
				} else {
					time.Sleep(1300 * time.Millisecond)
				}
				close(gate.release)
				for {
					env := tt.next()
					if env.Type == edgeproto.TypeFileAck {
						continue
					}
					var closed edgeproto.FileClose
					_ = json.Unmarshal(env.Payload, &closed)
					if env.Type != edgeproto.TypeFileClose || closed.Reason != edgeproto.FileReasonDone ||
						closed.Bytes != int64(len(data)) || closed.SHA256 != sha(data) {
						t.Fatalf("got %s %s, want done", env.Type, env.Payload)
					}
					return
				}
			})
			if got, err := os.ReadFile(dir + "/f"); err != nil || string(got) != string(data) {
				t.Errorf("file = %q (%v)", got, err)
			}
		})
	}
}

// A helper that took the commit and died without its final status: the file may or may not be
// in place, and the Edge says so instead of reporting a failure.
func TestFileUploadCommittedWithoutAnAnswerIsUncertain(t *testing.T) {
	sp := &pipeSpawner{body: func(in io.Reader, out io.Writer, _ <-chan struct{}) {
		var seen []byte
		buf := make([]byte, 4096)
		for answered := false; !bytes.Contains(seen, []byte(helperCommit)); {
			n, err := in.Read(buf)
			if err != nil {
				return
			}
			seen = append(seen, buf[:n]...)
			if !answered { // the request line is in: the target is free
				_, _ = io.WriteString(out, "{}\n")
				answered = true
			}
		}
	}}
	fileScript(t, fileTerminal(t.TempDir()), sp.spawn, func(tt *termTunnel) {
		tt.send(edgeproto.TypeFileOpen, "u1", fupload("/x", 3, false))
		if env := tt.next(); env.Type != edgeproto.TypeFileOpened {
			t.Fatalf("got %s %s", env.Type, env.Payload)
		}
		tt.send(edgeproto.TypeFileData, "u1", edgeproto.FileData{Data: []byte("abc"), EOF: true})
		for {
			env := tt.next()
			if env.Type == edgeproto.TypeFileAck {
				continue
			}
			var closed edgeproto.FileClose
			_ = json.Unmarshal(env.Payload, &closed)
			if env.Type != edgeproto.TypeFileClose || closed.Reason != edgeproto.FileReasonUncertain {
				t.Fatalf("got %s %s, want uncertain", env.Type, env.Payload)
			}
			return
		}
	})
}
