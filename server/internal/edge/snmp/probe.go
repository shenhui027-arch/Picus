package snmp

import (
	"context"
	"fmt"
	"net"
	"net/netip"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/gosnmp/gosnmp"

	"picus/internal/edgeproto"
)

const (
	probeConcurrency = 64
	defaultProbeWait = 1500 * time.Millisecond
	resolveTimeout   = 3 * time.Second
	maxRepetitions   = 20
	maxHostNameLen   = 253
)

// Probe asks every address the targets expand to for sysName and reports which ones answer. It
// sends one request per address and never retries: an address that stays silent is simply not a
// responder (wrong community, no agent, filtered, nobody home).
func Probe(ctx context.Context, p edgeproto.SNMPProbeParams) (edgeproto.SNMPProbeResult, error) {
	res := edgeproto.SNMPProbeResult{Responders: []edgeproto.SNMPResponder{}}
	// Fail on a bad credential once, not once per address.
	if err := applyCredential(&gosnmp.GoSNMP{}, p.Credential); err != nil {
		return res, err
	}
	addrs, truncated, invalid := expandTargets(ctx, p.Targets)
	res.Truncated = truncated
	if len(invalid) > 0 {
		res.Invalid = invalid
	}
	res.Probed = len(addrs)
	timeout := defaultProbeWait
	if p.TimeoutMillis > 0 {
		timeout = time.Duration(p.TimeoutMillis) * time.Millisecond
	}

	var mu sync.Mutex
	var wg sync.WaitGroup
	sem := make(chan struct{}, probeConcurrency)
loop:
	for _, ap := range addrs {
		select {
		case sem <- struct{}{}:
		case <-ctx.Done():
			break loop
		}
		wg.Add(1)
		go func() {
			defer func() { <-sem; wg.Done() }()
			if name, ok := probeOne(ctx, ap, p.Credential, timeout); ok {
				mu.Lock()
				res.Responders = append(res.Responders, edgeproto.SNMPResponder{Address: ap.String(), SysName: name})
				mu.Unlock()
			}
		}()
	}
	wg.Wait()
	if err := ctx.Err(); err != nil {
		return res, err
	}
	sort.Slice(res.Responders, func(i, j int) bool {
		a, _ := netip.ParseAddrPort(res.Responders[i].Address)
		b, _ := netip.ParseAddrPort(res.Responders[j].Address)
		if c := a.Addr().Compare(b.Addr()); c != 0 {
			return c < 0
		}
		return a.Port() < b.Port()
	})
	return res, nil
}

func probeOne(ctx context.Context, ap netip.AddrPort, cred edgeproto.SNMPCredential, timeout time.Duration) (string, bool) {
	c, err := dial(ctx, ap.Addr().String(), ap.Port(), cred, timeout, 0)
	if err != nil {
		return "", false
	}
	defer c.close()
	pkt, err := c.g.Get([]string{oidSysName})
	if err != nil || pkt == nil {
		return "", false
	}
	name := ""
	if len(pkt.Variables) > 0 {
		name = text(pkt.Variables[0])
	}
	return name, true
}

// expandTargets turns targets into the addresses to probe: at most edgeproto.MaxProbeAddresses,
// without duplicates, in the order given. A CIDR block drops its network and broadcast address
// (a /31 or /32 keeps all of its addresses). Targets that cannot be parsed are returned in invalid
// with the reason.
func expandTargets(ctx context.Context, targets []string) (addrs []netip.AddrPort, truncated bool, invalid map[string]string) {
	invalid = map[string]string{}
	seen := map[netip.AddrPort]bool{}
	reject := func(target string, err error) {
		invalid[target] = err.Error()
	}
	// add reports false once the cap is hit, which stops all expansion.
	add := func(ap netip.AddrPort) bool {
		if seen[ap] {
			return true
		}
		if len(addrs) >= edgeproto.MaxProbeAddresses {
			truncated = true
			return false
		}
		seen[ap] = true
		addrs = append(addrs, ap)
		return true
	}

	for _, raw := range targets {
		target := strings.TrimSpace(raw)
		if target == "" {
			continue
		}
		if strings.Contains(target, "/") {
			prefix, err := netip.ParsePrefix(target)
			if err != nil {
				reject(raw, fmt.Errorf("不是有效的 CIDR 网段"))
				continue
			}
			if !addPrefix(prefix, add) {
				return addrs, truncated, invalid
			}
			continue
		}
		if ap, err := netip.ParseAddrPort(target); err == nil {
			if ap.Port() == 0 {
				reject(raw, fmt.Errorf("端口不能是 0"))
			} else if !add(netip.AddrPortFrom(ap.Addr().Unmap(), ap.Port())) {
				return addrs, truncated, invalid
			}
			continue
		}
		if ip, err := netip.ParseAddr(target); err == nil {
			if !add(netip.AddrPortFrom(ip.Unmap(), defaultPort)) {
				return addrs, truncated, invalid
			}
			continue
		}
		host, port, err := splitHostPort(target)
		if err != nil {
			reject(raw, err)
			continue
		}
		if !validHostName(host) {
			reject(raw, fmt.Errorf("不是有效的 IP、主机名或网段"))
			continue
		}
		ip, err := resolve(ctx, host)
		if err != nil {
			reject(raw, fmt.Errorf("解析主机名失败"))
			continue
		}
		if !add(netip.AddrPortFrom(ip, port)) {
			return addrs, truncated, invalid
		}
	}
	return addrs, truncated, invalid
}

// addPrefix adds the usable addresses of a block, lazily, so a /8 costs only as much as the cap.
func addPrefix(p netip.Prefix, add func(netip.AddrPort) bool) bool {
	p = p.Masked()
	first, last := p.Addr(), lastAddr(p)
	if p.Addr().Is4() && p.Bits() <= 30 {
		// Skip the network and broadcast addresses: nothing answers there but a misconfigured box.
		first = first.Next()
		last = last.Prev()
	}
	for a := first; a.IsValid() && a.Compare(last) <= 0 && p.Contains(a); a = a.Next() {
		if !add(netip.AddrPortFrom(a, defaultPort)) {
			return false
		}
	}
	return true
}

func lastAddr(p netip.Prefix) netip.Addr {
	b := p.Masked().Addr().AsSlice()
	for i := p.Bits(); i < len(b)*8; i++ {
		b[i/8] |= 1 << (7 - i%8)
	}
	a, _ := netip.AddrFromSlice(b)
	return a
}

func validHostName(h string) bool {
	if h == "" || len(h) > maxHostNameLen {
		return false
	}
	for _, r := range h {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '-', r == '.', r == '_':
		default:
			return false
		}
	}
	return true
}

// resolve returns the host's address, IPv4 first (that is what SNMP gear listens on).
func resolve(ctx context.Context, host string) (netip.Addr, error) {
	ctx, cancel := context.WithTimeout(ctx, resolveTimeout)
	defer cancel()
	ips, err := net.DefaultResolver.LookupNetIP(ctx, "ip", host)
	if err != nil || len(ips) == 0 {
		return netip.Addr{}, fmt.Errorf("no address")
	}
	for _, ip := range ips {
		if ip = ip.Unmap(); ip.Is4() {
			return ip, nil
		}
	}
	return ips[0].Unmap(), nil
}
