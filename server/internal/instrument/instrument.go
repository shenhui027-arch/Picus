// Package instrument tells operators how to get traces from their programs, in the two ways Picus
// supports: an OpenTelemetry SDK or agent in the program (the "sdk" mode), or OBI, the OpenTelemetry
// eBPF instrumentation, running on the machine (the "obi" mode). Picus neither ships nor runs either:
// it reports where traces go, which machines can run OBI, whether OBI or Beyla already runs there,
// and an OBI configuration for each machine's request-serving programs.
package instrument

import (
	"cmp"
	"context"
	"log/slog"
	"net"
	"net/http"
	"slices"
	"strconv"
	"strings"

	"picus/internal/auth"
	"picus/internal/config"
	"picus/internal/devices"
	"picus/internal/httpapi"
	"picus/internal/telemetry"
	"picus/internal/topology/catalog"
)

const apiPath = "/api/v1/instrumentation"

// OBI support states of a machine, decided by obiSupport.
const (
	obiRunning       = "running"        // OBI or Beyla runs on the machine now
	obiReady         = "ready"          // spans and cross-service context propagation
	obiNoPropagation = "no_propagation" // spans, but the kernel cannot propagate trace context
	obiUnsupported   = "unsupported"    // OBI cannot run
	obiUnknown       = "unknown"        // the Edge did not report enough to tell
)

// Reason codes of a state other than running and ready.
const (
	reasonNoBTF       = "no_btf"         // /sys/kernel/btf/vmlinux is missing
	reasonOldKernel   = "kernel_too_old" // below 5.8, and not a 4.18 RHEL-family kernel with BTF
	reasonArch        = "arch"           // neither x86_64 nor aarch64
	reasonPropagation = "kernel_below_5_17"
	reasonNotReported = "not_reported" // an older Edge: no BTF report
)

// Endpoint is where both modes send traces (OTLP over HTTP/protobuf).
type Endpoint struct {
	// URL is the OTLP/HTTP base, e.g. http://10.0.0.5:4318.
	URL string `json:"url"`
	// Configured is true when apm.otlp_endpoint set it; false when derived from the bundled
	// collector's published port and the address the browser used.
	Configured bool `json:"configured"`
}

// App is a request-serving program on a machine: a listening process the topology did not
// recognize as middleware, collector, tool or host daemon.
type App struct {
	Process string `json:"process"`
	Ports   []int  `json:"ports"`
}

// Host is one machine with an Edge.
type Host struct {
	DeviceID int64  `json:"device_id"`
	Name     string `json:"name"`
	Kernel   string `json:"kernel"`
	Arch     string `json:"arch"`
	// BTF is nil when the Edge did not report it.
	BTF *bool `json:"btf"`
	// Running is "obi", "beyla" or "" (neither seen).
	Running string `json:"running"`
	OBI     string `json:"obi"`              // obiRunning, obiReady, ...
	Reason  string `json:"reason,omitempty"` // reason code for the other states
	Apps    []App  `json:"apps"`
	// OBIConfig is the OBI configuration for Apps (obiConfig); empty when OBI cannot run or there
	// is no app.
	OBIConfig string `json:"obi_config"`
}

type response struct {
	Endpoint Endpoint `json:"endpoint"`
	Hosts    []Host   `json:"hosts"`
}

// Devices and Sockets are what the module reads; *devices.Module and *topology.Module satisfy them.
type Devices interface {
	Devices(ctx context.Context) ([]devices.Device, error)
}
type Sockets interface {
	HostSockets(ctx context.Context) ([]telemetry.HostSockets, error)
}

type Module struct {
	cfg     *config.Config
	devices Devices
	sockets Sockets
}

func New(cfg *config.Config, d Devices, s Sockets) *Module {
	return &Module{cfg: cfg, devices: d, sockets: s}
}

// Register serves GET /api/v1/instrumentation to viewers.
func (m *Module) Register(r *httpapi.Router) {
	r.Handle("GET "+apiPath, "viewer", m.get)
}

