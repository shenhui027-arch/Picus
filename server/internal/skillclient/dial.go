package skillclient

import (
	"context"
	"io"
	"net"
	"net/netip"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"picus/internal/skilltool"
)

const defaultReadBudget = 32 << 20

// Dialer allows only registered endpoints and Kafka brokers explicitly learned from them.
// Every connection shares the read budget for the operation.
type Dialer struct {
	mu          sync.RWMutex
	allowed     map[string]struct{}
	learned     map[string]struct{}
	budget      int64
	remaining   atomic.Int64
	dialTimeout time.Duration
	dial        func(context.Context, string, string) (net.Conn, error)
}

func NewDialer(endpoints []string, dialTimeout time.Duration, readBudget int64) *Dialer {
	if readBudget <= 0 {
		readBudget = defaultReadBudget
	}
	if dialTimeout <= 0 || dialTimeout > 5*time.Second {
		dialTimeout = 5 * time.Second
	}
	d := &Dialer{allowed: make(map[string]struct{}, len(endpoints)), learned: make(map[string]struct{}),
		budget: readBudget, dialTimeout: dialTimeout, dial: (&net.Dialer{}).DialContext}
	d.remaining.Store(readBudget)
	for _, endpoint := range endpoints {
		if endpoint == skilltool.DockerSocket {
			d.allowed[endpoint] = struct{}{}
		} else if address := canonicalAddress(endpoint); address != "" {
			d.allowed[address] = struct{}{}
		}
	}
	return d
}

func canonicalAddress(address string) string {
	host, port, err := net.SplitHostPort(address)
	number, portErr := strconv.ParseUint(port, 10, 16)
	if err != nil || portErr != nil || number == 0 || host == "" {
		return ""
	}
	host = strings.ToLower(host)
	if ip, err := netip.ParseAddr(host); err == nil {
		host = ip.String()
	}
	return net.JoinHostPort(host, strconv.FormatUint(number, 10))
}

// Learn permits a broker advertised by the registered Kafka cluster.
func (d *Dialer) Learn(address string) {
	if address = canonicalAddress(address); address != "" {
		d.mu.Lock()
		d.learned[address] = struct{}{}
		d.mu.Unlock()
	}
}

func (d *Dialer) DialContext(ctx context.Context, network, address string) (net.Conn, error) {
	return d.dialContext(ctx, ctx, network, address)
}

// The protocol library can cancel its dial context as soon as the socket opens.
// Keep the socket tied to the whole operation in that case.
func (d *Dialer) dialContext(lifetime, ctx context.Context, network, address string) (net.Conn, error) {
	normalized := canonicalAddress(address)
	unix := network == "unix" && address == skilltool.DockerSocket
	if unix {
		normalized = address
	}
	d.mu.RLock()
	_, registered := d.allowed[normalized]
	_, learned := d.learned[normalized]
	d.mu.RUnlock()
	if !unix && network != "tcp" && network != "tcp4" && network != "tcp6" || !registered && !learned {
		return nil, Errorf(KindNotRegistered, "address %s is not a registered endpoint", address)
	}
	if err := lifetime.Err(); err != nil {
		return nil, err
	}
	timeout := d.dialTimeout
	if deadline, ok := lifetime.Deadline(); ok {
		timeout = min(timeout, time.Until(deadline))
	}
	dialCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	stop := context.AfterFunc(lifetime, cancel)
	defer stop()
	conn, err := d.dial(dialCtx, network, normalized)
	if err != nil {
		return nil, err
	}
	guarded := &budgetConn{Conn: conn, dialer: d}
	guarded.stop = context.AfterFunc(lifetime, func() { _ = conn.Close() })
	return guarded, nil
}

type budgetConn struct {
	net.Conn
	dialer *Dialer
	stop   func() bool
}

func (c *budgetConn) Read(p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	available := c.dialer.remaining.Load()
	if available < 0 {
		return 0, c.budgetError()
	}
	// Read at most one byte beyond the remaining budget to distinguish EOF at the limit.
	if int64(len(p)-1) > available {
		p = p[:available+1]
	}
	n, err := c.Conn.Read(p)
	if n == 0 {
		return 0, err
	}
	left := c.dialer.remaining.Add(-int64(n))
	if left < 0 {
		return int(max(0, int64(n)+left)), c.budgetError()
	}
	return n, err
}

func (c *budgetConn) budgetError() error {
	if c.dialer.budget == defaultReadBudget {
		return Errorf(KindProtocol, "response exceeds 32 MiB")
	}
	return Errorf(KindProtocol, "response exceeds %d bytes", c.dialer.budget)
}

func (c *budgetConn) Close() error {
	c.stop()
	return c.Conn.Close()
}

func finishOutput(out io.Writer, data []byte) error {
	n, err := out.Write(data)
	if err == nil && n != len(data) {
		return io.ErrShortWrite
	}
	return err
}
