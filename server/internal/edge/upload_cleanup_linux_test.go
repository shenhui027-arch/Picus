package edge

import (
	"bufio"
	"bytes"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"picus/internal/edgeproto"
)

// cleanupHelper runs the helper's cleanup of one recorded temporary file in this process.
func cleanupHelper(t *testing.T, p string) helperStatus {
	t.Helper()
	req, _ := json.Marshal(helperRequest{Op: helperOpCleanup, Path: p})
	var out bytes.Buffer
	RunFileHelper(strings.NewReader(string(req)+"\n"), &out)
	var st helperStatus
	if err := json.Unmarshal(bytes.TrimSpace(out.Bytes()), &st); err != nil {
		t.Fatalf("status %q: %v", out.String(), err)
	}
	return st
}

// The startup cleanup removes only a recorded upload's own temporary file: the name must follow
// the upload's pattern and be a regular file; anything else of the user's stays.
func TestUploadCleanupTouchesOnlyItsTemporaryFile(t *testing.T) {
	dir := t.TempDir()
	write := func(name string) string {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
		return p
	}
	temp := write(".report.pdf.0123456789abcdef.picus-part")
	if st := cleanupHelper(t, temp); st.Error != "" || st.Count != 1 {
		t.Fatalf("temp: %+v", st)
	}
	if _, err := os.Stat(temp); !os.IsNotExist(err) {
		t.Fatal("the temporary file is gone")
	}
	if st := cleanupHelper(t, temp); st.Error != "" || st.Count != 0 {
		t.Fatalf("already gone: %+v", st)
	}
	user := write("report.pdf")
	if st := cleanupHelper(t, user); st.Error == "" {
		t.Fatalf("a user's file is refused: %+v", st)
	}
	link := filepath.Join(dir, ".x.0123456789abcdef.picus-part")
	if err := os.Symlink(user, link); err != nil {
		t.Fatal(err)
	}
	if st := cleanupHelper(t, link); st.Error == "" {
		t.Fatalf("a link is refused: %+v", st)
	}
	for _, p := range []string{user, link} {
		if _, err := os.Lstat(p); err != nil {
			t.Fatalf("%s must stay: %v", p, err)
		}
	}
}

// The ledger keeps in-progress uploads across Edge restarts, in a private file.
func TestUploadLedgerPersists(t *testing.T) {
	dir := t.TempDir()
	l := newUploadLedger(dir)
	l.add("/home/ops", ".a.0123456789abcdef.picus-part")
	l.add("/home/ops/\xff", ".b.0123456789abcdef.picus-part")
	if st, err := os.Stat(filepath.Join(dir, "uploads.json")); err != nil || st.Mode().Perm() != 0o600 {
		t.Fatalf("ledger file %v %v", st, err)
	}
	again := newUploadLedger(dir)
	if got := again.entries(); len(got) != 2 {
		t.Fatalf("entries %+v", got)
	}
	again.remove("/home/ops", ".a.0123456789abcdef.picus-part")
	for _, e := range newUploadLedger(dir).entries() {
		again.clear(e)
	}
	if got := newUploadLedger(dir).entries(); len(got) != 0 {
		t.Fatalf("after clearing: %+v", got)
	}
}

// A helper whose parent is killed outright (no SIGTERM reaches it, no Pdeathsig set) notices the
// new parent and removes its temporary file on its own.
func TestFileHelperParentGoneRemovesTemporary(t *testing.T) {
	exe := helperBinary(t)
	dir := t.TempDir()
	// The shell stands in for the Edge: it starts the helper and is then killed with SIGKILL.
	cmd := exec.Command("/bin/sh", "-c", `exec 3<&0; "$0" `+FileHelperCommand+` <&3 & wait`, exe)
	// A pipe of our own: Wait on the killed shell must not close the helper's input (an EOF
	// would make it clean up for another reason).
	in, stdin, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer in.Close()
	cmd.Stdin = in
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer stdin.Close()
	req, _ := json.Marshal(helperRequest{Op: edgeproto.FileOpUpload, Path: dir + "/f", Size: 100})
	if _, err := stdin.Write(append(req, '\n')); err != nil {
		t.Fatal(err)
	}
	st, reason := readStatus(bufio.NewReader(stdout))
	if reason != "" || st.Temp == "" {
		t.Fatalf("go-ahead: %+v %s", st, reason)
	}
	if _, err := os.Stat(filepath.Join(dir, st.Temp)); err != nil {
		t.Fatalf("the go-ahead names the temporary file: %v", err)
	}
	if err := cmd.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	_ = cmd.Wait()
	deadline := time.Now().Add(5 * time.Second)
	for len(leftovers(t, dir)) != 0 {
		if time.Now().After(deadline) {
			t.Fatalf("left behind: %v", leftovers(t, dir))
		}
		time.Sleep(50 * time.Millisecond)
	}
}

// Whatever the uploaded name (non-UTF-8 bytes, a newline, a long Chinese name), the temporary
// name is ASCII, survives JSON as is and is one the cleanup accepts.
func TestUploadTempNameIsCleanable(t *testing.T) {
	for _, base := range []string{"a\xff.bin", "a\nb.txt", strings.Repeat("中", 67), ""} {
		name := tempName(base)
		raw, _ := json.Marshal(helperStatus{Temp: name})
		var back helperStatus
		if err := json.Unmarshal(raw, &back); err != nil || back.Temp != name || !uploadTempNamePattern.MatchString(name) {
			t.Errorf("%q -> %q (%v)", base, name, err)
		}
	}
}
