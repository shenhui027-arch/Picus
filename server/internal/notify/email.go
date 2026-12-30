package notify

import (
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/tls"
	"errors"
	"fmt"
	"mime"
	"mime/multipart"
	"mime/quotedprintable"
	"net"
	"net/mail"
	"net/netip"
	"net/smtp"
	"net/textproto"
	"strconv"
	"strings"
	"time"
	"unicode"

	"picus/internal/httpapi"
)

type emailSettings struct {
	Host       string   `json:"host"`
	Port       int      `json:"port"`
	Security   string   `json:"security"` // none, starttls, tls
	Username   string   `json:"username"`
	From       string   `json:"from"`
	SkipVerify bool     `json:"skip_verify"`
	Recipients []string `json:"recipients"`
	Language   string   `json:"language"` // zh-CN, zh-TW, en; empty uses the site default
}

func (e emailSettings) check() string {
	if e.Host == "" || strings.ContainsAny(e.Host, "/\\@") || strings.ContainsFunc(e.Host, unicode.IsSpace) || strings.ContainsFunc(e.Host, unicode.IsControl) {
		return "notify.email_host_invalid"
	}
	if e.Port < 1 || e.Port > 65535 {
		return "notify.email_port_invalid"
	}
	if e.Security != "none" && e.Security != "starttls" && e.Security != "tls" {
		return "notify.email_security_invalid"
	}
	if _, err := mail.ParseAddress(e.From); err != nil || strings.ContainsAny(e.From, "\r\n") {
		return "notify.email_from_invalid"
	}
	if n := len(e.Recipients); n < 1 || n > 50 {
		return "notify.email_recipients_invalid"
	}
	for _, item := range e.Recipients {
		if _, err := mail.ParseAddress(item); err != nil || strings.ContainsAny(item, "\r\n") {
			return "notify.email_recipients_invalid"
		}
	}
	switch e.Language {
	case "", "zh-CN", "zh-TW", "en":
		return ""
	default:
		return "notify.email_language_invalid"
	}
}

type mailMessage struct {
	Subject, Text, HTML, MessageID, InReplyTo string
	DeliveryKey                               string
	References                                []string
}

// emailPlainAuth is PLAIN for channels explicitly configured without TLS.
type emailPlainAuth string

func (a emailPlainAuth) Start(*smtp.ServerInfo) (string, []byte, error) {
	return "PLAIN", []byte("\x00" + string(a)), nil
}

func (emailPlainAuth) Next(_ []byte, more bool) ([]byte, error) {
	if more {
		return nil, errors.New("unexpected PLAIN challenge")
	}
	return nil, nil
}

