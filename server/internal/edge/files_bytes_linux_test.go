//go:build linux

package edge

import (
	"bufio"
	"bytes"
	"crypto/rand"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"picus/internal/edgeproto"
)

// A server that names its chunk gets frames of up to FileMaxChunk; one from before that gets
// FileLegacyChunk at most. Either way the Edge names its own in file.opened.
func TestFileChunkNegotiation(t *testing.T) {
	dir := t.TempDir()
	data := make([]byte, 3*edgeproto.FileMaxChunk+77)
	_, _ = rand.Read(data)
	if err := os.WriteFile(dir+"/f", data, 0o644); err != nil {
		t.Fatal(err)
	}
	cfg := fileTerminal(dir)
	cfg.MaxFileBytes, cfg.MaxWindowBytes = 16<<20, 64<<20
	// largest reads a download and returns its largest frame.
	largest := func(tt *termTunnel, id string, o edgeproto.FileOpen) int {
		t.Helper()
		tt.send(edgeproto.TypeFileOpen, id, o)
		most, got := 0, 0
		for {
			env := tt.next()
			switch env.Type {
			case edgeproto.TypeFileOpened:
				var opened edgeproto.FileOpened
				_ = json.Unmarshal(env.Payload, &opened)
				if opened.Chunk != edgeproto.FileMaxChunk {
					t.Errorf("the Edge named chunk %d", opened.Chunk)
				}
			case edgeproto.TypeFileData:
				var d edgeproto.FileData
				_ = json.Unmarshal(env.Payload, &d)
				most, got = max(most, len(d.Data)), got+len(d.Data)
				tt.send(edgeproto.TypeFileAck, id, edgeproto.FileAck{Bytes: len(d.Data)})
			case edgeproto.TypeFileClose:
				if got != len(data) {
					t.Fatalf("%s: %d bytes, %s", id, got, env.Payload)
				}
				return most
			}
		}
	}
	fileScript(t, cfg, realHelper().spawn, func(tt *termTunnel) {
		if most := largest(tt, "old", fopen(edgeproto.FileOpDownload, dir+"/f")); most > edgeproto.FileLegacyChunk {
			t.Errorf("a server that named no chunk got a frame of %d bytes", most)
		}
		o := fopen(edgeproto.FileOpDownload, dir+"/f")
		o.Chunk = edgeproto.FileMaxChunk
		if most := largest(tt, "new", o); most <= edgeproto.FileLegacyChunk || most > edgeproto.FileMaxChunk {
			t.Errorf("largest frame %d, want up to %d", most, edgeproto.FileMaxChunk)
		}
		// Uploads in full-size frames are taken.
		up := fupload(dir+"/g", int64(len(data)), false)
		up.Chunk = edgeproto.FileMaxChunk
		if closed := tt.upload("up", up, data, edgeproto.FileMaxChunk); closed.Reason != edgeproto.FileReasonDone || closed.SHA256 != sha(data) {
			t.Fatalf("upload: %+v", closed)
		}
	})
}

// Names and paths that are not UTF-8 (GBK here) are listed, read and written byte for byte.
func TestFileRawBytePaths(t *testing.T) {
	dir := t.TempDir()
	name := "\xd6\xd0\xce\xc4.txt" // "中文" in GBK
	if err := os.WriteFile(dir+"/"+name, []byte("gbk"), 0o644); err != nil {
		t.Fatal(err)
	}
	sub := "\xff\xfe"
	if err := os.Mkdir(dir+"/"+sub, 0o755); err != nil {
		t.Fatal(err)
	}
	raw := func(op, p string) edgeproto.FileOpen {
		o := fopen(op, "")
		o.Path, o.PathRaw = edgeproto.WirePath(p)
		return o
	}
	fileScript(t, fileTerminal(dir), realHelper().spawn, func(tt *termTunnel) {
		_, listing, closed := tt.fetch("l", fopen(edgeproto.FileOpList, dir))
		if closed.Reason != edgeproto.FileReasonDone {
			t.Fatalf("list: %+v", closed)
		}
		found := map[string]edgeproto.FileEntry{}
		sc := bufio.NewScanner(bytes.NewReader(listing))
		for sc.Scan() {
			var e edgeproto.FileEntry
			if err := json.Unmarshal(sc.Bytes(), &e); err != nil {
				t.Fatal(err)
			}
			found[edgeproto.RawPath(e.Name, e.NameRaw)] = e
		}
		e, ok := found[name]
		if !ok || e.Name != `\xD6\xD0\xCE\xC4.txt` || string(e.NameRaw) != name {
			t.Fatalf("entry %+v in %q", e, listing)
		}
		if e := found[sub]; e.Kind != "dir" || string(e.NameRaw) != sub {
			t.Errorf("directory entry %+v", e)
		}

		opened, back, closed := tt.fetch("d", raw(edgeproto.FileOpDownload, dir+"/"+name))
		if closed.Reason != edgeproto.FileReasonDone || string(back) != "gbk" {
			t.Fatalf("download: %+v %q", closed, back)
		}
		if opened == nil || edgeproto.RawPath(opened.Path, opened.PathRaw) != dir+"/"+name {
			t.Errorf("opened %+v", opened)
		}

		data := []byte("raw")
		target := dir + "/" + sub + "/\x80.bin"
		if closed := tt.upload("u", fupload("", int64(len(data)), false), nil, 1); closed.Reason != edgeproto.FileReasonInvalidPath {
			t.Errorf("an empty upload path: %+v", closed)
		}
		up := raw(edgeproto.FileOpUpload, target)
		up.Size = int64(len(data))
		if closed := tt.upload("u2", up, data, 2); closed.Reason != edgeproto.FileReasonDone {
			t.Fatalf("upload: %+v", closed)
		}
	})
	if got, err := os.ReadFile(dir + "/" + sub + "/\x80.bin"); err != nil || string(got) != "raw" {
		t.Errorf("uploaded file: %q %v", got, err)
	}
}

