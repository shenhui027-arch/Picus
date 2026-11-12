// Package edge is the picus-edge agent that runs on a managed machine.
//
// It enrolls once with a one-time token, then keeps a WebSocket tunnel open to the server: it
// reports host facts and a heartbeat with basic usage figures, and answers requests the server
// sends down the tunnel (today only "ping"). The wire format lives in package edgeproto.
//
// It never listens on a port, never runs commands and never writes outside its state directory.
// Credentials and tokens are never logged.
package edge

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"math/rand/v2"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/coder/websocket"

	"picus/internal/edgeproto"
)

// ErrRevoked means the server said, with edgeproto.RevokedHeader, that no device holds this credential:
// the device was removed and must enroll again. A bare 401 is not this error.
var ErrRevoked = errors.New("平台已不认识这台设备（凭据被拒绝），需要重新注册")

// errRejected is a 401 without the revoked marker, for example from a proxy or WAF; it is retried.
var errRejected = errors.New("平台拒绝了连接（401）但没有标识为吊销，将继续重试")

const (
	writeTimeout = 10 * time.Second
	dialTimeout  = 15 * time.Second
	readLimit    = 1 << 20
)

// Agent keeps the tunnel to the server. Zero timing fields take their production defaults.
type Agent struct {
	Server     string // http(s) address of the platform
	Insecure   bool   // accept a plain http:// Server (lab on a trusted network only)
	Credential string
	Version    string
	Log        *slog.Logger

	HeartbeatInterval time.Duration // default edgeproto.HeartbeatInterval
	FactsInterval     time.Duration // default edgeproto.FactsInterval
	MinBackoff        time.Duration // default 1s
	MaxBackoff        time.Duration // default edgeproto.MaxBackoff
	StableAfter       time.Duration // a tunnel held this long resets the backoff; default 1 minute
}

func (a *Agent) defaults() {
	if a.Log == nil {
		a.Log = slog.Default()
	}
	if a.HeartbeatInterval <= 0 {
		a.HeartbeatInterval = edgeproto.HeartbeatInterval
	}
	if a.FactsInterval <= 0 {
		a.FactsInterval = edgeproto.FactsInterval
	}
	if a.MinBackoff <= 0 {
		a.MinBackoff = time.Second
	}
	if a.MaxBackoff <= 0 {
		a.MaxBackoff = edgeproto.MaxBackoff
	}
	if a.StableAfter <= 0 {
		a.StableAfter = time.Minute
	}
}

// Run connects and reconnects until ctx is cancelled (returns nil) or the server marks the
// credential revoked (returns ErrRevoked).
func (a *Agent) Run(ctx context.Context) error {
	a.defaults()
	wsURL, err := tunnelURL(a.Server, a.Insecure)
	if err != nil {
		return err
	}
	if a.Insecure {
		a.Log.Warn("使用 --insecure：设备凭据在明文连接上传输，仅限可信内网")
	}
	CollectMetrics(ctx) // baseline: the first heartbeat should not be the average since boot

	backoff := a.MinBackoff
	for {
		started := time.Now()
		err := a.session(ctx, wsURL)
		if ctx.Err() != nil {
			return nil
		}
		if errors.Is(err, ErrRevoked) {
			return err
		}
		if time.Since(started) >= a.StableAfter {
			backoff = a.MinBackoff
		}
		if errors.Is(err, errRejected) {
			backoff = a.MaxBackoff
		}
		wait := backoff/2 + rand.N(backoff/2+1)
		a.Log.Warn("tunnel lost, will retry", "error", err, "retry_in", wait.Round(time.Millisecond).String())
		select {
		case <-ctx.Done():
			return nil
		case <-time.After(wait):
		}
		backoff = min(backoff*2, a.MaxBackoff)
	}
}

func tunnelURL(server string, insecure bool) (string, error) {
	server, err := NormalizeServer(server, insecure)
	if err != nil {
		return "", err
	}
	if rest, ok := strings.CutPrefix(server, "https://"); ok {
		server = "wss://" + rest
	} else {
		server = "ws://" + strings.TrimPrefix(server, "http://")
	}
	return server + "/api/v1/devices/tunnel", nil
}

