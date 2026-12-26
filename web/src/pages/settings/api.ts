import { keepPreviousData, useMutation, useQuery, useQueryClient, type QueryKey } from '@tanstack/react-query';
import { api } from '../../lib/api';
import type { ComponentStatus, User } from '../../lib/session';

export type Role = User['role'];
export const roles: Role[] = ['viewer', 'operator', 'admin'];

interface List<T> {
  items: T[];
  total: number;
}

// ---- Users ---------------------------------------------------------------------------------

export interface UserRow extends User {
  disabled: boolean;
  created_at: string;
  /** Sessions of this user that have not expired. */
  sessions: number;
}

interface UserPatch {
  display_name?: string;
  role?: Role;
  disabled?: boolean;
}

const usersKey = ['users'];

export function useUsers() {
  return useQuery({ queryKey: usersKey, queryFn: () => api<List<UserRow>>('/users'), retry: false });
}

/**
 * Puts the row the server answered with into the cached list at once, so the table changes in place rather than reloading.
 * `related` are other queries the change shows in, refetched with the list.
 */
function useUsersMutation<Input, Output>(
  request: (input: Input) => Promise<Output>, apply?: (items: UserRow[], output: Output, input: Input) => UserRow[], related: QueryKey[] = [],
) {
  const client = useQueryClient();
  return useMutation({
    mutationFn: request,
    onSuccess: (output, input) => {
      if (apply) client.setQueryData<List<UserRow>>(usersKey, data => (data ? { items: apply(data.items, output, input), total: data.total } : data));
    },
    onSettled: () => Promise.all([usersKey, ...related].map(queryKey => client.invalidateQueries({ queryKey }))),
  });
}

const replace = (items: UserRow[], row: UserRow) => items.map(item => (item.id === row.id ? row : item));

export const useCreateUser = () =>
  useUsersMutation((input: { username: string; display_name: string; role: Role; password: string }) => api<UserRow>('/users', { method: 'POST', body: input }), (items, row) => [...items, row]);

/** Disabling an account removes its IM bindings; a new display name of one's own shows in the shell. */
export const useUpdateUser = () =>
  useUsersMutation(({ id, ...patch }: UserPatch & { id: number }) => api<UserRow>(`/users/${id}`, { method: 'PATCH', body: patch }), replace, [['imbot', 'bindings'], ['me']]);

/** Every session of the user ends; the next sign-in asks for a new password. */
export const useResetPassword = () =>
  useUsersMutation(
    ({ id, password }: { id: number; password: string }) => api<void>(`/users/${id}/password`, { method: 'POST', body: { password } }),
    (items, _, { id }) => items.map(item => (item.id === id ? { ...item, initial_password: false, must_change_password: true, sessions: 0 } : item)),
  );


// ---- Audit log -----------------------------------------------------------------------------

export interface AuditRow {
  id: number;
  at: string;
  actor: string;
  action: string;
  target: string;
  /** The address the request came from, host only. */
  source: string;
  detail: Record<string, unknown>;
}

export type AuditRange = '1h' | '24h' | '7d' | '30d' | 'all';
export const auditRanges: AuditRange[] = ['1h', '24h', '7d', '30d', 'all'];
const rangeMs: Record<Exclude<AuditRange, 'all'>, number> = { '1h': 3_600_000, '24h': 86_400_000, '7d': 7 * 86_400_000, '30d': 30 * 86_400_000 };

export const auditPageSize = 50;

interface AuditFilter {
  /** Prefixes. */
  actor: string;
  action: string;
  range: AuditRange;
  page: number;
}

export function useAuditLog(filter: AuditFilter) {
  return useQuery({
    queryKey: ['audit', filter],
    queryFn: () => {
      const query = new URLSearchParams({ limit: String(auditPageSize), offset: String((filter.page - 1) * auditPageSize) });
      if (filter.actor) query.set('actor', filter.actor);
      if (filter.action) query.set('action', filter.action);
      // The window is measured when the page is fetched, so a refetch moves with the clock.
      if (filter.range !== 'all') query.set('from', new Date(Date.now() - rangeMs[filter.range]).toISOString());
      return api<List<AuditRow>>(`/audit?${query}`);
    },
    placeholderData: keepPreviousData,
    retry: false,
  });
}

