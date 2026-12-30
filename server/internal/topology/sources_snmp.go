package topology

import (
	"context"
	"errors"
	"sort"
	"strconv"
	"sync"

	"picus/internal/devices"
	"picus/internal/edgeproto"
	"picus/internal/topology/discover"
	"picus/internal/topology/snmpprofiles"
)

const (
	snmpProfileConcurrency = 4
	snmpWalkConcurrency    = edgeConcurrencyPerDevice
)

type snmpRunnerState struct {
	mu      sync.Mutex
	running bool
}

var snmpStates sync.Map // *Module -> *snmpRunnerState

func (m *Module) snmpState() *snmpRunnerState {
	if v, ok := snmpStates.Load(m); ok {
		return v.(*snmpRunnerState)
	}
	v, _ := snmpStates.LoadOrStore(m, &snmpRunnerState{})
	return v.(*snmpRunnerState)
}

func (m *Module) cleanupSNMPState() {
	snmpStates.Delete(m)
}

func (m *Module) beginSNMP() bool {
	m.mu.Lock()
	stopped := m.stopped
	m.mu.Unlock()
	if stopped {
		return false
	}
	st := m.snmpState()
	st.mu.Lock()
	defer st.mu.Unlock()
	if st.running {
		return false
	}
	st.running = true
	return true
}

func (m *Module) endSNMP() {
	st := m.snmpState()
	st.mu.Lock()
	st.running = false
	st.mu.Unlock()
	if m.ctx != nil && m.ctx.Err() != nil {
		snmpStates.Delete(m)
	}
}

func (m *Module) isSNMPRunning() bool {
	v, ok := snmpStates.Load(m)
	if !ok {
		return false
	}
	st := v.(*snmpRunnerState)
	st.mu.Lock()
	defer st.mu.Unlock()
	return st.running
}

func (m *Module) trySNMPRound(ctx context.Context, force bool) bool {
	if !m.beginSNMP() {
		return false
	}
	defer m.endSNMP()
	m.snmpRound(ctx, force)
	return true
}

func (m *Module) startSNMPRound(ctx context.Context, force bool) bool {
	m.mu.Lock()
	if m.stopped {
		m.mu.Unlock()
		return false
	}
	st := m.snmpState()
	st.mu.Lock()
	if st.running {
		st.mu.Unlock()
		m.mu.Unlock()
		return false
	}
	st.running = true
	st.mu.Unlock()
	m.wg.Add(1)
	m.mu.Unlock()
	go func() {
		defer m.wg.Done()
		defer m.endSNMP()
		m.snmpRound(ctx, force)
	}()
	return true
}

func (m *Module) snmpRound(ctx context.Context, force bool) {
	m.runSNMP(ctx, force)
	if err := m.recordPresence(ctx); err != nil && ctx.Err() == nil {
		m.log.Error("record topology presence", "error", err)
	}
	m.assets.invalidate()
}

// runSNMP walks the network of every enabled profile using a bounded worker pool.
func (m *Module) runSNMP(ctx context.Context, force bool) {
	profiles, err := m.store.profiles(ctx, 0)
	if err != nil {
		if ctx.Err() == nil {
			m.log.Error("list snmp profiles", "error", err)
		}
		return
	}
	enabled := make([]profile, 0, len(profiles))
	for _, p := range profiles {
		if p.Enabled {
			enabled = append(enabled, p)
		}
	}
	if len(enabled) == 0 {
		return
	}
	list, listErr := m.devices.TopologyDevices(ctx)
	byID := map[int64]devices.Device{}
	for _, d := range list {
		byID[d.ID] = d
	}
	jobs := make(chan profile)
	workers := min(len(enabled), snmpProfileConcurrency)
	var wg sync.WaitGroup
	for range workers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for p := range jobs {
				if ctx.Err() != nil {
					return
				}
				m.record(ctx, string(discover.SourceSNMP), strconv.FormatInt(p.ID, 10), p.Name, func(ctx context.Context) (outcome, error) {
					if listErr != nil {
						return outcome{}, listErr
					}
					d, ok := byID[p.EdgeDeviceID]
					switch {
					case !ok:
						return outcome{}, fail("device_missing", "")
					case d.Status != "online":
						return outcome{}, fail("device_offline", d.Name)
					}
					return m.scanProfile(ctx, p, force)
				})
			}
		}()
	}
profileLoop:
	for _, p := range enabled {
		select {
		case jobs <- p:
		case <-ctx.Done():
			break profileLoop
		}
	}
	close(jobs)
	wg.Wait()
}

