package accounts

import "testing"

func TestReservedUsernames(t *testing.T) {
	for name, want := range map[string]bool{"ai": true, "AI": true, "System": true, "picus-Investigator": true, "aiden": false, "lina": false} {
		if got := reservedUsername(name); got != want {
			t.Errorf("%s: %v, want %v", name, got, want)
		}
	}
}
