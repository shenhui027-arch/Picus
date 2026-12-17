package telemetry

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"net"
	"net/http"
	"net/netip"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	v1 "github.com/prometheus/client_golang/api/prometheus/v1"
	"github.com/prometheus/common/model"

	"picus/internal/config"
	"picus/internal/devices"
)

// Object kinds, in the order Capabilities.Objects lists them.
const (
	ObjectHost      = "host"
	ObjectContainer = "container"
	ObjectPod       = "pod"
	ObjectProcess   = "process"
)

const capabilityInterval = time.Hour

// Capabilities is what the metrics source holds for each kind of object, as last probed.
type Capabilities struct {
	ProbedAt         time.Time      `json:"probed_at"`
	Source           string         `json:"source"`
	Error            string         `json:"error,omitempty"`
	ErrorCode        string         `json:"error_code,omitempty"`
	ErrorParams      map[string]any `json:"error_params,omitempty"`
	DevicesErrorCode string         `json:"devices_error_code,omitempty"`
	Objects          []ObjectCaps   `json:"objects"`
	Hosts            []HostBinding  `json:"hosts"`
}

type ObjectCaps struct {
	Object       string            `json:"object"`
	Status       string            `json:"status"` // available, absent or failed
	Schema       string            `json:"schema,omitempty"`
	Series       []SeriesCaps      `json:"series"`
	Labels       map[string]string `json:"labels,omitempty"` // observed label name by role
	ReasonCode   string            `json:"reason_code,omitempty"`
	ReasonParams map[string]any    `json:"reason_params,omitempty"`

	// LabelsBySchema is each dialect's own role labels, set when more than one dialect of the object is in use:
	// a panel or selector written for one dialect must use that dialect's labels, not the object's merged ones.
	LabelsBySchema map[string]map[string]string `json:"labels_by_schema,omitempty"`
}

type SeriesCaps struct {
	Name       string   `json:"name"`
	Schema     string   `json:"schema"`
	Meaning    string   `json:"meaning"`
	MeaningKey string   `json:"meaning_key,omitempty"`
	Present    bool     `json:"present"`
	Labels     []string `json:"labels,omitempty"`
}

type Selector struct {
	Label string `json:"label"`
	Value string `json:"value"`
}

// HostBinding identifies a Picus device in the metrics, if matched.
type HostBinding struct {
	DeviceID  int64     `json:"device_id"`
	Device    string    `json:"device"`
	State     string    `json:"state"`
	Schema    string    `json:"schema,omitempty"`
	Label     string    `json:"label,omitempty"`
	Value     string    `json:"value,omitempty"`
	MatchedBy string    `json:"matched_by,omitempty"` // hostname or ip
	Container *Selector `json:"container,omitempty"`
	Process   *Selector `json:"process,omitempty"`
}

// DeviceLister is the devices module, as far as the probe needs it.
type DeviceLister interface {
	Devices(ctx context.Context) ([]devices.Device, error)
}

// capabilityState is the last probe, the lock that keeps probes from overlapping, and the request
// for an early probe.
type capabilityState struct {
	mu   sync.Mutex // one probe at a time; reading the last result does not wait for it
	last atomic.Pointer[keyedCapabilities]
	kick chan struct{}
}

// keyedCapabilities is a probe result for a specific source and dialect catalog.
type keyedCapabilities struct {
	key             string
	directory       *dialectCatalog
	caps            Capabilities
	panelRetryAfter time.Time
}

// UseDevices supplies the devices to bind. Call it before starting the probe.
func (m *Module) UseDevices(d DeviceLister) { m.devices = d }

// Capabilities returns the last probe for the current source, probing now if needed.
func (m *Module) Capabilities(ctx context.Context) Capabilities {
	caps, _ := m.probe(ctx, false, nil)
	return caps
}

// RefreshCapabilities probes now and keeps the result. Probes never overlap.
func (m *Module) RefreshCapabilities(ctx context.Context) Capabilities {
	caps, _ := m.probe(ctx, true, nil)
	return caps
}

// ProbeSoon asks for a probe in the background after a data source change.
func (m *Module) ProbeSoon() {
	select {
	case m.capabilities.kick <- struct{}{}:
	default:
	}
}