func (m *Module) scanProfile(ctx context.Context, p profile, force bool) (outcome, error) {
	credential, err := m.credential(p)
	if err != nil {
		return outcome{}, err
	}
	responders := p.Responders
	probed := force || p.ProbedAt == nil || p.ProbeDue
	var probe edgeproto.SNMPProbeResult
	var notes []discover.Note
	if probed {
		if err := m.callEdge(ctx, p.EdgeDeviceID, edgeproto.MethodSNMPProbe,
			edgeproto.SNMPProbeParams{Targets: p.Targets, Credential: credential}, m.probeTimeout, &probe); err != nil {
			return outcome{}, err
		}
		responders = make([]string, 0, len(probe.Responders))
		for _, r := range probe.Responders {
			responders = append(responders, r.Address)
		}
		if err := m.store.saveResponders(ctx, p.ID, responders); err != nil {
			return outcome{}, err
		}
		notes = append(notes, discover.Note{Code: "probe_summary", Params: map[string]any{"probed": probe.Probed, "responders": len(responders)}})
		if probe.Truncated {
			notes = append(notes, discover.Note{Code: "probe_truncated", Params: map[string]any{"limit": edgeproto.MaxProbeAddresses}})
		}
		if len(probe.Invalid) > 0 {
			targets := make([]string, 0, len(probe.Invalid))
			for target := range probe.Invalid {
				targets = append(targets, target)
			}
			sort.Strings(targets)
			notes = append(notes, discover.Note{Code: "targets_invalid", Params: map[string]any{"targets": targets}})
		}
	}
	known, err := m.store.snmpNodes(ctx, p.ID)
	if err != nil {
		return outcome{}, err
	}
	skipped := map[string]bool{}
	// Only a complete probe can establish that a previously known device stopped answering.
	markFailing := func(walkedOK, failed map[string]bool) error {
		for address, id := range known {
			if walkedOK[address] || skipped[address] {
				continue
			}
			code := "snmp_walk_failed"
			if !failed[address] {
				if !probed || probe.Truncated {
					continue
				}
				code = "snmp_no_probe_answer"
			}
			if err := m.store.markSNMP(ctx, []int64{id}, p.ID, because(code, nil)); err != nil {
				return err
			}
		}
		return nil
	}
	if len(responders) == 0 {
		if err := markFailing(nil, nil); err != nil {
			return outcome{}, err
		}
		return outcome{notes: notes}, fail("no_responders", "")
	}

	results := m.walkResponders(ctx, p.EdgeDeviceID, credential, responders)

	var good []edgeproto.SNMPDevice
	failed := map[string]bool{}
	for _, r := range results {
		if r.err != nil {
			var f *failure
			if errors.As(r.err, &f) && (f.Code == "edge_busy" || f.Code == "device_offline") {
				skipped[r.device.Address] = true
				notes = append(notes, discover.Note{Code: "walk_skipped", Params: map[string]any{"address": r.device.Address, "reason": f.Code}})
				continue
			}
			failed[r.device.Address] = true
			m.log.Debug("SNMP walk failed", "profile_id", p.ID, "address", r.device.Address, "error", r.err)
			notes = append(notes, discover.Note{Code: "walk_failed", Params: map[string]any{"address": r.device.Address}})
			continue
		}
		good = append(good, r.device)
	}
	if len(good) == 0 {
		if err := markFailing(nil, failed); err != nil {
			return outcome{}, err
		}
		if len(failed) > 0 {
			return outcome{notes: notes}, fail("snmp_walks_failed", "")
		}
		return outcome{notes: notes}, nil
	}

	obs := discover.FromSNMP(p.Name, good)
	result, res, err := m.applyObservation(ctx, obs)
	if err != nil {
		return outcome{}, err
	}
	result.notes = append(notes, result.notes...)
	walkedOK := map[string]bool{}
	for _, d := range good {
		walkedOK[d.Address] = true
	}
	var okIDs []int64
	for _, n := range obs.Nodes {
		address, _ := n.Attrs[discover.AttrAddress].(string)
		if !n.Weak && n.Owner == "" && walkedOK[address] {
			okIDs = append(okIDs, res.ids[n.Ref])
		}
	}
	if err := m.store.markSNMP(ctx, okIDs, p.ID, nil); err != nil {
		return outcome{}, err
	}
	if err := markFailing(walkedOK, failed); err != nil {
		return outcome{}, err
	}
	return result, nil
}

type snmpWalked struct {
	device edgeproto.SNMPDevice
	err    error
}

func (m *Module) walkResponders(ctx context.Context, edgeDeviceID int64, credential edgeproto.SNMPCredential, responders []string) []snmpWalked {
	wireProfiles := snmpprofiles.Current().Wire()
	results := make([]snmpWalked, len(responders))
	indices := make(chan int)
	workers := min(len(responders), snmpWalkConcurrency)
	var wg sync.WaitGroup
	for range workers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := range indices {
				address := responders[i]
				results[i].err = m.callEdge(ctx, edgeDeviceID, edgeproto.MethodSNMPWalkProfile,
					edgeproto.SNMPWalkProfileParams{Address: address, Credential: credential, Profiles: wireProfiles},
					m.walkTimeout, &results[i].device)
				capDevice(&results[i].device)
				results[i].device.Address = address
			}
		}()
	}
	for i := range responders {
		if ctx.Err() != nil {
			results[i].err = fail("edge_busy", ctx.Err().Error())
			results[i].device.Address = responders[i]
			continue
		}
		select {
		case indices <- i:
		case <-ctx.Done():
			results[i].err = fail("edge_busy", ctx.Err().Error())
			results[i].device.Address = responders[i]
		}
	}
	close(indices)
	wg.Wait()
	return results
}

func capDevice(dev *edgeproto.SNMPDevice) {
	dev.Interfaces = dev.Interfaces[:min(len(dev.Interfaces), edgeproto.MaxSNMPInterfaces)]
	dev.Addresses = dev.Addresses[:min(len(dev.Addresses), edgeproto.MaxSNMPAddresses)]
	dev.LLDPPorts = dev.LLDPPorts[:min(len(dev.LLDPPorts), edgeproto.MaxSNMPInterfaces)]
	dev.LLDPNeighbors = dev.LLDPNeighbors[:min(len(dev.LLDPNeighbors), edgeproto.MaxSNMPNeighbors)]
	dev.CDPNeighbors = dev.CDPNeighbors[:min(len(dev.CDPNeighbors), edgeproto.MaxSNMPNeighbors)]
	dev.BridgePorts = dev.BridgePorts[:min(len(dev.BridgePorts), edgeproto.MaxSNMPBridgePorts)]
	dev.FDB = dev.FDB[:min(len(dev.FDB), edgeproto.MaxFDBEntries)]
	dev.ARP = dev.ARP[:min(len(dev.ARP), edgeproto.MaxSNMPARPEntries)]
}
