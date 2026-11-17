package devices

import (
	"slices"
	"testing"

	"picus/internal/edgeproto"
)

// A terminal that cannot open a pty for a while is runtime state: the device history records no
// change of what the owner allowed; another user is one.
func TestTerminalUnavailableIsNoGrantChange(t *testing.T) {
	on := edgeproto.TerminalScope{Enabled: true, User: "ops", Shell: "/bin/bash"}
	broken := on
	broken.Unavailable = "打不开伪终端：open /dev/ptmx: permission denied"
	if got := changedGrants(edgeproto.HostFacts{Terminal: &on}, edgeproto.HostFacts{Terminal: &broken}); len(got) != 0 {
		t.Fatalf("changed %v", got)
	}
	other := on
	other.User = "root"
	if got := changedGrants(edgeproto.HostFacts{Terminal: &on}, edgeproto.HostFacts{Terminal: &other}); !slices.Equal(got, []string{"terminal"}) {
		t.Fatalf("changed %v", got)
	}
}
