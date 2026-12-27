import { useQueries, type UseQueryResult } from '@tanstack/react-query';
import { api } from '../../../lib/api';
import { catalogKeys, tryCatalog, useCatalogEntries, type CatalogEntry } from '../../../lib/catalog';
import type { Coverage, MetricObject, PanelUnit } from '../metricsApi';

/** The catalog category of the metric dialects: how each exporter names its metrics, labels and panel queries. */
export const dialectDir = 'metric-dialects';

export interface DialectSeries {
  /** The canonical name, without the site's prefix. */
  name: string;
  meaning: string;
}

export interface LabelRole {
  from?: string;
  candidates?: string[];
  default?: string;
  unless?: string[];
  matchers?: Record<string, string>;
}

export interface Capability {
  id: string;
  /** Empty for a panel; `rca` for a root-cause host resource query. */
  use?: string;
  title?: string;
  unit?: PanelUnit | string;
  legend?: string;
  requires?: string[];
  group_by?: string[];
  group_by_if_present?: string[];
  group_by_if_role?: string[];
  query: string;
}

export interface Dialect {
  dialect: string;
  display: string;
  object: MetricObject;
  priority?: number;
  metric_prefix?: string;
  series: DialectSeries[];
  labels?: Record<string, LabelRole>;
  vars?: Record<string, string>;
  capabilities?: Capability[];
}

export const objectOrder: MetricObject[] = ['host', 'container', 'pod', 'process'];

/** Every dialect with its layers; the entries share their cache with `useCatalogEntry`, so a save refreshes the list too. */
export function useDialects() {
  const entries = useCatalogEntries(dialectDir);
  const details = useQueries({
    queries: (entries.data ?? []).map(entry => ({
      queryKey: catalogKeys.entry(dialectDir, entry.key),
      queryFn: () => api<CatalogEntry<Dialect>>(`/catalog/${dialectDir}/entries/${encodeURIComponent(entry.key)}`),
    })),
  });
  const items = details.map(d => d.data).filter((d): d is CatalogEntry<Dialect> => !!d?.effective);
  const pending = entries.isPending || details.some(d => d.isPending);
  const refreshing = entries.fetchStatus !== 'idle' || details.some(d => d.fetchStatus !== 'idle');
  const error = entries.error ?? details.find(d => d.error)?.error ?? null;
  const refetch = () => {
    if (entries.error) void entries.refetch();
    for (const detail of details) if (detail.error) void detail.refetch();
  };
  return { items, pending, refreshing, error, refetch };
}

/** Whether the current source has a dialect's metrics, as last probed. */
export type Detection = 'detected' | 'absent' | 'failed' | 'unknown';

/** What the last probe says about one dialect: found or not, its series and the labels it resolved. */
export function detection(coverage: Coverage | undefined, dialect: Pick<Dialect, 'dialect' | 'object'>): { state: Detection; present: Set<string>; labels: Record<string, string> } {
  const obj = coverage?.objects.find(o => o.object === dialect.object);
  const own = (obj?.series ?? []).filter(s => s.schema === dialect.dialect);
  const present = new Set(own.filter(s => s.present).map(s => s.name));
  const inUse = (obj?.schema ?? '').split('+').includes(dialect.dialect);
  const labels = obj?.labels_by_schema?.[dialect.dialect] ?? (inUse ? obj?.labels ?? {} : {});
  let state: Detection = 'unknown';
  if (obj?.status === 'failed' || (!obj && (coverage?.error || coverage?.error_code))) state = 'failed';
  else if (present.size > 0) state = 'detected';
  else if (obj) state = 'absent';
  return { state, present, labels };
}

/** Direct links can target the full catalog. Only the ordered navigation rows can be picked automatically. */
export function dialectNavigation(
  { items, pending, refreshing, error }: Omit<ReturnType<typeof useDialects>, 'refetch'>,
  coverage: Pick<UseQueryResult<Coverage>, 'data' | 'status' | 'fetchStatus' | 'isStale'>,
  selected: string,
) {
  const current = items.find(entry => entry.key === selected);
  const groups = objectOrder.map(object => ({
    object,
    rows: items.flatMap(entry => {
      const dialect = entry.effective;
      return dialect?.object === object ? [{ entry, dialect, state: detection(coverage.data, dialect).state }] : [];
    }).sort((a, b) => (a.dialect.priority ?? 0) - (b.dialect.priority ?? 0) || a.entry.key.localeCompare(b.entry.key)),
  })).filter(group => group.rows.length > 0);

  // Cached rows are useful for browsing while requests settle. Only a successful,
  // current probe can choose a URL. Fall back to the first row on confirmed absence.
  const rows = groups.flatMap(group => group.rows);
  const ready = !selected && !pending && !refreshing && !error && coverage.status === 'success'
    && coverage.fetchStatus === 'idle' && !coverage.isStale && !coverage.data?.error && !coverage.data?.error_code;
  const candidate = rows.find(row => row.state === 'detected') ?? (rows.every(row => row.state === 'absent') ? rows[0] : undefined);
  const defaultKey = ready ? candidate?.entry.key : undefined;
  return { groups, current, defaultKey };
}

/** A metric's name as the source has it: the dialect's site prefix in front of the canonical name. */
export const actualName = (prefix: string | undefined, name: string) => `${prefix ?? ''}${name}`;

export interface TryProblem {
  code: string;
  message: string;
}

export interface DialectTryResult {
  source: string;
  dialect: string;
  object: MetricObject;
  status: 'available' | 'absent' | 'failed';
  detected: boolean;
  labels: Record<string, string>;
  series: { name: string; schema: string; present: boolean }[];
  query?: {
    capability: string;
    template: string;
    rendered: string;
    executed: string;
    placeholders: { token: string; value: string }[];
    series: { labels: Record<string, string>; value: number | null }[];
    total: number;
    warnings: string[];
    error?: TryProblem;
  };
  error?: TryProblem;
}

/** Probes the candidate (the form as it is, unsaved) against the current source and, with a capability, runs its query once. */
export const tryDialect = (key: string, value: unknown, capability: string) =>
  tryCatalog<DialectTryResult>(dialectDir, { key, value, input: { dialect: key, capability } });
