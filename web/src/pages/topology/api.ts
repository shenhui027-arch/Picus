import { keepPreviousData, useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { useEffect } from 'react';
import { recordMiddlewareSnapshot } from '../../app/navApi';
import { api, ApiError } from '../../lib/api';
import type { MetricsStatus } from '../devices/api';
import type { IncidentTitle } from '../incidents/api';

/** The node kinds the server knows. */
export type NodeKind = 'application' | 'service' | 'workload' | 'middleware' | 'cluster' | 'external' | 'host' | 'container' | 'network_device' | 'interface' | 'process';
export type Layer = 'application' | 'service' | 'workload' | 'middleware' | 'device' | 'network';
export type NodeStatus = 'ok' | 'warn' | 'bad' | 'offline' | 'idle' | 'unknown';
/** talks_to: an instance's process connects to another's listener (from the Edges' TCP connections). */
export type Relation = 'calls' | 'depends_on' | 'runs_on' | 'belongs_to' | 'connects' | 'talks_to' | 'monitors';

/** A stable code plus its parameters; the console words it (see text.ts). */
export interface Coded {
  code: string;
  params?: Record<string, unknown> | null;
}

/** Whether a node or relation is still seen (the server's presence.go). */
/** pending and dormant are states of a relation that carries traffic: an end came back since the
 * last traffic, or there was none for a long while. */
export type PresenceState = 'online' | 'disconnected' | 'unknown' | 'known_offline' | 'pending' | 'dormant';

export interface Presence {
  state: PresenceState;
  /** When it entered this state; null until the next round records it. */
  since: string | null;
  last_seen_at: string | null;
  sources: string[] | null;
  /** Why it is unknown (edge_offline, source_failed, …), or endpoint_down for a relation one end of which went away. */
  reason?: string;
  /** For endpoint_down: what told that end was gone (container, kube, edge, traces). */
  basis?: string;
  /** Found again after a person removed it. */
  new?: boolean;
}

/** One source's evidence for an edge or relation. */
export interface EdgeSource {
  source: string;
  via: string;
  reporter: string;
  /** Null for manual relations. */
  last_seen_at: string | null;
  stale: boolean;
}

export interface HostMetrics {
  cpu_percent?: number;
  memory_percent?: number;
  disk_percent?: number;
}

export interface HostViewInfo {
  primary_ip?: string;
  ips: string[];
  edge_runtime?: 'host' | 'k8s';
  edge_runtimes?: string[];
  online: boolean;
  last_seen?: string;
  /** Only managed hosts report sample freshness. */
  metrics_status?: MetricsStatus;
  metrics_at?: string;
  metrics?: HostMetrics;
  health: 'ok' | 'warn' | 'bad' | 'unknown';
  stale: boolean;
}

export interface HostCounts {
  online: number;
  offline: number;
  abnormal: number;
}

export interface TopoNode {
  id: number;
  kind: NodeKind;
  name: string;
  display_name?: string;
  /** The source's subtype code (mysql, switch, ...); empty when there is none. */
  subtype: string;
  /** The Kubernetes namespace of a workload. */
  namespace?: string;
  layer: Layer;
  status: NodeStatus;
  /** Why the node has its status; null when there is nothing to say. */
  reason: Coded | null;
  /** More to tell that does not decide the status (a cluster's NotReady on a machine with an Edge). */
  hints?: Coded[] | null;
  stale: boolean;
  manual: boolean;
  discovered: boolean;
  /** Go may serialize an empty slice as null. */
  sources: string[] | null;
  /** Null for manual nodes. */
  last_seen_at: string | null;
  presence: Presence;
  /** Host card metadata returned on `kind === 'host'` nodes. */
  host?: HostViewInfo;
  /** Physical host node ID when this node represents the same machine (e.g. k3s node). */
  same_machine_as?: number;
  /** Component counts returned on `kind === 'host'` nodes. */
  counts?: HostCounts;
}

export interface TopoEdge {
  id: string;
  ids: number[] | null;
  from: number;
  to: number;
  relation: Relation;
  stale: boolean;
  manual: boolean;
  /** The hand-made rows it stands for, which a person may delete; absent when none is. */
  manual_ids?: number[] | null;
  last_seen_at: string | null;
  /** When traffic last passed, for a relation that carries it. */
  last_traffic_at?: string | null;
  from_port: string;
  to_port: string;
  sources: EdgeSource[] | null;
  presence: Presence;
  /** The relations it shows, as a confirmation names them. */
  objects: string[] | null;
  /** Live APM edge selectors from trace_service_graph metrics when correlated on the backend. */
  apm_selectors?: Record<string, string>[] | null;
}

interface Graph extends GraphSummary {
  nodes: TopoNode[] | null;
  edges: TopoEdge[] | null;
  total_nodes: number;
  total_edges: number;
  applications: { id: number; name: string }[] | null;
  incident?: IncidentTitle & { id: number; matched: number[] | null; reason: '' | 'no_match' | 'not_found' };
  warnings: Coded[] | null;
}

export interface GraphSummary {
  /** Entire inventory at now, independent of the current graph filter. */
  middleware_total?: number;
  discovery: { last_finished_at: string | null; running: boolean; unmanaged: number };
  /** The database clock; relative times are measured against it. */
  now: string;
  /** What waits for a person, and what is unknown or kept offline, across the whole topology. */
  offline: { nodes: number; edges: number; unknown: number; known_offline: number };
  /** The latest presence change; the page polls for changes after it. */
  presence_cursor: number;
}

export interface GraphQuery {
  kinds?: NodeKind[];
  app?: number;
  incident?: number;
  interfaces?: boolean;
  /** Show each host's containers as nodes; folded into the host otherwise. */
  containers?: boolean;
  /** Include what collects what (Prometheus scrapes, exporters, sentinels). */
  monitors?: boolean;
  /** Focus neighborhood around this node id within `depth` hops. */
  focus?: number;
  depth?: number;
}

export type SummaryUnit = 'per_second' | 'ratio' | 'seconds' | 'percent' | 'count';

/** One metric of a node; value is null when it could not be read. */
export interface SummaryItem {
  key: string;
  value: number | null;
  unit: SummaryUnit;
  tone: 'neutral' | 'warn' | 'bad';
}

export interface NodeDetail {
  auto_checks?: { id: 'prometheus_scrape'; state: 'up' | 'down' | 'unknown'; reason?: 'unavailable' | 'expired' | 'unmatched' | 'ambiguous' | 'missing_health'; observed_at?: string }[];
  node: TopoNode & {
    attrs: Record<string, unknown> | null;
    aliases: { type: string; value: string }[] | null;
    owner: { id: number; name: string; kind: NodeKind } | null;
  };
  summary: SummaryItem[] | null;
  relations: {
    otlp_targets?: { signal: 'traces' | 'metrics' | 'logs'; endpoint: string; source: 'env' | 'jvm'; scope: 'signal' | 'global' }[];
    relation: Relation;
    direction: 'out' | 'in';
    peer: { id: number; kind: NodeKind; name: string; display_name?: string; subtype?: string; status: NodeStatus; stale: boolean; presence: PresenceState };
    from_port: string;
    to_port: string;
    stale: boolean;
    manual: boolean;
    /** The hand-made rows among edge_ids; absent when none is. */
    manual_ids?: number[] | null;
    /** When traffic last passed, for a relation that carries it. */
    last_traffic_at?: string | null;
    edge_ids: number[] | null;
    sources: EdgeSource[] | null;
    presence: Presence;
  }[] | null;
  /** metric_labels: the job and instance labels of the one scrape target that reports this middleware instance, when the metrics source found exactly one. */
  /** metric_labels_ambiguous: the scrape targets that report it share their labels with other instances, so no selector picks out its series. */
  links: { device_id?: number; service?: string; kube_cluster_id?: number; metric_labels?: { job: string; instance: string }; metric_labels_ambiguous?: boolean };
  now: string;
}

export interface ImpactItem {
  owner_service_id?: number;
  node: { id: number; kind: NodeKind; name: string; display_name?: string; subtype?: string; status: NodeStatus; stale: boolean };
  hops: number;
  via: Relation;
  path: number[];
  path_names: string[];
  stale: boolean;
  redundant: boolean;
}

export interface Impact {
  node_id: number;
  counts: Partial<Record<NodeKind, number>> & { total: number };
  items: ImpactItem[] | null;
  /** Only the relations of the items kept. */
  edge_ids: string[] | null;
  /** How many items the server keeps at most. */
  limit?: number;
  /** What was left out past the limit, by kind; absent when nothing was. */
  omitted?: Partial<Record<NodeKind, number>> | null;
}

/** Why a run failed; cluster_unreachable carries the cluster's reason code as params.reason, with its parameters. */
export interface RunError {
  code: string;
  detail: string;
  params?: Record<string, unknown> | null;
}

type CollectionState = 'complete' | 'partial' | 'failed';

export interface DiscoveryQuality {
  status: CollectionState | 'unknown';
  backlog: number;
  not_scheduled: number;
  timed_out: number;
  never_succeeded: number;
  oldest_success_at: string | null;
  oldest_unsuccessful_at: string | null;
  worst_sample_age_seconds: number | null;
}

export interface DiscoveryRun {
  scope: string;
  label: string;
  started_at: string | null;
  finished_at: string | null;
  ok: boolean;
  last_success_at?: string | null;
  collection_state?: CollectionState;
  resources?: Record<string, { state: CollectionState; last_complete_at?: string }>;
  /** Set when the run failed; detail is the raw upstream error text, possibly empty. */
  error: RunError | null;
  notes: Coded[] | null;
  nodes: number;
  edges: number;
}

export interface Discovery {
  running: boolean;
  now: string;
  sources: {
    source: string;
    interval_seconds: number;
    runs: DiscoveryRun[] | null;
    quality?: DiscoveryQuality;
  }[] | null;
}

export type SnmpVersion = '2c' | '3';

export interface SnmpProfile {
  id: number;
  name: string;
  edge_device_id: number;
  /** Empty when the device no longer exists. */
  edge_device_name: string;
  targets: string[] | null;
  version: SnmpVersion;
  username: string;
  auth_protocol: string;
  priv_protocol: string;
  has_secret: boolean;
  enabled: boolean;
  last_run: DiscoveryRun | null;
}

/** Credentials are only ever sent, never returned; on update a missing field keeps the stored value. */
export interface SnmpProfileInput {
  name: string;
  edge_device_id: number;
  targets: string[];
  version: SnmpVersion;
  community?: string;
  username?: string;
  auth_protocol?: string;
  auth_password?: string;
  priv_protocol?: string;
  priv_password?: string;
  enabled: boolean;
}

const topologyKey = ['topology'];
const graphKey = [...topologyKey, 'graph'];
const discoveryKey = [...topologyKey, 'discovery'];
const snmpKey = [...topologyKey, 'snmp-profiles'];

function graphPath(query: GraphQuery): string {
  const params = new URLSearchParams();
  if (query.kinds?.length) params.set('kinds', query.kinds.join(','));
  if (query.app) params.set('app', String(query.app));
  if (query.incident) params.set('incident', String(query.incident));
  if (query.interfaces) params.set('interfaces', '1');
  if (query.containers) params.set('containers', '1');
  if (query.monitors) params.set('monitors', '1');
  if (query.focus) {
    params.set('focus', String(query.focus));
    if (query.depth) params.set('depth', String(query.depth));
  }
  const text = params.toString();
  return `/topology/graph${text ? `?${text}` : ''}`;
}

/** A request the server refused (4xx, such as a node that no longer exists) is answered for good; retrying only delays the message. */
const retryUnlessRefused = (count: number, error: Error) => !(error instanceof ApiError && error.status >= 400 && error.status < 500) && count < 2;

/** The graph, refreshed every 30 seconds; the previous graph stays on screen while the next one loads. */
export function useGraph(query: GraphQuery, enabled = true) {
  const graph = useQuery({
    queryKey: [...graphKey, query],
    queryFn: () => api<Graph>(graphPath(query)),
    enabled,
    staleTime: 3000,
    // A filter naming something that no longer exists (a stale link) is answered at once; retrying it only delays the message.
    retry: retryUnlessRefused,
    refetchInterval: 30_000,
    placeholderData: keepPreviousData,
  });
  useMiddlewareSnapshot(enabled && graph.isSuccess && !graph.isPlaceholderData ? graph.data : undefined);
  return graph;
}

export function useMiddlewareSnapshot(snapshot: GraphSummary | undefined) {
  const client = useQueryClient();
  useEffect(() => {
    if (snapshot) recordMiddlewareSnapshot(client, snapshot);
  }, [client, snapshot]);
}

export function useNodeDetail(id: number | null) {
  return useQuery({
    queryKey: [...topologyKey, 'node', id],
    queryFn: () => api<NodeDetail>(`/topology/nodes/${id}`),
    enabled: id !== null,
    retry: retryUnlessRefused,
    refetchInterval: 30_000,
  });
}

export function useImpact(id: number | null) {
  return useQuery({
    queryKey: [...topologyKey, 'impact', id],
    // The most the server lists: the canvas lights up the whole impact it can.
    queryFn: () => api<Impact>(`/topology/nodes/${id}/impact?limit=100`),
    enabled: id !== null,
    retry: retryUnlessRefused,
    refetchInterval: 30_000,
  });
}

/** Discovery state; polled every 2 seconds while a scan runs (or `watch` says one was just started). */
export function useDiscovery(watch = false, enabled = true) {
  return useQuery({
    queryKey: discoveryKey,
    queryFn: () => api<Discovery>('/topology/discovery'),
    enabled,
    refetchInterval: query => (watch || query.state.data?.running ? 2_000 : 30_000),
  });
}

export function useRunDiscovery() {
  const client = useQueryClient();
  return useMutation({
    mutationFn: () => api<{ started: boolean }>('/topology/discovery/run', { method: 'POST', body: {} }),
    // A state read still on its way was asked before the run began; it must not be taken for the run's end.
    onSettled: () => client.cancelQueries({ queryKey: discoveryKey }),
  });
}

/** After a scan or a manual change, everything derived from the graph is out of date. */
export function useInvalidateTopology() {
  const client = useQueryClient();
  return () => client.invalidateQueries({ queryKey: topologyKey });
}

export const createNodeKey = [...topologyKey, 'create-node'];

export function useCreateNode() {
  const client = useQueryClient();
  return useMutation({
    mutationKey: createNodeKey,
    mutationFn: (input: { kind: NodeKind; name: string; subtype?: string; description?: string }) => api<TopoNode>('/topology/nodes', { method: 'POST', body: input }),
    onSuccess: () => client.invalidateQueries({ queryKey: topologyKey }),
  });
}

/** Declares a relation the sources cannot see (a short-lived connection, say); it never expires. */
export function useCreateRelation() {
  const client = useQueryClient();
  return useMutation({
    mutationFn: (input: { from: number; to: number; relation: Relation }) => api<TopoEdge>('/topology/edges', { method: 'POST', body: input }),
    onSuccess: () => client.invalidateQueries({ queryKey: topologyKey }),
  });
}

/** Removes the hand-made rows of a relation; what a source saw stays. One already gone counts as removed. */
export function useDeleteManualRelation() {
  const client = useQueryClient();
  return useMutation({
    mutationFn: async (ids: number[]) => {
      for (const id of ids) {
        try {
          await api<void>(`/topology/edges/${id}`, { method: 'DELETE' });
        } catch (error) {
          if (!(error instanceof ApiError && error.status === 404)) throw error;
        }
      }
    },
    onSettled: () => client.invalidateQueries({ queryKey: topologyKey }),
  });
}

export function useDeleteNode() {
  const client = useQueryClient();
  return useMutation({
    mutationFn: (id: number) => api<void>(`/topology/nodes/${id}`, { method: 'DELETE' }),
    onSuccess: () => client.invalidateQueries({ queryKey: topologyKey }),
  });
}

/** Admins only: the server refuses everyone else, so the list is not even asked for then. */
export function useSnmpProfiles(enabled: boolean) {
  return useQuery({ queryKey: snmpKey, queryFn: () => api<{ items: SnmpProfile[] | null; total: number }>('/topology/snmp-profiles'), enabled });
}

export function useSaveSnmpProfile(id: number | null) {
  const client = useQueryClient();
  return useMutation({
    mutationFn: (input: SnmpProfileInput) =>
      id === null
        ? api<SnmpProfile>('/topology/snmp-profiles', { method: 'POST', body: input })
        : api<SnmpProfile>(`/topology/snmp-profiles/${id}`, { method: 'PUT', body: input }),
    onSuccess: () => client.invalidateQueries({ queryKey: topologyKey }),
  });
}

export function useDeleteSnmpProfile() {
  const client = useQueryClient();
  return useMutation({
    mutationFn: (id: number) => api<void>(`/topology/snmp-profiles/${id}`, { method: 'DELETE' }),
    onSuccess: () => client.invalidateQueries({ queryKey: topologyKey }),
  });
}

export interface OfflineItem {
  object: string;
  type: 'node' | 'edge';
  id?: number;
  kind?: NodeKind;
  relation?: Relation;
  name: string;
  from?: { id: number; kind: NodeKind; name: string };
  to?: { id: number; kind: NodeKind; name: string };
  presence: Presence;
  /** What goes with a node: what it holds and the relations touching it. */
  with: number;
  /** A machine with an Edge: it can be kept, not removed here. */
  managed: boolean;
  incidents: (IncidentTitle & { id: number; severity: string; status: string })[] | null;
}

interface OfflineList {
  items: OfflineItem[] | null;
  counts: Graph['offline'];
}

export function useOffline(state: 'disconnected' | 'known_offline', enabled: boolean) {
  return useQuery({
    queryKey: [...topologyKey, 'offline', state],
    queryFn: () => api<OfflineList>(`/topology/offline?state=${state}`),
    enabled,
    refetchInterval: 30_000,
  });
}

/** The server takes at most this many objects per confirmation. */
const maxConfirm = 500;

type ConfirmResult = { done: string[] | null; refused: { object: string; reason: string }[] | null };

/** Confirms any number of objects, a server-sized batch at a time. */
export function useConfirmOffline() {
  const client = useQueryClient();
  return useMutation({
    mutationFn: async ({ action, objects }: { action: 'remove' | 'keep'; objects: string[] }) => {
      const result = { done: [] as string[], refused: [] as NonNullable<ConfirmResult['refused']> };
      for (let start = 0; start < objects.length; start += maxConfirm) {
        const part = await api<ConfirmResult>('/topology/offline/confirm', { method: 'POST', body: { action, objects: objects.slice(start, start + maxConfirm) } });
        result.done.push(...(part.done ?? []));
        result.refused.push(...(part.refused ?? []));
      }
      return result;
    },
    onSettled: () => client.invalidateQueries({ queryKey: topologyKey }),
  });
}

export interface PresenceChange {
  id: number;
  object: string;
  node_id: number | null;
  from_id: number | null;
  to_id: number | null;
  relation: Relation | null;
  name: string;
  from_state: PresenceState | '';
  to_state: PresenceState | 'removed';
  reason: string;
  actor: string;
  at: string;
}

/**
 * Watches the presence timeline after cursor: when a discovery round changed what is seen, the
 * graph and what derives from it are read again at once instead of at the next 30-second refresh.
 */
export function usePresenceWatch(cursor: number | undefined, selectedId: number | null = null) {
  const client = useQueryClient();
  const query = useQuery({
    // Outside topologyKey: refreshing the topology must not ask again after a cursor about to be replaced.
    queryKey: ['topology-presence-watch', cursor],
    queryFn: () => api<{ changes: PresenceChange[] | null; cursor: number }>(`/topology/presence/changes?after=${cursor}&limit=1`),
    enabled: cursor !== undefined,
    refetchInterval: 12_000,
  });
  const latest = query.data?.cursor;
  useEffect(() => {
    if (cursor === undefined || latest === undefined || latest <= cursor) return;
    void client.invalidateQueries({ queryKey: [...topologyKey, 'map'] });
    void client.invalidateQueries({ queryKey: graphKey });
    if (selectedId !== null) {
      void client.invalidateQueries({ queryKey: [...topologyKey, 'node', selectedId] });
      void client.invalidateQueries({ queryKey: [...topologyKey, 'impact', selectedId] });
      void client.invalidateQueries({ queryKey: [...topologyKey, 'presence-timeline', selectedId] });
    }
  }, [cursor, latest, selectedId, client]);
}

/** A node's presence timeline: its own changes and its relations', newest last. */
export function usePresenceTimeline(id: number | null) {
  return useQuery({
    queryKey: [...topologyKey, 'presence-timeline', id],
    queryFn: () => api<{ changes: PresenceChange[] | null; cursor: number }>(`/topology/presence/changes?node=${id}&limit=20`),
    enabled: id !== null,
    refetchInterval: 30_000,
  });
}
