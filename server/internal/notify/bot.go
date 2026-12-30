package notify

import (
	"context"
	"net/url"
	"strings"
)

// Bot is the IM bot as this package uses it; *imbot.Module satisfies it.
type Bot interface {
	// Deliver posts a notification into a chat of the bot. For an incident (incidentID != 0) the
	// bot builds a card people can act on; anything else goes out as title and text.
	Deliver(ctx context.Context, deliveryID int64, deliveryKey, platform, chat string, incidentID int64, title, text string) error
	BoundRecipientEnabled(platform string) bool
	DeliverToBoundUser(ctx context.Context, deliveryID int64, platform, imUserID, title, text string) error
}

// UseBot lets channels of kind "imbot" deliver through the IM bot. Call it before serving.
func (s *Service) UseBot(bot Bot) { s.bot = bot }

// targetFits reports whether address is of the kind's form: "imbot://…" for a channel of the IM
// bot and only for it.
func targetFits(kind, address string) bool {
	return (kind == kindIMBot) == strings.HasPrefix(address, kindIMBot+"://")
}

// viaBot sends msg to the chat an "imbot://<platform>/<chat id>" address names.
func (s *Service) viaBot(ctx context.Context, deliveryID int64, deliveryKey, address string, msg Message) error {
	u, err := url.Parse(address)
	if err != nil || u.Scheme != kindIMBot || u.Host == "" {
		return &DeliveryFailure{Code: "notify.delivery_message_invalid"}
	}
	if s.bot == nil {
		return &DeliveryFailure{Code: "notify.delivery_im_disabled"}
	}
	var incidentID int64
	if msg.Event == "created" && msg.Incident != nil && msg.Incident.Activity != nil {
		incidentID = msg.Incident.ID
	}
	return s.bot.Deliver(ctx, deliveryID, deliveryKey, u.Host, strings.TrimPrefix(u.Path, "/"), incidentID, msg.Title, msg.Text)
}
