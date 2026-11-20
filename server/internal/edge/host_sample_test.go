//go:build linux

package edge

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

var updateHostSamples = flag.Bool("update-hosts", false, "rewrite testdata/hosts/*/expected.json")

// hostSample is one kind of machine under testdata/hosts/<name>:
//
//	root/           the files the probes read, as on that machine; a file named .dir only makes its
//	                directory exist, anything under a bin or sbin directory is made executable
//	sample.json     what is not a file: the euid, each command's output, the PTY probe's error
//	expected.json   the probe's result (go test -run TestHostSamples -update-hosts rewrites it)
//
// A new Linux whose mechanisms the probes already know needs only a new directory here.
type hostSample struct {
	EUID int `json:"euid"`
	// Commands maps an argument list, joined by spaces, to its standard output; a command missing
	// here fails as a program that exits with an error would.
	Commands map[string]string `json:"commands"`
	PTYError string            `json:"pty_error"`
	Terminal bool              `json:"terminal"`
}

type hostSampleResult struct {
	Host    *Host       `json:"host"`
	Journal JournalInfo `json:"journal"`
}

// Each sample's probe result is what expected.json holds: CentOS 7's kernel 3.10, systemd 219 and
// cgroup v1 under SELinux among them, so reworking a probe cannot change what an old machine gets.
func TestHostSamples(t *testing.T) {
	dirs, err := filepath.Glob(filepath.Join("testdata", "hosts", "*"))
	if err != nil || len(dirs) == 0 {
		t.Fatalf("no samples: %v", err)
	}
	for _, dir := range dirs {
		t.Run(filepath.Base(dir), func(t *testing.T) {
			h := sampleHost(t, dir)
			journal := h.RefreshJournal(context.Background())
			got, _ := json.MarshalIndent(hostSampleResult{Host: h, Journal: journal}, "", "  ")
			got = append(got, '\n')
			want := filepath.Join(dir, "expected.json")
			if *updateHostSamples {
				if err := os.WriteFile(want, got, 0o644); err != nil {
					t.Fatal(err)
				}
				return
			}
			if expected, err := os.ReadFile(want); err != nil || string(expected) != string(got) {
				t.Errorf("probe result differs from expected.json:\n%s", got)
			}
		})
	}
}

// sampleHost probes the sample in dir as if it were the machine.
func sampleHost(t *testing.T, dir string) *Host {
	t.Helper()
	var s hostSample
	raw, err := os.ReadFile(filepath.Join(dir, "sample.json"))
	if err != nil || json.Unmarshal(raw, &s) != nil {
		t.Fatalf("sample.json: %v", err)
	}
	root := copySampleRoot(t, filepath.Join(dir, "root"))
	env := hostEnv{
		root: root,
		run: func(_ context.Context, argv []string) ([]byte, error) {
			key := strings.Join(append([]string{strings.TrimPrefix(argv[0], root)}, argv[1:]...), " ")
			if out, ok := s.Commands[key]; ok {
				return []byte(out), nil
			}
			return nil, errors.New("exit status 1")
		},
		caps: func() (CapInfo, error) { return sampleCaps(root) },
		euid: func() int { return s.EUID },
		pty: func(TerminalConfig) error {
			if s.PTYError != "" {
				return errors.New(s.PTYError)
			}
			return nil
		},
	}
	return probeHost(context.Background(), HostConfig{Terminal: TerminalConfig{Enabled: s.Terminal}}, env)
}

// sampleCaps reads the capability sets from the sample's /proc/self/status, as an old kernel's
// status file without CapAmb is read on the machine.
func sampleCaps(root string) (CapInfo, error) {
	data, err := os.ReadFile(root + "/proc/self/status")
	if err != nil {
		return CapInfo{}, err
	}
	var c CapInfo
	for _, f := range []struct {
		name string
		into *uint64
	}{{"CapEff", &c.Effective}, {"CapPrm", &c.Permitted}, {"CapBnd", &c.Bounding}, {"CapAmb", &c.Ambient}} {
		v, _, err := statusCapLine(string(data), f.name)
		if err != nil {
			return CapInfo{}, err
		}
		*f.into = v
	}
	return c, nil
}

func copySampleRoot(t *testing.T, from string) string {
	t.Helper()
	to := t.TempDir()
	err := filepath.WalkDir(from, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(from, path)
		target := filepath.Join(to, rel)
		if d.IsDir() {
			return os.MkdirAll(target, 0o755)
		}
		if d.Name() == ".dir" {
			return nil
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		mode := os.FileMode(0o644)
		if dir := filepath.Base(filepath.Dir(path)); dir == "bin" || dir == "sbin" {
			mode = 0o755
		}
		return os.WriteFile(target, data, mode)
	})
	if err != nil {
		t.Fatal(err)
	}
	return to
}
