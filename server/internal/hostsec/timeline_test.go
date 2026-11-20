package hostsec

import (
	"testing"

	"picus/internal/incidents"
)

// The model reads the lines word for word as before they had codes.
func TestTimelineLinesAreTheOldWording(t *testing.T) {
	found := incidents.TimelineEntry{Code: TimelineHostSecurityFound, Params: map[string]any{"rule": "SSH 允许口令登录", "count": float64(2), "item": "sshd_config"}}
	if got := found.Line(); got != "主机安全：SSH 允许口令登录，2 条隐患：sshd_config" {
		t.Errorf("found: %q", got)
	}
	if got := (incidents.TimelineEntry{Code: TimelineHostSecurityResolved}).Line(); got != "主机安全隐患已修复、确认或忽略，事件自动恢复" {
		t.Errorf("resolved: %q", got)
	}
}
