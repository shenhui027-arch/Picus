//go:build linux

package edge

import (
	"io"
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"

	"picus/internal/edgeproto"
)

// helperBinary copies the test binary (whose TestMain runs the file helper when asked to) to a
// directory another user may enter, as the Edge's binary in /usr/local/bin is.
func helperBinary(t *testing.T) string {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	dir, err := os.MkdirTemp("", "picus-helper-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	if err := os.Chmod(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	src, err := os.Open(exe)
	if err != nil {
		t.Fatal(err)
	}
	defer src.Close()
	path := filepath.Join(dir, "picus-edge")
	dst, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY, 0o755)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := io.Copy(dst, src); err != nil {
		t.Fatal(err)
	}
	if err := dst.Close(); err != nil {
		t.Fatal(err)
	}
	return path
}

// TestRealFileHelperAsAnotherUser runs the real helper process as nobody: the kernel, not the
// Edge, decides what it may read and write.
func TestRealFileHelperAsAnotherUser(t *testing.T) {
	if os.Geteuid() != 0 {
		t.Skip("starting the helper as another user needs root")
	}
	cfg, err := ResolveTerminal(true, "nobody", "/bin/sh", false, TransferOptions{Upload: true, Download: true, MaxFileBytes: 1 << 20, MaxWindowBytes: 4 << 20})
	if err != nil {
		t.Skipf("cannot use nobody here: %v", err)
	}
	exe := helperBinary(t)
	base, err := os.MkdirTemp("", "picus-files-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(base)
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	must(os.Chmod(base, 0o755))
	must(os.Mkdir(base+"/locked", 0o755)) // root's
	must(os.WriteFile(base+"/secret", []byte("root only"), 0o600))
	must(os.Mkdir(base+"/open", 0o755))
	must(os.Chown(base+"/open", int(cfg.uid), int(cfg.gid)))
	as := func(op, p string, size int64) edgeproto.FileOpen {
		return edgeproto.FileOpen{Window: "w1", RemainingSeconds: 60, User: cfg.User, Shell: cfg.Shell, Op: op, Path: p, Chunk: edgeproto.FileMaxChunk, Size: size}
	}
	tunnelScripts(t, func(a *Agent) {
		a.Terminal = cfg
		a.fileSpawn = func(cfg TerminalConfig) (*helperProcess, error) { return spawnFileHelper(exe, cfg) }
	}, func(tt *termTunnel) {
		tt.send(edgeproto.TypeFileOpen, "locked", as(edgeproto.FileOpUpload, base+"/locked/f", 3))
		tt.expectFileClose("locked", edgeproto.FileReasonPermission)
		if _, data, closed := tt.fetch("secret", as(edgeproto.FileOpDownload, base+"/secret", 0)); closed.Reason != edgeproto.FileReasonPermission || len(data) != 0 {
			t.Errorf("reading root's file: %+v, %d bytes", closed, len(data))
		}
		data := []byte("written by nobody")
		if closed := tt.upload("up", as(edgeproto.FileOpUpload, base+"/open/f", int64(len(data))), data, 4); closed.Reason != edgeproto.FileReasonDone || closed.SHA256 != sha(data) {
			t.Fatalf("upload: %+v", closed)
		}
		if _, back, closed := tt.fetch("down", as(edgeproto.FileOpDownload, base+"/open/f", 0)); closed.Reason != edgeproto.FileReasonDone || string(back) != string(data) {
			t.Errorf("download: %+v %q", closed, back)
		}
		// Cancelled half-way: the helper is asked to abort and removes its temporary file.
		tt.send(edgeproto.TypeFileOpen, "cancel", as(edgeproto.FileOpUpload, base+"/open/g", 100))
		if env := tt.next(); env.Type != edgeproto.TypeFileOpened {
			t.Fatalf("got %s %s", env.Type, env.Payload)
		}
		tt.send(edgeproto.TypeFileData, "cancel", edgeproto.FileData{Data: make([]byte, 10)})
		tt.next() // its ack
		tt.send(edgeproto.TypeFileClose, "cancel", edgeproto.FileClose{Reason: edgeproto.FileReasonCancelled})
		deadline := time.Now().Add(5 * time.Second)
		for len(leftovers(t, base+"/open")) > 0 {
			if time.Now().After(deadline) {
				t.Fatalf("left behind: %v", leftovers(t, base+"/open"))
			}
			time.Sleep(20 * time.Millisecond)
		}
	})
	info, err := os.Stat(base + "/open/f")
	if err != nil {
		t.Fatal(err)
	}
	if st := info.Sys().(*syscall.Stat_t); st.Uid != cfg.uid {
		t.Errorf("uploaded file belongs to uid %d, want %d", st.Uid, cfg.uid)
	}
	if _, err := os.Stat(base + "/open/g"); err == nil {
		t.Error("a cancelled upload was put in place")
	}
}
