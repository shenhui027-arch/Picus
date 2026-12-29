package notify

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptrace"
	"net/url"
	"strconv"
	"sync/atomic"
	"time"
)

const (
	kindDingTalk = "dingtalk"
	kindFeishu   = "feishu"
	kindWeCom    = "wecom"
	kindWebhook  = "webhook"
	// kindIMBot is a chat of the IM bot: the address is "imbot://<platform>/<chat id>" and the
	// message goes out through the bot as a card people can act on.
	kindIMBot = "imbot"
	kindEmail = "email"

	sendTimeout     = 10 * time.Second
	maxResponseSize = 64 << 10
	maxRemoteReason = 200
)

// credentials is what the encrypted column holds. Both parts can identify the receiver or let
// someone post as us, so they never leave the server.
type credentials struct {
	URL    string         `json:"url"`
	Secret string         `json:"secret"`
	Email  *emailSettings `json:"email,omitempty"`
	// The first revision in which each current address was continuously authorized.
	// Keep this private alongside the credentials, separate from the channel API.
	RecipientSince map[string]int64 `json:"recipient_since,omitempty"`
}

// send posts msg to the receiver and judges its answer. Transport errors can expose the
// address and its token, so only their classification is returned.
func send(ctx context.Context, client *http.Client, kind string, c credentials, msg Message, claim *sendClaim) error {
	ctx, cancel := context.WithTimeout(ctx, sendTimeout)
	defer cancel()
	var started atomic.Bool
	ctx = httptrace.WithClientTrace(ctx, &httptrace.ClientTrace{WroteHeaders: func() { started.Store(true) }})
	request, err := buildRequest(ctx, kind, c, msg, time.Now())
	if err != nil {
		return &DeliveryFailure{Code: "notify.delivery_message_invalid"}
	}
	if kind == kindWebhook {
		request.Header.Set("Idempotency-Key", claim.key)
		// A receiver may ignore the key. Keep one wire request per recorded
		// attempt instead of letting Transport silently replay this POST.
		request.GetBody = nil
	}
	response, err := client.Do(request)
	if err != nil {
		if started.Load() {
			return &DeliveryFailure{Code: "notify.delivery_unknown"}
		}
		return &DeliveryFailure{Code: "notify.delivery_unreachable"}
	}
	defer response.Body.Close()
	claim.httpStatus = response.StatusCode
	// A generic webhook acknowledges with its status alone. Only bot
	// endpoints require an application code from the response body.
	if kind == kindWebhook || response.StatusCode < 200 || response.StatusCode > 299 {
		return judge(kind, response.StatusCode, nil)
	}
	body, err := io.ReadAll(io.LimitReader(response.Body, maxResponseSize))
	if err != nil {
		return &DeliveryFailure{Code: "notify.delivery_receiver_invalid"}
	}
	return judge(kind, response.StatusCode, body)
}

// buildRequest shapes msg for the receiver and signs it when a secret is set.
func buildRequest(ctx context.Context, kind string, c credentials, msg Message, now time.Time) (*http.Request, error) {
	target, err := url.Parse(c.URL)
	if err != nil {
		return nil, err
	}
	var body any
	header := http.Header{"Content-Type": {"application/json"}}
	switch kind {
	case kindDingTalk:
		body = map[string]any{"msgtype": "markdown", "markdown": map[string]string{"title": msg.Title, "text": withHeading(msg)}}
		if c.Secret != "" {
			timestamp := strconv.FormatInt(now.UnixMilli(), 10)
			query := target.Query()
			query.Set("timestamp", timestamp)
			query.Set("sign", sign([]byte(c.Secret), timestamp+"\n"+c.Secret))
			target.RawQuery = query.Encode() // also url-encodes the base64 signature, as DingTalk requires
		}
	case kindFeishu:
		card := map[string]any{
			"header":   map[string]any{"title": map[string]string{"tag": "plain_text", "content": msg.Title}, "template": msg.Color},
			"elements": []any{map[string]any{"tag": "div", "text": map[string]string{"tag": "lark_md", "content": msg.Text}}},
		}
		fields := map[string]any{"msg_type": "interactive", "card": card}
		if c.Secret != "" {
			timestamp := strconv.FormatInt(now.Unix(), 10)
			fields["timestamp"] = timestamp
			fields["sign"] = sign([]byte(timestamp+"\n"+c.Secret), "") // Feishu keys the HMAC with the string to sign and signs nothing
		}
		body = fields
	case kindWeCom:
		body = map[string]any{"msgtype": "markdown", "markdown": map[string]string{"content": withHeading(msg)}}
	default:
		// Group keys can contain every original alert label. Transform at the
		// outbound boundary so queued messages and retries are covered too.
		incident := msg.Incident
		if incident != nil && incident.GroupKey != "" {
			payload := *incident
			sum := sha256.Sum256([]byte(payload.GroupKey))
			payload.GroupKey = "sha256:" + base64.RawURLEncoding.EncodeToString(sum[:])
			incident = &payload
		}
		fields := map[string]any{"event": msg.Event, "incident": incident, "url": msg.Link}
		if msg.Event == "conclusion" || msg.Incident == nil || msg.Incident.Activity != nil {
			fields["title"], fields["text"] = msg.Title, msg.Text
		}
		if msg.Event == "conclusion" {
			fields["review"] = msg.Review
			if len(msg.Unverified) > 0 {
				fields["unverified"] = msg.Unverified
			}
		}
		body = fields
		if c.Secret != "" {
			header.Set("Authorization", "Bearer "+c.Secret)
		}
	}
	payload, err := json.Marshal(body)
	if err != nil {
		return nil, err
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, target.String(), bytes.NewReader(payload))
	if err != nil {
		return nil, err
	}
	request.Header = header
	return request, nil
}

// withHeading puts the title into the body of services that show only the body (WeCom) or, like DingTalk,
// show the title only in the notification preview.
func withHeading(msg Message) string {
	return "### " + msg.Title + "\n\n" + msg.Text
}

func sign(key []byte, message string) string {
	mac := hmac.New(sha256.New, key)
	mac.Write([]byte(message))
	return base64.StdEncoding.EncodeToString(mac.Sum(nil))
}

// judge decides from the HTTP status and body whether the receiver accepted the message. The chat
// services answer 200 with an error code in the body, so the status alone proves nothing.
func judge(kind string, status int, body []byte) error {
	if status < 200 || status > 299 {
		return &DeliveryFailure{Code: "notify.delivery_receiver_http", Params: map[string]any{"upstream_status": status}}
	}
	if kind == kindWebhook {
		return nil
	}
	codeField, reasonField := "errcode", "errmsg"
	if kind == kindFeishu {
		codeField, reasonField = "code", "msg"
	}
	var answer map[string]json.RawMessage
	if err := json.Unmarshal(body, &answer); err != nil {
		return &DeliveryFailure{Code: "notify.delivery_receiver_invalid"}
	}
	var code *int
	if err := json.Unmarshal(answer[codeField], &code); err != nil || code == nil {
		return &DeliveryFailure{Code: "notify.delivery_receiver_invalid"}
	}
	if *code == 0 {
		return nil
	}
	var reason string
	_ = json.Unmarshal(answer[reasonField], &reason)
	if runes := []rune(reason); len(runes) > maxRemoteReason {
		reason = string(runes[:maxRemoteReason]) + "…"
	}
	params := map[string]any{"upstream_code": *code}
	if reason != "" {
		params["detail"] = reason
	}
	return &DeliveryFailure{Code: "notify.delivery_receiver_rejected", Params: params}
}