// The helper runs as the terminal user, so a symbolic link does not lead it anywhere that user may
// not go, a link at the target of an upload is replaced rather than followed, and a path that
// climbs with ".." is refused before anything runs.
func TestRealFileHelperLinksAndTraversal(t *testing.T) {
	if os.Geteuid() != 0 {
		t.Skip("starting the helper as another user needs root")
	}
	cfg, err := ResolveTerminal(true, "nobody", "/bin/sh", false, TransferOptions{Upload: true, Download: true, MaxFileBytes: 1 << 20, MaxWindowBytes: 4 << 20})
	if err != nil {
		t.Skipf("cannot use nobody here: %v", err)
	}
	exe := helperBinary(t)
	base, err := os.MkdirTemp("", "picus-links-")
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
	must(os.WriteFile(base+"/secret", []byte("root only"), 0o600))
	must(os.WriteFile(base+"/readable", []byte("root's, readable"), 0o644))
	must(os.Mkdir(base+"/open", 0o755))
	must(os.Chown(base+"/open", int(cfg.uid), int(cfg.gid)))
	must(os.Symlink(base+"/secret", base+"/open/to-secret"))
	must(os.Symlink(base+"/readable", base+"/open/to-readable"))
	as := func(op, p string, size int64, overwrite bool) edgeproto.FileOpen {
		return edgeproto.FileOpen{Window: "w1", RemainingSeconds: 60, User: cfg.User, Shell: cfg.Shell, Op: op, Path: p, Size: size, Overwrite: overwrite}
	}
	tunnelScripts(t, func(a *Agent) {
		a.Terminal = cfg
		a.fileSpawn = func(cfg TerminalConfig) (*helperProcess, error) { return spawnFileHelper(exe, cfg) }
	}, func(tt *termTunnel) {
		if _, data, closed := tt.fetch("s", as(edgeproto.FileOpDownload, base+"/open/to-secret", 0, false)); closed.Reason != edgeproto.FileReasonPermission || len(data) != 0 {
			t.Errorf("reading root's file through a link: %+v, %d bytes", closed, len(data))
		}
		tt.send(edgeproto.TypeFileOpen, "dots", as(edgeproto.FileOpDownload, base+"/open/../secret", 0, false))
		tt.expectFileClose("dots", edgeproto.FileReasonInvalidPath)

		data := []byte("nobody's")
		tt.send(edgeproto.TypeFileOpen, "keep", as(edgeproto.FileOpUpload, base+"/open/to-readable", int64(len(data)), false))
		tt.expectFileClose("keep", edgeproto.FileReasonExists)
		if closed := tt.upload("over", as(edgeproto.FileOpUpload, base+"/open/to-readable", int64(len(data)), true), data, 4); closed.Reason != edgeproto.FileReasonDone {
			t.Fatalf("replacing a link: %+v", closed)
		}
	})
	if got, _ := os.ReadFile(base + "/readable"); string(got) != "root's, readable" {
		t.Errorf("the link's target was written: %q", got)
	}
	if info, err := os.Lstat(base + "/open/to-readable"); err != nil || !info.Mode().IsRegular() {
		t.Errorf("the link was not replaced by a file: %v %v", info, err)
	}
}

// A helper told to stop half-way through an upload (SIGTERM: the Edge's unit stopping, or the Edge
// gone and Pdeathsig) removes its temporary file before it exits.
func TestFileHelperTermRemovesTemporary(t *testing.T) {
	exe := helperBinary(t)
	dir := t.TempDir()
	cmd := exec.Command(exe, FileHelperCommand)
	stdin, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer cmd.Process.Kill()
	req, _ := json.Marshal(helperRequest{Op: edgeproto.FileOpUpload, Path: dir + "/f", Size: 100})
	if _, err := stdin.Write(append(req, '\n')); err != nil {
		t.Fatal(err)
	}
	if st, reason := readStatus(bufio.NewReader(stdout)); reason != "" {
		t.Fatalf("go-ahead: %+v %s", st, reason)
	}
	if _, err := stdin.Write(make([]byte, 10)); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(5 * time.Second)
	for len(leftovers(t, dir)) == 0 {
		if time.Now().After(deadline) {
			t.Fatal("no temporary file appeared")
		}
		time.Sleep(10 * time.Millisecond)
	}
	if err := cmd.Process.Signal(syscall.SIGTERM); err != nil {
		t.Fatal(err)
	}
	_ = cmd.Wait()
	if l := leftovers(t, dir); len(l) != 0 {
		t.Errorf("left behind: %v", l)
	}
	if entries, _ := os.ReadDir(dir); len(entries) != 0 {
		names := []string{}
		for _, e := range entries {
			names = append(names, filepath.Join(dir, e.Name()))
		}
		t.Errorf("directory not empty: %s", strings.Join(names, " "))
	}
}
