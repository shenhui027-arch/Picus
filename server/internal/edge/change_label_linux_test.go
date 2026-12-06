package edge

import (
	"errors"
	"strings"
	"testing"

	"golang.org/x/sys/unix"
)

// stubLabels makes every file report labels[fd] and every set fail with setErr.
func stubLabels(t *testing.T, labels map[int]string, setErr error) {
	t.Helper()
	get, set := changeGetxattr, changeSetxattr
	t.Cleanup(func() { changeGetxattr, changeSetxattr = get, set })
	changeGetxattr = func(fd int, _ string, dest []byte) (int, error) {
		label, ok := labels[fd]
		if !ok {
			return 0, unix.ENODATA
		}
		if dest == nil {
			return len(label), nil
		}
		return copy(dest, label), nil
	}
	changeSetxattr = func(int, string, []byte, int) error { return setErr }
}

func TestPreserveLabelOnMountWithOneContext(t *testing.T) {
	const label = "system_u:object_r:container_file_t:s0:c1,c2\x00"
	// The new file already has the mount's label: refusing to set it is not a failure.
	stubLabels(t, map[int]string{1: label, 2: label}, unix.EOPNOTSUPP)
	if err := preserveChangeLabel(1, 2); err != nil {
		t.Fatalf("same label on a context= mount: %v", err)
	}
	// A different label that cannot be set is still a failure, and says why.
	stubLabels(t, map[int]string{1: label, 2: "system_u:object_r:tmp_t:s0\x00"}, unix.EOPNOTSUPP)
	if err := preserveChangeLabel(1, 2); !errors.Is(err, unix.EOPNOTSUPP) || !strings.Contains(err.Error(), "set SELinux label") {
		t.Fatalf("different label: %v", err)
	}
	// Other errors are never excused.
	stubLabels(t, map[int]string{1: label, 2: label}, unix.EACCES)
	if err := preserveChangeLabel(1, 2); !errors.Is(err, unix.EACCES) {
		t.Fatalf("permission error: %v", err)
	}
	// No label to carry over.
	stubLabels(t, map[int]string{}, unix.EACCES)
	if err := preserveChangeLabel(1, 2); err != nil {
		t.Fatalf("unlabeled file: %v", err)
	}
}

func TestConfigWriteFailedSaysWhy(t *testing.T) {
	got := configWriteFailed(errors.New("set SELinux label: operation not supported"))
	if got.Reason != "config_write_failed" || got.ExitCode != exitCannotRun || !strings.Contains(got.Output, "SELinux") {
		t.Fatalf("response = %+v", got)
	}
}
