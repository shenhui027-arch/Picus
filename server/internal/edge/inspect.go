package edge

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net"
	"os/exec"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/shirou/gopsutil/v4/cpu"
	"github.com/shirou/gopsutil/v4/disk"
	"github.com/shirou/gopsutil/v4/load"
	"github.com/shirou/gopsutil/v4/mem"

	"picus/internal/actioncatalog"
	"picus/internal/edgeproto"
)

const (
	inspectDeadline = 30 * time.Second // the whole request
	probeTimeout    = 5 * time.Second  // one systemctl call or TLS dial
	maxErrorText    = 200
)

// RunInspection measures the checks the server asks for. It only reads: no check takes a program or
// a command line from the server, and a figure it cannot read is reported as missing, never as 0.
func (e *Executor) RunInspection(ctx context.Context, raw json.RawMessage) (any, error) {
	var p *edgeproto.InspectParams
	if json.Unmarshal(raw, &p) != nil || p == nil || len(p.Checks) > edgeproto.MaxChecks {
		return nil, errors.New("invalid_request")
	}
	seen := make(map[string]bool, len(p.Checks))
	needsReadings := false
	for _, check := range p.Checks {
		if seen[check.ID] || len(check.Targets) > edgeproto.MaxCheckTargets {
			return nil, errors.New("invalid_request")
		}
		seen[check.ID] = true
		needsReadings = needsReadings || check.ID != edgeproto.CheckTime
	}
	result := edgeproto.InspectResult{At: time.Now().UTC(), Checks: make([]edgeproto.CheckReadings, len(p.Checks))}
	if !needsReadings {
		for i, check := range p.Checks {
			result.Checks[i] = edgeproto.CheckReadings{ID: check.ID, Readings: []edgeproto.Reading{}}
		}
		return result, nil
	}
	ctx, cancel := context.WithTimeout(ctx, inspectDeadline)
	defer cancel()

	each(len(p.Checks), func(i int) { result.Checks[i] = e.runCheck(ctx, p.Checks[i]) })
	return result, nil
}

// each runs fn for 0..n-1 concurrently and waits; every call writes only its own slot.
func each(n int, fn func(i int)) {
	var wg sync.WaitGroup
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			fn(i)
		}()
	}
	wg.Wait()
}

func (e *Executor) runCheck(ctx context.Context, req edgeproto.CheckRequest) edgeproto.CheckReadings {
	out := edgeproto.CheckReadings{ID: req.ID, Readings: []edgeproto.Reading{}}
	switch req.ID {
	case edgeproto.CheckDisk:
		out.Readings = diskReadings(ctx)
	case edgeproto.CheckMemory:
		out.Readings = []edgeproto.Reading{memoryReading(ctx)}
	case edgeproto.CheckLoad:
		out.Readings = []edgeproto.Reading{loadReading(ctx)}
	case edgeproto.CheckService, edgeproto.CheckCert:
		if len(req.Targets) == 0 {
			out.Error = edgeproto.ReadingInvalidTarget
			return out
		}
		out.Readings = make([]edgeproto.Reading, len(req.Targets))
		probe := serviceReading
		if req.ID == edgeproto.CheckCert {
			probe = e.certReading
		}
		each(len(req.Targets), func(i int) { out.Readings[i] = probe(ctx, req.Targets[i]) })
	case edgeproto.CheckTime:
		// No readings: the server measures the offset from the result's At.
	default:
		out.Error = edgeproto.ReadingUnsupportedCheck
	}
	return out
}

func missing(target string, err error) edgeproto.Reading {
	return edgeproto.Reading{Target: target, Error: short(err.Error())}
}

func short(s string) string {
	s = strings.TrimSpace(s)
	if len(s) > maxErrorText {
		s = strings.ToValidUTF8(s[:maxErrorText], "")
	}
	return s
}