// StartCapabilityProbe probes periodically and retries sooner after a failure.
func (m *Module) StartCapabilityProbe(ctx context.Context) {
	for ctx.Err() == nil {
		caps := m.RefreshCapabilities(ctx)
		interval := capabilityInterval
		if caps.Error != "" {
			interval = time.Minute
		}
		timer := time.NewTimer(interval)
		select {
		case <-ctx.Done():
		case <-timer.C:
		case <-m.capabilities.kick:
		}
		timer.Stop()
	}
}

// capabilityProblem keeps upstream response text in diagnostics and returns the probe's public code and parameters.
func (m *Module) capabilityProblem(err error) (code string, params map[string]any) {
	_, code, _, params = m.classify(prometheusSource, err)
	var user *userError
	if !errors.As(err, &user) {
		m.log.Warn("telemetry capability probe failed", "source", prometheusSource.name, "error", err)
	}
	switch code {
	case "telemetry.prometheus_not_configured", "telemetry.query_invalid":
		return code, nil
	case "telemetry.query_rejected", "telemetry.bad_response":
		return code, map[string]any{"source": params["source"]}
	case "telemetry.upstream_error":
		params = map[string]any{"source": params["source"], "upstream_status": params["upstream_status"]}
		switch params["upstream_status"] {
		case http.StatusUnauthorized, http.StatusForbidden:
			return "telemetry.capabilities_auth_rejected", params
		}
	}
	return code, params
}

func (m *Module) presentMetrics(ctx context.Context, prom v1.API, directory *dialectCatalog, now time.Time) (map[string]bool, error) {
	query := `count by (__name__) ({__name__=~"` + strings.Join(directory.names, "|") + `"})`
	queryCtx, stop := context.WithTimeout(ctx, m.timeout)
	value, warnings, err := prom.Query(queryCtx, query, now)
	stop()
	if err != nil {
		return nil, err
	}
	vector, ok := value.(model.Vector)
	if !ok || len(warnings) > 0 {
		return nil, &badResponseError{errors.New("指标清单查询未返回完整的瞬时向量")}
	}
	present := make(map[string]bool)
	for _, sample := range vector {
		present[string(sample.Metric[model.MetricNameLabel])] = true
	}
	return present, nil
}

