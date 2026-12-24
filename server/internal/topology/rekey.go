package topology

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"picus/internal/auth"
	"picus/internal/topology/discover"
)

type rekeyInstance struct {
	key, family string
	id          int64
	attrs       map[string]any
	socket      instanceEndpoint
	ports       []int
}

func rekeyFacts(id int64, key string, attrs map[string]any) rekeyInstance {
	subtype, _ := attrs[discover.AttrSubtype].(string)
	socket := instanceSocket(attrs, key)
	ports := slices.Concat(socket.reachablePorts(attrs), instancePorts(attrs, discover.AttrContainerPorts))
	return rekeyInstance{key: key, family: discover.SubtypeFamily(subtype), id: id, attrs: attrs, socket: socket, ports: ports}
}

func (old rekeyInstance) sameContainer(next rekeyInstance) bool {
	oldID, nextID := old.socket.containerID, next.socket.containerID
	oldName, _ := old.attrs[discover.AttrContainerName].(string)
	nextName, _ := next.attrs[discover.AttrContainerName].(string)
	if oldID == nextID && (oldID != "" || oldName == "" && nextName == "") {
		return true
	}
	if oldName == "" || oldName != nextName {
		return false
	}
	oldPod, _ := old.attrs[discover.AttrPod].(string)
	nextPod, _ := next.attrs[discover.AttrPod].(string)
	if oldPod != "" && nextPod != "" {
		if old.attrs[discover.AttrNamespace] != next.attrs[discover.AttrNamespace] {
			return false
		}
		return oldPod == nextPod || sameKubeWorkloadPod(oldPod, nextPod)
	}
	return true
}

// sameKubeWorkloadPod reports whether two Pod names in the same namespace are ephemeral instances
// of the same Deployment or DaemonSet (e.g. "redis-7f9b8c7d4-abc12" and "redis-6a1b2c3d4-xyz89").
func sameKubeWorkloadPod(a, b string) bool {
	stemA, kindA, okA := kubePodWorkloadStem(a)
	stemB, kindB, okB := kubePodWorkloadStem(b)
	return okA && okB && kindA == kindB && stemA == stemB
}

func kubePodWorkloadStem(pod string) (stem, kind string, ok bool) {
	pod = strings.ToLower(strings.TrimSpace(pod))
	last := strings.LastIndexByte(pod, '-')
	if last <= 0 || !isKubePodHash(pod[last+1:], 5, 5) {
		return "", "", false
	}
	prefix := pod[:last]
	if prev := strings.LastIndexByte(prefix, '-'); prev > 0 && isKubePodHash(prefix[prev+1:], 5, 10) {
		return prefix[:prev], "deployment", true
	}
	return prefix, "daemonset", true
}

// isKubePodHash matches Kubernetes generated pod/ReplicaSet suffixes: lowercase ASCII alnum of
// length [minLen, maxLen] that either contains a digit or uses only Kubernetes's SafeEncodeString
// alphabet (no vowels a/e/i/o/u, avoiding false matches on human words like "primary" or "local").
func isKubePodHash(s string, minLen, maxLen int) bool {
	if len(s) < minLen || len(s) > maxLen {
		return false
	}
	hasDigit := false
	allSafeEncode := true
	for i := 0; i < len(s); i++ {
		c := s[i]
		isDigit := c >= '0' && c <= '9'
		isLower := c >= 'a' && c <= 'z'
		if !isDigit && !isLower {
			return false
		}
		if isDigit {
			hasDigit = true
		}
		if !strings.ContainsRune("bcdfghjklmnpqrstvwxz2456789", rune(c)) {
			allSafeEncode = false
		}
	}
	return hasDigit || allSafeEncode
}

