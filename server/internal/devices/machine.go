package devices

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/jackc/pgx/v5"

	"picus/internal/auth"
	"picus/internal/edgeproto"
)

// # Folding Edges into machines
//
// An Edge's machine is known by MachineID (/etc/machine-id) and checked by BootID (the kernel's
// boot_id, the same inside the DaemonSet's container):
//
//   - enrollment (placeAgent): a new Edge whose machine is already a device joins it;
//   - a facts report that changes an agent's identity (reconcileAgent) flags other devices for review;
//   - an administrator confirming a merge (confirmDeviceMerge) folds one device's data into the other;
//   - an administrator splitting an agent off (splitAgent), after which it is never merged again.
//
// Without a MachineID nothing is merged: the Edge stays its own device, as before.

// mergeDecision is what decideMerge concluded about an agent and a device.
type mergeDecision int

const (
	mergeNone     mergeDecision = iota // different machines, or not enough to tell
	mergeSame                          // the same machine: the agent belongs to the device
	mergeConflict                      // same machine ID with conflicting identity evidence
)

// machineIdentity is what decideMerge looks at for one agent.
type machineIdentity struct {
	AgentID      int64
	DeviceID     int64
	Runtime      string
	MachineID    string // normalized; "" unknown
	BootID       string // "" unknown
	Hostname     string
	MergeBlocked bool
}

// identityOf extracts what decideMerge needs from a stored agent.
func identityOf(a agentRow) machineIdentity {
	return machineIdentity{AgentID: a.ID, DeviceID: a.DeviceID, Runtime: a.Runtime, MachineID: a.MachineID,
		BootID: a.BootID, Hostname: a.Hostname, MergeBlocked: a.MergeBlocked}
}

// decideMerge says whether the incoming agent is on the same machine as the device whose agents are
// given (the incoming agent itself excluded).
func decideMerge(incoming machineIdentity, device []machineIdentity) mergeDecision {
	if incoming.MachineID == "" || incoming.MergeBlocked {
		return mergeNone
	}
	var peers []machineIdentity
	for _, peer := range device {
		if peer.MachineID != incoming.MachineID {
			continue
		}
		if peer.MergeBlocked {
			return mergeNone
		}
		peers = append(peers, peer)
	}
	for _, peer := range peers {
		if incoming.BootID != "" && peer.BootID != "" && incoming.BootID != peer.BootID {
			return mergeConflict
		}
	}
	sameBoot := func(peer machineIdentity) bool { return incoming.BootID != "" && incoming.BootID == peer.BootID }
	sameRuntime := false
	for _, peer := range peers {
		if peer.Runtime == incoming.Runtime {
			sameRuntime = true
			if sameBoot(peer) {
				return mergeSame
			}
		}
	}
	if sameRuntime {
		return mergeConflict
	}
	opposite := func(peer machineIdentity) bool {
		return incoming.Runtime == edgeproto.EdgeRuntimeHost && peer.Runtime == edgeproto.EdgeRuntimeK8s ||
			incoming.Runtime == edgeproto.EdgeRuntimeK8s && peer.Runtime == edgeproto.EdgeRuntimeHost
	}
	for _, peer := range peers {
		if opposite(peer) && sameBoot(peer) {
			return mergeSame
		}
	}
	for _, peer := range peers {
		oneBootUnknown := (incoming.BootID == "") != (peer.BootID == "")
		if opposite(peer) && oneBootUnknown {
			if incoming.Hostname != "" && strings.EqualFold(incoming.Hostname, peer.Hostname) {
				return mergeSame
			}
			return mergeConflict
		}
	}
	return mergeNone
}

// chooseSurvivor picks which of two devices of one machine keeps its id when they are merged.
func chooseSurvivor(a, b []machineIdentity) (into, from int64) {
	isHost := func(i machineIdentity) bool { return i.Runtime == edgeproto.EdgeRuntimeHost }
	aHost, bHost := slices.ContainsFunc(a, isHost), slices.ContainsFunc(b, isHost)
	aID, bID := a[0].DeviceID, b[0].DeviceID
	if aHost && !bHost || aHost == bHost && aID < bID {
		return aID, bID
	}
	return bID, aID
}

