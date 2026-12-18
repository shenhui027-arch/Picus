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

// NewSafeTransport returns an http.Transport with Proxy disabled (to prevent HTTP_PROXY
// bypasses), dial-time SSRF validation via CheckDialAddr, and connection pooling timeouts.
func NewSafeTransport() *http.Transport {
	dialer := &net.Dialer{
		Timeout:   10 * time.Second,
		KeepAlive: 30 * time.Second,
		Control:   safeDialControl,
	}
	return &http.Transport{
		Proxy:                 nil,
		DialContext:           safeDialContext(dialer),
		ForceAttemptHTTP2:     true,
		MaxIdleConns:          100,
		MaxIdleConnsPerHost:   10,
		MaxConnsPerHost:       32,
		IdleConnTimeout:       90 * time.Second,
		TLSHandshakeTimeout:   10 * time.Second,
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
