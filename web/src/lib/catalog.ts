import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { api, ApiError } from './api';

/**
 * The client of /api/v1/catalog: the site's product knowledge (host checks, alert rules, redaction…)
 * lives in YAML files, in three layers — built in, the server's catalog.d files, and what the
 * console wrote under catalog.d/<dir>/ui/ — with the console's on top. Every save, restore and
 * rollback is a version in the database. Module pages edit through forms; nobody types YAML.
 *
 * Usage (see `ui/catalog` for the parts):
 *
 *   const entry = useCatalogEntry<HostCheck>('host-checks', 'disk_usage');
 *   const save = useCatalogSave('host-checks');
 *   save.mutate({ key: 'disk_usage', value: { id: 'disk_usage', params: { used_pct: 90 } }, note, base_version: entry.data?.version ?? 0 });
 *   <Field error={issueAt(save.issues, 'params.used_pct')} …/>
 */

/** Where an entry's effective value comes from: built in, a file on the server, or the console. */
export type Layer = 'builtin' | 'file' | 'ui';

/** When a saved change takes effect. */
export type ApplyMode = 'hot' | 'next_dispatch' | 'next_walk' | 'restart';

export type VersionOp = 'create' | 'update' | 'delete' | 'restore' | 'rollback' | 'file_change' | 'import';
export type VersionSource = 'ui' | 'file' | 'upgrade';

/** A problem the server found in a candidate: `path` is `$.params.x` style, relative to the entry. */
export interface CatalogIssue {
  file: string;
  path: string;
  message: string;
}

/** One field-level change between two versions, as the server or `diffValues` reports it. */
export interface FieldChange {
  /** Dotted path inside the entry, e.g. `params.used_pct`, `roles[name=leader].port`; "" for the whole entry. */
  path: string;
  kind: 'added' | 'removed' | 'changed';
  /** Set for one element added to or removed from a list (the path is the list's); otherwise a field gained, lost or changed its value. */
  item?: boolean;
  before?: unknown;
  after?: unknown;
}

/**
 * How a field of a category merges over the layers below, from the server. Forms use it to lock
 * controls: a `fixed` field is read only, an `append` list cannot lose elements that come from
 * below (show those as locked chips), `replace` and `patch` are free to edit.
 */
export interface FieldRule {
  /** Dotted path, `*` for one segment: `params.*`, `roles[*].ports`. */
  path: string;
  merge: 'replace' | 'append' | 'patch' | 'fixed';
  /** One sentence for a tooltip on a locked control. */
  note: string;
}

export interface CatalogDomain {
  dir: string;
  name: string;
  editable: boolean;
  /** Whether the signed-in user may write this category (some need admin). */
  can_edit: boolean;
  fields: FieldRule[];
  apply_mode: ApplyMode;
  loaded_at: string | null;
  last_error: string;
  last_error_at: string | null;
  warnings: string[];
  entries: number;
  ui_entries: number;
}

export interface CatalogEntrySummary {
  key: string;
  source: Layer;
  layers: Layer[];
  version: number;
  updated_at: string | null;
  updated_by: string | null;
}

export interface CatalogEntry<T = Record<string, unknown>> {
  key: string;
  source: Layer;
  layers: {
    builtin: { file: string; yaml: string } | null;
    file: { file: string; index: number; yaml: string }[];
    ui: { file: string; yaml: string } | null;
  };
  /** The merged value in effect. */
  effective: T | null;
  effective_yaml: string;
  /** Only what the console wrote (a patch over the layers below). */
  ui_value: Partial<T> | null;
  /** What would be in effect without the console's layer: the target of "restore". */
  below_value: T | null;
  /** The entry's latest version number; send it back as `base_version`. 0 when it has none. */
  version: number;
  apply_mode: ApplyMode;
}

export interface CatalogVersion {
  id: number;
  version: number;
  op: VersionOp;
  source: VersionSource;
  layer: 'ui' | 'file';
  file: string;
  actor: string | null;
  note: string;
  created_at: string;
  rollback_of: number | null;
  changes: FieldChange[];
}

export interface SaveResult<T = Record<string, unknown>> {
  version: number;
  op: VersionOp;
  apply_mode: ApplyMode;
  /** Accepted, but worth telling (e.g. a threshold below the lowest level step). */
  warnings: CatalogIssue[];
  entry: CatalogEntry<T>;
}

