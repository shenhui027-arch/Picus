// Package imbot is the bot in Feishu, DingTalk and WeCom: it pushes incident and approval cards,
// lets bound people act on them, and answers questions through the assistant.
//
// What holds whatever a platform, a card or a message says:
//   - an IM identity does nothing until it is bound to a Picus user, and then acts as that user,
//     with that user's role read at the moment of each action;
//   - who acted is the user id the platform signed (or sent over the authenticated long
//     connection), never a field of a card or a message;
//   - every inbound event is verified, then checked for age and repetition, before any work;
//   - nothing here starts an action, changes configuration or runs a workflow.
package imbot

import (
	"context"
	"errors"
	"net/http"
	"time"
)

// The platforms.
const (
	Feishu   = "feishu"
	DingTalk = "dingtalk"
	WeCom    = "wecom"
)

var platforms = []string{Feishu, DingTalk, WeCom}

// How events arrive: over a connection the server opens (no inbound access needed), or by the
// platform calling our public callback route. Feishu offers both; DingTalk is stream only, because
// its HTTP callback signs the timestamp and not the body; WeCom is callback only.
const (
	modeStream   = "stream"
	modeCallback = "callback"
)

// replayWindow is how old an inbound event may be.
const replayWindow = 5 * time.Minute

// settings is the non-secret part of a platform's configuration.
type settings struct {
	BaseURL        string `json:"base_url"`         // "" = the platform's public API; set for private deployments
	AgentID        string `json:"agent_id"`         // WeCom: the application's AgentId
	RobotCode      string `json:"robot_code"`       // DingTalk: defaults to the AppKey
	CardTemplateID string `json:"card_template_id"` // DingTalk: the card template; without it cards go out as text
	Language       string `json:"language"`         // language of what the bot writes: zh-CN, zh-TW or en
}

// credentials is the sealed part.
type credentials struct {
	AppSecret   string `json:"app_secret"`
	VerifyToken string `json:"verify_token"` // Feishu Verification Token, WeCom Token
	EncryptKey  string `json:"encrypt_key"`  // Feishu Encrypt Key, WeCom EncodingAESKey
}

// config is one platform's application as stored.
type config struct {
	Platform string
	Enabled  bool
	Mode     string
	AppID    string // App ID, AppKey or CorpID
	settings
	credentials
}

// target is where a message goes: a group chat, or one person.
type target struct {
	Chat string
	User string
}

// card is what the bot shows about an incident or an action request, before a platform shapes it.
// All text is plain: a connector escapes it for its own markup.
type card struct {
	Title         string
	Tone          string // red, orange, yellow, blue, green or grey
	Fields        []field
	Text          string   // a paragraph under the fields; may be empty
	Footer        string   // the state line, e.g. who acknowledged; may be empty
	Link          string   // console address; empty without a public URL
	LinkTo        string   // label of the link
	RelatedFault  string   // related fault line; may be empty
	RunbookLink   string   // the alert's runbook (http or https only); may be empty
	RunbookLabel  string   // label of the runbook link
	AnalysisLink  string   // console address of the fault analysis
	AnalysisLabel string   // label of the analysis link
	Buttons       []button // none on a card that can no longer be acted on
}

type field struct{ Label, Value string }

// button carries a token naming the object and the action ("incident:12:acknowledge"). It never
// names a person: who pressed it comes from the platform.
type button struct {
	Label string
	Token string
	Style string // "primary", "danger" or ""
}

// inMessage is a text message someone sent to the bot.
type inMessage struct {
	Platform  string
	UserID    string // the sender as the platform identifies them
	UserName  string // for display only
	ChatID    string // empty in a direct chat
	ChatName  string
	Group     bool
	Mentioned bool // the bot was @-mentioned; always true in a direct chat
	Text      string
}

// inAction is a button of a card being pressed.
type inAction struct {
	Platform   string
	UserID     string // the person who pressed it, as the platform identifies them
	Token      string // the button's token
	MessageRef string // the card, as sendCard returned it
}