// ---- Data sources --------------------------------------------------------------------------

export type SourceKind = 'prometheus' | 'loki' | 'tempo' | 'alertmanager' | 'grafana' | 'elasticsearch' | 'opensearch';
export type LogStoreKind = 'elasticsearch' | 'opensearch';
export type AuthType = 'none' | 'basic' | 'bearer' | 'api_key';
export const authTypes: AuthType[] = ['none', 'basic', 'bearer'];
export const logStoreAuthTypes: AuthType[] = ['none', 'basic', 'bearer', 'api_key'];

export const isLogStoreKind = (kind: SourceKind): kind is LogStoreKind =>
  kind === 'elasticsearch' || kind === 'opensearch';

export interface LogFieldMapping {
  timestamp: string;
  service: string;
  level: string;
  trace_id: string;
  message: string;
  host: string;
  environment: string;
}

export const ecsDefaultFields: LogFieldMapping = {
  timestamp: '@timestamp',
  service: 'service.name',
  level: 'log.level',
  trace_id: 'trace.id',
  message: 'message',
  host: 'host.name',
  environment: 'service.environment',
};

// A blank environment mapping lets the server match either ECS or OTel.
// An explicit service.environment is a single-field override, even though it is the hint.
export const logFieldDefaults: LogFieldMapping = { ...ecsDefaultFields, environment: '' };

const logIndexPatternRe = /^[a-zA-Z0-9_][a-zA-Z0-9_.*:@-]{0,254}$/;

/** Mirrors backend config.ValidLogIndexPattern: rejects bare `*`, `_all`, path traversal, and invalid chars. */
export function isValidLogIndexPattern(raw: string): boolean {
  const pattern = raw.trim();
  if (!pattern || pattern === '_all' || pattern.includes('..')) return false;
  if (!logIndexPatternRe.test(pattern)) return false;
  return pattern.replace(/[*.]/g, '') !== '';
}

export interface Source {
  kind: SourceKind;
  /** Display name, also the component's name in /system/components. */
  name: string;
  url: string;
  /** Only Grafana: the address a browser can reach. */
  public_url: string;
  auth_type: AuthType;
  username: string;
  has_secret: boolean;
  /** The saved secret cannot be decrypted any more (the master key changed); it has to be entered again. */
  secret_unreadable: boolean;
  /** `default` comes from the deployment's environment; `saved` was set here. */
  origin: 'default' | 'saved';
  updated_at: string | null;
  updated_by: string;
  /** Set when Prometheus, Loki or Tempo is reached through Grafana's proxy instead of its own address. */
  grafana_uid: string;
  grafana_name: string;
  /** Only Elasticsearch / OpenSearch log sources. */
  engine?: string;
  environment?: string;
  indices?: string[];
  fields?: Partial<LogFieldMapping>;
  /** Set by a save that replaced Grafana: the sources picked from the old one's catalog, now unbound. */
  unbound?: UnboundSource[];
}

/** A source chosen from Grafana's catalog that replacing Grafana drops, and the address it falls back to. */
export interface UnboundSource {
  kind: SourceKind;
  name: string;
  grafana_name: string;
  /** Empty when the configuration file names no address. */
  fallback_url: string;
  /** Names this binding as previewed; the save sends them back, in preview order, to confirm. */
  confirm_token: string;
}

export interface Draft {
  url: string;
  public_url: string;
  auth_type: AuthType;
  username: string;
  /** Empty keeps the saved secret (when the auth type is unchanged). */
  secret: string;
  /** A Grafana data source to go through; address and sign-in are then Grafana's. */
  grafana_uid: string;
  /** Only Elasticsearch / OpenSearch log sources. */
  engine?: string;
  environment?: string;
  indices?: string[];
  fields?: LogFieldMapping;
}

export interface TestSourceResult extends Omit<ComponentStatus, 'status'> {
  status: ComponentStatus['status'] | 'forbidden' | 'unreachable';
  engine?: string;
  detected_engine?: string;
  version?: string;
  cluster_name?: string;
  environment?: string;
  indices_checked?: string[];
  indices_accessible?: string[];
  indices_errors?: Record<string, string>;
}

