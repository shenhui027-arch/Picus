//go:build linux

package edge

import (
	"path/filepath"
	"testing"

	"picus/internal/actioncatalog"
	"picus/internal/edgeproto"
)

// What each sample machine reports before any work has been done there: an old systemd host
// whose sandbox cannot hand out a pty, a newer one with lldpcli, and a container without an init.
// The restart observers say nothing until they have looked.
func TestCapabilitiesOfSamples(t *testing.T) {
	type want struct{ state, reason string }
	for sample, expect := range map[string]map[string]want{
		"systemd219-kernel310-cgroup1-selinux": {
			edgeproto.CapTerminal:          {edgeproto.StateUnavailable, edgeproto.ReasonPermissionDenied},
			edgeproto.CapFileUpload:        {edgeproto.StateUnavailable, edgeproto.ReasonNotGranted},
			edgeproto.CapAction:            {edgeproto.StateOK, ""},
			edgeproto.CapTopologyLLDP:      {edgeproto.StateUnavailable, edgeproto.ReasonMissingDependency},
			edgeproto.CapTopologyProcesses: {edgeproto.StateOK, ""},
			edgeproto.CapKube:              {edgeproto.StateUnavailable, edgeproto.ReasonNotApplicable},
		},
		"systemd252-cgroup2-apparmor": {
			edgeproto.CapTerminal:     {edgeproto.StateUnavailable, edgeproto.ReasonNotGranted},
			edgeproto.CapTopologyLLDP: {edgeproto.StateOK, ""},
		},
		"container-noinit": {
			edgeproto.CapInspect: {edgeproto.StateDegraded, edgeproto.ReasonNotApplicable},
			edgeproto.CapAction:  {edgeproto.StateDegraded, edgeproto.ReasonMissingDependency},
		},
	} {
		t.Run(sample, func(t *testing.T) {
			got := sampleCapabilities(t, sample, nil)
			if len(got) != 18 {
				t.Errorf("%d capabilities, want 18", len(got))
			}
			if c := got[edgeproto.CapChange]; c.Name != "change" || c.Granted ||
				c.State != edgeproto.StateUnavailable || c.Reason != edgeproto.ReasonNotGranted {
				t.Errorf("change without specific grants: %+v", c)
			}
			// An observer not started yet is reported unavailable, not left out.
			if c := got[edgeproto.CapRestartsContainers]; c.Granted && c.State != edgeproto.StateUnavailable {
				t.Errorf("container restarts before the observer = %+v", c)
			}
			for name, w := range expect {
				if c := got[name]; c.State != w.state || c.Reason != w.reason {
					t.Errorf("%s = %+v, want %s/%s", name, c, w.state, w.reason)
				}
			}
		})
	}
}

func TestChangeCapabilityFollowsScopeAndDependencies(t *testing.T) {
	const oldHost = "systemd219-kernel310-cgroup1-selinux"
	const newHost = "systemd252-cgroup2-apparmor"
	const noInit = "container-noinit"
	for _, tc := range []struct {
		name, sample  string
		prepare       func(*Agent)
		granted       bool
		state, reason string
	}{
		{"old systemd with an authorized unit", oldHost, func(a *Agent) {
			a.Scope.Units = []string{"example.service"}
			// The socket for package and config changes is irrelevant to a unit-only grant.
			a.ChangeHelperCheckFailure = CheckChangeHelper(t.Context(), filepath.Join(t.TempDir(), "absent.sock"), a.Scope)
		}, true, edgeproto.StateOK, ""},
		{"restart helper denies authorization", oldHost, func(a *Agent) {
			a.Scope.Units = []string{"example.service"}
			a.RestartHelperCheckFailure = "unit_not_authorized"
		}, true, edgeproto.StateDegraded, edgeproto.ReasonPermissionDenied},
		{"unit grant without systemd", noInit, func(a *Agent) {
			a.Scope.Units = []string{"example.service"}
		}, true, edgeproto.StateDegraded, edgeproto.ReasonMissingDependency},
		{"config grant without systemd, helper healthy", noInit, func(a *Agent) {
			a.Scope = changeTestScope()
			a.Scope.Packages, a.Scope.Units = nil, nil
		}, true, edgeproto.StateOK, ""},
		{"config grant with missing helper", newHost, func(a *Agent) {
			a.Scope = changeTestScope()
			a.ChangeHelperCheckFailure = "helper_unavailable"
		}, true, edgeproto.StateDegraded, edgeproto.ReasonMissingDependency},
		{"actions disabled", newHost, func(a *Agent) {
			a.Scope.Units = []string{"example.service"}
			a.Scope.Actions = false
		}, false, edgeproto.StateUnavailable, edgeproto.ReasonNotGranted},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := sampleCapabilities(t, tc.sample, tc.prepare)[edgeproto.CapChange]
			if c.Granted != tc.granted || c.State != tc.state || c.Reason != tc.reason {
				t.Fatalf("change capability = %+v, want granted=%v %s/%s", c, tc.granted, tc.state, tc.reason)
			}
		})
	}
}

// The latest actual result wins over what the probes suggest, and a later success restores it;
// the systemd observer's journal reason carries into its unit-properties mode.
func TestCapabilitiesFollowOutcomes(t *testing.T) {
	got := sampleCapabilities(t, "systemd252-cgroup2-apparmor", func(a *Agent) {
		a.outcomes.fail(edgeproto.CapTopologyLLDP, edgeproto.StateUnavailable, edgeproto.ReasonTemporaryFailure, "lldpd is not running")
		a.restarts = &restartLog{outcomes: &a.outcomes, observers: map[string]edgeproto.RestartObserver{}}
		a.restarts.observe(edgeproto.RestartObserver{Form: edgeproto.FormSystemd, Reason: edgeproto.ObserverJournalDenied, Detail: "denied"})
		a.restarts.observe(edgeproto.RestartObserver{Form: edgeproto.FormSystemd, Observable: true, Mode: "properties"})
	})
	if c := got[edgeproto.CapTopologyLLDP]; c.State != edgeproto.StateUnavailable || c.Detail != "lldpd is not running" {
		t.Errorf("lldp after a failed run: %+v", c)
	}
	if c := got[edgeproto.CapRestartsSystemd]; c.State != edgeproto.StateDegraded || c.Reason != edgeproto.ReasonPermissionDenied {
		t.Errorf("restarts.systemd on unit properties: %+v", c)
	}
	got = sampleCapabilities(t, "systemd252-cgroup2-apparmor", func(a *Agent) {
		a.outcomes.fail(edgeproto.CapTopologyLLDP, edgeproto.StateUnavailable, edgeproto.ReasonTemporaryFailure, "lldpd is not running")
		a.outcomes.ok(edgeproto.CapTopologyLLDP)
	})
	if c := got[edgeproto.CapTopologyLLDP]; c.State != edgeproto.StateOK {
		t.Errorf("lldp after it worked again: %+v", c)
	}
}

func sampleCapabilities(t *testing.T, sample string, prepare func(*Agent)) map[string]edgeproto.Capability {
	t.Helper()
	h := sampleHost(t, filepath.Join("testdata", "hosts", sample))
	old := currentHost.Load()
	UseHost(h)
	t.Cleanup(func() { currentHost.Store(old) })
	a := &Agent{Scope: actioncatalog.Scope{Actions: true}, Terminal: TerminalConfig{Enabled: h.PTY.Probed}}
	if prepare != nil {
		prepare(a)
	}
	got := map[string]edgeproto.Capability{}
	for _, c := range a.capabilities(theHost().Container()) {
		got[c.Name] = c
	}
	return got
}
