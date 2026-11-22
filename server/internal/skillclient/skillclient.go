// Package skillclient runs approved read-only operations over native protocols.
package skillclient

import (
	"context"
	"errors"
	"io"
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
	Run(ctx context.Context, t *Target, op Op, out io.Writer) error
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

// Op holds one approved command or builtin operation.
type Op struct {
	Program     string
	Args        []string
	Builtin     string
	BuiltinArgs map[string]string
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
	ReadFile func(path string) ([]byte, error)
	Timeout  time.Duration
	Dialer   *Dialer
	secrets  []string
}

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

func remaining(ctx context.Context, fallback time.Duration) time.Duration {
	if deadline, ok := ctx.Deadline(); ok {
		return max(time.Millisecond, time.Until(deadline))
	}
	if fallback > 0 {
		return fallback
	}
	return 15 * time.Second
}

