import { keepPreviousData, useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { i18n } from '../../i18n';
import { api, ApiError } from '../../lib/api';

/** The eight node kinds the server knows. */
export type NodeKind = 'application' | 'service' | 'middleware' | 'external' | 'host' | 'container' | 'network_device' | 'interface';
export type Layer = 'application' | 'service' | 'middleware' | 'device' | 'network';
export type NodeStatus = 'ok' | 'warn' | 'bad' | 'offline' | 'idle' | 'unknown';
export type Relation = 'calls' | 'depends_on' | 'runs_on' | 'belongs_to' | 'connects';

/** A stable code plus its parameters; the console words it (see text.ts). */
export interface Coded {
  code: string;
  params?: Record<string, unknown> | null;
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

export interface TopoNode {
  id: number;
  kind: NodeKind;
  name: string;
  /** The source's subtype code (mysql, switch, ...); empty when there is none. */
  subtype: string;
  layer: Layer;
  status: NodeStatus;
  /** Why the node has its status; null when there is nothing to say. */
  reason: Coded | null;
  stale: boolean;
  manual: boolean;
  discovered: boolean;
  /** Go may serialize an empty slice as null. */
  sources: string[] | null;
  /** Null for manual nodes. */
  last_seen_at: string | null;
}

export interface TopoEdge {
  id: string;
  ids: number[] | null;
  from: number;
  to: number;
  relation: Relation;
  stale: boolean;
  manual: boolean;
  last_seen_at: string | null;
  from_port: string;
  to_port: string;
  sources: EdgeSource[] | null;
}

export interface Graph {
  nodes: TopoNode[] | null;
  edges: TopoEdge[] | null;
  total_nodes: number;
  total_edges: number;
  applications: { id: number; name: string }[] | null;
  incident?: { id: number; title: string; matched: number[] | null; reason: '' | 'no_match' | 'not_found' };
  discovery: { last_finished_at: string | null; running: boolean; unmanaged: number };
  /** The database clock; relative times are measured against it. */
  now: string;
  warnings: Coded[] | null;
}

export interface GraphQuery {
  kinds?: NodeKind[];
  app?: number;
  incident?: number;
  interfaces?: boolean;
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
  node: TopoNode & {
    attrs: Record<string, unknown> | null;
    aliases: { type: string; value: string }[] | null;
    owner: { id: number; name: string; kind: NodeKind } | null;
  };
  summary: SummaryItem[] | null;
  relations: {
    relation: Relation;
    direction: 'out' | 'in';
    peer: { id: number; kind: NodeKind; name: string; status: NodeStatus; stale: boolean };
    from_port: string;
    to_port: string;
    stale: boolean;
    manual: boolean;
    edge_ids: number[] | null;
    sources: EdgeSource[] | null;
  }[] | null;
  links: { device_id?: number; service?: string };
  now: string;
}

export interface ImpactItem {
  node: { id: number; kind: NodeKind; name: string; status: NodeStatus; stale: boolean };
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
  edge_ids: string[] | null;
}

export interface DiscoveryRun {
  scope: string;
  label: string;
  started_at: string | null;
  finished_at: string | null;
  ok: boolean;
  /** Set when the run failed; detail is the raw upstream error text, possibly empty. */
  error: { code: string; detail: string } | null;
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
    stale_after_seconds: number;
    runs: DiscoveryRun[] | null;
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

/**
 * Calls the API and words a topology error from this module's own namespace (`topology:errors.<name>`
 * for the code `topology.<name>`); any other error keeps the shell's wording.
 */
async function call<T>(path: string, init?: Parameters<typeof api>[1]): Promise<T> {
  try {
    return await api<T>(path, init);
  } catch (error) {
    if (!(error instanceof ApiError) || !error.code?.startsWith('topology.')) throw error;
    const key = `errors.${error.code.slice('topology.'.length)}`;
    if (!i18n.exists(key, { ns: 'topology' })) throw error;
    throw new ApiError(error.status, i18n.t(key, { ns: 'topology' }), error.code);
  }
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
  const text = params.toString();
  return `/topology/graph${text ? `?${text}` : ''}`;
}

/** A request the server refused (4xx, such as a node that no longer exists) is answered for good; retrying only delays the message. */
const retryUnlessRefused = (count: number, error: Error) => !(error instanceof ApiError && error.status >= 400 && error.status < 500) && count < 2;

/** The graph, refreshed every 30 seconds; the previous graph stays on screen while the next one loads. */
export function useGraph(query: GraphQuery) {
  return useQuery({
    queryKey: [...graphKey, query],
    queryFn: () => call<Graph>(graphPath(query)),
    // A filter naming something that no longer exists (a stale link) is answered at once; retrying it only delays the message.
    retry: retryUnlessRefused,
    refetchInterval: 30_000,
    placeholderData: keepPreviousData,
  });
}

export function useNodeDetail(id: number | null) {
  return useQuery({
    queryKey: [...topologyKey, 'node', id],
    queryFn: () => call<NodeDetail>(`/topology/nodes/${id}`),
    enabled: id !== null,
    retry: retryUnlessRefused,
    refetchInterval: 30_000,
  });
}

export function useImpact(id: number | null) {
  return useQuery({
    queryKey: [...topologyKey, 'impact', id],
    queryFn: () => call<Impact>(`/topology/nodes/${id}/impact`),
    enabled: id !== null,
    retry: retryUnlessRefused,
    refetchInterval: 30_000,
  });
}

/** Discovery state; polled every 2 seconds while a scan runs (or `watch` says one was just started). */
export function useDiscovery(watch = false) {
  return useQuery({
    queryKey: discoveryKey,
    queryFn: () => call<Discovery>('/topology/discovery'),
    refetchInterval: query => (watch || query.state.data?.running ? 2_000 : 30_000),
  });
}

export function useRunDiscovery() {
  return useMutation({ mutationFn: () => call<{ started: boolean }>('/topology/discovery/run', { method: 'POST', body: {} }) });
}

/** After a scan or a manual change, everything derived from the graph is out of date. */
export function useInvalidateTopology() {
  const client = useQueryClient();
  return () => client.invalidateQueries({ queryKey: topologyKey });
}

export function useCreateNode() {
  const client = useQueryClient();
  return useMutation({
    mutationFn: (input: { kind: NodeKind; name: string; subtype?: string; description?: string }) => call<TopoNode>('/topology/nodes', { method: 'POST', body: input }),
    onSuccess: () => client.invalidateQueries({ queryKey: topologyKey }),
  });
}

export function useDeleteNode() {
  const client = useQueryClient();
  return useMutation({
    mutationFn: (id: number) => call<void>(`/topology/nodes/${id}`, { method: 'DELETE' }),
    onSuccess: () => client.invalidateQueries({ queryKey: topologyKey }),
  });
}

export function useSnmpProfiles() {
  return useQuery({ queryKey: snmpKey, queryFn: () => call<{ items: SnmpProfile[] | null; total: number }>('/topology/snmp-profiles') });
}

export function useSaveSnmpProfile(id: number | null) {
  const client = useQueryClient();
  return useMutation({
    mutationFn: (input: SnmpProfileInput) =>
      id === null
        ? call<SnmpProfile>('/topology/snmp-profiles', { method: 'POST', body: input })
        : call<SnmpProfile>(`/topology/snmp-profiles/${id}`, { method: 'PUT', body: input }),
    onSuccess: () => client.invalidateQueries({ queryKey: topologyKey }),
  });
}

export function useDeleteSnmpProfile() {
  const client = useQueryClient();
  return useMutation({
    mutationFn: (id: number) => call<void>(`/topology/snmp-profiles/${id}`, { method: 'DELETE' }),
    onSuccess: () => client.invalidateQueries({ queryKey: topologyKey }),
  });
}
