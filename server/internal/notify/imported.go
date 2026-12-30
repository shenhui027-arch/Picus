package notify

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"

	"picus/internal/amconfig"
	"picus/internal/auth"
	"picus/internal/catalog"
	"picus/internal/store"
)

// AlertmanagerChannelRefs lists names and kinds, including disabled channels, for import collision checks.
func (s *Service) AlertmanagerChannelRefs(ctx context.Context) ([]amconfig.ChannelRef, error) {
	channels, err := s.Channels(ctx)
	if err != nil {
		return nil, err
	}
	refs := make([]amconfig.ChannelRef, 0, len(channels))
	for _, ch := range channels {
		refs = append(refs, amconfig.ChannelRef{Name: ch.Name, Kind: ch.Kind})
	}
	return refs, nil
}

// ImportChannels creates the draft channels and their audit records in the import transaction.
func (s *Service) ImportChannels(ctx context.Context, tx pgx.Tx, drafts []amconfig.ChannelDraft, actor string) ([]int64, error) {
	ids := make([]int64, 0, len(drafts))
	for _, draft := range drafts {
		body := channelRequest{Name: draft.Name, Kind: draft.Kind, URL: draft.URL, Secret: draft.Secret}
		if e := draft.Email; e != nil {
			body.Email = &emailSettings{
				Host: e.Host, Port: e.Port, Security: e.TLS, From: e.From, Username: e.Username, Recipients: e.To,
			}
		}
		if code, message := validInput(&body, true, draft.MissingSecret); code != "" {
			return nil, &catalog.PublishError{
				Status: http.StatusBadRequest, Code: code, Message: fmt.Sprintf("导入通知渠道 %q：%s", draft.Name, message),
			}
		}
		in := channelInput{Name: body.Name, Kind: body.Kind, URL: body.URL, Secret: body.Secret, Email: body.Email}
		enabled := !draft.MissingSecret
		in.Enabled = &enabled
		id, err := s.createChannel(ctx, tx, in, actor, map[string]any{"origin": "alertmanager_import"})
		if err != nil {
			return nil, fmt.Errorf("导入通知渠道 %q：%w", in.Name, err)
		}
		ids = append(ids, id)
	}
	return ids, nil
}

// ImportedChannelConflicts finds imported channels that have been edited or appear in a current workflow definition.
func (s *Service) ImportedChannelConflicts(ctx context.Context, ids []int64) ([]amconfig.ChannelConflict, error) {
	return importedChannelConflicts(ctx, s.pool, ids)
}

func importedChannelConflicts(ctx context.Context, db interface {
	Query(context.Context, string, ...any) (pgx.Rows, error)
}, ids []int64) ([]amconfig.ChannelConflict, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	rows, err := db.Query(ctx, `
		SELECT id, name, reason FROM (
			SELECT c.id, c.name, CASE
				WHEN c.updated_at > c.created_at THEN 'modified'
				WHEN EXISTS (
					SELECT 1 FROM workflows w
					JOIN workflow_versions v ON v.workflow_id = w.id AND v.version = w.version
					CROSS JOIN LATERAL jsonb_array_elements(v.definition->'steps') AS step(value)
					WHERE step.value->>'type' = 'notify' AND EXISTS (
						SELECT 1 FROM jsonb_each(CASE WHEN jsonb_typeof(step.value->'config') = 'object'
							THEN step.value->'config' ELSE '{}'::jsonb END) AS config(key, value)
						WHERE lower(config.key) = 'channel_id' AND config.value = to_jsonb(c.id)
					)
				) THEN 'workflow'
			END AS reason
			FROM notify_channels c WHERE c.id = ANY($1::bigint[])
		) conflicts WHERE reason IS NOT NULL ORDER BY id`, ids)
	if err != nil {
		return nil, fmt.Errorf("检查导入的通知渠道冲突：%w", err)
	}
	items, err := pgx.CollectRows(rows, pgx.RowToStructByPos[amconfig.ChannelConflict])
	if err != nil {
		return nil, fmt.Errorf("检查导入的通知渠道冲突：%w", err)
	}
	return items, nil
}