// cleanMachineIdentity normalizes the identity an Edge reported, at the boundary: a machine ID or
// boot ID that is not well formed is dropped.
func cleanMachineIdentity(facts *edgeproto.HostFacts) {
	facts.MachineID = edgeproto.NormalizeMachineID(facts.MachineID)
	facts.BootID = edgeproto.NormalizeBootID(facts.BootID)
}

// errLastAgent refuses to split off or remove the only Edge of a device: removing the device is the way then.
var errLastAgent = errors.New("the device has no other Edge")

func lockMachine(ctx context.Context, tx pgx.Tx, machineID string) error {
	_, err := tx.Exec(ctx, "SELECT pg_advisory_xact_lock(hashtext('devices:machine:' || $1))", machineID)
	return err
}

// machineAgents locks candidate devices in ID order, with the same device-first order used
// by facts, heartbeat, split and removal. Include the current device during reconciliation.
func machineAgents(ctx context.Context, tx pgx.Tx, machineID string, current int64) (map[int64][]agentRow, []int64, error) {
	rows, err := tx.Query(ctx, `SELECT d.id FROM devices d
		WHERE d.id = $1 OR ($2 <> '' AND (d.machine_id = $2 OR EXISTS (
			SELECT 1 FROM edge_agents a WHERE a.device_id = d.id AND a.machine_id = $2
				AND NOT a.merge_blocked AND NOT (a.facts ? $3))))
		ORDER BY d.id FOR NO KEY UPDATE OF d`, current, machineID, pendingKey)
	if err != nil {
		return nil, nil, err
	}
	ids, err := pgx.CollectRows(rows, pgx.RowTo[int64])
	if err != nil {
		return nil, nil, err
	}
	byDevice, err := readAgents(ctx, tx.Query, "WHERE device_id = ANY($2) ORDER BY id", ids)
	return byDevice, ids, err
}

func activeIdentities(agents []agentRow) []machineIdentity {
	identities := make([]machineIdentity, 0, len(agents))
	for _, a := range agents {
		if !a.PendingReplacement {
			identities = append(identities, identityOf(a))
		}
	}
	return identities
}

// placeAgent decides, inside the enrollment transaction, which device a newly enrolling Edge joins:
// an existing device's id, or 0 for a new device. facts are already cleaned.
func (s *store) placeAgent(ctx context.Context, tx pgx.Tx, facts edgeproto.HostFacts) (deviceID int64, conflict, pending bool, err error) {
	if facts.MachineID == "" {
		return 0, false, false, nil
	}
	if err := lockMachine(ctx, tx, facts.MachineID); err != nil {
		return 0, false, false, err
	}
	byDevice, ids, err := machineAgents(ctx, tx, facts.MachineID, 0)
	if err != nil {
		return 0, false, false, err
	}
	incoming := machineIdentity{MachineID: facts.MachineID, BootID: facts.BootID, Hostname: facts.Hostname, Runtime: agentRuntime(facts)}
	var conflicts []int64
	for _, id := range ids {
		peers := activeIdentities(byDevice[id])
		switch decideMerge(incoming, peers) {
		case mergeSame:
			if deviceID == 0 {
				deviceID = id
			} else {
				deviceID, _ = chooseSurvivor(activeIdentities(byDevice[deviceID]), peers)
			}
		case mergeConflict:
			conflicts = append(conflicts, id)
		}
	}
	if len(conflicts) != 0 {
		_, err := tx.Exec(ctx, "UPDATE devices SET machine_conflict = true WHERE id = ANY($1)", conflicts)
		return 0, true, false, err
	}
	pending = slices.ContainsFunc(activeIdentities(byDevice[deviceID]), func(peer machineIdentity) bool {
		return peer.Runtime == incoming.Runtime
	})
	return deviceID, false, pending, nil
}