export type InspectStatus = 'ok' | 'empty' | 'forbidden' | 'unreachable';
export type FieldConfidence = 'high' | 'medium' | 'low';

export interface InspectSourceResult {
  kind: SourceKind | string;
  status: InspectStatus | string;
  version?: string;
  summary: string;
  fields?: Partial<LogFieldMapping> | null;
  confidence?: Record<string, FieldConfidence | string>;
  sampled_count?: number;
  detected_services?: string[];
  detected_labels?: string[];
  detected_metrics?: string[];
  detected_receivers?: string[];
  capabilities?: Record<string, boolean>;
  recommendations?: string[];
  preview_rows?: Record<string, unknown>[];
}

/** Merges inferred ES/OpenSearch log fields over current/ECS defaults without blanking undetected keys. */
export function mergeInferredFields(
  current: LogFieldMapping | undefined,
  inferred: Partial<LogFieldMapping> | null | undefined,
): LogFieldMapping {
  const base = current ?? logFieldDefaults;
  if (!inferred) return { ...base };
  const pick = (key: keyof LogFieldMapping) => {
    const val = inferred[key]?.trim();
    return val ? val : base[key];
  };
  return {
    timestamp: pick('timestamp'),
    service: pick('service'),
    level: pick('level'),
    trace_id: pick('trace_id'),
    message: pick('message'),
    host: pick('host'),
    environment: pick('environment'),
  };
}

/** Only these can be reached through Grafana. */
export const viaGrafanaKinds: SourceKind[] = ['prometheus', 'loki', 'tempo'];

/** A data source in the configured Grafana that Picus can query. */
interface CatalogEntry {
  uid: string;
  name: string;
  type: string;
  kind: SourceKind;
}

export function useGrafanaCatalog(enabled: boolean) {
  return useQuery({ queryKey: ['datasources', 'grafana-catalog'], queryFn: () => api<List<CatalogEntry>>('/datasources/grafana/catalog'), enabled, retry: false, staleTime: 30_000 });
}

const sourcesKey = ['datasources'];

export function useSources() {
  return useQuery({ queryKey: sourcesKey, queryFn: () => api<List<Source>>('/datasources'), retry: false });
}

/** Saving or resetting changes where every module reads from: the list, the live status and the telemetry config follow. */
function useSourceMutation<Input>(request: (input: Input) => Promise<Source>) {
  const client = useQueryClient();
  return useMutation({
    mutationFn: request,
    onSuccess: saved => client.setQueryData<List<Source>>(sourcesKey, data => (data ? { ...data, items: data.items.map(item => (item.kind === saved.kind ? saved : item)) } : data)),
    onSettled: () => Promise.all([
      client.invalidateQueries({ queryKey: sourcesKey }),
      client.invalidateQueries({ queryKey: ['system-components'] }),
      client.invalidateQueries({ queryKey: ['telemetry', 'config'] }),
    ]),
  });
}

/**
 * Where a source is saved. `dryRun` asks which Grafana bindings the save would drop, without saving;
 * `confirmed` names the set the person agreed to drop, and the server refuses the save if it changed.
 */
export function sourcePath(kind: SourceKind, options: { dryRun?: boolean; confirmed?: readonly string[] } = {}): string {
  const query = new URLSearchParams();
  if (options.dryRun) query.set('dry_run', '1');
  if (options.confirmed) query.set('confirm_unbind', options.confirmed.join(','));
  const text = query.toString();
  return `/datasources/${kind}${text ? `?${text}` : ''}`;
}

export const useSaveSource = () => useSourceMutation(({ kind, confirmed, ...draft }: Draft & { kind: SourceKind; confirmed?: string[] }) =>
  api<Source>(sourcePath(kind, { confirmed }), { method: 'PUT', body: draft }));

export const usePreviewSource = () => useMutation({
  mutationFn: ({ kind, ...draft }: Draft & { kind: SourceKind }) =>
    api<List<UnboundSource>>(sourcePath(kind, { dryRun: true }), { method: 'PUT', body: draft }),
});

/** Resetting Grafana drops the sources picked from its catalog too, so it takes the same preview and confirmation as a save. */
export const resetSource = ({ kind, confirmed }: { kind: SourceKind; confirmed?: string[] }) =>
  api<Source>(sourcePath(kind, { confirmed }), { method: 'DELETE' });