func sendEmail(ctx context.Context, e emailSettings, password, to string, m mailMessage) error {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	fail := func(stage, detail string, err error) error {
		// SMTP replies may echo credentials or the message. Keep only the numeric reply code.
		var response *textproto.Error
		switch {
		case errors.Is(ctx.Err(), context.DeadlineExceeded):
			detail = "操作超时"
		case errors.Is(ctx.Err(), context.Canceled):
			detail = "操作已取消"
		case errors.As(err, &response):
			detail = fmt.Sprintf("%s（SMTP %d）", detail, response.Code)
		}
		return &DeliveryFailure{Code: "notify.delivery_smtp_failed", Params: map[string]any{
			"stage": stage, "detail": cutRunes(detail, maxRemoteReason),
		}}
	}
	from, err := mail.ParseAddress(e.From)
	if err != nil {
		return fail("send", "发件人地址无效", err)
	}
	if m.MessageID == "" {
		domain := from.Address[strings.LastIndexByte(from.Address, '@')+1:]
		// An SMTP Message-ID aids reconciliation, but does not guarantee deduplication.
		digest := sha256.Sum256([]byte(strings.ToLower(to)))
		m.MessageID = fmt.Sprintf("<picus.%s.%x@%s>", m.DeliveryKey, digest[:6], domain)
	}

	recipient := (&mail.Address{Address: to}).String()
	sender := (&mail.Address{Address: from.Address}).String()
	var wire bytes.Buffer
	parts := multipart.NewWriter(&wire)
	fmt.Fprintf(&wire, "From: %s\r\nTo: %s\r\nSubject: %s\r\nDate: %s\r\nMessage-ID: %s\r\n",
		from.String(), recipient, mime.BEncoding.Encode("UTF-8", m.Subject),
		time.Now().Format(time.RFC1123Z), m.MessageID)
	if m.InReplyTo != "" {
		fmt.Fprintf(&wire, "In-Reply-To: %s\r\n", m.InReplyTo)
	}
	if len(m.References) != 0 {
		fmt.Fprintf(&wire, "References: %s\r\n", strings.Join(m.References, " "))
	}
	fmt.Fprintf(&wire, "MIME-Version: 1.0\r\nContent-Type: multipart/alternative; boundary=%q\r\n\r\n", parts.Boundary())
	for _, part := range []struct{ mediaType, body string }{{"text/plain", m.Text}, {"text/html", m.HTML}} {
		writer, err := parts.CreatePart(textproto.MIMEHeader{
			"Content-Type":              {part.mediaType + "; charset=UTF-8"},
			"Content-Transfer-Encoding": {"quoted-printable"},
		})
		if err != nil {
			return fail("send", "无法构造邮件正文", err)
		}
		encoded := quotedprintable.NewWriter(writer)
		if _, err := encoded.Write([]byte(part.body)); err != nil {
			return fail("send", "无法编码邮件正文", err)
		}
		if err := encoded.Close(); err != nil {
			return fail("send", "无法结束邮件正文", err)
		}
	}
	if err := parts.Close(); err != nil {
		return fail("send", "无法结束 MIME 消息", err)
	}

	if addr, parseErr := netip.ParseAddr(strings.Trim(e.Host, "[]")); parseErr == nil {
		if checkErr := httpapi.CheckDialAddr(net.IP(addr.AsSlice())); checkErr != nil {
			return fail("connect", "SMTP 服务器地址不被允许", checkErr)
		}
	}
	deadline, _ := ctx.Deadline()
	dialer := net.Dialer{Timeout: 15 * time.Second, Deadline: deadline, Control: httpapi.SafeDialControl}
	target := net.JoinHostPort(e.Host, strconv.Itoa(e.Port))
	tlsConfig := &tls.Config{ServerName: e.Host, InsecureSkipVerify: e.SkipVerify}
	var conn net.Conn
	if e.Security == "tls" {
		if err := ctx.Err(); err != nil {
			return fail("connect", "无法连接 SMTP 服务器", err)
		}
		conn, err = tls.DialWithDialer(&dialer, "tcp", target, tlsConfig)
	} else {
		conn, err = dialer.DialContext(ctx, "tcp", target)
	}
	if err != nil {
		if errors.Is(err, httpapi.ErrBlockedDial) {
			return fail("connect", "SMTP 服务器地址不被允许", err)
		}
		var networkErr *net.OpError
		if e.Security == "tls" && (!errors.As(err, &networkErr) || networkErr.Op != "dial") {
			return fail("tls", "无法建立 TLS 连接", err)
		}
		return fail("connect", "无法连接 SMTP 服务器", err)
	}
	defer conn.Close()
	if err := conn.SetDeadline(deadline); err != nil {
		return fail("connect", "无法设置 SMTP 超时", err)
	}
	stop := context.AfterFunc(ctx, func() { _ = conn.Close() })
	defer stop()
	client, err := smtp.NewClient(conn, e.Host)
	if err != nil {
		return fail("connect", "SMTP 欢迎响应无效", err)
	}
	if e.Security == "starttls" {
		if ok, _ := client.Extension("STARTTLS"); !ok {
			return fail("tls", "SMTP 服务器未提供 STARTTLS", nil)
		}
		if err := client.StartTLS(tlsConfig); err != nil {
			return fail("tls", "STARTTLS 升级失败", err)
		}
	}
	if e.Username != "" {
		a := smtp.PlainAuth("", e.Username, password, e.Host)
		if e.Security == "none" {
			a = emailPlainAuth(e.Username + "\x00" + password)
		}
		if err := client.Auth(a); err != nil {
			return fail("auth", "SMTP PLAIN 认证失败", err)
		}
	}
	if err := client.Mail(strings.TrimSuffix(strings.TrimPrefix(sender, "<"), ">")); err != nil {
		return fail("send", "SMTP 服务器拒绝发件人", err)
	}
	if err := client.Rcpt(strings.TrimSuffix(strings.TrimPrefix(recipient, "<"), ">")); err != nil {
		return fail("send", "SMTP 服务器拒绝收件人", err)
	}
	body, err := client.Data()
	if err != nil {
		return fail("send", "SMTP 服务器拒绝接收邮件数据", err)
	}
	if _, err := wire.WriteTo(body); err != nil {
		return fail("send", "写入 SMTP 邮件失败", err)
	}
	if err := body.Close(); err != nil {
		var reply *textproto.Error
		if !errors.As(err, &reply) {
			// The final dot may have arrived while the acknowledgement was lost.
			return &DeliveryFailure{Code: "notify.delivery_unknown"}
		}
		return fail("send", "SMTP 服务器未确认接收邮件", err)
	}
	return nil
}