// reconcileAgent flags devices for review after an enrolled agent's identity changed.
// Once two devices exist, joining them would move history and requires administrator confirmation.
func (s *store) reconcileAgent(ctx context.Context, agentID int64) error {
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		var deviceID int64
		var machineID string
		var excluded bool
		err := tx.QueryRow(ctx, `SELECT device_id, machine_id, merge_blocked OR facts ? $2
			FROM edge_agents WHERE id = $1`, agentID, pendingKey).Scan(&deviceID, &machineID, &excluded)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		if err != nil || excluded {
			return err
		}
		if machineID != "" {
			if err := lockMachine(ctx, tx, machineID); err != nil {
				return err
			}
		}
		// Re-read the device after the machine lock, since another reporter may have merged it.
		if err := tx.QueryRow(ctx, "SELECT device_id FROM edge_agents WHERE id = $1", agentID).Scan(&deviceID); err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				return nil
			}
			return err
		}
		byDevice, ids, err := machineAgents(ctx, tx, machineID, deviceID)
		if err != nil {
			return err
		}
		current := byDevice[deviceID]
		index := slices.IndexFunc(current, func(a agentRow) bool { return a.ID == agentID })
		if index < 0 || current[index].MachineID != machineID || current[index].MergeBlocked || current[index].PendingReplacement {
			return nil
		}
		incoming := identityOf(current[index])
		review := []int64{deviceID}
		for _, id := range ids {
			if id == deviceID {
				continue
			}
			if decideMerge(incoming, activeIdentities(byDevice[id])) != mergeNone {
				review = append(review, id)
			}
		}
		_, err = tx.Exec(ctx, "UPDATE devices SET machine_conflict = $2 WHERE id = ANY($1)", review, len(review) > 1)
		return err
	})
}

var errMachineMergeChanged = errors.New("the devices no longer match for merge")

// confirmDeviceMerge rechecks the two devices under the machine and device locks before moving history.
func (s *store) confirmDeviceMerge(ctx context.Context, actor string, from, into int64) error {
	if from == into {
		return errMachineMergeChanged
	}
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		var machineID string
		err := tx.QueryRow(ctx, "SELECT machine_id FROM devices WHERE id = $1", into).Scan(&machineID)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		if machineID == "" {
			return errMachineMergeChanged
		}
		if err := lockMachine(ctx, tx, machineID); err != nil {
			return err
		}
		byDevice, ids, err := machineAgents(ctx, tx, machineID, into)
		if err != nil {
			return err
		}
		source, target := activeIdentities(byDevice[from]), activeIdentities(byDevice[into])
		if len(source) == 0 || len(target) == 0 {
			return errMachineMergeChanged
		}
		for _, pair := range [][2][]machineIdentity{{source, target}, {target, source}} {
			for _, incoming := range pair[0] {
				if incoming.MachineID != machineID || decideMerge(incoming, pair[1]) != mergeSame {
					return errMachineMergeChanged
				}
			}
		}
		if err := s.mergeDevices(ctx, tx, actor, from, into); err != nil {
			return err
		}
		review := []int64{into}
		merged := append(target, source...)
		for _, id := range ids {
			if id == from || id == into {
				continue
			}
			peers := activeIdentities(byDevice[id])
			if slices.ContainsFunc(merged, func(incoming machineIdentity) bool {
				return decideMerge(incoming, peers) != mergeNone
			}) {
				review = append(review, id)
			}
		}
		_, err = tx.Exec(ctx, "UPDATE devices SET machine_conflict = $2 WHERE id = ANY($1)", review, len(review) > 1)
		return err
	})
}

