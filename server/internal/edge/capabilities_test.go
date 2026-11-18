//go:build linux

package edge

import (
	"path/filepath"
	"testing"

	"picus/internal/actioncatalog"
	"picus/internal/edgeproto"
)

// What each sample machine reports: an old systemd host whose sandbox cannot hand out a pty, and
// a newer one whose journal the Edge cannot read, each with the reason the device page shows.
func TestCapabilitiesOfSamples(t *testing.T) {
	type want struct{ state, reason string }
	for sample, expect := range map[string]map[string]want{
		"systemd219-kernel310-cgroup1-selinux": {
			edgeproto.CapTerminal:          {edgeproto.StateUnavailable, edgeproto.ReasonPermissionDenied},
			edgeproto.CapFileUpload:        {edgeproto.StateUnavailable, edgeproto.ReasonNotGranted},
			edgeproto.CapAction:            {edgeproto.StateOK, ""},
			edgeproto.CapRestartsSystemd:   {edgeproto.StateOK, ""},
			edgeproto.CapTopologyLLDP:      {edgeproto.StateUnavailable, edgeproto.ReasonMissingDependency},
			edgeproto.CapTopologyProcesses: {edgeproto.StateOK, ""},
			edgeproto.CapKube:              {edgeproto.StateUnavailable, edgeproto.ReasonNotApplicable},
		},
		"systemd252-cgroup2-apparmor": {
			edgeproto.CapTerminal:        {edgeproto.StateUnavailable, edgeproto.ReasonNotGranted},
			edgeproto.CapRestartsSystemd: {edgeproto.StateDegraded, edgeproto.ReasonPermissionDenied},
			edgeproto.CapTopologyLLDP:    {edgeproto.StateOK, ""},
		},
		"container-noinit": {
			edgeproto.CapRestartsSystemd: {edgeproto.StateUnavailable, edgeproto.ReasonNotApplicable},
			edgeproto.CapInspect:         {edgeproto.StateDegraded, edgeproto.ReasonNotApplicable},
		},
	} {
		t.Run(sample, func(t *testing.T) {
			h := sampleHost(t, filepath.Join("testdata", "hosts", sample))
			old := currentHost.Load()
			UseHost(h)
			defer currentHost.Store(old)
			a := &Agent{Scope: actioncatalog.Scope{Actions: true}, Terminal: TerminalConfig{Enabled: h.PTY.Probed}}
			got := map[string]edgeproto.Capability{}
			for _, c := range a.capabilities() {
				got[c.Name] = c
			}
			if len(got) != 12 {
				t.Errorf("%d capabilities, want all 12", len(got))
			}
			for name, w := range expect {
				if c := got[name]; c.State != w.state || c.Reason != w.reason {
					t.Errorf("%s = %+v, want %s/%s", name, c, w.state, w.reason)
				}
			}
		})
	}
}
