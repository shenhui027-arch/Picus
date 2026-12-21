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

// runSNMP walks the network of every enabled profile, each through its own Edge.
func (m *Module) runSNMP(ctx context.Context, force bool) {
	profiles, err := m.store.profiles(ctx, 0)
	if err != nil {
		if ctx.Err() == nil {
			m.log.Error("list snmp profiles", "error", err)
		}
		return
	}
	list, listErr := m.devices.Devices(ctx)
	byID := map[int64]devices.Device{}
	for _, d := range list {
		byID[d.ID] = d
	}
	var wg sync.WaitGroup
	for _, p := range profiles {
		if !p.Enabled {
			continue
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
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
		}()
	}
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

	type walked struct {
		device edgeproto.SNMPDevice
		err    error
	}
	results := make([]walked, len(responders))
	var wg sync.WaitGroup
	for i, address := range responders {
		wg.Add(1)
		go func() {
			defer wg.Done()
			results[i].err = m.callEdge(ctx, p.EdgeDeviceID, edgeproto.MethodSNMPWalkProfile,
				edgeproto.SNMPWalkProfileParams{Address: address, Credential: credential, Profiles: snmpprofiles.Current().Wire()},
				m.walkTimeout, &results[i].device)
			capDevice(&results[i].device)
			results[i].device.Address = address
		}()
	}
	wg.Wait()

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