// rekeyInstances runs under applyLock, immediately before the regular owned-node upsert.
func (a *applier) rekeyInstances(ctx context.Context, nodes []discover.Node) error {
	byOwner := map[int64][]discover.Node{}
	for _, n := range nodes {
		if n.Kind == discover.KindMiddleware && n.Owner != "" {
			owner := a.resolve(a.refs[n.Owner])
			byOwner[owner] = append(byOwner[owner], n)
		}
	}
	for owner, observed := range byOwner {
		if !slices.ContainsFunc(observed, func(n discover.Node) bool {
			return !n.Weak && n.Attrs[discover.AttrSubtype] != nil
		}) {
			continue
		}
		seen, occupied := map[string]bool{}, map[string]bool{}
		for _, n := range observed {
			seen[n.Key] = true
		}
		rows, err := a.tx.Query(ctx, `SELECT n.id, n.key, n.attrs,
				NOT n.manual AND EXISTS (SELECT 1 FROM topology_node_sources s WHERE s.node_id = n.id AND s.source = 'edge')
			FROM topology_nodes n
			JOIN topology_nodes h ON h.id = n.owner_id AND h.kind = 'host'
			WHERE n.owner_id = $1 AND n.kind = 'middleware' ORDER BY n.id`, owner)
		if err != nil {
			return fmt.Errorf("read middleware rekey candidates: %w", err)
		}
		var previous []rekeyInstance
		for rows.Next() {
			var id int64
			var key string
			var attrs map[string]any
			var eligible bool
			if err := rows.Scan(&id, &key, &attrs, &eligible); err != nil {
				rows.Close()
				return err
			}
			occupied[key] = true
			if eligible && !seen[key] {
				previous = append(previous, rekeyFacts(id, key, attrs))
			}
		}
		if err := rows.Err(); err != nil {
			return err
		}
		var incoming []rekeyInstance
		for _, n := range observed {
			if !occupied[n.Key] && !n.Weak && n.Attrs[discover.AttrSubtype] != nil {
				incoming = append(incoming, rekeyFacts(0, n.Key, n.Attrs))
			}
		}

		oldMatched, newMatched := make([]bool, len(previous)), make([]bool, len(incoming))
		for _, reason := range []string{"port_overlap", "sole_candidate"} {
			oldCount := make([]int, len(previous))
			newCount, candidate := make([]int, len(incoming)), make([]int, len(incoming))
			for i, next := range incoming {
				if newMatched[i] || next.family == "" {
					continue
				}
				for j, old := range previous {
					if oldMatched[j] || old.family != next.family || !old.sameContainer(next) {
						continue
					}
					if reason == "port_overlap" && !slices.ContainsFunc(old.ports, func(p int) bool {
						return slices.Contains(next.ports, p)
					}) {
						continue
					}
					candidate[i] = j
					newCount[i]++
					oldCount[j]++
				}
			}
			for i, next := range incoming {
				j := candidate[i]
				if newCount[i] != 1 || oldCount[j] != 1 {
					continue
				}
				old := previous[j]
				tag, err := a.tx.Exec(ctx, `UPDATE topology_nodes AS n SET key = $1 WHERE n.id = $2
					AND NOT EXISTS (SELECT 1 FROM topology_nodes occupied
						WHERE occupied.owner_id = n.owner_id AND occupied.kind = n.kind AND occupied.key = $1)`, next.key, old.id)
				if err != nil {
					return fmt.Errorf("rekey middleware %d: %w", old.id, err)
				}
				oldMatched[j], newMatched[i] = true, true
				if tag.RowsAffected() == 0 {
					continue
				}
				// A person's removal of the node under its old key still marks it as found again.
				if _, err := a.tx.Exec(ctx, `UPDATE topology_removals SET key = $2 WHERE kind = 'middleware' AND key = $1`,
					removalKey(string(discover.KindMiddleware), owner, old.key), removalKey(string(discover.KindMiddleware), owner, next.key)); err != nil {
					return fmt.Errorf("rekey middleware removals %d: %w", old.id, err)
				}
				detail := map[string]any{"old_key": old.key, "new_key": next.key, "reason": reason}
				if err := auth.AuditDetailIn(ctx, a.tx, "system", "topology.rekey", fmt.Sprintf("topology_node/%d", old.id), detail); err != nil {
					return fmt.Errorf("audit middleware rekey: %w", err)
				}
			}
		}
	}
	return nil
}
