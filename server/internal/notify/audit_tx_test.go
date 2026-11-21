package notify

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"

	"picus/internal/amconfig"
)

// failAudit makes every insert into audit_log fail until the test ends.
func failAudit(t *testing.T) {
	t.Helper()
	ctx := context.Background()
	for _, statement := range []string{
		`CREATE OR REPLACE FUNCTION notify_test_fail_audit() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN RAISE EXCEPTION 'audit unavailable'; END $$`,
		`CREATE TRIGGER notify_test_fail_audit BEFORE INSERT ON audit_log FOR EACH ROW EXECUTE FUNCTION notify_test_fail_audit()`,
	} {
		if _, err := testPool.Exec(ctx, statement); err != nil {
			t.Fatal(err)
		}
	}
	t.Cleanup(func() {
		_, _ = testPool.Exec(context.Background(), `DROP TRIGGER IF EXISTS notify_test_fail_audit ON audit_log`)
		_, _ = testPool.Exec(context.Background(), `DROP FUNCTION IF EXISTS notify_test_fail_audit()`)
	})
}

// A channel change that cannot be audited must not take effect: where notifications go is exactly
// what the audit log has to show.
func TestFailedAuditKeepsChannelUnchanged(t *testing.T) {
	setup(t)
	channel := newChannel(t, "webhook", "https://old.example.com/hook", "")
	failAudit(t)
	status, raw := api(t, "admin", http.MethodPut, fmt.Sprintf("/api/v1/notify/channels/%d", channel.ID),
		map[string]any{"name": "新名称", "url": "https://new.example.com/hook"})
	mustStatus(t, http.StatusInternalServerError, status, raw)
	items, err := testService.channels(context.Background(), channel.ID)
	if err != nil || len(items) != 1 || items[0].Name != channel.Name || items[0].Target != channel.Target {
		t.Fatalf("channel changed after failed update: %+v, %v", items, err)
	}
}

func TestRetireImportedChannelsPreservesDeliveries(t *testing.T) {
	setup(t)
	ctx := context.Background()
	name := strings.Repeat("渠", maxNameLength)
	const label = "#42"
	const suffix = "（已撤回 #42）"
	drafts := []amconfig.ChannelDraft{
		{Name: name, Kind: "webhook", URL: "https://example.com/hook"},
		{Name: "无投递", Kind: "webhook", URL: "https://example.com/hook"},
		{Name: strings.Repeat("渠", maxNameLength-utf8.RuneCountInString(suffix)) + suffix, Kind: "webhook", URL: "https://example.com/hook"},
	}
	var ids []int64
	if err := pgx.BeginFunc(ctx, testPool, func(tx pgx.Tx) error {
		var err error
		ids, err = testService.ImportChannels(ctx, tx, drafts, "admin")
		return err
	}); err != nil {
		t.Fatal(err)
	}
	var deliveryID int64
	if err := testPool.QueryRow(ctx, `INSERT INTO notify_deliveries (channel_id, event, title, message, status)
		VALUES ($1, 'created', '已投递', '{}', 'sent') RETURNING id`, ids[0]).Scan(&deliveryID); err != nil {
		t.Fatal(err)
	}
	if err := pgx.BeginFunc(ctx, testPool, func(tx pgx.Tx) error {
		kept, err := testService.RetireImportedChannels(ctx, tx, ids[:2], "admin", label)
		if len(kept) != 0 {
			return fmt.Errorf("意外保留的冲突渠道：%v", kept)
		}
		return err
	}); err != nil {
		t.Fatal(err)
	}
	channels, err := testService.Channels(ctx)
	if err != nil || len(channels) != 2 {
		t.Fatalf("撤回后的渠道：%+v，错误：%v", channels, err)
	}
	retired := channels[0]
	if retired.ID != ids[0] || retired.Enabled || !strings.HasSuffix(retired.Name, suffix+" 2") ||
		utf8.RuneCountInString(retired.Name) != maxNameLength || channels[1].ID != ids[2] || channels[1].Name != drafts[2].Name {
		t.Fatalf("停用、改名或重名渠道状态有误：%+v", channels)
	}
	if delivery := deliveryByID(t, deliveryID); delivery.ChannelID != ids[0] || delivery.Status != "sent" {
		t.Fatalf("历史投递有变动：%+v", delivery)
	}
	for i, action := range []string{"notify.channel.update", "notify.channel.delete"} {
		var audited bool
		if err := testPool.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM audit_log WHERE action = $1 AND target = $2)`,
			action, fmt.Sprintf("notify_channel:%d", ids[i])).Scan(&audited); err != nil || !audited {
			t.Fatalf("缺少渠道撤回审计 %s：%v", action, err)
		}
	}
}

func TestImportedChannelConflictsUsesCurrentWorkflowDefinition(t *testing.T) {
	setup(t)
	ctx := context.Background()
	old := newChannel(t, "webhook", "https://example.com/old", "")
	current := newChannel(t, "webhook", "https://example.com/current", "")
	var workflowID int64
	if err := testPool.QueryRow(ctx, `INSERT INTO workflows (name, trigger_type, version)
		VALUES ('撤回中的工作流', 'manual', 2) RETURNING id`).Scan(&workflowID); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if _, err := testPool.Exec(ctx, `DELETE FROM workflows WHERE id = $1`, workflowID); err != nil {
			t.Error(err)
		}
	})
	definition := func(channel int64) string {
		return fmt.Sprintf(`{"steps":[{"type":"notify","config":{"channel_id":%d}}]}`, channel)
	}
	if _, err := testPool.Exec(ctx, `INSERT INTO workflow_versions (workflow_id, version, definition)
		VALUES ($1, 1, $2), ($1, 2, $3)`, workflowID, definition(old.ID), definition(current.ID)); err != nil {
		t.Fatal(err)
	}
	ids := []int64{old.ID, current.ID}
	conflicts, err := testService.ImportedChannelConflicts(ctx, ids)
	want := amconfig.ChannelConflict{ID: current.ID, Name: current.Name, Reason: "workflow"}
	if err != nil || len(conflicts) != 1 || conflicts[0] != want {
		t.Fatalf("工作流冲突：%+v，错误：%v", conflicts, err)
	}
	if err := pgx.BeginFunc(ctx, testPool, func(tx pgx.Tx) error {
		kept, err := testService.RetireImportedChannels(ctx, tx, ids, "admin", "#42")
		if err == nil && (len(kept) != 1 || kept[0] != current.ID) {
			return fmt.Errorf("保留渠道有误：%v", kept)
		}
		return err
	}); err != nil {
		t.Fatal(err)
	}
	channels, err := testService.Channels(ctx)
	if err != nil || len(channels) != 1 || channels[0].ID != current.ID || !channels[0].Enabled || channels[0].Name != current.Name {
		t.Fatalf("工作流引用的渠道有变动：%+v，错误：%v", channels, err)
	}
}