func (m *Module) get(w http.ResponseWriter, r *http.Request, _ auth.User) {
	ctx := r.Context()
	devices, err := m.devices.Devices(ctx)
	if err != nil {
		httpapi.Fail(slog.Default(), w, r, err)
		return
	}
	listeners := make(map[int64][]telemetry.Socket)
	if sockets, err := m.sockets.HostSockets(ctx); err == nil {
		for _, h := range sockets {
			listeners[h.DeviceID] = h.Listeners
		}
	}

	out := response{Endpoint: m.endpoint(r.Host), Hosts: make([]Host, 0, len(devices))}
	for _, d := range devices {
		if len(d.Agents) == 0 {
			continue
		}
		h := Host{DeviceID: d.ID, Name: d.Name, Kernel: d.Facts.KernelVersion, Arch: d.Facts.Arch}
		if summary := d.Facts.Host; summary != nil {
			h.BTF, h.Running = summary.BTF, summary.EBPFInstrumentation
		}
		h.OBI, h.Reason = obiSupport(h.Arch, h.Kernel, h.BTF, h.Running)
		h.Apps = appsOf(listeners[d.ID])
		switch h.OBI {
		case obiRunning, obiReady, obiNoPropagation:
			h.OBIConfig = obiConfig(h.Apps, h.OBI == obiReady)
		}
		out.Hosts = append(out.Hosts, h)
	}
	slices.SortFunc(out.Hosts, func(a, b Host) int {
		if byName := cmp.Compare(a.Name, b.Name); byName != 0 {
			return byName
		}
		return cmp.Compare(a.DeviceID, b.DeviceID)
	})
	httpapi.WriteJSON(w, http.StatusOK, out)
}

// obiSupport decides what OBI can do on a machine from the Edge's facts: arch is HostFacts.Arch,
// kernel is HostFacts.KernelVersion (e.g. "5.14.0-427.el9.x86_64", "3.10.0-1160.el7.x86_64",
// "6.8.0-45-generic"), btf is HostSummary.BTF (nil from an older Edge), running is
// HostSummary.EBPFInstrumentation.
//
// Order: running != "" → obiRunning. arch not x86_64/amd64/aarch64/arm64 → unsupported/arch.
// btf nil → unknown/not_reported. btf false → unsupported/no_btf. Kernel below 5.8 → unsupported/
// kernel_too_old, except 4.18.x kernels of the RHEL family (release contains ".el8") which OBI
// supports through backports → no_propagation/kernel_below_5_17. 5.8 to below 5.17 →
// no_propagation/kernel_below_5_17 (RHEL 9's 5.14 ".el9" kernels have the BPF loop backport from 9.2
// on, but the minor release cannot be read reliably from the version, so they are no_propagation
// too). 5.17 and above → ready. An unparsable kernel → unknown/not_reported.
// Source: https://opentelemetry.io/docs/zero-code/obi/ and .../obi/distributed-traces/
func obiSupport(arch, kernel string, btf *bool, running string) (state, reason string) {
	if running != "" {
		return obiRunning, ""
	}
	switch arch {
	case "x86_64", "amd64", "aarch64", "arm64":
	default:
		return obiUnsupported, reasonArch
	}
	if btf == nil {
		return obiUnknown, reasonNotReported
	}
	if !*btf {
		return obiUnsupported, reasonNoBTF
	}
	version, _, _ := strings.Cut(kernel, "-")
	parts := strings.SplitN(version, ".", 3)
	if len(parts) < 2 {
		return obiUnknown, reasonNotReported
	}
	major, majorErr := strconv.ParseUint(parts[0], 10, 32)
	minor, minorErr := strconv.ParseUint(parts[1], 10, 32)
	if majorErr != nil || minorErr != nil {
		return obiUnknown, reasonNotReported
	}
	switch {
	case major == 4 && minor == 18 && strings.Contains(kernel, ".el8"):
		return obiNoPropagation, reasonPropagation
	case major < 5 || major == 5 && minor < 8:
		return obiUnsupported, reasonOldKernel
	case major == 5 && minor < 17:
		return obiNoPropagation, reasonPropagation
	default:
		return obiReady, ""
	}
}

