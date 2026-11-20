package notify

import (
	"context"
	"fmt"
	"net/http"

	"github.com/jackc/pgx/v5"

	"picus/internal/amconfig"
	"picus/internal/auth"
	"picus/internal/catalog"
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

// DeleteImportedChannels removes the listed channels and audits each deletion in the caller's transaction.
func (s *Service) DeleteImportedChannels(ctx context.Context, tx pgx.Tx, ids []int64, actor string) error {
	if len(ids) == 0 {
		return nil
	}
	rows, err := tx.Query(ctx, `DELETE FROM notify_channels WHERE id = ANY($1::bigint[]) RETURNING id`, ids)
	if err != nil {
		return fmt.Errorf("撤回导入的通知渠道：%w", err)
	}
	deleted, err := pgx.CollectRows(rows, pgx.RowTo[int64])
	if err != nil {
		return fmt.Errorf("撤回导入的通知渠道：%w", err)
	}
	for _, id := range deleted {
		if err := auth.AuditIn(ctx, tx, actor, "notify.channel.delete", fmt.Sprintf("notify_channel:%d", id)); err != nil {
			return err
		}
	}
	return nil
}