// mergeDevices folds device from into device into inside tx: from's agents move to into, the
// references other packages keep move or are dropped, the merge hooks run, from is deleted, and
// the audit entry is written. Credentials are not revoked: the agents keep connecting.
func (s *store) mergeDevices(ctx context.Context, tx pgx.Tx, actor string, from, into int64) error {
	var machineID string
	if err := tx.QueryRow(ctx, "SELECT COALESCE(NULLIF(i.machine_id, ''), f.machine_id) FROM devices i, devices f WHERE i.id = $1 AND f.id = $2",
		into, from).Scan(&machineID); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `WITH moved AS (
		UPDATE edge_agents a SET device_id = $1, facts = CASE
			WHEN EXISTS (SELECT 1 FROM edge_agents p WHERE p.device_id = $1 AND p.runtime = a.runtime AND NOT (p.facts ? $3))
			THEN a.facts || jsonb_build_object($3::text, true) ELSE a.facts END
		WHERE a.device_id = $2 RETURNING a.id)
		INSERT INTO device_events (device_id, kind, agent_id) SELECT $1, 'agent_joined', id FROM moved`,
		into, from, pendingKey); err != nil {
		return err
	}
	batch := &pgx.Batch{}
	for _, table := range []string{"action_requests", "terminal_sessions", "terminal_windows", "terminal_transfers",
		"skill_tool_runs", "inspection_results", "kube_clusters", "device_events", "restart_records"} {
		batch.Queue("UPDATE "+table+" SET device_id = $1 WHERE device_id = $2", into, from)
	}
	batch.Queue("UPDATE topology_snmp_profiles SET edge_device_id = $1 WHERE edge_device_id = $2", into, from)
	for _, table := range []string{"host_security_runs", "host_security_tasks", "inspection_tasks"} {
		batch.Queue("UPDATE "+table+` SET device_ids = ARRAY(
			SELECT id FROM unnest(array_replace(device_ids, $2, $1)) WITH ORDINALITY AS moved(id, pos)
			GROUP BY id ORDER BY min(pos))
			WHERE $2 = ANY(device_ids)`, into, from)
	}
	batch.Queue(`UPDATE managed_targets f SET device_id = $1 WHERE f.device_id = $2
		AND NOT EXISTS (SELECT 1 FROM managed_targets i WHERE i.device_id = $1 AND i.kind = f.kind)`, into, from)
	if err := tx.SendBatch(ctx, batch).Close(); err != nil {
		return fmt.Errorf("move references for device %d: %w", from, err)
	}
	for _, hook := range s.onMerge {
		if err := hook(ctx, tx, actor, from, into); err != nil {
			return err
		}
	}
	if _, err := tx.Exec(ctx, "DELETE FROM devices WHERE id = $1", from); err != nil {
		return err
	}
	target := fmt.Sprintf("device/%d -> device/%d machine %s", from, into, machineID[:min(8, len(machineID))])
	if err := auth.AuditIn(ctx, tx, actor, "device.merge", target); err != nil {
		return err
	}
	return s.refreshDevice(ctx, tx, into)
}

// agentChange locks the device and returns the named agent and its peers.
func agentChange(ctx context.Context, tx pgx.Tx, deviceID, agentID int64) (agentRow, []agentRow, error) {
	var locked int64
	err := tx.QueryRow(ctx, "SELECT id FROM devices WHERE id = $1 FOR NO KEY UPDATE", deviceID).Scan(&locked)
	if errors.Is(err, pgx.ErrNoRows) {
		return agentRow{}, nil, ErrNotFound
	}
	if err != nil {
		return agentRow{}, nil, err
	}
	byDevice, err := readAgents(ctx, tx.Query, "WHERE device_id = $2 ORDER BY id FOR UPDATE", deviceID)
	if err != nil {
		return agentRow{}, nil, err
	}
	agents := byDevice[deviceID]
	for _, a := range agents {
		if a.ID == agentID {
			return a, agents, nil
		}
	}
	return agentRow{}, nil, ErrNotFound
}

// revokeAgents keeps the revoked credentials so removed Edges are told to re-enroll.
func revokeAgents(ctx context.Context, tx pgx.Tx, deviceID int64, agentIDs []int64) error {
	if _, err := tx.Exec(ctx, `INSERT INTO edge_revoked_credentials (secret_hash, device_id, agent_id)
		SELECT secret_hash, $1, agent_id FROM edge_credentials WHERE agent_id = ANY($2)
		ON CONFLICT (secret_hash) DO NOTHING`, deviceID, agentIDs); err != nil {
		return err
	}
	_, err := tx.Exec(ctx, `WITH removed AS (
		DELETE FROM edge_agents WHERE device_id = $1 AND id = ANY($2) RETURNING id
	)
	INSERT INTO device_events (device_id, kind, agent_id) SELECT $1, 'agent_left', id FROM removed`, deviceID, agentIDs)
	return err
}