export const previewReset = (kind: SourceKind) => api<List<UnboundSource>>(sourcePath(kind, { dryRun: true }), { method: 'DELETE' });

export const useResetSource = () => useSourceMutation(resetSource);
export const usePreviewReset = () => useMutation({ mutationFn: previewReset });

/** Tries a draft without saving it. */
export const useTestSource = () =>
  useMutation({ mutationFn: ({ kind, ...draft }: Draft & { kind: SourceKind }) => api<TestSourceResult>(`/datasources/${kind}/test`, { method: 'POST', body: draft }) });

/** Strictly read-only inspection across all external datasources (and ES/OpenSearch ECS field inference). */
export const useInspectSource = () =>
  useMutation({
    mutationFn: ({ kind, ...draft }: Draft & { kind: SourceKind }) =>
      api<InspectSourceResult>(`/datasources/${kind}/inspect`, { method: 'POST', body: draft }),
  });

// ---- Metric capabilities -------------------------------------------------------------------

export type MetricObject = 'host' | 'container' | 'pod' | 'process';

export interface SeriesCaps {
  name: string;
  /** The catalog's own wording, shown when there is no meaning_key or no text for it. */
  meaning: string;
  /** Built-in series only: the canonical name, worded at telemetry:meaning.<key>. */
  meaning_key?: string;
  present: boolean;
}

export interface ObjectCaps {
  object: MetricObject;
  status: 'available' | 'absent' | 'failed';
  schema?: string;
  series: SeriesCaps[];
  /** Why it could not be told, as a telemetry error code ("telemetry.query_timeout") with its values. */
  reason_code?: string;
  reason_params?: Record<string, unknown> | null;
}

export interface HostBinding {
  device_id: number;
  device: string;
  /** bound: found in the metrics; unmatched: looked everywhere, not there; ambiguous: several hosts fit; unknown: the lookup did not finish. */
  state: 'bound' | 'unmatched' | 'ambiguous' | 'unknown';
  /** What a bound device was found by: its hostname, or one of its addresses. */
  matched_by?: 'hostname' | 'ip';
}

/** What the metrics source holds for each kind of object, as last probed. */
export interface Capabilities {
  probed_at: string;
  source: string;
  error?: string;
  error_code?: string;
  error_params?: Record<string, unknown> | null;
  /** The device list could not be read, as a telemetry error code. */
  devices_error_code?: string;
  objects: ObjectCaps[];
  hosts: HostBinding[];
}

const capabilitiesKey = ['telemetry', 'capabilities'];

/** `changedAt` is the last data source save: the server probes again after it, so until a newer probe arrives the panel asks every two seconds. */
export function useCapabilities(changedAt?: string) {
  return useQuery({
    queryKey: capabilitiesKey,
    queryFn: () => api<Capabilities>('/telemetry/capabilities'),
    retry: false,
    refetchInterval: query => (changedAt && query.state.data && Date.parse(query.state.data.probed_at) < Date.parse(changedAt) ? 2000 : false),
  });
}

export function useRefreshCapabilities() {
  const client = useQueryClient();
  return useMutation({
    mutationFn: () => api<Capabilities>('/telemetry/capabilities/refresh', { method: 'POST' }),
    // A poll still in flight must not put the older answer back.
    onSuccess: async caps => {
      await client.cancelQueries({ queryKey: capabilitiesKey });
      client.setQueryData(capabilitiesKey, caps);
      // The chart templates follow the probe.
      void client.invalidateQueries({ queryKey: ['telemetry', 'metrics', 'panels'] });
    },
  });
}

/** The draft that tests a saved source exactly as it is. */
export const savedDraft = (source: Source): Draft => {
  const base: Draft = {
    url: source.url,
    public_url: source.public_url,
    auth_type: source.auth_type,
    username: source.username,
    secret: '',
    grafana_uid: source.grafana_uid,
  };
  if (isLogStoreKind(source.kind)) {
    base.engine = source.engine || source.kind;
    base.environment = source.environment ?? '';
    base.indices = source.indices ? [...source.indices] : [];
    base.fields = { ...logFieldDefaults, ...source.fields };
  }
  return base;
};
