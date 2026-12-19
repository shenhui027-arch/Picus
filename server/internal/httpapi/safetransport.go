package httpapi

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"syscall"
	"time"
)

// ErrBlockedDial indicates that a dial target resolved to a blocked link-local,
// unspecified, or cloud metadata address.
var ErrBlockedDial = errors.New("dial target address is blocked")

var metadataAddrs = map[netip.Addr]struct{}{
	netip.MustParseAddr("100.100.100.200"): {}, // Alibaba Cloud metadata
	netip.MustParseAddr("169.254.169.254"): {}, // AWS/GCP/Azure metadata
	netip.MustParseAddr("169.254.170.2"):   {}, // AWS ECS task metadata
	netip.MustParseAddr("fd00:ec2::254"):   {}, // AWS EC2 IPv6 metadata
}

// CheckDialAddr rejects link-local unicast/multicast, unspecified, and cloud metadata IPs
// while allowing RFC1918 private addresses and loopback addresses.
func CheckDialAddr(ip net.IP) error {
	if len(ip) == 0 {
		return fmt.Errorf("%w: empty IP address", ErrBlockedDial)
	}
	addr, ok := netip.AddrFromSlice(ip)
	if !ok {
		return fmt.Errorf("%w: invalid IP address %v", ErrBlockedDial, ip)
	}
	return checkDialNetip(addr)
}

func checkDialNetip(addr netip.Addr) error {
	addr = addr.Unmap().WithZone("")
	if !addr.IsValid() {
		return fmt.Errorf("%w: invalid IP address", ErrBlockedDial)
	}
	if addr.IsLinkLocalUnicast() || addr.IsLinkLocalMulticast() || addr.IsUnspecified() {
		return fmt.Errorf("%w: %s", ErrBlockedDial, addr)
	}
	if _, blocked := metadataAddrs[addr]; blocked {
		return fmt.Errorf("%w: %s", ErrBlockedDial, addr)
	}
	return nil
}

// SafeDialControl validates the dialed address against link-local, unspecified,
// and cloud metadata IPs at socket creation time.
func SafeDialControl(network, address string, raw syscall.RawConn) error {
	return safeDialControl(network, address, raw)
}

func safeDialControl(_, address string, _ syscall.RawConn) error {
	if ap, err := netip.ParseAddrPort(address); err == nil {
		return checkDialNetip(ap.Addr())
	}
	host, _, err := net.SplitHostPort(address)
	if err != nil {
		host = address
	}
	addr, err := netip.ParseAddr(host)
	if err != nil {
		return fmt.Errorf("%w: invalid address %q", ErrBlockedDial, address)
	}
	return checkDialNetip(addr)
}

func safeDialContext(dialer *net.Dialer) func(context.Context, string, string) (net.Conn, error) {
	return func(ctx context.Context, network, address string) (net.Conn, error) {
		host, port, err := net.SplitHostPort(address)
		if err != nil {
			return nil, fmt.Errorf("%w: invalid address %q", ErrBlockedDial, address)
		}
		// Validate literal IPs directly before net.Dialer rewrites wildcard 0.0.0.0/:: to loopback.
		if addr, err := netip.ParseAddr(host); err == nil {
			if err := checkDialNetip(addr); err != nil {
				return nil, err
			}
			return dialer.DialContext(ctx, network, address)
		}
		resolver := dialer.Resolver
		if resolver == nil {
			resolver = net.DefaultResolver
		}
		ips, err := resolver.LookupIPAddr(ctx, host)
		if err != nil {
			return nil, err
		}
		if len(ips) == 0 {
			return nil, fmt.Errorf("%w: no addresses for %q", ErrBlockedDial, host)
		}
		for _, ipAddr := range ips {
			if err := CheckDialAddr(ipAddr.IP); err != nil {
				return nil, err
			}
		}
		// Dial only the already-validated resolved IPs to eliminate DNS rebinding between check and connect.
		var firstErr error
		for _, ipAddr := range ips {
			conn, dialErr := dialer.DialContext(ctx, network, net.JoinHostPort(ipAddr.String(), port))
			if dialErr == nil {
				return conn, nil
			}
			if firstErr == nil {
				firstErr = dialErr
			}
		}
		return nil, firstErr
	}
}