// splitAgent moves one agent of a device to a new device of its own and marks it never to be merged
// again. It returns the new device's id. ErrNotFound when the agent is not part of the device;
// errLastAgent when it is the device's only agent.
func (s *store) splitAgent(ctx context.Context, actor string, deviceID, agentID int64) (int64, error) {
	var newID int64
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		a, agents, err := agentChange(ctx, tx, deviceID, agentID)
		if err != nil {
			return err
		}
		if a.PendingReplacement {
			return errPendingReplacement
		}
		if len(activeIdentities(agents)) <= 1 {
			return errLastAgent
		}
		if err := tx.QueryRow(ctx, `INSERT INTO devices (name, facts)
			SELECT hostname, facts FROM edge_agents WHERE id = $1 RETURNING id`, agentID).Scan(&newID); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, "UPDATE edge_agents SET device_id = $2, merge_blocked = true WHERE id = $1", agentID, newID); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `INSERT INTO device_events (device_id, kind, agent_id)
			VALUES ($1, 'agent_left', $3), ($2, 'agent_joined', $3)`, deviceID, newID, agentID); err != nil {
			return err
		}
		if err := auth.AuditIn(ctx, tx, actor, "device.split", fmt.Sprintf("device/%d agent/%d -> device/%d", deviceID, agentID, newID)); err != nil {
			return err
		}
		if err := s.refreshDevice(ctx, tx, deviceID); err != nil {
			return err
		}
		return s.refreshDevice(ctx, tx, newID)
	})
	return newID, err
}

// removeAgent revokes one agent's credential and deletes it, keeping the device and its other agents.
// errLastAgent when it is the device's only agent: removing the device is the way then.
func (s *store) removeAgent(ctx context.Context, actor string, deviceID, agentID int64) error {
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		a, agents, err := agentChange(ctx, tx, deviceID, agentID)
		if err != nil {
			return err
		}
		if !a.PendingReplacement && len(activeIdentities(agents)) <= 1 {
			return errLastAgent
		}
		if err := revokeAgents(ctx, tx, deviceID, []int64{agentID}); err != nil {
			return err
		}
		action := "device.agent.remove"
		if a.PendingReplacement {
			action = "device.agent.reject"
		}
		if err := auth.AuditIn(ctx, tx, actor, action, fmt.Sprintf("device/%d agent/%d", deviceID, agentID)); err != nil {
			return err
		}
		return s.refreshDevice(ctx, tx, deviceID)
	})
}

var errPendingReplacement = errors.New("the Edge is awaiting replacement approval")
var errReplacementChanged = errors.New("the pending Edge no longer matches the device")

func (s *store) approveAgent(ctx context.Context, actor string, deviceID, agentID int64) ([]int64, error) {
	var replaced []int64
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		a, agents, err := agentChange(ctx, tx, deviceID, agentID)
		if err != nil {
			return err
		}
		if !a.PendingReplacement {
			return ErrNotFound
		}
		if decideMerge(identityOf(a), activeIdentities(agents)) != mergeSame {
			return errReplacementChanged
		}
		for _, peer := range agents {
			if !peer.PendingReplacement && peer.Runtime == a.Runtime {
				replaced = append(replaced, peer.ID)
			}
		}
		if len(replaced) > 0 {
			if err := revokeAgents(ctx, tx, deviceID, replaced); err != nil {
				return err
			}
		}
		if _, err := tx.Exec(ctx, "UPDATE edge_agents SET facts = facts - $2::text WHERE id = $1", agentID, pendingKey); err != nil {
			return err
		}
		if err := auth.AuditIn(ctx, tx, actor, "device.agent.approve", fmt.Sprintf("device/%d agent/%d", deviceID, agentID)); err != nil {
			return err
		}
		if err := s.refreshDevice(ctx, tx, deviceID); err != nil {
			return err
		}
		if a.Online {
			return recordOnline(ctx, tx, deviceID)
		}
		return nil
	})
	return replaced, err
}