func (m *Module) probe(ctx context.Context, refresh bool, panelMiss *keyedCapabilities) (Capabilities, bool) {
	state := m.capabilities
	sourceKey := func(base config.Component) string {
		sum := sha256.Sum256([]byte(base.URL + "\x00" + base.AuthHeader))
		return hex.EncodeToString(sum[:])
	}
	if last := state.last.Load(); !refresh && last != nil && last.key == sourceKey(m.source(prometheusSource.name)) && last.directory == activeDialects.Load() {
		return last.caps, true
	}
	state.mu.Lock()
	defer state.mu.Unlock()

	base := m.source(prometheusSource.name)
	key := sourceKey(base)
	directory := activeDialects.Load()
	last := state.last.Load()
	sameSource := last != nil && last.key == key && last.directory == directory
	// Concurrent panel misses share the probe that replaced their snapshot.
	if sameSource && (!refresh || (panelMiss != nil && last != panelMiss)) {
		return last.caps, ctx.Err() == nil
	}

	now := m.now()
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	out := Capabilities{ProbedAt: now, Source: base.Label}

	var devs []devices.Device
	if m.devices != nil {
		if listed, err := m.devices.Devices(ctx); err == nil {
			devs = listed
		} else {
			out.DevicesErrorCode = "telemetry.capabilities_devices_unavailable"
		}
	}

	// Use the same source snapshot for the client, label lookups, and cache key.
	probeModule := *m
	probeModule.source = func(string) config.Component { return base }
	prom, _, err := probeModule.promAPI()

	var present map[string]bool
	if err == nil {
		present, err = m.presentMetrics(ctx, prom, directory, now)
	}
	if err != nil {
		out.ErrorCode, out.ErrorParams = m.capabilityProblem(err)
		out.Error = CapabilityText(out.ErrorCode, out.ErrorParams)
	}

	var observed map[string]*seriesObservation
	var hosts []hostInventory
	var targets []bindingTarget
	var inventoryErrors []error
	if err == nil {
		observed, hosts, targets, inventoryErrors = m.probeDialectSeries(ctx, base, prom, now, directory, present, len(devs) > 0)
	}
	for _, kind := range objectKinds {
		obj, reason := directory.deriveObjectCaps(kind, observed, err != nil, inventoryErrors)
		if err != nil {
			obj.ReasonCode, obj.ReasonParams = out.ErrorCode, out.ErrorParams
		} else if reason != nil {
			obj.ReasonCode, obj.ReasonParams = m.capabilityProblem(reason)
		}
		out.Objects = append(out.Objects, obj)
	}
	out.Hosts = bindHosts(devs, hosts, targets, err != nil || len(inventoryErrors) > 0)
	current := m.source(prometheusSource.name)
	currentKey := sourceKey(current)
	complete := ctx.Err() == nil
	currentDirectory := activeDialects.Load()
	if currentKey != key || currentDirectory != directory {
		if latest := state.last.Load(); latest != nil && latest.key == currentKey && latest.directory == currentDirectory {
			return latest.caps, complete
		}
		out = Capabilities{
			Source:    current.Label,
			ErrorCode: "telemetry.capabilities_source_changed",
			Objects:   []ObjectCaps{}, Hosts: []HostBinding{},
		}
		out.Error = CapabilityText(out.ErrorCode, out.ErrorParams)
		return out, complete
	}
	if !complete {
		if sameSource {
			out = last.caps
		}
		out.ErrorCode = "telemetry.capabilities_probe_timeout"
		out.ErrorParams = map[string]any{"cached": sameSource}
		out.Error = CapabilityText(out.ErrorCode, out.ErrorParams)
		if sameSource && panelMiss == nil {
			return out, false
		}
	}
	next := &keyedCapabilities{key: key, directory: directory, caps: out}
	if panelMiss != nil {
		next.panelRetryAfter = now.Add(time.Minute)
		// A failed extra probe must not evict other objects' working panels.
		if sameSource && out.Error != "" {
			next.caps = last.caps
		}
	}
	state.last.Store(next)
	return out, complete
}