const base = (dir: string) => `/catalog/${encodeURIComponent(dir)}`;
const entryPath = (dir: string, key: string) => `${base(dir)}/entries/${encodeURIComponent(key)}`;

export const catalogKeys = {
  domains: ['catalog'] as const,
  entries: (dir: string) => ['catalog', dir, 'entries'] as const,
  entry: (dir: string, key: string) => ['catalog', dir, 'entry', key] as const,
  versions: (dir: string, key: string) => ['catalog', dir, 'versions', key] as const,
};

export function useCatalogDomains() {
  return useQuery({ queryKey: catalogKeys.domains, queryFn: () => api<{ items: CatalogDomain[] }>('/catalog').then(r => r.items) });
}

/** The status of one category: how its changes apply, and the last reload error if any. */
export function useCatalogDomain(dir: string) {
  const domains = useCatalogDomains();
  return { ...domains, data: domains.data?.find(d => d.dir === dir) };
}

/** The rule for a field path, or undefined (free to edit). The most specific matching path wins. */
export function fieldRule(rules: FieldRule[] | undefined, path: string): FieldRule | undefined {
  // `*` stands for one segment, so `roles[*].ports` also covers `roles[name=leader].ports`.
  const escape = (s: string) => s.replace(/[.+?^${}()|[\]\\]/g, '\\$&');
  const matches = (pattern: string) => new RegExp(`^${pattern.split('*').map(escape).join('[^.]+?')}$`).test(path);
  return (rules ?? []).filter(r => matches(r.path)).sort((a, b) => b.path.length - a.path.length)[0];
}

/** The field rules of a category, for locking controls. */
export function useFieldRules(dir: string) {
  return useCatalogDomain(dir).data?.fields;
}

export function useCatalogEntries(dir: string) {
  return useQuery({ queryKey: catalogKeys.entries(dir), queryFn: () => api<{ items: CatalogEntrySummary[] }>(`${base(dir)}/entries`).then(r => r.items) });
}

/** One entry, with its layers. Pass `key: null` to wait (e.g. while nothing is selected). */
export function useCatalogEntry<T = Record<string, unknown>>(dir: string, key: string | null) {
  return useQuery({
    queryKey: catalogKeys.entry(dir, key ?? ''),
    queryFn: () => api<CatalogEntry<T>>(entryPath(dir, key!)),
    enabled: key != null,
  });
}

export function useCatalogVersions(dir: string, key: string | null) {
  return useQuery({
    queryKey: catalogKeys.versions(dir, key ?? ''),
    queryFn: () => api<{ items: CatalogVersion[] }>(`${entryPath(dir, key!)}/versions`).then(r => r.items),
    enabled: key != null,
  });
}

export function compareVersions(dir: string, key: string, from: number, to: number) {
  return api<{ changes: FieldChange[] }>(`${entryPath(dir, key)}/compare?from=${from}&to=${to}`).then(r => r.changes);
}

export function previewRollback(dir: string, key: string, versionId: number) {
  return api<{ changes: FieldChange[] }>(`${entryPath(dir, key)}/versions/${versionId}/preview-rollback`).then(r => r.changes);
}

/** Runs a module's "try it" against the candidate without saving it. */
export function tryCatalog<R>(dir: string, body: { key: string; value?: unknown; input: unknown }) {
  return api<{ result: R }>(`${base(dir)}/try`, { method: 'POST', body }).then(r => r.result);
}

export function validateCatalog(dir: string, body: { key: string; value: unknown }) {
  return api<{ ok: boolean; errors: CatalogIssue[]; warnings: CatalogIssue[]; changes: FieldChange[] }>(`${base(dir)}/validate`, { method: 'POST', body });
}

/** The problems a refused save carries (HTTP 422, `catalog.invalid`); empty for any other error. */
export function issuesOf(error: unknown): CatalogIssue[] {
  if (!(error instanceof ApiError) || error.code !== 'catalog.invalid') return [];
  const list = error.details?.errors;
  return Array.isArray(list) ? (list as CatalogIssue[]) : [];
}

/** `$.params.x`, `$[0].params.x` → `params.x`. */
export function issuePath(path: string): string {
  return path.replace(/^\$(\[\d+\])?\.?/, '');
}