// actionResult is what pressing a button led to: a short line for the person and, when the card
// changed, the card to show in its place.
type actionResult struct {
	Toast string
	Card  *card
}

// handler is what a connector hands verified events to.
type handler interface {
	// fresh reports whether the event is new: not older than replayWindow and not seen before.
	// Connectors call it after verifying and before anything else, and drop the event on false.
	fresh(ctx context.Context, platform, eventID string, at time.Time) bool
	// message handles a text message. It returns at once; slow work goes on in the background.
	message(in inMessage)
	// action handles a pressed button and returns what to show, within the platform's deadline.
	action(ctx context.Context, in inAction) actionResult
	// seen records a group chat the bot is in.
	seen(ctx context.Context, platform, chatID, name string)
}

// connector is one platform's protocol.
type connector interface {
	// check proves the credentials by fetching an access token.
	check(ctx context.Context) error
	// run holds the long connection of stream mode: it connects, calls up once the platform has
	// accepted the connection, serves events until the connection ends or ctx is done, and
	// returns why it ended. The caller reconnects with backoff.
	run(ctx context.Context, h handler, up func()) error
	// callback serves the platform's HTTP callback: verify and decrypt, then hand to h.
	callback(w http.ResponseWriter, r *http.Request, h handler)
	sendText(ctx context.Context, to target, text string) error
	// sendCard returns what updateCard and inAction.MessageRef identify the card by, and what
	// else the platform needs to update it later (aux).
	// key is the caller's UUID; retries reuse it to avoid duplicate messages.
	// DingTalk text delivery has no platform idempotency key.
	sendCard(ctx context.Context, to target, c card, key string) (ref, aux string, err error)
	updateCard(ctx context.Context, ref, aux string, c card) error
	// displayName asks the platform's directory for a person's name, for showing whom a binding
	// code belongs to. An empty name with a nil error means the platform would not say.
	displayName(ctx context.Context, userID string) (string, error)
}

// errNotUpdatable is what updateCard returns for a message the platform can never change in place.
var errNotUpdatable = errors.New("imbot: message cannot be updated")

// Reason codes of a failed platform call, shown in the console as "imbot.reason.<code>".
const (
	reasonAuth               = "auth_failed"          // the platform refused the application's credentials
	reasonUnreachable        = "unreachable"          // no answer from the platform's address
	reasonRejected           = "rejected"             // the platform answered with an error; Detail carries its code
	reasonProtocol           = "protocol"             // the answer was not what the protocol says
	reasonCredentials        = "credentials_lost"     // the stored credentials cannot be opened with the current master key
	reasonIncomplete         = "incomplete"           // a required field of the configuration is empty
	reasonNoStream           = "no_stream"            // the platform has no long connection; use callback mode
	reasonStreamOfficialOnly = "stream_official_only" // the long connection only goes to the official platform; use callback mode
)

// platformError is a failed platform call. Detail is the platform's own error code and message,
// cut short; it never contains an address, a token or a secret.
type platformError struct {
	Code   string
	Detail string
}

func (e *platformError) Error() string {
	if e.Detail == "" {
		return e.Code
	}
	return e.Code + ": " + e.Detail
}

func failure(code, detail string) error { return &platformError{Code: code, Detail: detail} }

// reasonOf returns the reason code and detail of err; anything unexpected is "unreachable".
func reasonOf(err error) (code, detail string) {
	var pe *platformError
	if errors.As(err, &pe) {
		return pe.Code, pe.Detail
	}
	return reasonUnreachable, ""
}

// newConnector builds the connector of a platform from its configuration.
func newConnector(cfg config, client *http.Client) connector {
	switch cfg.Platform {
	case Feishu:
		return &feishu{cfg: cfg, client: client}
	case DingTalk:
		return &dingtalk{cfg: cfg, client: client}
	default:
		return &wecom{cfg: cfg, client: client}
	}
}