type safeTransportConfig struct {
	dialTimeout           time.Duration
	tlsHandshakeTimeout   time.Duration
	responseHeaderTimeout time.Duration
	maxIdleConns          int
}

// SafeTransportOption customizes transports returned by NewSafeTransport.
type SafeTransportOption func(*safeTransportConfig)

// WithDialTimeout sets the TCP dial timeout used by NewSafeTransport.
func WithDialTimeout(d time.Duration) SafeTransportOption {
	return func(c *safeTransportConfig) {
		if d > 0 {
			c.dialTimeout = d
		}
	}
}

// WithTLSHandshakeTimeout sets the TLS handshake timeout used by NewSafeTransport.
func WithTLSHandshakeTimeout(d time.Duration) SafeTransportOption {
	return func(c *safeTransportConfig) {
		if d > 0 {
			c.tlsHandshakeTimeout = d
		}
	}
}

// WithResponseHeaderTimeout sets the response header timeout used by NewSafeTransport.
func WithResponseHeaderTimeout(d time.Duration) SafeTransportOption {
	return func(c *safeTransportConfig) {
		if d > 0 {
			c.responseHeaderTimeout = d
		}
	}
}

// WithMaxIdleConns sets the maximum idle connection pool size used by NewSafeTransport.
func WithMaxIdleConns(n int) SafeTransportOption {
	return func(c *safeTransportConfig) {
		if n > 0 {
			c.maxIdleConns = n
		}
	}
}

// NewSafeTransport returns an http.Transport with Proxy disabled (to prevent HTTP_PROXY
// bypasses), dial-time SSRF validation via CheckDialAddr, and connection pooling timeouts.
func NewSafeTransport(opts ...SafeTransportOption) *http.Transport {
	cfg := safeTransportConfig{
		dialTimeout:         10 * time.Second,
		tlsHandshakeTimeout: 10 * time.Second,
		maxIdleConns:        100,
	}
	for _, opt := range opts {
		if opt != nil {
			opt(&cfg)
		}
	}
	dialer := &net.Dialer{
		Timeout:   cfg.dialTimeout,
		KeepAlive: 30 * time.Second,
		Control:   safeDialControl,
	}
	return &http.Transport{
		Proxy:                 nil,
		DialContext:           safeDialContext(dialer),
		ForceAttemptHTTP2:     true,
		MaxIdleConns:          cfg.maxIdleConns,
		MaxIdleConnsPerHost:   32,
		MaxConnsPerHost:       64,
		IdleConnTimeout:       90 * time.Second,
		TLSHandshakeTimeout:   cfg.tlsHandshakeTimeout,
		ResponseHeaderTimeout: cfg.responseHeaderTimeout,
		ExpectContinueTimeout: time.Second,
	}
}

type safeClientConfig struct {
	followRedirects bool
}

// SafeClientOption customizes clients returned by NewSafeClient.
type SafeClientOption func(*safeClientConfig)

// WithFollowRedirects configures whether NewSafeClient follows HTTP redirects.
// By default redirects are rejected via NoRedirect.
func WithFollowRedirects(allow bool) SafeClientOption {
	return func(c *safeClientConfig) {
		c.followRedirects = allow
	}
}

// NewSafeClient builds an http.Client backed by NewSafeTransport.
// By default it refuses redirects via NoRedirect unless WithFollowRedirects(true) is given.
func NewSafeClient(timeout time.Duration, opts ...SafeClientOption) *http.Client {
	var cfg safeClientConfig
	for _, opt := range opts {
		if opt != nil {
			opt(&cfg)
		}
	}
	client := &http.Client{
		Transport: NewSafeTransport(),
		Timeout:   timeout,
	}
	if !cfg.followRedirects {
		client.CheckRedirect = NoRedirect
	}
	return client
}
