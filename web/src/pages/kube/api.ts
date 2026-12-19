import { keepPreviousData, useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { api, ApiError } from '../../lib/api';

/* The shapes of server/internal/kube/views.go. Go writes an empty slice or map as null, so every list may be null. */

/** Why something failed or is not available: a code the console words, and its parameters. */
export interface Reason {
  code: string;
  params?: Record<string, unknown>;
}

export type ClusterMode = 'direct' | 'edge';

export interface Cluster {
  id: number;
  name: string;
  mode: ClusterMode;
  /** direct: the saved address; edge: what the Edge reports, "" when unknown. */
  api_url: string;
  device_id?: number;
  /** "" when the device is gone. */
  device_name?: string;
  auth_type: 'kubeconfig' | 'token' | '';
  has_secret: boolean;
  has_ca: boolean;
  tls_verify: boolean;
  /** The last connection test: "" before the first one, "ok", or a Reason code. */
  status: string;
  status_params?: Record<string, unknown>;
  version: string;
  checked_at: string | null;
  updated_at: string;
  updated_by: string;
}

/** The settings form. An update that brings neither kubeconfig nor token keeps the saved credentials. */
export interface Draft {
  name: string;
  mode: ClusterMode;
  kubeconfig: string;
  context: string;
  api_url: string;
  token: string;
  ca: string;
  device_id: number;
}

export interface TestResult {
  ok: boolean;
  reason?: Reason;
  version?: string;
  latency_ms: number;
}

export interface Page<T> {
  items: T[] | null;
  /** Workloads only: the kinds that could not be listed, by kind, with why. The others are listed as usual. */
  missing?: Record<string, Reason> | null;
  total: number;
  /** The cluster holds more objects than the platform reads at once: the list and its total are a lower bound. */
  truncated: boolean;
  fetched_at: string;
}

interface Namespace {
  name: string;
  phase: string;
  created_at: string;
}

export interface Condition {
  type: string;
  status: 'True' | 'False' | 'Unknown' | string;
  reason?: string;
  message?: string;
  since?: string;
}

type NodeStatus = 'ready' | 'not_ready' | 'unknown';

interface KubeNode {
  name: string;
  status: NodeStatus;
  unschedulable: boolean;
  roles: string[] | null;
  version: string;
  internal_ip: string;
  hostname: string;
  ips: string[] | null;
  os_image: string;
  kernel: string;
  runtime: string;
  arch: string;
  cpu: string;
  memory_bytes: number;
  pod_capacity: number;
  /** null when the pods could not be listed. */
  pod_count: number | null;
  pressures: string[] | null;
  created_at: string;
}

interface Taint {
  key: string;
  value?: string;
  effect: string;
}

interface NodeDetail extends KubeNode {
  conditions: Condition[] | null;
  taints: Taint[] | null;
  labels: Record<string, string> | null;
  pods: Pod[] | null;
  events: KubeEvent[] | null;
}

export const workloadKinds = ['Deployment', 'StatefulSet', 'DaemonSet', 'Job', 'CronJob'] as const;
export type WorkloadKind = (typeof workloadKinds)[number];

export interface Workload {
  kind: WorkloadKind;
  namespace: string;
  name: string;
  /** healthy / idle / down / degraded; Job: complete / failed / running / suspended / pending; CronJob: suspended / running / scheduled. */
  status: string;
  desired: number;
  ready: number;
  updated: number;
  available: number;
  images: string[] | null;
  /** null when the pods could not be listed. */
  restarts: number | null;
  succeeded?: number;
  failed?: number;
  active?: number;
  started_at?: string;
  finished_at?: string;
  schedule?: string;
  last_schedule?: string;
  created_at: string;
}

interface WorkloadDetail extends Workload {
  selector: Record<string, string> | null;
  labels: Record<string, string> | null;
  strategy?: string;
  conditions: Condition[] | null;
  pods: Pod[] | null;
  events: KubeEvent[] | null;
}

export interface OwnerRef {
  kind: string;
  name: string;
}

export interface Termination {
  reason: string;
  exit_code: number;
  signal?: number;
  message?: string;
  finished_at?: string;
}

export interface Container {
  name: string;
  image: string;
  init?: boolean;
  ready: boolean;
  restarts: number;
  state: 'running' | 'waiting' | 'terminated' | '';
  reason?: string;
  message?: string;
  exit_code?: number;
  started_at?: string;
  last_termination?: Termination;
}

export type PodHealth = 'ok' | 'done' | 'warn' | 'error';

export interface Pod {
  namespace: string;
  name: string;
  phase: string;
  /** The word kubectl would print: Running, CrashLoopBackOff, Init:1/2, ... */
  status: string;
  health: PodHealth;
  ready: number;
  total: number;
  restarts: number;
  node: string;
  pod_ip: string;
  host_ip: string;
  owner: OwnerRef | null;
  containers: Container[] | null;
  qos: string;
  created_at: string;
  started_at: string | null;
}

export interface PodDetail extends Pod {
  labels: Record<string, string> | null;
  conditions: Condition[] | null;
  events: KubeEvent[] | null;
}

export interface ServicePort {
  name?: string;
  port: number;
  target_port: string;
  node_port?: number;
  protocol: string;
}

interface Service {
  namespace: string;
  name: string;
  type: string;
  cluster_ip: string;
  external_ips: string[] | null;
  ports: ServicePort[] | null;
  selector: Record<string, string> | null;
  /** null for a service without a selector or when the pods could not be listed. */
  pods_ready: number | null;
  pods_total: number | null;
  created_at: string;
}

interface IngressRule {
  host: string;
  path: string;
  path_type?: string;
  service: string;
  port: string;
}

interface Ingress {
  namespace: string;
  name: string;
  class: string;
  hosts: string[] | null;
  rules: IngressRule[] | null;
  tls_hosts: string[] | null;
  addresses: string[] | null;
  created_at: string;
}

export interface KubeEvent {
  namespace: string;
  type: 'Normal' | 'Warning' | string;
  reason: string;
  message: string;
  object: { kind: string; name: string };
  count: number;
  source: string;
  first_seen: string | null;
  last_seen: string | null;
}

export interface Tally {
  total: number;
  healthy: number;
}

export interface PodTally {
  total: number;
  running: number;
  pending: number;
  failed: number;
  succeeded: number;
  unhealthy: number;
}

/** A section that could not be read is null and named in `missing`, so a partial answer shows as partial. */
export interface Overview {
  version: string;
  nodes: Tally | null;
  namespaces: number | null;
  pods: PodTally | null;
  /** By kind; a kind that could not be listed is absent. */
  workloads: Partial<Record<WorkloadKind, Tally | null>> | null;
  cpu_cores: number | null;
  memory_bytes: number | null;
  unhealthy: Workload[] | null;
  restarting: Pod[] | null;
  warnings: KubeEvent[] | null;
  warning_count: number | null;
  missing?: Record<string, Reason> | null;
  /** Resources whose list was cut at the read limit: their counts are lower bounds, their lists partial. */
  truncated?: string[] | null;
  fetched_at: string;
}

interface Logs {
  container: string;
  text: string;
  lines: number;
  truncated: boolean;
}

/** The fields of a device this page reads; `kube_api` is the address the Edge was started with (--kube-api), "" or absent when none. */
interface EdgeDevice {
  id: number;
  name: string;
  status: 'online' | 'offline';
  facts: { hostname?: string; kube_api?: string } | null;
}

/* Requests */

const viewRefresh = 15_000;
export const pageSize = 50;

/**
 * A failure worth one more try: not a refusal (4xx), and not a cluster the server already found
 * unreadable (kube.unavailable: unreachable, no permission, bad certificate), which will not change by asking again.
 */
function retryOnce(count: number, error: Error) {
  return count < 1 && !(error instanceof ApiError && ((error.status >= 400 && error.status < 500) || error.code === 'kube.unavailable'));
}

const base = (cluster: number) => `/kube/clusters/${cluster}`;
const query = (params: Record<string, string | number | boolean | undefined>) => {
  const search = new URLSearchParams();
  for (const [key, value] of Object.entries(params)) if (value !== undefined && value !== '' && value !== false) search.set(key, String(value));
  const text = search.toString();
  return text ? `?${text}` : '';
};
const seg = encodeURIComponent;

export const kubeKey = (cluster: number) => ['kube', cluster];
const clustersKey = ['kube', 'clusters'];

export function useClusters() {
  return useQuery({ queryKey: clustersKey, queryFn: () => api<{ items: Cluster[] | null; total: number }>('/kube/clusters'), refetchInterval: viewRefresh });
}

/** The view queries of a cluster: refreshed every 15 seconds, keeping the previous answer only for the same cluster. */
function useView<T>(cluster: number, key: unknown[], path: string, enabled = true, refetchInterval = viewRefresh) {
  return useQuery({
    queryKey: [...kubeKey(cluster), ...key],
    queryFn: () => api<T>(`${base(cluster)}${path}`),
    enabled: enabled && cluster > 0,
    refetchInterval,
    placeholderData: (data, previous) => {
      const prevKey = previous?.queryKey;
      return prevKey && prevKey[0] === 'kube' && prevKey[1] === cluster ? data : undefined;
    },
    retry: retryOnce,
  });
}

interface ListParams {
  namespace?: string;
  q?: string;
  page?: number;
  [key: string]: string | number | boolean | undefined;
}

function listQuery({ page = 1, ...rest }: ListParams) {
  return query({ ...rest, limit: pageSize, offset: (page - 1) * pageSize });
}

export const useOverview = (cluster: number) => useView<Overview>(cluster, ['overview'], '/overview');
export const useNamespaces = (cluster: number) => useView<Page<Namespace>>(cluster, ['namespaces'], `/namespaces${query({ limit: 500 })}`, true, 60_000);
export const useNodes = (cluster: number, params: ListParams) => useView<Page<KubeNode>>(cluster, ['nodes', params], `/nodes${listQuery(params)}`);
export const useWorkloads = (cluster: number, params: ListParams) => useView<Page<Workload>>(cluster, ['workloads', params], `/workloads${listQuery(params)}`);
export const usePods = (cluster: number, params: ListParams) => useView<Page<Pod>>(cluster, ['pods', params], `/pods${listQuery(params)}`);
export const useServices = (cluster: number, params: ListParams) => useView<Page<Service>>(cluster, ['services', params], `/services${listQuery(params)}`);
export const useIngresses = (cluster: number, params: ListParams) => useView<Page<Ingress>>(cluster, ['ingresses', params], `/ingresses${listQuery(params)}`);
export interface EventBucket {
  time: string;
  normal: number;
  warning: number;
}

export interface EventReasonCount {
  reason: string;
  count: number;
}

export interface EventSummary {
  buckets: EventBucket[];
  reasons: EventReasonCount[];
}

export interface EventPage extends Page<KubeEvent> {
  summary?: EventSummary;
}

export const useEvents = (cluster: number, params: ListParams) => useView<EventPage>(cluster, ['events', params], `/events${listQuery(params)}`);

export const useNode = (cluster: number, name: string | null) =>
  useView<NodeDetail>(cluster, ['node', name], `/nodes/${seg(name ?? '')}`, !!name);
export const useWorkload = (cluster: number, ref: { kind: string; namespace: string; name: string } | null) =>
  useView<WorkloadDetail>(cluster, ['workload', ref], ref ? `/workloads/${seg(ref.kind)}/${seg(ref.namespace)}/${seg(ref.name)}` : '', !!ref);
export const usePod = (cluster: number, ref: { namespace: string; name: string } | null) =>
  useView<PodDetail>(cluster, ['pod', ref], ref ? `/pods/${seg(ref.namespace)}/${seg(ref.name)}` : '', !!ref);

/** A service or an ingress by name: there is no detail route, so the one with exactly that name is taken from its namespace's list. */
export function useServiceByName(cluster: number, ref: { namespace: string; name: string } | null) {
  const list = useView<Page<Service>>(cluster, ['services', 'one', ref], `/services${query({ namespace: ref?.namespace, q: ref?.name, limit: 500 })}`, !!ref);
  return { ...list, item: list.data?.items?.find(item => item.namespace === ref?.namespace && item.name === ref?.name) };
}
export function useIngressByName(cluster: number, ref: { namespace: string; name: string } | null) {
  const list = useView<Page<Ingress>>(cluster, ['ingresses', 'one', ref], `/ingresses${query({ namespace: ref?.namespace, q: ref?.name, limit: 500 })}`, !!ref);
  return { ...list, item: list.data?.items?.find(item => item.namespace === ref?.namespace && item.name === ref?.name) };
}

/** A container's log tail; read when asked for, never followed. */
export function useLogs(cluster: number, ref: { namespace: string; name: string }, params: { container: string; tail: number; previous: boolean }, enabled: boolean) {
  return useQuery({
    queryKey: [...kubeKey(cluster), 'logs', ref, params],
    queryFn: () => api<Logs>(`${base(cluster)}/pods/${seg(ref.namespace)}/${seg(ref.name)}/logs${query(params)}`),
    enabled: enabled && cluster > 0 && params.container !== '',
    placeholderData: keepPreviousData,
    retry: retryOnce,
    staleTime: Infinity,
  });
}

/* Settings */

export function useRbacManifest(enabled: boolean) {
  return useQuery({ queryKey: ['kube', 'rbac'], queryFn: () => api<{ manifest: string }>('/kube/rbac'), enabled, staleTime: Infinity });
}

export function useEdgeDevices(enabled: boolean) {
  return useQuery({ queryKey: ['devices'], queryFn: () => api<{ items: EdgeDevice[] | null; total: number }>('/devices'), enabled, refetchInterval: 10_000 });
}

export function useSaveCluster() {
  const client = useQueryClient();
  return useMutation({
    mutationFn: ({ id, draft }: { id?: number; draft: Draft }) =>
      id ? api<Cluster>(`/kube/clusters/${id}`, { method: 'PUT', body: draft }) : api<Cluster>('/kube/clusters', { method: 'POST', body: draft }),
    onSuccess: (cluster, { id }) => {
      void client.invalidateQueries({ queryKey: clustersKey });
      if (id) void client.invalidateQueries({ queryKey: kubeKey(cluster.id) });
    },
  });
}

export function useDeleteCluster() {
  const client = useQueryClient();
  return useMutation({
    mutationFn: (id: number) => api<void>(`/kube/clusters/${id}`, { method: 'DELETE' }),
    onSuccess: (_, id) => {
      void client.invalidateQueries({ queryKey: clustersKey });
      client.removeQueries({ queryKey: kubeKey(id) });
    },
  });
}

/** Tests a form before it is saved; `id` lets the saved credentials stand in for empty fields. */
export function useTestDraft() {
  return useMutation({ mutationFn: (body: Draft & { id?: number }) => api<TestResult>('/kube/clusters/test', { method: 'POST', body }) });
}

/** Tests a saved cluster; the outcome is recorded on it. */
export function useTestCluster() {
  const client = useQueryClient();
  return useMutation({
    mutationFn: (id: number) => api<TestResult>(`/kube/clusters/${id}/test`, { method: 'POST', body: {} }),
    onSettled: () => client.invalidateQueries({ queryKey: clustersKey }),
  });
}
