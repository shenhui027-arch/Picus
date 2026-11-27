package edge

import (
	"errors"
	"sync"
	"testing"
	"time"

	"picus/internal/edgeproto"
)

// fakeRootShells stands in for the root shell helper.
type fakeRootShells struct {
	mu     sync.Mutex
	shells []*fakeShell
	limits []time.Duration
	nonces []string
	err    error
}

func (f *fakeRootShells) spawn(cols, rows int, limit time.Duration, nonce string) (shellProcess, string, string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.err != nil {
		return nil, "", "", f.err
	}
	s := newFakeShell()
	f.shells, f.limits = append(f.shells, s), append(f.limits, limit)
	f.nonces = append(f.nonces, nonce)
	var capture string
	if nonce != "" {
		capture = "bash"
	}
	return s, "/bin/bash", capture, nil
}

// withRootHelper makes the helper look installed (problem "") or not, and starts root shells with f.
func withRootHelper(t *testing.T, problem string, f *fakeRootShells) {
	t.Helper()
	oldProblem, oldSpawn := rootHelperProblem, spawnRootShell
	rootHelperProblem = func() string { return problem }
	spawnRootShell = f.spawn
	t.Cleanup(func() { rootHelperProblem, spawnRootShell = oldProblem, oldSpawn })
}

func grant(window string, in time.Duration) *edgeproto.RootGrant {
	return &edgeproto.RootGrant{Window: window, Session: "42", Requester: "alice", ExpiresAt: time.Now().Add(in).Unix()}
}

// The Edge checks a root grant itself: the owner must allow root, the grant must be for the window
// it comes in and still in time, and the helper must start the shell. Nothing falls back to an
// ordinary shell.
func TestRootGrantIsCheckedByTheEdge(t *testing.T) {
	rootCfg := testTerminal
	rootCfg.Root = true

	t.Run("the owner did not allow root", func(t *testing.T) {
		roots := &fakeRootShells{}
		withRootHelper(t, "", roots)
		sp := &fakeSpawner{}
		termScript(t, testTerminal, sp.spawn, func(tt *termTunnel) {
			if s := tt.facts.Terminal; s.Root || s.RootUnavailable != "" {
				t.Errorf("facts.terminal = %+v", s)
			}
			o := open(80, 24, 60)
			o.Root = grant("w1", time.Minute)
			tt.send(edgeproto.TypeTermOpen, "t1", o)
			tt.expectClose("t1", edgeproto.TermReasonRootUnavailable)
		})
		if len(sp.shells)+len(roots.shells) != 0 {
			t.Fatal("a shell was started")
		}
	})

	t.Run("the helper is missing", func(t *testing.T) {
		roots := &fakeRootShells{err: errors.New("connect: no such file")}
		withRootHelper(t, "没有 root 会话助手", roots)
		sp := &fakeSpawner{}
		termScript(t, rootCfg, sp.spawn, func(tt *termTunnel) {
			if s := tt.facts.Terminal; s.Root || s.RootUnavailable != "没有 root 会话助手" {
				t.Errorf("facts.terminal = %+v", s)
			}
			o := open(80, 24, 60)
			o.Root = grant("w1", time.Minute)
			tt.send(edgeproto.TypeTermOpen, "t1", o)
			tt.expectClose("t1", edgeproto.TermReasonRootUnavailable)
		})
		if len(sp.shells) != 0 {
			t.Fatal("an ordinary shell was started instead")
		}
	})

	t.Run("allowed", func(t *testing.T) {
		roots := &fakeRootShells{}
		withRootHelper(t, "", roots)
		sp := &fakeSpawner{}
		termScript(t, rootCfg, sp.spawn, func(tt *termTunnel) {
			if s := tt.facts.Terminal; !s.Root || s.RootUnavailable != "" {
				t.Errorf("facts.terminal = %+v", s)
			}
			other := open(80, 24, 60)
			other.Root = grant("w2", time.Minute)
			tt.send(edgeproto.TypeTermOpen, "t1", other)
			tt.expectClose("t1", edgeproto.TermReasonRootUnavailable)
			over := open(80, 24, 60)
			over.Root = grant("w1", -time.Second)
			tt.send(edgeproto.TypeTermOpen, "t2", over)
			tt.expectClose("t2", edgeproto.TermReasonRootExpired)

			// A root shell, ending with the grant before its window.
			o := open(80, 24, 3600)
			o.Root = grant("w1", 2*time.Second)
			o.CaptureNonce = "ROOTCAP"
			start := time.Now()
			tt.send(edgeproto.TypeTermOpen, "t3", o)
			if opened := tt.expectOpened("t3"); !opened.Root || opened.User != "root" ||
				opened.Shell != "/bin/bash" || opened.Capture != "bash" {
				t.Errorf("opened %+v", opened)
			}
			// An ordinary shell of the same window is not touched by the grant.
			tt.send(edgeproto.TypeTermOpen, "t4", open(80, 24, 3600))
			if opened := tt.expectOpened("t4"); opened.Root || opened.User != "alice" {
				t.Errorf("opened %+v", opened)
			}
			tt.expectClose("t3", edgeproto.TermReasonRootExpired)
			if d := time.Since(start); d < 900*time.Millisecond || d > 4*time.Second {
				t.Errorf("the root shell ended after %v", d)
			}
		})
		if len(roots.shells) != 1 || len(sp.shells) != 1 {
			t.Fatalf("%d root and %d ordinary shells", len(roots.shells), len(sp.shells))
		}
		if l := roots.limits[0]; l <= 0 || l > 2*time.Second {
			t.Errorf("helper told %v", l)
		}
		if nonce := roots.nonces[0]; nonce != "ROOTCAP" {
			t.Errorf("helper nonce %q", nonce)
		}
		select {
		case <-roots.shells[0].terminated:
		default:
			t.Error("the root shell was not terminated")
		}
	})
}