func diskReadings(ctx context.Context) []edgeproto.Reading {
	parts := partitions(ctx)
	out := make([]edgeproto.Reading, 0, len(parts))
	for _, p := range parts {
		usage, err := disk.UsageWithContext(ctx, p.Mountpoint)
		if err != nil {
			out = append(out, missing(p.Mountpoint, err))
			continue
		}
		if usage.Total == 0 {
			continue
		}
		r := edgeproto.Reading{Target: p.Mountpoint, Value: pct(usage.UsedPercent)}
		if r.Value == nil {
			r.Error = "no usage figure"
		}
		out = append(out, r)
	}
	return out
}

func memoryReading(ctx context.Context) edgeproto.Reading {
	vm, err := mem.VirtualMemoryWithContext(ctx)
	if err != nil {
		return missing("", err)
	}
	r := edgeproto.Reading{Value: pct(vm.UsedPercent)}
	if r.Value == nil {
		r.Error = "no usage figure"
	}
	return r
}

func loadReading(ctx context.Context) edgeproto.Reading {
	avg, err := load.AvgWithContext(ctx)
	if err != nil {
		return missing("", err)
	}
	cores, err := cpu.CountsWithContext(ctx, true)
	if err != nil || cores <= 0 {
		cores = runtime.NumCPU()
	}
	if math.IsNaN(avg.Load1) || math.IsInf(avg.Load1, 0) {
		return edgeproto.Reading{Error: "no load figure"}
	}
	ratio := math.Round(avg.Load1/float64(cores)*100) / 100
	return edgeproto.Reading{Value: &ratio, Text: fmt.Sprintf("load1 %.2f / %d cores", avg.Load1, cores)}
}

func serviceReading(ctx context.Context, target string) edgeproto.Reading {
	unit, ok := actioncatalog.ServiceUnit(target)
	if !ok {
		return edgeproto.Reading{Target: short(target), Error: edgeproto.ReadingInvalidTarget}
	}
	state, err := readUnitState(ctx, unit)
	if errors.Is(err, exec.ErrNotFound) {
		return edgeproto.Reading{Target: unit, Error: edgeproto.ReadingSystemctlUnavailable}
	}
	if err != nil {
		return missing(unit, err)
	}
	value := 0.0
	if state == "active" {
		value = 1
	}
	return edgeproto.Reading{Target: unit, Value: &value, Text: short(state)}
}

func (e *Executor) certReading(ctx context.Context, target string) edgeproto.Reading {
	if strings.ContainsFunc(target, func(r rune) bool { return unicode.IsControl(r) || unicode.IsSpace(r) }) {
		return edgeproto.Reading{Target: short(target), Error: edgeproto.ReadingInvalidTarget}
	}
	host, port, err := net.SplitHostPort(target)
	if n, convErr := strconv.Atoi(port); err != nil || host == "" || convErr != nil || n < 1 || n > 65535 {
		return edgeproto.Reading{Target: short(target), Error: edgeproto.ReadingInvalidTarget}
	}
	if !e.Scope.AllowsCertTarget(target) {
		return edgeproto.Reading{Target: target, Error: edgeproto.ReadingTargetNotAllowed}
	}
	ctx, cancel := context.WithTimeout(ctx, probeTimeout)
	defer cancel()
	cfg := &tls.Config{InsecureSkipVerify: true, MinVersion: tls.VersionTLS12} // only the certificate's dates are read
	if net.ParseIP(host) == nil {
		cfg.ServerName = host
	}
	conn, err := (&tls.Dialer{Config: cfg}).DialContext(ctx, "tcp", target)
	if err != nil {
		return missing(target, err) // the dialer's own text: that is data
	}
	defer conn.Close()
	certs := conn.(*tls.Conn).ConnectionState().PeerCertificates
	if len(certs) == 0 {
		return edgeproto.Reading{Target: target, Error: "no certificate presented"}
	}
	notAfter := certs[0].NotAfter
	days := math.Round(time.Until(notAfter).Hours()/24*10) / 10
	return edgeproto.Reading{Target: target, Value: &days, Text: notAfter.UTC().Format(time.RFC3339)}
}
