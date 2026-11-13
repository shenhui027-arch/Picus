package imbot

import (
	"context"
	"strings"
	"sync/atomic"
	"time"

	larkcore "github.com/larksuite/oapi-sdk-go/v3/core"
	"github.com/larksuite/oapi-sdk-go/v3/event/dispatcher"
	"github.com/larksuite/oapi-sdk-go/v3/event/dispatcher/callback"
	larkim "github.com/larksuite/oapi-sdk-go/v3/service/im/v1"
	larkws "github.com/larksuite/oapi-sdk-go/v3/ws"
)

func connFeishuString(value *string) string {
	if value == nil {
		return ""
	}
	return *value
}

func (f *feishu) run(ctx context.Context, h handler, up func()) error {
	if f.cfg.AppID == "" || f.cfg.AppSecret == "" {
		return failure(reasonIncomplete, "")
	}
	f.loadBot(ctx)
	d := dispatcher.NewEventDispatcher("", "").
		OnP2MessageReceiveV1(func(ctx context.Context, e *larkim.P2MessageReceiveV1) error {
			ctx, cancel := context.WithTimeout(ctx, 2500*time.Millisecond)
			defer cancel()
			if e == nil || e.EventV2Base == nil || e.EventV2Base.Header == nil {
				return failure(reasonProtocol, "")
			}
			at, valid := connTime(e.EventV2Base.Header.CreateTime)
			if !valid || !h.fresh(ctx, Feishu, e.EventV2Base.Header.EventID, at) {
				return nil
			}
			if e.Event == nil || e.Event.Sender == nil || e.Event.Sender.SenderId == nil || e.Event.Message == nil {
				return failure(reasonProtocol, "")
			}
			message := connFeishuMessage{
				UserID:      connFeishuString(e.Event.Sender.SenderId.OpenId),
				ChatID:      connFeishuString(e.Event.Message.ChatId),
				ChatType:    connFeishuString(e.Event.Message.ChatType),
				MessageType: connFeishuString(e.Event.Message.MessageType),
				Content:     connFeishuString(e.Event.Message.Content),
			}
			for _, mention := range e.Event.Message.Mentions {
				if mention != nil && mention.Id != nil {
					message.MentionIDs = append(message.MentionIDs, connFeishuString(mention.Id.OpenId))
				}
			}
			return f.message(ctx, message, h)
		}).
		OnP2ChatMemberBotAddedV1(func(ctx context.Context, e *larkim.P2ChatMemberBotAddedV1) error {
			ctx, cancel := context.WithTimeout(ctx, 2500*time.Millisecond)
			defer cancel()
			if e == nil || e.EventV2Base == nil || e.EventV2Base.Header == nil {
				return failure(reasonProtocol, "")
			}
			at, valid := connTime(e.EventV2Base.Header.CreateTime)
			if !valid || !h.fresh(ctx, Feishu, e.EventV2Base.Header.EventID, at) {
				return nil
			}
			if e.Event == nil || connFeishuString(e.Event.ChatId) == "" {
				return failure(reasonProtocol, "")
			}
			h.seen(ctx, Feishu, connFeishuString(e.Event.ChatId), connFeishuString(e.Event.Name))
			return nil
		}).
		OnP2CardActionTrigger(func(ctx context.Context, e *callback.CardActionTriggerEvent) (*callback.CardActionTriggerResponse, error) {
			ctx, cancel := context.WithTimeout(ctx, 2500*time.Millisecond)
			defer cancel()
			response := &callback.CardActionTriggerResponse{}
			if e == nil || e.EventV2Base == nil || e.EventV2Base.Header == nil {
				return nil, failure(reasonProtocol, "")
			}
			at, valid := connTime(e.EventV2Base.Header.CreateTime)
			if !valid || !h.fresh(ctx, Feishu, e.EventV2Base.Header.EventID, at) {
				return response, nil
			}
			if e.Event == nil || e.Event.Operator == nil || e.Event.Action == nil || e.Event.Context == nil {
				return nil, failure(reasonProtocol, "")
			}
			token, _ := e.Event.Action.Value["t"].(string)
			if e.Event.Operator.OpenID == "" || token == "" {
				return nil, failure(reasonProtocol, "")
			}
			result := h.action(ctx, inAction{Platform: Feishu, UserID: e.Event.Operator.OpenID,
				Token: token, MessageRef: e.Event.Context.OpenMessageID})
			if result.Toast != "" {
				response.Toast = &callback.Toast{Type: "info", Content: result.Toast}
			}
			if result.Card != nil {
				response.Card = &callback.Card{Type: "raw", Data: connFeishuCard(*result.Card)}
			}
			return response, nil
		})
	var tooLarge atomic.Bool
	httpClient := connClient(f.client)
	httpClient.Transport = &cappedTransport{next: httpClient.Transport, limit: connBodyLimit, tripped: &tooLarge}
	opts := []larkws.ClientOption{
		larkws.WithHttpClient(httpClient),
		larkws.WithEventHandler(d),
		larkws.WithAutoReconnect(false),
		larkws.WithOnReady(func() {
			if up != nil {
				up()
			}
		}),
		larkws.WithLogLevel(larkcore.LogLevelError),
	}
	if f.cfg.BaseURL != "" {
		opts = append(opts, larkws.WithDomain(f.cfg.BaseURL))
	}
	client := larkws.NewClient(f.cfg.AppID, f.cfg.AppSecret, opts...)
	defer client.Close()
	if err := client.Start(ctx); err != nil {
		if tooLarge.Load() {
			return failure(reasonProtocol, "")
		}
		reason := reasonUnreachable
		message := strings.ToLower(err.Error())
		if strings.Contains(message, "auth") || (strings.Contains(message, "app") && strings.Contains(message, "secret")) {
			reason = reasonAuth
		}
		return failure(reason, "")
	}
	return nil
}
