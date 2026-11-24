package skillclient

import (
	"context"
	"errors"
	"fmt"
	"net"
	"strings"
	"unicode"
)

type Kind string

const (
	KindAuth          Kind = "auth"
	KindTLS           Kind = "tls"
	KindConnect       Kind = "connect"
	KindTimeout       Kind = "timeout"
	KindNotRegistered Kind = "not_registered"
	KindConfig        Kind = "config"
	KindServer        Kind = "server"
	KindProtocol      Kind = "protocol"
	KindNoVariant     Kind = "no_variant"
	KindWrongRole     Kind = "wrong_role"
)

type Error struct {
	Kind Kind
	Msg  string
}

func (e *Error) Error() string { return string(e.Kind) + ": " + e.Msg }

func Errorf(kind Kind, format string, args ...any) *Error {
	return &Error{Kind: kind, Msg: oneLine(fmt.Sprintf(format, args...))}
}

func oneLine(s string) string {
	s = strings.TrimSpace(strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return ' '
		}
		return r
	}, s))
	runes := []rune(s)
	return string(runes[:min(len(runes), 300)])
}

// Sanitize redacts credentials before the diagnostic is shortened or sent to a caller.
func (t *Target) Sanitize(s string) string {
	return oneLine(t.Redact(s))
}

// Redact masks registered credentials and connection strings without shortening the text.
func (t *Target) Redact(s string) string {
	for _, secret := range t.Secrets() {
		s = strings.ReplaceAll(s, secret, "***")
	}
	return MaskConnectionStrings(s)
}

func (t *Target) failure(ctx context.Context, err error, fallback Kind) *Error {
	if ctx.Err() != nil {
		return Errorf(KindTimeout, "%s", ctx.Err())
	}
	var classified *Error
	if errors.As(err, &classified) {
		return &Error{Kind: classified.Kind, Msg: t.Redact(classified.Msg)}
	}
	var networkErr net.Error
	message := err.Error()
	lower := strings.ToLower(message)
	kind := fallback
	switch {
	case errors.Is(err, context.DeadlineExceeded), strings.Contains(lower, "i/o timeout"),
		errors.As(err, &networkErr) && networkErr.Timeout():
		kind = KindTimeout
	case strings.Contains(lower, "x509:"), strings.Contains(lower, "tls:"),
		strings.Contains(lower, "does not support tls"), strings.Contains(lower, "refused tls"),
		strings.Contains(lower, "http response to https client"):
		kind = KindTLS
	case strings.Contains(lower, "connection refused"), strings.Contains(lower, "no such host"),
		strings.Contains(lower, "network is unreachable"), strings.Contains(lower, "no route to host"):
		kind = KindConnect
	}
	return &Error{Kind: kind, Msg: t.Redact(message)}
}

func outputError(t *Target, ctx context.Context, err error) error {
	if err == nil || errors.Is(err, ErrOutputFull) {
		return nil
	}
	return t.failure(ctx, err, KindProtocol)
}