// appsOf picks the request-serving programs from a machine's listeners: TCP listeners the topology
// gave no role (not middleware, collector, tool, nor a suspected middleware) with a known Process,
// whose process the component catalog does not know as a host daemon, collector or observability
// product, excluding loopback-only addresses and docker-proxy. Grouped by process with sorted,
// unique ports, sorted by process.
func appsOf(listeners []telemetry.Socket) []App {
	byProcess := make(map[string][]int)
	for _, l := range listeners {
		if l.Protocol != "tcp" || l.Process == "" || l.Process == "docker-proxy" || l.Role != "" ||
			net.ParseIP(l.Address).IsLoopback() || notApp(l.Process) {
			continue
		}
		byProcess[l.Process] = append(byProcess[l.Process], l.Port)
	}
	apps := make([]App, 0, len(byProcess))
	for process, ports := range byProcess {
		slices.Sort(ports)
		apps = append(apps, App{Process: process, Ports: slices.Compact(ports)})
	}
	slices.SortFunc(apps, func(a, b App) int { return cmp.Compare(a.Process, b.Process) })
	return apps
}

// obiConfig renders the OBI configuration file (Config v1, YAML) for apps. Only keys documented
// for OBI 1.0 are used (https://opentelemetry.io/docs/zero-code/obi/configure/service-discovery/):
//
//	discovery:
//	  instrument:
//	    - open_ports: "8080,9000"     # every app port, comma separated, ascending
//	  exclude_otel_instrumented_services: true
//	ebpf:
//	  context_propagation: "all"      # only when propagate is true
//
// propagate is true when the machine's state is obiReady. The endpoint is not in the file: the run
// commands set OTEL_EXPORTER_OTLP_ENDPOINT, and OBI is started as `obi -config <file>`. Returns ""
// when apps is empty. Output is deterministic (golden-tested).
func obiConfig(apps []App, propagate bool) string {
	var ports []int
	for _, app := range apps {
		ports = append(ports, app.Ports...)
	}
	if len(ports) == 0 {
		return ""
	}
	slices.Sort(ports)
	var values []string
	for _, port := range slices.Compact(ports) {
		values = append(values, strconv.Itoa(port))
	}
	cfg := "discovery:\n  instrument:\n    - open_ports: \"" + strings.Join(values, ",") + "\"\n" +
		"  exclude_otel_instrumented_services: true\n"
	if propagate {
		cfg += "ebpf:\n  context_propagation: \"all\"\n"
	}
	return cfg
}

// endpoint resolves where traces go: cfg.APM.OTLPEndpoint when set (Configured); otherwise
// "http://" + the request's host name (without its port) + ":" + the port of
// cfg.Deploy.Ports.OTLPHTTP (which may be "4318" or "IP:4318"; an explicit IP other than 0.0.0.0
// is used instead of the request host).
func (m *Module) endpoint(requestHost string) Endpoint {
	if configured := m.cfg.APM.OTLPEndpoint; configured != "" {
		return Endpoint{URL: configured, Configured: true}
	}
	host := requestHost
	if name, _, err := net.SplitHostPort(requestHost); err == nil {
		host = name
	} else if name, ok := strings.CutPrefix(requestHost, "["); ok {
		host = strings.TrimSuffix(name, "]")
	}
	port := m.cfg.Deploy.Ports.OTLPHTTP
	if ip, published, err := net.SplitHostPort(port); err == nil {
		port = published
		if ip != "0.0.0.0" {
			host = ip
		}
	}
	return Endpoint{URL: "http://" + net.JoinHostPort(host, port)}
}

// notApp reports a process the component catalog knows as a host daemon, collector or observability
// product rather than a program serving requests.
func notApp(process string) bool {
	cat := catalog.Active()
	name := strings.ToLower(process)
	family, _ := cat.ProcessFamily(name, nil)
	switch cat.Kind(family) {
	case catalog.InfraDaemon, catalog.Collector:
		return true
	}
	return cat.CollectorProduct(name, "") || cat.ObservabilityProduct(name)
}