/**
 * The message for a form field, given its dotted path: an issue at the field or inside it
 * (`params.used_pct` also takes `params.used_pct.value`). Undefined when the field is fine.
 */
export function issueAt(issues: CatalogIssue[] | undefined, path: string): string | undefined {
  const hit = issues?.find(i => {
    const p = issuePath(i.path);
    return p === path || p.startsWith(`${path}.`) || p.startsWith(`${path}[`);
  });
  return hit?.message;
}

/** Issues that no field of the form claimed: show them above the save button. */
export function unclaimedIssues(issues: CatalogIssue[], paths: string[]): CatalogIssue[] {
  return issues.filter(i => {
    const p = issuePath(i.path);
    return !paths.some(path => p === path || p.startsWith(`${path}.`) || p.startsWith(`${path}[`));
  });
}

function invalidate(client: ReturnType<typeof useQueryClient>, dir: string, key: string) {
  void client.invalidateQueries({ queryKey: catalogKeys.entry(dir, key) });
  void client.invalidateQueries({ queryKey: catalogKeys.versions(dir, key) });
  void client.invalidateQueries({ queryKey: catalogKeys.entries(dir) });
  void client.invalidateQueries({ queryKey: catalogKeys.domains });
}

type Mutation<V> = ReturnType<typeof useMutation<SaveResult, Error, V>> & { issues: CatalogIssue[] };

/** Saves the console's layer of an entry. `value` is the whole console layer (a patch over the layers below); a new key creates the entry. */
export function useCatalogSave(dir: string, onSaved?: (result: SaveResult) => void): Mutation<{ key: string; value: unknown; note?: string; base_version: number }> {
  const client = useQueryClient();
  const mutation = useMutation({
    mutationFn: ({ key, ...body }: { key: string; value: unknown; note?: string; base_version: number }) => api<SaveResult>(entryPath(dir, key), { method: 'PUT', body }),
    onSuccess: (result, { key }) => { invalidate(client, dir, key); onSaved?.(result); },
  });
  return Object.assign(mutation, { issues: issuesOf(mutation.error) });
}

/** Drops the console's layer: the entry goes back to the server file's setting, or the default. */
export function useCatalogRestore(dir: string, onDone?: (result: SaveResult) => void): Mutation<{ key: string; note?: string; base_version: number }> {
  const client = useQueryClient();
  const mutation = useMutation({
    mutationFn: ({ key, ...body }: { key: string; note?: string; base_version: number }) => api<SaveResult>(`${entryPath(dir, key)}/restore`, { method: 'POST', body }),
    onSuccess: (result, { key }) => { invalidate(client, dir, key); onDone?.(result); },
  });
  return Object.assign(mutation, { issues: issuesOf(mutation.error) });
}

/** Writes an old version back as a new one; history is never rewritten. */
export function useCatalogRollback(dir: string, onDone?: (result: SaveResult) => void): Mutation<{ key: string; version_id: number; note?: string; base_version: number }> {
  const client = useQueryClient();
  const mutation = useMutation({
    mutationFn: ({ key, ...body }: { key: string; version_id: number; note?: string; base_version: number }) => api<SaveResult>(`${entryPath(dir, key)}/rollback`, { method: 'POST', body }),
    onSuccess: (result, { key }) => { invalidate(client, dir, key); onDone?.(result); },
  });
  return Object.assign(mutation, { issues: issuesOf(mutation.error) });
}

/**
 * Saves or restores several entries in one go (e.g. switching ten checks off): one validation,
 * one reload, one version per entry; all or nothing.
 */
export function useCatalogBatch(dir: string, onDone?: (result: BatchResult) => void) {
  const client = useQueryClient();
  const mutation = useMutation({
    mutationFn: (body: { items: ({ key: string; value: unknown } | { key: string; restore: true })[]; note?: string; base_versions?: Record<string, number> }) =>
      api<BatchResult>(`${base(dir)}/batch`, { method: 'POST', body }),
    onSuccess: result => {
      void client.invalidateQueries({ queryKey: ['catalog', dir] });
      void client.invalidateQueries({ queryKey: catalogKeys.domains });
      onDone?.(result);
    },
  });
  return Object.assign(mutation, { issues: issuesOf(mutation.error) });
}

