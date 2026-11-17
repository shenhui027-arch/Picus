package assistant

import (
	"context"

	"picus/internal/auth"
)

// OwnsReply reports whether message id is a finished reply of the model in one of user's own
// conversations: not a person's message, not a notice the platform wrote (no model, no run), not a
// reply still being written. Anyone else's, an administrator's included, is as if it did not exist.
func (m *Module) OwnsReply(ctx context.Context, user auth.User, id int64) (bool, error) {
	var owned bool
	err := m.pool.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM assistant_messages msg JOIN assistant_conversations c ON c.id = msg.conversation_id
		WHERE msg.id = $1 AND msg.role = 'assistant' AND (msg.run_id IS NOT NULL OR msg.model_name <> '') AND msg.status <> $3
		  AND c.user_id = $2)`, id, user.ID, statusStreaming).Scan(&owned)
	return owned, err
}

// OwnsConversation reports whether conversation id is user's own.
func (m *Module) OwnsConversation(ctx context.Context, user auth.User, id int64) (bool, error) {
	var owned bool
	err := m.pool.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM assistant_conversations WHERE id = $1 AND user_id = $2)`, id, user.ID).Scan(&owned)
	return owned, err
}
