import { keepPreviousData, useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { recordHostSnapshot, recordMiddlewareSnapshot } from '../../app/navApi';
import { api, ApiError } from '../../lib/api';
import type { HomeChanges } from '../home/api';
import type { Incident } from '../incidents/api';
import type { Coded, NodeKind, NodeStatus } from '../topology/api';
import type { ResourceSample } from '../topology/ResourceTrends';

interface DeviceDisk {
  mountpoint: string;
  device: string;
  fstype: string;
  total_bytes: number;
}

interface DeviceInterface {
  name: string;
  mac: string;
  /** CIDR addresses. Go serializes an empty slice as null. */
  addrs: string[] | null;
  up: boolean;
}

export interface DeviceFacts {
  hostname: string;
  os: string;
  platform: string;
  platform_version: string;
  kernel_version: string;
  arch: string;
  cpu_model: string;
  cpu_cores: number;
  memory_bytes: number;
  boot_time: string;
  disks: DeviceDisk[] | null;
  interfaces: DeviceInterface[] | null;
  /** What the machine's owner lets the platform do there (Edge flags); missing until the Edge reports it. Lists may be null. */
  scope?: DeviceScope | null;
  /** Whether the machine's owner opened remote terminals, and as which system user; missing until the Edge reports it. */
  terminal?: { enabled: boolean; user: string; shell: string; /** The user is root or in a group that is as good as root. */ privileged?: boolean; /** Which root-equivalent groups the user is in (wheel, sudo, docker ...). */ privileged_groups?: string[];
    /** Which directions of file transfer the owner opened, and the limits (0 or missing = not reported). */
    upload?: boolean; download?: boolean; max_file_bytes?: number; max_window_bytes?: number;
    /** Why the Edge cannot open a terminal on this machine right now (it checks on every report); empty when it can. */
    unavailable?: string;
    /** The owner lets approvers grant root sessions here, and the root shell helper answers. */
    root?: boolean;
    /** The owner allowed root, but root shells cannot open now; for people. */
    root_unavailable?: string;
  } | null;
  /** Whether the owner turned container collection on, the socket in use and the runtime answering there (empty when none); missing until the Edge reports it. */
  containers?: { enabled: boolean; socket?: string; runtime?: string } | null;
  /** The owner's grant for skill tools and the connections the Edge has (no secrets); missing until the Edge reports it. */
  skill_tools?: DeviceSkillTools | null;
  /** What the Edge can do here, with why not; missing until the Edge reports it. */
  capabilities?: DeviceCapability[] | null;
  /** The machine's mechanisms as the Edge found them. */
  host?: { systemd_version?: number; cgroup?: number; selinux?: string; apparmor?: boolean } | null;
}

export interface DeviceSkillTools {
  enabled: boolean;
  scripts: boolean;
  connections?: { name: string; component: string; address: string }[] | null;
  /** Why the Edge could not load its connections file (owner, mode or syntax); empty when it could or there is none. */
  connections_error?: string;
}

export interface DeviceCapability {
  name: string;
  /** The owner turned it on here (true as well for what needs no grant). */
  granted: boolean;
  state: 'ok' | 'degraded' | 'unavailable';
  reason?: 'not_granted' | 'missing_dependency' | 'permission_denied' | 'not_applicable' | 'temporary_failure';
  detail?: string;
}

/** The current tunnel's negotiation; absent while the device is not connected. */
export interface EdgeLink {
  protocol: number;
  status: 'ok' | 'edge_outdated' | 'server_outdated';
  features: string[];
}

export interface DeviceScope {
  /** --allow-actions: the master switch for actions. */
  actions: boolean;
  /** Restartable systemd units; a trailing "*" is a wildcard. */
  units: string[] | null;
  /** Directories files may be cleaned under. */
  clean_dirs: string[] | null;
  /** host:port the certificate check may connect to (loopback always). */
  cert_targets: string[] | null;
}

/** A percentage is null when the Edge could not read that item; it is never filled in with 0. */
export interface DeviceMetrics {
  at: string;
  cpu_percent: number | null;
  memory_percent: number | null;
  disk_percent: number | null;
  disk_mountpoint: string;
}

export type MetricsStatus = 'missing' | 'stale' | 'fresh';

export type EdgeRuntime = 'host' | 'k8s' | 'unknown';
export type AgentCapability = 'host' | 'terminal' | 'action' | 'skill' | 'containers' | 'kube';
export type AgentStatus = 'online' | 'offline' | 'pending_approval';

export interface Agent {
  id: number;
  runtime: EdgeRuntime;
  status: AgentStatus;
  hostname: string;
  edge_version: string;
  edge_link?: EdgeLink;
  capabilities: AgentCapability[];
  enrolled_at: string;
  last_seen_at: string | null;
  /** Set by the server while a same-runtime replacement waits for an administrator. */
  pending_replacement?: boolean;
}

/** The status shown for an Edge: a pending replacement overrides its live state. */
export function agentStatus(agent: Pick<Agent, 'status' | 'pending_replacement'>): AgentStatus {
  return agent.pending_replacement ? 'pending_approval' : agent.status;
}

export interface ConflictDevice {
  id: number;
  name: string;
  status: 'online' | 'offline';
  edge_runtimes: string[];
}

export interface Device {
  edge_runtime?: EdgeRuntime;
  edge_runtimes: string[];
  agents: Agent[];
  machine_conflict: boolean;
  /** Other devices reporting the same machine ID that an administrator should review. */
  machine_conflict_with?: ConflictDevice[];
  id: number;
  name: string;
  status: 'online' | 'offline';
  health: 'ok' | 'warn' | 'unknown' | 'offline';
  metrics_status: MetricsStatus;
  /** The readings over the warning line: "cpu", "memory", "disk". */
  warning_codes: string[];
  primary_ip: string;
  edge_version: string;
  edge_link?: EdgeLink;
  enrolled_at: string;
  last_seen_at: string | null;
  facts: DeviceFacts;
  /** Last valid sample, retained even after it expires or the Edge disconnects. */
  metrics: DeviceMetrics | null;
}

export interface DeviceList {
  items: Device[];
  total: number;
  /** The server's clock; relative times are measured against it, not the browser's. */
  now: string;
  /** The Edge release this platform ships; empty in a development build. */
  recommended_edge?: string;
}

const devicesKey = ['devices'];

/** All devices, refreshed every 30 seconds so online status stays current. */
export function useDevices(enabled = true) {
  const client = useQueryClient();
  return useQuery({
    queryKey: devicesKey,
    queryFn: async () => {
      const list = await api<DeviceList>('/devices');
      recordHostSnapshot(client, list);
      return list;
    },
    enabled,
    staleTime: 15_000,
    refetchInterval: 30_000,
  });
}

/** Devices whose owner granted skill tools but whose Edge could not load its connections file, so every host tool there is refused. */
export function unreadableConnections(devices: Device[]): { id: number; name: string; error: string }[] {
  return devices.flatMap(d => {
    const tools = d.facts.skill_tools;
    return tools?.enabled && tools.connections_error ? [{ id: d.id, name: d.name, error: tools.connections_error }] : [];
  });
}

/** Removes a device; its Edge credential stops working at once. */
export function useRemoveDevice() {
  const client = useQueryClient();
  return useMutation({
    mutationFn: (id: number) => api<void>(`/devices/${id}`, { method: 'DELETE' }),
    onSuccess: () => client.invalidateQueries({ queryKey: devicesKey }),
  });
}

/** Removes one Edge of a device; its work moves to the device's other Edges. */
export function useRemoveAgent() {
  const client = useQueryClient();
  return useMutation({
    mutationFn: ({ deviceId, agentId }: { deviceId: number; agentId: number }) =>
      api<void>(`/devices/${deviceId}/agents/${agentId}`, { method: 'DELETE' }),
    onSuccess: () => client.invalidateQueries({ queryKey: devicesKey }),
  });
}

/** Merges another device into this one after an administrator confirms they are one machine. */
export function useConfirmMerge() {
  const client = useQueryClient();
  return useMutation({
    mutationFn: ({ deviceId, sourceId }: { deviceId: number; sourceId: number }) =>
      api<void>(`/devices/${deviceId}/merge/${sourceId}`, { method: 'POST', body: {} }),
    onSuccess: () => client.invalidateQueries({ queryKey: devicesKey }),
  });
}

/** Splits one Edge off into its own device and prevents future automatic merging. */
export function useSplitAgent() {
  const client = useQueryClient();
  return useMutation({
    mutationFn: ({ deviceId, agentId }: { deviceId: number; agentId: number }) =>
      api<{ device_id: number }>(`/devices/${deviceId}/agents/${agentId}/split`, { method: 'POST', body: {} }),
    onSuccess: () => client.invalidateQueries({ queryKey: devicesKey }),
  });
}

/** Approves a pending replacement Edge so it replaces the existing Edge of the same runtime. */
export function useApproveAgent() {
  const client = useQueryClient();
  return useMutation({
    mutationFn: ({ deviceId, agentId }: { deviceId: number; agentId: number }) =>
      api<void>(`/devices/${deviceId}/agents/${agentId}/approve`, { method: 'POST', body: {} }),
    onSuccess: () => client.invalidateQueries({ queryKey: devicesKey }),
  });
}

/** Rejects a pending replacement Edge and revokes its credential. */
export function useRejectAgent() {
  const client = useQueryClient();
  return useMutation({
    mutationFn: ({ deviceId, agentId }: { deviceId: number; agentId: number }) =>
      api<void>(`/devices/${deviceId}/agents/${agentId}`, { method: 'DELETE' }),
    onSuccess: () => client.invalidateQueries({ queryKey: devicesKey }),
  });
}

export interface ContainerPort {
  protocol: string;
  host_ip?: string;
  /** 0 when the port is exposed but not published. */
  host_port: number;
  container_port: number;
}

export interface HostContainer {
  /** The topology node id. */
  id: number;
  sample?: ResourceSample;
  container_id: string;
  name: string;
  image: string;
  state: string;
  runtime: string;
  started_at: string | null;
  /** null when the runtime does not expose ports (CRI); empty when there are none. */
  ports: ContainerPort[] | null;
  pod: string;
  namespace: string;
}

/**
 * How container collection stands on one host: `collected` (items is the full list), `not_enabled`
 * (the owner left it off), `failed` (reason / detail say why), `unknown` (never reported).
 */
export interface HostContainers {
  state: 'collected' | 'not_enabled' | 'failed' | 'unknown';
  reason: string;
  detail: string;
  observed_at: string | null;
  stale: boolean;
  dropped: number;
  items: HostContainer[];
  total: number;
}

/** The containers the Edge of one device last reported, refreshed with discovery. */
export function useHostContainers(deviceId: number) {
  return useQuery({
    queryKey: ['devices', deviceId, 'containers'],
    queryFn: () => api<HostContainers>(`/topology/hosts/${deviceId}/containers`),
    refetchInterval: 30_000,
  });
}

interface EnrollmentToken {
  id: number;
  token: string;
  expires_at: string;
  uses: number;
}

/** Creates an enrollment token, one-time unless options ask for more uses. It is only ever returned by this call. */
export function useCreateEnrollmentToken() {
  const client = useQueryClient();
  return useMutation({ mutationFn: (options?: { uses: number; ttl_hours: number }) => api<EnrollmentToken>('/devices/enrollment-tokens', { method: 'POST', body: options ?? {} }), onSuccess: () => client.invalidateQueries({ queryKey: tokensKey }) });
}

/** An enrollment token still usable: not used up, not expired. The token itself is never listed. */
export interface PendingToken {
  id: number;
  created_by: string;
  created_at: string;
  uses: number;
  max_uses: number;
  expires_at: string;
}

const tokensKey = ['devices', 'enrollment-tokens'];

/** The enrollment tokens that can still be used (admin only). */
export function usePendingTokens(enabled: boolean) {
  return useQuery({ queryKey: tokensKey, queryFn: () => api<{ items: PendingToken[]; total: number }>('/devices/enrollment-tokens'), enabled });
}

/** Revokes a token: machines that have not enrolled with it yet can no longer do so. */
export function useRevokeEnrollmentToken() {
  const client = useQueryClient();
  return useMutation({
    mutationFn: (id: number) => api<void>(`/devices/enrollment-tokens/${id}`, { method: 'DELETE' }),
    onSuccess: () => client.invalidateQueries({ queryKey: tokensKey }),
  });
}

/** A topology node as the asset pages see it; `device_id` is set on a machine with an Edge. */
export interface AssetNode {
  display_name?: string;
  id: number;
  kind: NodeKind;
  name: string;
  subtype: string;
  status: NodeStatus;
  reason: Coded | null;
  stale: boolean;
  device_id?: number;
}

export interface AssetRelation {
  node: AssetNode;
  relation: string;
  direction: 'in' | 'out';
  stale: boolean;
  /** How the edge's first source knows it ("listen", "trace", ...); "" when it does not say. */
  via: string;
  last_seen_at: string | null;
}

/** `not_in_topology`: discovery has no node for this machine yet, so nothing can be said to run on it. */
type AssetState = 'ok' | 'not_in_topology';

interface HostWorkloads {
  state: AssetState;
  node: AssetNode | null;
  items: AssetRelation[] | null;
  now: string;
}

/** How an incident was tied to the asset: its labels name the asset, something on it, its host, a service that uses it, or (for a service) a machine it runs on or something it depends on (`via`). */
export type IncidentMatch = 'direct' | 'runs_on' | 'host' | 'dependent' | 'service_host' | 'dependency';

export interface RelatedIncident extends Incident {
  match: IncidentMatch;
  ambiguous?: boolean;
  via: AssetNode | null;
}

/** Open incidents first, then the ones recovered or closed within `window_days`; `truncated` when not every incident was compared. */
interface RelatedIncidents {
  state: AssetState;
  items: RelatedIncident[] | null;
  next_cursor?: string;
  truncated_reason?: 'page_limit' | 'candidate_limit';
  scanned: number;
  truncated: boolean;
  window_days: number;
}

export type Liveness = 'up' | 'down' | 'unknown';

export interface MiddlewareInstance extends AssetNode {
  /** The listening "ip:port" an Edge saw; "" for an instance known from traces only. */
  address: string;
  protocol: string;
  /** 0 when unknown. */
  port: number;
  process: string;
  host: AssetNode | null;
  dependents: AssetNode[] | null;
  liveness: Liveness;
  /** Why the liveness is what it is when it is not plain (host_unmanaged, edge_stale, ...); "" otherwise. */
  liveness_reason: string;
  sources: string[] | null;
  last_seen_at: string | null;
/** The client_deployment_environment the service graph series of an instance known from traces carry; "" when some do not, or otherwise. */
  environment: string;
  /** The server.address and port its calls carried, as reported; empty when none did. */
  peer_endpoints: PeerEndpoint[] | null;
  /** Instances known from traces that this Edge-found one stands for: every call to them named this host's address and port. */
  joined: (AssetNode & { environment: string; peer_endpoints: PeerEndpoint[] | null })[] | null;
  /** Which source each fact comes from, when `joined` is not empty. */
  origins?: Partial<Record<'host' | 'liveness' | 'dependents' | 'calls', string>>;
}

export interface PeerEndpoint {
  address: string;
  port: number;
}

/** "address:port", as the traces named it. */
export const endpointText = ({ address, port }: PeerEndpoint) => (port > 0 ? `${address.includes(':') ? `[${address}]` : address}:${port}` : address);

export interface MiddlewareSummary {
  liveness: Record<string, number>;
  subtypes: { subtype: string; count: number }[];
  stale: number;
}

interface MiddlewareList {
  items: MiddlewareInstance[] | null;
  total: number;
  middleware_total?: number;
  now: string;
  summary?: MiddlewareSummary;
}

// No placeholder from the previous key: these are read by id, and another asset's answer must never stand in for this one.
const assetPoll = { refetchInterval: 30_000, retry: 1 } as const;

export function useHostWorkloads(deviceId: number) {
  return useQuery({ queryKey: ['assets', 'host', deviceId, 'workloads'], queryFn: () => api<HostWorkloads>(`/assets/hosts/${deviceId}/workloads`), ...assetPoll });
}

/** Each asset and cursor owns its page. A previous page must never stand in for a new one. */
export function useRelatedIncidents(path: string, cursor = '') {
  const suffix = cursor ? `?cursor=${encodeURIComponent(cursor)}` : '';
  return useQuery({
    queryKey: ['assets', path, 'incidents', cursor],
    queryFn: () => api<RelatedIncidents>(`/assets/${path}/incidents${suffix}`),
    ...assetPoll,
  });
}

export function useHostChanges(deviceId: number) {
  return useQuery({ queryKey: ['assets', 'host', deviceId, 'changes'], queryFn: () => api<HomeChanges>(`/assets/hosts/${deviceId}/changes`), ...assetPoll });
}

export const middlewarePageSize = 50;

export function useMiddlewareList(q: string, page: number) {
  const client = useQueryClient();
  const params = new URLSearchParams({ page: String(page), page_size: String(middlewarePageSize) });
  if (q) params.set('q', q);
  return useQuery({
    queryKey: ['assets', 'middleware', 'list', q, page],
    queryFn: async () => {
      const list = await api<MiddlewareList>(`/assets/middleware?${params}`);
      recordMiddlewareSnapshot(client, { now: list.now, middleware_total: list.middleware_total ?? (q ? undefined : list.total) });
      return list;
    },
    ...assetPoll,
    placeholderData: keepPreviousData,
  });
}

export function useMiddlewareInstance(id: number) {
  const client = useQueryClient();
  return useQuery({
    queryKey: ['assets', 'middleware', id],
    queryFn: async () => {
      const detail = await api<{ instance: MiddlewareInstance; now: string; middleware_total?: number }>(`/assets/middleware/${id}`);
      recordMiddlewareSnapshot(client, detail);
      return detail;
    },
    ...assetPoll,
    // A missing instance stays missing; asking again only delays saying so.
    retry: (count, error) => !(error instanceof ApiError && error.status === 404) && count < 1,
  });
}

interface ServiceEntry extends AssetNode {
  namespace: string;
  environment: string;
}

/** The /services verdict's figures; a null figure is missing, never zero. */
export interface ServiceFigures {
  source: string;
  status: string;
  rps: number | null;
  error_rate: number | null;
  p99_seconds: number | null;
  instances: number | null;
}

export interface ServiceDetail extends ServiceEntry {
  /** Null when the metrics store has no row for it or could not be read. */
  figures: ServiceFigures | null;
  application: AssetNode | null;
  hosts: AssetRelation[] | null;
  workloads: AssetRelation[] | null;
  upstream: AssetRelation[] | null;
  downstream: AssetRelation[] | null;
  sources: string[] | null;
  last_seen_at: string | null;
}

/** Only request topology links for the identities on the visible page. */
export function serviceEntriesQuery(identities: string[]) {
  type Identity = Pick<ServiceEntry, 'id' | 'name' | 'namespace' | 'environment'>;
  const unique = [...new Set(identities)].sort();
  return {
    queryKey: ['assets', 'services', unique],
    queryFn: () => api<{ items: Identity[] | null; total: number }>(`/assets/services?${new URLSearchParams(unique.map(identity => ['identity', identity]))}&fields=identity`),
    enabled: unique.length > 0,
    staleTime: 30_000,
    retry: 1,
  };
}

export function useService(id: number) {
  return useQuery({
    queryKey: ['assets', 'service', id],
    queryFn: () => api<{ service: ServiceDetail; now: string }>(`/assets/services/${id}`),
    ...assetPoll,
    retry: (count, error) => !(error instanceof ApiError && error.status === 404) && count < 1,
  });
}

/** `no_managed_host`: none of the machines it runs on has an Edge, so no change can be tied to it. */
export function useServiceChanges(id: number) {
  return useQuery({ queryKey: ['assets', 'service', id, 'changes'], queryFn: () => api<HomeChanges & { state: 'ok' | 'no_managed_host' }>(`/assets/services/${id}/changes`), ...assetPoll });
}
