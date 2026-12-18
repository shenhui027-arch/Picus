package gitfetch

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
	"sync/atomic"
	"syscall"
	"time"

	gitclient "github.com/go-git/go-git/v5/plumbing/transport/client"
	githttp "github.com/go-git/go-git/v5/plumbing/transport/http"

	"picus/internal/httpapi"
)

// Egress: every Git request of the server (the knowledge module's sync and check, and this
// package) goes through one HTTP transport installed for go-git's http and https protocols. It
// sends a request only to the origin the caller's context allows, does not follow redirects and
// counts what it receives against the context's byte budget. A request without such a context is
// refused.
//
// This moves here unchanged from knowledge/repo_git.go (egress, egressKey, repoTransport,
// countedBody, installGitTransport, origin, sameOrigin), exported as:
//
//	func Guard(ctx context.Context, rawURL string, maxBytes int64) (context.Context, *Egress)
//	func (e *Egress) Redirected() bool
//	func (e *Egress) TooLarge() bool
//	func (e *Egress) Received() int64
//	func InstallTransport(next http.RoundTripper)   // tests: trust a TLS test server
//	func SameOrigin(a, b string) bool

// Egress is what one check or sync may do on the network.
type Egress struct {
	origin     string       // scheme://host:port the requests may go to
	remaining  atomic.Int64 // bytes it may still receive
	redirected atomic.Bool
	tooLarge   atomic.Bool
	responded  atomic.Bool
	maxBytes   int64
}

type egressKey struct{}

// Guard limits Git requests to rawURL's origin and maxBytes received.
func Guard(ctx context.Context, rawURL string, maxBytes int64) (context.Context, *Egress) {
	e := &Egress{maxBytes: maxBytes}
	if u, err := url.Parse(rawURL); err == nil {
		e.origin = origin(u)
	}
	e.remaining.Store(maxBytes)
	return context.WithValue(ctx, egressKey{}, e), e
}

// Redirected reports whether the server attempted a redirect.
func (e *Egress) Redirected() bool { return e.redirected.Load() }

// TooLarge reports whether the byte budget was exceeded.
func (e *Egress) TooLarge() bool { return e.tooLarge.Load() }

// Received returns the bytes received, including a read that exceeded the budget.
func (e *Egress) Received() int64 { return e.maxBytes - e.remaining.Load() }

type repoTransport struct{ next http.RoundTripper }

func (t repoTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	e, _ := req.Context().Value(egressKey{}).(*Egress)
	if e == nil || origin(req.URL) != e.origin {
		return nil, errors.New("request outside the configured repository host refused")
	}
	resp, err := t.next.RoundTrip(req)
	if err != nil {
		return nil, err
	}
	e.responded.Store(true)
	if resp.StatusCode/100 == 3 {
		resp.Body.Close()
		e.redirected.Store(true)
		return nil, errors.New("the server answered with a redirect")
	}
	resp.Body = &countedBody{ReadCloser: resp.Body, e: e}
	return resp, nil
}

type countedBody struct {
	io.ReadCloser
	e *Egress
}

func (b *countedBody) Read(p []byte) (int, error) {
	n, err := b.ReadCloser.Read(p)
	if b.e.remaining.Add(-int64(n)) < 0 {
		b.e.tooLarge.Store(true)
		return 0, errors.New("the repository is larger than the transfer limit")
	}
	return n, err
}

var metadataAddrs = map[netip.Addr]bool{
	netip.MustParseAddr("100.100.100.200"): true,
	netip.MustParseAddr("fd00:ec2::254"):   true,
}

func checkDialAddr(_, address string, _ syscall.RawConn) error {
	ap, err := netip.ParseAddrPort(address)
	if err != nil {
		return err
	}
	if ip := ap.Addr().Unmap(); ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() || ip.IsUnspecified() || metadataAddrs[ip] {
		return fmt.Errorf("地址 %s 是链路本地、未指定或云元数据地址，平台不连接", ip)
	}
	return nil
}

var defaultTransport = &http.Transport{
	Proxy:               nil,
	DialContext:         (&net.Dialer{Timeout: 30 * time.Second, KeepAlive: 30 * time.Second, Control: checkDialAddr}).DialContext,
	TLSHandshakeTimeout: 10 * time.Second,
	MaxIdleConns:        32,
	IdleConnTimeout:     90 * time.Second,
}

func init() { InstallTransport(defaultTransport) }

// InstallTransport routes go-git's HTTP(S) through repoTransport over next. Tests pass the
// transport of a TLS test server, which trusts its certificate.
func InstallTransport(next http.RoundTripper) {
	if next == nil {
		next = defaultTransport
	}
	c := githttp.NewClient(&http.Client{Timeout: 2 * time.Minute, Transport: repoTransport{next: next}, CheckRedirect: httpapi.NoRedirect})
	gitclient.InstallProtocol("http", c)
	gitclient.InstallProtocol("https", c)
}

// origin is scheme://host:port with the scheme's default port written out, so https://h and
// https://h:443 compare equal (go-git drops a default port when it builds request URLs).
func origin(u *url.URL) string {
	scheme := strings.ToLower(u.Scheme)
	port := u.Port()
	if port == "" {
		port = map[string]string{"http": "80", "https": "443"}[scheme]
	}
	return scheme + "://" + strings.ToLower(u.Hostname()) + ":" + port
}

// SameOrigin reports whether two repository addresses lead to the same server: a stored token
// may only ever be sent to the origin it was saved for.
func SameOrigin(a, b string) bool {
	ua, errA := url.Parse(a)
	ub, errB := url.Parse(b)
	return errA == nil && errB == nil && origin(ua) == origin(ub)
}