// session runs one tunnel until it breaks or ctx ends.
func (a *Agent) session(ctx context.Context, wsURL string) error {
	dialCtx, cancel := context.WithTimeout(ctx, dialTimeout)
	conn, resp, err := websocket.Dial(dialCtx, wsURL, &websocket.DialOptions{
		HTTPHeader: http.Header{"Authorization": {"Bearer " + a.Credential}},
	})
	cancel()
	if err != nil {
		if resp != nil && resp.StatusCode == http.StatusUnauthorized {
			if resp.Header.Get(edgeproto.RevokedHeader) == "1" {
				return ErrRevoked
			}
			return errRejected
		}
		return fmt.Errorf("连接隧道失败：%w", withoutURL(err))
	}
	conn.SetReadLimit(readLimit)
	a.Log.Info("tunnel connected")

	t := &tunnel{conn: conn}
	ctx, stop := context.WithCancel(ctx)
	defer stop()

	// The reader gets its own context: cancelling a read tears the connection down at once, which
	// on shutdown would cut the close handshake short.
	readCtx, stopRead := context.WithCancel(context.WithoutCancel(ctx))
	defer stopRead()
	readErr := make(chan error, 1)
	go func() { readErr <- a.readLoop(readCtx, t) }()

	err = a.sendLoop(ctx, t, readErr)
	if err == nil {
		conn.Close(websocket.StatusNormalClosure, "edge stopping")
		return nil
	}
	conn.CloseNow()
	return err
}

// withoutURL drops the request URL from a dial error; it is noise for the user.
func withoutURL(err error) error {
	var ue *url.Error
	if errors.As(err, &ue) {
		return ue.Err
	}
	return err
}

// sendLoop writes hello, facts and heartbeat, then heartbeats and facts on their timers. It
// returns nil only when ctx ends.
func (a *Agent) sendLoop(ctx context.Context, t *tunnel, readErr <-chan error) error {
	sendFacts := func() error {
		facts, err := CollectFacts(ctx)
		if err != nil {
			a.Log.Warn("collecting host facts failed", "error", err)
			return nil // retry on the next tick; the tunnel itself is fine
		}
		return t.write(ctx, edgeproto.TypeFacts, "", facts)
	}
	sendHeartbeat := func() error {
		if err := t.write(ctx, edgeproto.TypeHeartbeat, "", edgeproto.Heartbeat{Metrics: CollectMetrics(ctx)}); err != nil {
			return err
		}
		// A write can succeed into a dead connection for minutes; the ping proves the server still answers.
		pingCtx, cancel := context.WithTimeout(ctx, writeTimeout)
		defer cancel()
		return t.conn.Ping(pingCtx)
	}

	if err := t.write(ctx, edgeproto.TypeHello, "", edgeproto.Hello{EdgeVersion: a.Version}); err != nil {
		return ctxOr(ctx, err)
	}
	if err := sendFacts(); err != nil {
		return ctxOr(ctx, err)
	}
	if err := sendHeartbeat(); err != nil {
		return ctxOr(ctx, err)
	}

	hb := time.NewTicker(a.HeartbeatInterval)
	defer hb.Stop()
	fc := time.NewTicker(a.FactsInterval)
	defer fc.Stop()
	for {
		select {
		case <-ctx.Done():
			return nil
		case err := <-readErr:
			return ctxOr(ctx, err)
		case <-hb.C:
			if err := sendHeartbeat(); err != nil {
				return ctxOr(ctx, err)
			}
		case <-fc.C:
			if err := sendFacts(); err != nil {
				return ctxOr(ctx, err)
			}
		}
	}
}

// ctxOr maps any error caused by cancellation to nil, so a shutdown closes the tunnel cleanly.
func ctxOr(ctx context.Context, err error) error {
	if ctx.Err() != nil {
		return nil
	}
	return err
}

func (a *Agent) readLoop(ctx context.Context, t *tunnel) error {
	for {
		_, data, err := t.conn.Read(ctx)
		if err != nil {
			return err
		}
		var env edgeproto.Envelope
		if err := json.Unmarshal(data, &env); err != nil {
			a.Log.Warn("ignoring malformed frame", "error", err)
			continue
		}
		if env.Type != edgeproto.TypeRequest {
			continue
		}
		var resp edgeproto.Response
		var req edgeproto.Request
		switch {
		case json.Unmarshal(env.Payload, &req) != nil:
			resp.Error = "malformed request"
		case req.Method == edgeproto.MethodPing:
			resp.Result = json.RawMessage(`{}`)
		default:
			resp.Error = "unsupported method: " + req.Method
		}
		if err := t.write(ctx, edgeproto.TypeResponse, env.ID, resp); err != nil {
			return err
		}
	}
}

// tunnel serializes writes: the heartbeat loop and the request handler share one connection.
type tunnel struct {
	conn *websocket.Conn
	mu   sync.Mutex
}

func (t *tunnel) write(ctx context.Context, typ, id string, payload any) error {
	frame, err := edgeproto.Encode(typ, id, payload)
	if err != nil {
		return err
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	ctx, cancel := context.WithTimeout(ctx, writeTimeout)
	defer cancel()
	return t.conn.Write(ctx, websocket.MessageText, frame)
}