export interface BatchResult {
  items: { key: string; version: number; op: VersionOp }[];
  apply_mode: ApplyMode;
  warnings: CatalogIssue[];
}

/** Rereads the category's files on the server (after someone edited them by hand). */
export function useCatalogReload(dir: string) {
  const client = useQueryClient();
  return useMutation({
    mutationFn: () => api<{ file_changes: number; warnings: string[]; error: string }>(`${base(dir)}/reload`, { method: 'POST' }),
    onSuccess: () => void client.invalidateQueries({ queryKey: ['catalog'] }),
  });
}

const identities = ['name', 'id', 'family', 'role', 'port'];

function isObject(v: unknown): v is Record<string, unknown> {
  return v !== null && typeof v === 'object' && !Array.isArray(v);
}

function same(a: unknown, b: unknown): boolean {
  return JSON.stringify(a) === JSON.stringify(b);
}

function identityOf(list: unknown[]): string | null {
  if (list.length === 0 || !list.every(isObject)) return null;
  return identities.find(id => list.every(item => typeof (item as Record<string, unknown>)[id] === 'string' || typeof (item as Record<string, unknown>)[id] === 'number')) ?? null;
}

/**
 * The field-level changes from `before` to `after`, by the same rules as the server: maps by key down
 * to the leaves (a missing map counts as empty); lists of plain values as sets, one change per element
 * (`item`); lists of objects paired by name/id/family/role/port when they have one, an unpaired
 * element being one `item` change; any other list changed as a whole. For a form's "what will
 * change" preview before saving.
 */
export function diffValues(before: unknown, after: unknown, path = ''): FieldChange[] {
  const at = (key: string) => (path ? `${path}.${key}` : key);
  if (same(before, after)) return [];
  const none = (v: unknown) => v === undefined || v === null;
  if ((isObject(before) || none(before)) && (isObject(after) || none(after))) {
    if (none(before) && none(after)) return [];
    const [b, a] = [(before ?? {}) as Record<string, unknown>, (after ?? {}) as Record<string, unknown>];
    return [...new Set([...Object.keys(b), ...Object.keys(a)])].flatMap(k => diffValues(b[k], a[k], at(k)));
  }
  if ((Array.isArray(before) || none(before)) && (Array.isArray(after) || none(after))) {
    const [b, a] = [(before ?? []) as unknown[], (after ?? []) as unknown[]];
    const plain = [...b, ...a].every(v => !isObject(v) && !Array.isArray(v));
    if (plain) {
      return [
        ...a.filter(v => !b.some(x => same(x, v))).map(v => ({ path, kind: 'added' as const, item: true, after: v })),
        ...b.filter(v => !a.some(x => same(x, v))).map(v => ({ path, kind: 'removed' as const, item: true, before: v })),
      ];
    }
    const id = identityOf([...b, ...a]);
    if (id) {
      const byId = (list: unknown[]) => new Map(list.map(item => [String((item as Record<string, unknown>)[id]), item]));
      const [bm, am] = [byId(b), byId(a)];
      return [...new Set([...bm.keys(), ...am.keys()])].flatMap(v => {
        const [x, y] = [bm.get(v), am.get(v)];
        if (x === undefined) return [{ path, kind: 'added' as const, item: true, after: y }];
        if (y === undefined) return [{ path, kind: 'removed' as const, item: true, before: x }];
        return diffValues(x, y, `${path}[${id}=${v}]`);
      });
    }
    return [{ path, kind: 'changed', before: b, after: a }];
  }
  if (none(before)) return [{ path, kind: 'added', after }];
  if (none(after)) return [{ path, kind: 'removed', before }];
  return [{ path, kind: 'changed', before, after }];
}

/**
 * The console layer to write for a form's whole value: only the fields that differ from what is
 * below (`below_value`), plus the key field. Null when nothing differs: restore instead of saving,
 * so the console does not pin values the server file may change later.
 */
export function patchOver<T extends Record<string, unknown>>(below: Partial<T> | null | undefined, value: T, keyField: keyof T & string): Partial<T> | null {
  if (!below) return value;
  const out: Record<string, unknown> = {};
  for (const [k, v] of Object.entries(value)) {
    if (k === keyField || !same(below[k], v)) out[k] = v;
  }
  return Object.keys(out).some(k => k !== keyField) ? (out as Partial<T>) : null;
}
