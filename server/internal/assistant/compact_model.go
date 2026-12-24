package assistant

import (
	"context"

	"picus/internal/llm"
)

// compactModel resolves the model used for conversation compaction: a dedicated PurposeFast
// default when configured, otherwise keeping the conversation's model (falling back to PurposeChat).
func (m *Module) compactModel(ctx context.Context, fallbackClient llm.Client, fallbackModel llm.Model) (llm.Client, llm.Model) {
	if m.models == nil {
		return fallbackClient, fallbackModel
	}
	fastID, err := m.models.DefaultID(ctx, llm.PurposeFast)
	if err != nil {
		return fallbackClient, fallbackModel
	}
	if fallbackClient != nil && fastID != 0 {
		if fastID == fallbackModel.ID {
			return fallbackClient, fallbackModel
		}
		if chatID, chatErr := m.models.DefaultID(ctx, llm.PurposeChat); chatErr == nil && fastID == chatID {
			return fallbackClient, fallbackModel
		}
	}
	if client, model, err := m.models.Default(ctx, llm.PurposeFast); err == nil && client != nil {
		return client, model
	}
	return fallbackClient, fallbackModel
}
