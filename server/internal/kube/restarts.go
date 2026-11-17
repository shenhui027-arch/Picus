package kube

import (
	"context"
	"time"

	"golang.org/x/sync/errgroup"
)

// ClusterRestarts is every pod container of one cluster with its restart counter, for the restart
// records (package restarts): a counter that went up is a restart, LastTermination says when and
// why the previous run ended, StartedAt when the current one began.
type ClusterRestarts struct {
	ClusterID int64
	Cluster   string
	// Err is set when the pods could not be read; Containers is then empty.
	Err        *Reason
	Truncated  bool
	Containers []ContainerRestarts
}

// ContainerRestarts is one regular container or native sidecar of one pod.
type ContainerRestarts struct {
	Namespace, Pod, Container, Node string
	PodUID                          string
	// WorkloadKind and WorkloadName are the workload owning the pod (a Deployment through its
	// ReplicaSet, a CronJob through its Job), as the pod list resolves it; empty for a pod no
	// controller owns.
	WorkloadKind, WorkloadName string
	Restarts                   int32
	State                      string     // "running", "waiting", "terminated", ""
	Waiting                    string     // the waiting reason ("CrashLoopBackOff"); "" unless waiting
	StartedAt                  *time.Time // of the current run when running
	LastTermination            *Termination
}

// Restarts reads the pods of every configured cluster through the same cached lists the console
// uses (pods, replicasets and jobs to resolve the workload), each cluster under viewTimeout, side
// by side like Inventories. Only a failure to read the cluster table is returned as an error.
func (m *Module) Restarts(ctx context.Context) ([]ClusterRestarts, error) {
	rows, err := m.store.list(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]ClusterRestarts, len(rows))
	var group errgroup.Group
	group.SetLimit(4)
	for i, r := range rows {
		group.Go(func() error {
			inv := ClusterRestarts{ClusterID: r.ID, Cluster: r.Name, Containers: []ContainerRestarts{}}
			defer func() { out[i] = inv }()
			ctx, cancel := context.WithTimeout(ctx, viewTimeout)
			defer cancel()
			client, err := m.clients.of(r)
			if err != nil {
				inv.Err = reasonOf(err, "")
				return nil
			}
			var g errgroup.Group
			pods := fetch(&g, func() (listing[podItem], error) { return m.listPods(ctx, client, "") })
			rs := fetch(&g, func() (listing[ownerItem], error) { return m.listReplicaSets(ctx, client, "") })
			jobs := fetch(&g, func() (listing[workloadItem], error) { return m.listJobs(ctx, client, "") })
			_ = g.Wait()
			if pods.err != nil {
				inv.Err = reasonOf(pods.err, resPods)
				return nil
			}
			inv.Truncated = pods.l.truncated || rs.l.truncated || jobs.l.truncated
			owners := ownersOf(rs.l.items, jobs.l.items)
			for j := range pods.l.items {
				pod := pods.l.items[j].withOwner(owners)
				for _, c := range pod.Containers {
					if c.Init && !c.Sidecar {
						continue
					}
					it := ContainerRestarts{Namespace: pod.Namespace, Pod: pod.Name, Container: c.Name, Node: pod.Node,
						PodUID: pods.l.items[j].uid, Restarts: c.Restarts, State: c.State,
						StartedAt: c.StartedAt, LastTermination: c.LastTermination}
					if c.State == "waiting" {
						it.Waiting = c.Reason
					}
					if pod.Owner != nil {
						it.WorkloadKind, it.WorkloadName = pod.Owner.Kind, pod.Owner.Name
					}
					inv.Containers = append(inv.Containers, it)
				}
			}
			return nil
		})
	}
	_ = group.Wait()
	return out, nil
}
