package assistant

import (
	"context"

	"picus/internal/auth"
)

// OwnsReply reports whether message id is a reply (not a person's message) in one of user's own
// conversations. Anyone else's, an administrator's included, is as if it did not exist.
func (m *Module) OwnsReply(ctx context.Context, user auth.User, id int64) (bool, error) {
	var owned bool
	err := m.pool.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM assistant_messages msg JOIN assistant_conversations c ON c.id = msg.conversation_id
		WHERE msg.id = $1 AND msg.role = 'assistant' AND c.user_id = $2)`, id, user.ID).Scan(&owned)
	return owned, err
}

// OwnsConversation reports whether conversation id is user's own.
func (m *Module) OwnsConversation(ctx context.Context, user auth.User, id int64) (bool, error) {
	var owned bool
	err := m.pool.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM assistant_conversations WHERE id = $1 AND user_id = $2)`, id, user.ID).Scan(&owned)
	return owned, err
}
