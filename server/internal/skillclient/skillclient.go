// Package skillclient runs approved read-only operations over native protocols.
package skillclient

import (
	"context"
	"errors"
	"io"
	"strconv"
	"strings"
	"time"

	"picus/internal/skilltool"
)

// ErrOutputFull tells drivers to stop reading results and return success.
var ErrOutputFull = errors.New("skill tool output is full")

// Driver runs the read-only operations of one protocol inside the Edge process.
type Driver interface {
	Protocol() string
	// Run writes the result of an operation already rendered and approved by skilltool.
	// Empty results write nothing. Failures are *Error.
	Run(ctx context.Context, t *Target, call Call, out io.Writer) error
	// Version returns the raw string accepted by skilltool.ParseVersion.
	Version(ctx context.Context, t *Target) (string, error)
	// Probe makes the lightest read-only call and returns a one-line summary.
	Probe(ctx context.Context, t *Target) (string, error)
}

var drivers = make(map[string]Driver)

// Register installs a driver from init and panics on a duplicate protocol.
func Register(d Driver) {
	protocol := d.Protocol()
	if _, ok := drivers[protocol]; ok {
		panic("duplicate skill driver: " + protocol)
	}
	drivers[protocol] = d
}

// DriverFor resolves the component and its native protocol driver.
func DriverFor(component string) (Driver, skilltool.ComponentInfo, bool) {
	info, ok := skilltool.LookupComponent(component)
	d := drivers[info.Protocol]
	return d, info, ok && d != nil
}

// Call holds a protocol request approved by skilltool.CheckRequest and optional redis-cli settings.
type Call struct {
	Request    skilltool.Request
	MaxRows    int // 0 uses the default
	RedisDB    int  // redis-cli -n
	RedisNoRaw bool // redis-cli --no-raw
	RedisTLS   bool // redis-cli --tls requires TLS
}

func (c Call) rowLimit() int {
	if c.MaxRows > 0 {
		return min(c.MaxRows, skilltool.MaxRows)
	}
	return skilltool.DefaultRows
}

// Target is an endpoint and the local connection data resolved by the Edge.
// All network access goes through Dialer.
type Target struct {
	Component    string
	Info         skilltool.ComponentInfo
	Endpoints    []string
	Username     string
	Password     string
	Database     string
	TLS          string
	CA           []byte
	ClientConfig []byte
	// ReadFile opens files named by client_config under the Edge's protected file rules.
	// A nil function refuses every file.
	ReadFile      func(path string) ([]byte, error)
	Timeout       time.Duration
	Dialer        *Dialer
	secrets       []string
	probedVersion string
}

// ProbedVersion returns the raw version read during a successful Probe.
func (t *Target) ProbedVersion() string { return t.probedVersion }

// AddSecret marks a credential discovered in the local client configuration.
func (t *Target) AddSecret(s string) {
	if s != "" {
		t.secrets = append(t.secrets, s)
	}
}

// Secrets returns the connection password and any credentials found by a driver.
func (t *Target) Secrets() []string {
	result := make([]string, 0, 1+len(t.secrets))
	if t.Password != "" {
		result = append(result, t.Password)
	}
	return append(result, t.secrets...)
}

func (t *Target) configFile(path string) ([]byte, error) {
	if t.ReadFile == nil {
		return nil, Errorf(KindConfig, "client_config cannot open referenced files")
	}
	data, err := t.ReadFile(path)
	if err != nil {
		return nil, Errorf(KindConfig, "client_config could not read a referenced file")
	}
	return data, nil
}

// probeSummary keeps the raw version for the Edge cache and displays its parsed number.
func probeSummary(t *Target, summary, label, raw string) string {
	t.probedVersion = t.Sanitize(raw)
	if raw == "" {
		return summary
	}
	if version, ok := skilltool.ParseVersion(t.Component, raw); ok {
		parts := make([]string, len(version.Parts))
		for i, part := range version.Parts {
			parts[i] = strconv.Itoa(part)
		}
		raw = strings.Join(parts, ".")
		switch version.Flavor {
		case "mariadb":
			label = "MariaDB"
		case "kraft", "zookeeper":
			raw += " " + version.Flavor
		}
	}
	return t.Sanitize(summary + "（" + label + " " + raw + "）")
}

func remaining(ctx context.Context, fallback time.Duration) time.Duration {
	if deadline, ok := ctx.Deadline(); ok {
		return max(time.Millisecond, time.Until(deadline))
	}
	if fallback > 0 {
		return fallback
	}
	return skilltool.DefaultTimeout * time.Second
}

