package notify

import (
	"bufio"
	"encoding/base64"
	"io"
	"mime"
	"mime/multipart"
	"net"
	"net/mail"
	"strings"
	"sync"
	"testing"
)

// fakeSMTP is a plain SMTP server for tests: it takes AUTH PLAIN, records each message, and can refuse
// the next few messages with a temporary error.
type fakeSMTP struct {
	addr string
	ln   net.Listener

	mu          sync.Mutex
	mails       []receivedMail
	auths       []string        // "user\x00password" as decoded
	failNext    int             // answer DATA with 451 this many more times
	dropNextAck bool            // accept the next message, then close before replying
	beforeAck   <-chan struct{} // optional barrier between accepting DATA and replying
}

type receivedMail struct {
	From   string
	To     []string
	Header mail.Header
	Text   string // the text/plain part
	HTML   string // the text/html part
}

func newFakeSMTP(t *testing.T) *fakeSMTP {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	f := &fakeSMTP{addr: ln.Addr().String(), ln: ln}
	go f.serve()
	t.Cleanup(func() { _ = ln.Close() })
	return f
}

func (f *fakeSMTP) host() string { h, _, _ := net.SplitHostPort(f.addr); return h }
func (f *fakeSMTP) port() string { _, p, _ := net.SplitHostPort(f.addr); return p }

func (f *fakeSMTP) received() []receivedMail {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]receivedMail(nil), f.mails...)
}

func (f *fakeSMTP) serve() {
	for {
		conn, err := f.ln.Accept()
		if err != nil {
			return
		}
		go f.session(conn)
	}
}

func (f *fakeSMTP) session(conn net.Conn) {
	defer conn.Close()
	r := bufio.NewReader(conn)
	say := func(line string) { _, _ = io.WriteString(conn, line+"\r\n") }
	say("220 fake ESMTP")
	var from string
	var to []string
	for {
		line, err := r.ReadString('\n')
		if err != nil {
			return
		}
		line = strings.TrimRight(line, "\r\n")
		verb := strings.ToUpper(strings.SplitN(line, " ", 2)[0])
		switch verb {
		case "EHLO", "HELO":
			say("250-fake")
			say("250 AUTH PLAIN")
		case "AUTH":
			parts := strings.Fields(line)
			if len(parts) == 3 {
				raw, _ := base64.StdEncoding.DecodeString(parts[2])
				f.mu.Lock()
				f.auths = append(f.auths, strings.TrimPrefix(string(raw), "\x00"))
				f.mu.Unlock()
			}
			say("235 ok")
		case "MAIL":
			from, to = strings.Trim(strings.TrimPrefix(line[5:], "FROM:"), "<> "), nil
			say("250 ok")
		case "RCPT":
			to = append(to, strings.Trim(strings.TrimPrefix(line[5:], "TO:"), "<> "))
			say("250 ok")
		case "DATA":
			f.mu.Lock()
			beforeAck := f.beforeAck
			fail := f.failNext > 0
			if fail {
				f.failNext--
			}
			f.mu.Unlock()
			if fail {
				say("451 try again later")
				continue
			}
			say("354 go on")
			var data strings.Builder
			for {
				l, err := r.ReadString('\n')
				if err != nil {
					return
				}
				if l == ".\r\n" {
					break
				}
				data.WriteString(strings.TrimPrefix(l, "."))
			}
			f.record(from, to, data.String())
			f.mu.Lock()
			dropAck := f.dropNextAck
			f.dropNextAck = false
			f.mu.Unlock()
			if dropAck {
				return
			}
			if beforeAck != nil {
				<-beforeAck
			}
			say("250 queued")
		case "RSET", "NOOP":
			say("250 ok")
		case "QUIT":
			say("221 bye")
			return
		default:
			say("502 not implemented")
		}
	}
}

func (f *fakeSMTP) record(from string, to []string, data string) {
	got := receivedMail{From: from, To: to}
	if msg, err := mail.ReadMessage(strings.NewReader(data)); err == nil {
		got.Header = msg.Header
		if _, params, err := mime.ParseMediaType(msg.Header.Get("Content-Type")); err == nil && params["boundary"] != "" {
			parts := multipart.NewReader(msg.Body, params["boundary"])
			for {
				part, err := parts.NextPart() // decodes quoted-printable
				if err != nil {
					break
				}
				body, _ := io.ReadAll(part)
				switch {
				case strings.HasPrefix(part.Header.Get("Content-Type"), "text/plain"):
					got.Text = string(body)
				case strings.HasPrefix(part.Header.Get("Content-Type"), "text/html"):
					got.HTML = string(body)
				}
			}
		}
	}
	f.mu.Lock()
	f.mails = append(f.mails, got)
	f.mu.Unlock()
}

// subject decodes the RFC 2047 subject of a received mail.
func (m receivedMail) subject() string {
	s, err := new(mime.WordDecoder).DecodeHeader(m.Header.Get("Subject"))
	if err != nil {
		return m.Header.Get("Subject")
	}
	return s
}