func bindHosts(devs []devices.Device, hosts []hostInventory, targets []bindingTarget, lookupFailed bool) []HostBinding {
	const (
		shortMatch = 1
		exactMatch = 2
	)
	shortHost := func(name string) string {
		short, _, _ := strings.Cut(name, ".")
		return short
	}
	// A shared scrape endpoint cannot narrow a query to one node.
	type endpoint struct {
		kind, label string
		value       model.LabelValue
	}
	nodesByEndpoint := map[endpoint]model.LabelValue{}
	sharedEndpoints := map[endpoint]bool{}
	for _, target := range targets {
		if target.nodeLabel == "" {
			continue
		}
		for _, sample := range target.samples {
			instance := sample.Metric[model.LabelName(target.endpointLabel)]
			node := sample.Metric[model.LabelName(target.nodeLabel)]
			if instance == "" || node == "" {
				continue
			}
			key := endpoint{target.kind, target.endpointLabel, instance}
			if previous := nodesByEndpoint[key]; previous != "" && previous != node {
				sharedEndpoints[key] = true
			}
			nodesByEndpoint[key] = node
		}
	}
	// Reject a short-name fallback when the prefix belongs to multiple devices.
	shortNameOwner := map[string]int{}
	for i, d := range devs {
		for _, alias := range []string{d.Facts.Hostname, d.Name} {
			if _, err := netip.ParseAddr(alias); alias == "" || err == nil {
				continue
			}
			short := shortHost(strings.ToLower(alias))
			if owner, exists := shortNameOwner[short]; exists && owner != i {
				shortNameOwner[short] = -1
			} else {
				shortNameOwner[short] = i
			}
		}
	}
	bindings := make([]HostBinding, 0, len(devs))
	for i, d := range devs {
		binding := HostBinding{DeviceID: d.ID, Device: d.Name}
		hostname, name := strings.ToLower(d.Facts.Hostname), strings.ToLower(d.Name)
		ips := map[netip.Addr]bool{}
		shortNames := map[string]bool{}
		for _, alias := range []string{hostname, name} {
			if ip, err := netip.ParseAddr(alias); err == nil {
				ips[ip.Unmap()] = true
			} else if short := shortHost(alias); short != "" {
				shortNames[short] = true
			}
		}
		if ip, err := netip.ParseAddr(d.PrimaryIP); err == nil {
			ips[ip.Unmap()] = true
		}
		for _, iface := range d.Facts.Interfaces {
			for _, addr := range iface.Addrs {
				host, _, _ := strings.Cut(addr, "/")
				if ip, err := netip.ParseAddr(host); err == nil {
					ips[ip.Unmap()] = true
				}
			}
		}

		match := func(aliases ...string) (int, string) {
			level, matchedBy := 0, ""
			for _, alias := range aliases {
				if alias == "" {
					continue
				}
				if ip, err := netip.ParseAddr(alias); err == nil {
					if ips[ip.Unmap()] {
						level, matchedBy = exactMatch, "ip"
					}
					continue
				}
				alias = strings.ToLower(alias)
				if alias == hostname || alias == name {
					level, matchedBy = exactMatch, "hostname"
					break
				}
				if level == 0 && shortNames[shortHost(alias)] {
					level, matchedBy = shortMatch, "hostname"
				}
			}
			return level, matchedBy
		}
		best := binding
		bestLevel, missingLevel := 0, 0
		ambiguous := false
		consider := func(schema, label, value string, aliases ...string) {
			level, matchedBy := match(aliases...)
			if level == 0 {
				return
			}
			if value == "" {
				missingLevel = max(missingLevel, level)
				return
			}
			if level > bestLevel {
				best.Schema, best.Label, best.Value, best.MatchedBy = schema, label, value, matchedBy
				bestLevel, ambiguous = level, false
			} else if level == bestLevel && value != best.Value {
				ambiguous = true
			}
		}
		for _, inventory := range hosts {
			for _, entry := range inventory.entries {
				consider(inventory.schema, inventory.label, entry.value, entry.aliases...)
			}
		}

		switch {
		case bestLevel > 0 && bestLevel >= missingLevel && !ambiguous && (bestLevel == exactMatch || !lookupFailed):
			binding = best
			binding.State = "bound"
		case lookupFailed || missingLevel > bestLevel:
			binding.State = "unknown"
		case ambiguous:
			binding.State = "ambiguous"
		default:
			binding.State = "unmatched"
		}
		selectFor := func(kind string) *Selector {
			var best *Selector
			bestLevel := 0
			for _, target := range targets {
				if target.kind != kind {
					continue
				}
				for _, sample := range target.samples {
					for _, label := range []string{target.endpointLabel, target.nodeLabel} {
						if label == "" {
							continue
						}
						isEndpoint := label == target.endpointLabel
						value := sample.Metric[model.LabelName(label)]
						if value == "" || isEndpoint && sharedEndpoints[endpoint{kind, label, value}] {
							continue
						}
						alias := string(value)
						if isEndpoint {
							if host, _, err := net.SplitHostPort(alias); err == nil {
								alias = host
							}
						}
						level, matchedBy := match(alias)
						if !isEndpoint && matchedBy == "ip" {
							continue
						}
						if level == shortMatch && shortNameOwner[shortHost(strings.ToLower(alias))] != i {
							continue
						}
						if level == exactMatch && isEndpoint {
							level++
						}
						candidate := Selector{Label: label, Value: string(value)}
						if level > bestLevel {
							best, bestLevel = &candidate, level
						} else if best != nil && level == bestLevel && *best != candidate {
							best = nil
						}
					}
				}
			}
			return best
		}
		binding.Container = selectFor(ObjectContainer)
		binding.Process = selectFor(ObjectProcess)
		bindings = append(bindings, binding)
	}
	slices.SortFunc(bindings, func(a, b HostBinding) int { return cmp.Compare(a.DeviceID, b.DeviceID) })
	return bindings
}
