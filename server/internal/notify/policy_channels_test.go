package notify

import (
	"context"
	"net/http"
	"testing"
)

func TestPolicyChannelsPageAndEnabledScope(t *testing.T) {
	setup(t)
	ctx := t.Context()
	check := func(want int, truncated bool) {
		t.Helper()
		status, body := api(t, "viewer", http.MethodGet, "/api/v1/notify/channel-names", nil)
		mustStatus(t, http.StatusOK, status, body)
		page := decode[struct {
			Items     []ChannelRef `json:"items"`
			Truncated *bool        `json:"truncated"`
		}](t, body)
		if page.Items == nil || len(page.Items) != want || page.Truncated == nil || *page.Truncated != truncated {
			t.Fatalf("page has %d items, truncated=%v", len(page.Items), page.Truncated)
		}
	}
	check(0, false)
	if _, err := testPool.Exec(ctx, `
		INSERT INTO notify_channels(name, kind, target_hint, credentials, enabled)
		SELECT 'disabled-' || i, 'wecom', '', '', false FROM generate_series(1,$1::int) i`, channelRefLimit); err != nil {
		t.Fatal(err)
	}
	check(channelRefLimit, false)
	view, err := testService.PolicyChannels(ctx)
	if err != nil || view.Status() != "disabled" || view.EnabledCount != 0 || view.TargetStatus([]string{"*"}) != "none" {
		t.Fatalf("disabled page: %s, %v", view.Status(), err)
	}
	if _, err := testPool.Exec(ctx, `
		INSERT INTO notify_channels(name, kind, target_hint, credentials, enabled)
		VALUES ('late', 'wecom', '', '', true)`); err != nil {
		t.Fatal(err)
	}
	check(channelRefLimit, true)
	view, err = testService.PolicyChannels(ctx)
	if err != nil || view.Status() != "enabled" || view.EnabledCount != 1 || view.TargetStatus([]string{"*"}) != "enabled" ||
		view.TargetStatus([]string{"disabled-1"}) != "none" || view.TargetStatus([]string{"late"}) != "unknown" {
		t.Fatalf("truncation hid enabled channels: %s, %d, %v", view.Status(), view.EnabledCount, err)
	}
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := testService.PolicyChannels(cancelled); err == nil {
		t.Fatal("cancelled read reported an empty channel set")
	}
}