// RetireImportedChannels leaves conflicts alone, deletes unused channels, and disables channels with delivery history.
func (s *Service) RetireImportedChannels(ctx context.Context, tx pgx.Tx, ids []int64, actor, label string) ([]int64, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	type channel struct {
		ID   int64
		Name string
	}
	rows, err := tx.Query(ctx, `
		SELECT id, name FROM notify_channels WHERE id = ANY($1::bigint[]) ORDER BY id FOR UPDATE`, ids)
	if err != nil {
		return nil, fmt.Errorf("锁定导入的通知渠道：%w", err)
	}
	locked, err := pgx.CollectRows(rows, pgx.RowToStructByPos[channel])
	if err != nil {
		return nil, fmt.Errorf("锁定导入的通知渠道：%w", err)
	}
	// Use a fresh snapshot after acquiring the locks: a workflow writer or delivery may have just committed.
	conflicts, err := importedChannelConflicts(ctx, tx, ids)
	if err != nil {
		return nil, err
	}
	conflicting := make(map[int64]bool, len(conflicts))
	kept := make([]int64, 0, len(conflicts))
	for _, item := range conflicts {
		conflicting[item.ID] = true
		kept = append(kept, item.ID)
	}
	for _, ch := range locked {
		if conflicting[ch.ID] {
			continue
		}
		tag, err := tx.Exec(ctx, `
			DELETE FROM notify_channels WHERE id = $1
			AND NOT EXISTS (SELECT 1 FROM notify_deliveries WHERE channel_id = $1)`, ch.ID)
		if err != nil {
			return nil, fmt.Errorf("删除撤回的通知渠道：%w", err)
		}
		action := "notify.channel.delete"
		if tag.RowsAffected() == 0 {
			if err := disableImportedChannel(ctx, tx, ch.ID, ch.Name, label); err != nil {
				return nil, err
			}
			action = "notify.channel.update"
		}
		if err := auth.AuditIn(ctx, tx, actor, action, fmt.Sprintf("notify_channel:%d", ch.ID)); err != nil {
			return nil, err
		}
	}
	return kept, nil
}

func disableImportedChannel(ctx context.Context, tx pgx.Tx, id int64, name, label string) error {
	nameRunes, labelRunes := []rune(name), []rune(label)
	for n := 1; ; n++ {
		var sequence string
		if n > 1 {
			sequence = fmt.Sprintf(" %d", n)
		}
		labelLimit := maxNameLength - utf8.RuneCountInString("（已撤回 ）"+sequence)
		suffix := "（已撤回 " + string(labelRunes[:min(len(labelRunes), labelLimit)]) + "）" + sequence
		nameLimit := maxNameLength - utf8.RuneCountInString(suffix)
		candidate := string(nameRunes[:min(len(nameRunes), nameLimit)]) + suffix
		// A savepoint lets a name collision retry without aborting the caller's transaction.
		err := pgx.BeginFunc(ctx, tx, func(sp pgx.Tx) error {
			_, err := sp.Exec(ctx, `UPDATE notify_channels SET enabled = false, name = $2, target_revision = target_revision + 1, updated_at = now()
				WHERE id = $1`, id, candidate)
			return store.UniqueViolation(err, errNameTaken)
		})
		switch {
		case err == nil:
			return revokeChannel(ctx, tx, id, "channel_disabled", nil)
		case errors.Is(err, errNameTaken):
			continue
		default:
			return fmt.Errorf("停用撤回的通知渠道：%w", err)
		}
	}
}

// LockChannelStates serializes saving workflow channel references with retirement.
func (s *Service) LockChannelStates(ctx context.Context, tx pgx.Tx, ids []int64) (map[int64]bool, error) {
	states := make(map[int64]bool, len(ids))
	if len(ids) == 0 {
		return states, nil
	}
	rows, err := tx.Query(ctx, `
		SELECT id, enabled FROM notify_channels WHERE id = ANY($1::bigint[]) ORDER BY id FOR SHARE`, ids)
	if err == nil {
		var id int64
		var enabled bool
		_, err = pgx.ForEachRow(rows, []any{&id, &enabled}, func() error {
			states[id] = enabled
			return nil
		})
	}
	if err != nil {
		return nil, fmt.Errorf("锁定工作流引用的通知渠道：%w", err)
	}
	return states, nil
}
