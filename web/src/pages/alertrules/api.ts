import type { TFunction } from 'i18next';
import { keepPreviousData, useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { api } from '../../lib/api';
import { catalogKeys, patchOver, type CatalogEntry, type Layer } from '../../lib/catalog';
import type { IncidentTitle } from '../incidents/api';

export type RuleSource = 'builtin' | 'custom' | 'anomaly' | 'external';
export type RuleState = 'inactive' | 'pending' | 'firing' | 'disabled' | 'unknown';
export type AnomalyCategory = 'latency' | 'error_rate' | 'saturation' | 'backlog';
export type AnomalyForm = 'service' | 'host' | 'container' | 'pod' | 'process' | 'component';

export interface AnomalyInfo {
  rule: string;
  category: AnomalyCategory | string;
  form: AnomalyForm | string;
  family?: string;
  title: string;
  signal: string;
  by: string[];
  unit: string;
  baseline_window: string;
  quantile: number;
  exclude_recent: string;
  min_coverage: number;
  weekly: boolean;
  weekly_window?: string;
  ratio: number;
  absolute_min: number;
  volume_min: number | null;
  new_normal_after?: string;
  /** Growth rules only (category growth). */
  growth?: { window: string; start_window: string; day_window: string; max_gap?: string; min_rise_ratio: number };
  records: Record<string, string>;
  /** `shadow`: alerts are only counted, no incident opens. */
  mode?: 'active' | 'shadow' | string;
  /** How loud the rule has been; absent when the statistics could not be read. */
  noise?: AnomalyNoise | null;
  /** Shadow rules only: whether the running Alertmanager sends their alerts to Picus alone. */
  shadow_isolation?: ShadowIsolation | null;
}

/** Until a shadow rule's alerts reach only Picus, its alerting rule is held back. */
export interface ShadowIsolation {
  ok: boolean;
  reason: string;
  /** Receivers other than Picus that would get the shadow alerts. */
  receivers: string[];
}

/** An anomaly rule's noise over the last 7 and 30 days (firings, and what its investigations found). */
export interface AnomalyNoise {
  firings_7d: number;
  firings_30d: number;
  avg_minutes_30d: number | null;
  investigated_30d: number;
  no_fault_30d: number;
  confirmed_30d: number;
}

export interface Rule {
  /** Stable and unique across sources; the row identity. */
  key: string;
  source: RuleSource;
  /** For a custom rule, the layer of the site catalog it comes from (a server file or the console); null for the others, and for a custom rule Prometheus still has but the catalog no longer does. */
  catalog_source?: Layer;
  /** Every layer that has the rule; a rule only the console has can be deleted, others only restored. */
  catalog_layers: Layer[];
  /** The custom rule's latest version in the history; 0 when it has none. */
  version: number;
  name: string;
  expr: string;
  /** Prometheus duration such as "2m"; empty fires at once. */
  for: string;
  /** The severity label; empty when the rule has none. */
  severity: string;
  /** The incident level (P1..P4) this rule's alerts become. */
  incident_severity: string;
  labels: Record<string, string>;
  annotations: { summary?: string; description?: string };
  group: string;
  file: string;
  enabled: boolean;
  state: RuleState;
  firing_count: number;
  pending_count: number;
  health: 'ok' | 'err' | 'unknown';
  last_error: string;
  last_evaluation: string | null;
  incidents: ({ id: number } & IncidentTitle)[];
  updated_at: string | null;
  updated_by: string | null;
  anomaly?: AnomalyInfo | null;
}

/** A custom rule Prometheus has but the catalog does not: it can only be looked at. */
export function isUnsaved(rule: Pick<Rule, 'source' | 'catalog_source'>): boolean {
  return rule.source === 'custom' && !rule.catalog_source;
}

/** Whether a rule comes from the anomaly detection pack with its metadata intact. */
export function isAnomaly(rule: Pick<Rule, 'source' | 'anomaly'>): rule is Pick<Rule, 'source'> & { anomaly: AnomalyInfo } {
  return rule.source === 'anomaly' && !!rule.anomaly;
}

/** Localize only the display copy. A site file or UI layer can replace each annotation independently. */
export function localizeAnomalyRule(rule: Rule, t: TFunction<'alertrules'>): Rule {
  if (!isAnomaly(rule) || rule.catalog_layers.length !== 1 || rule.catalog_layers[0] !== 'builtin') return rule;
  const a = rule.anomaly;
  const title = t(`anomaly.builtinTitles.${a.rule}`, { defaultValue: '' });
  if (!title) return rule;

  const annotations = { ...rule.annotations };
  const growth = a.category === 'growth';
  if (annotations.summary && a.by[0]) {
    annotations.summary = t(growth ? 'anomaly.growthSummary' : 'anomaly.baselineSummary', {
      title, label: `{{ $labels.${a.by[0]} }}`,
    });
  }
  if (annotations.description) {
    // Preserve the Prometheus template expressions and the resolved thresholds in the preview.
    const values = { title, value: '{{ $value | printf "%.3g" }}', duration: rule.for, ratio: a.ratio, floor: a.absolute_min };
    if (!growth) {
      annotations.description = t('anomaly.baselineDescription', {
        ...values, quantile: a.quantile, weekly: a.weekly ? t('anomaly.weeklyClause') : '',
      });
    } else if (a.growth?.max_gap) {
      annotations.description = t('anomaly.growthDescription', {
        ...values, window: a.growth.window, rise: a.growth.min_rise_ratio, gap: a.growth.max_gap,
        ifMissing: '{{ if ne $value $value }}', otherwise: '{{ else }}', end: '{{ end }}',
      });
    }
  }
  return { ...rule, anomaly: { ...a, title }, annotations };
}

export interface SeverityLevel {
  value: string;
  incident_severity: string;
}

interface RuleList {
  items: Rule[];
  total: number;
  editable: boolean;
  readonly_reason: '' | 'not_configured';
  delivery: RuleDelivery;
  severities: SeverityLevel[];
  /** Why the live state could not be read; the rules themselves are still listed. */
  load_error: { code: string; message: string; params?: Record<string, unknown> } | null;
}

/**
 * How the saved rules reach the rule engine: written for the bundled Prometheus, pushed to a ruler
 * (Mimir, Cortex), or a file to download for any other (Prometheus, Thanos Ruler, vmalert), with a
 * check that what runs there matches. `unknown`: whether it is Mimir could not be told, so saving is refused for now.
 */
export interface RuleDelivery {
  mode: 'bundled' | 'ruler' | 'file' | 'unknown' | 'none';
  namespace?: string;
  /** `unverified`: settings the rule engine's runtime API does not show as written (a group's evaluation interval is only reported as the effective one), so they were not compared. */
  drift: { state: 'in_sync' | 'drifted' | 'unreadable'; differences: string[] | null; message: string; unverified?: UnverifiedField[] | null } | null;
}

export type UnverifiedField = 'group_interval' | 'group_query_offset' | 'group_limit' | 'keep_firing_for';

export const ruleFileURL = '/api/v1/alert-rules/file';

export interface RuleInput {
  name: string;
  expr: string;
  for: string;
  severity: string;
  labels: Record<string, string>;
  summary: string;
  description: string;
  enabled: boolean;
}

const listKey = ['alert-rules'];

/** The rules, refreshed every 30 s; a refresh keeps the old rows on screen so the table does not flash. */
export function useAlertRules() {
  return useQuery({
    queryKey: listKey,
    queryFn: () => api<RuleList>('/alert-rules'),
    refetchInterval: 30_000,
    placeholderData: keepPreviousData,
  });
}

/** A rule the console created and no server file has: deleting it removes it. */
export function deletable(rule: Pick<Rule, 'catalog_layers'>): boolean {
  return rule.catalog_layers.length === 1 && rule.catalog_layers[0] === 'ui';
}

/** The catalog where custom rules live: catalog.d/alert-rules/, one entry per rule, keyed by name. */
export const rulesDir = 'alert-rules';

/** The catalog where anomaly detection rules and category profiles live. */
export const anomalyRulesDir = 'anomaly-rules';
export const anomalyProfilesDir = 'anomaly-profiles';

/** Builds the catalog payload for an anomaly rule's mode (`{name, mode}` over any existing UI overrides). */
export function buildAnomalyModeValue(ruleKey: string, mode: 'active' | 'shadow', uiValue?: Record<string, unknown> | null): Record<string, unknown> {
  return { ...(uiValue ?? {}), name: ruleKey, mode };
}

/** Builds the catalog payload for toggling an anomaly rule (`{name, enabled}` over any existing UI overrides). */
export function buildAnomalyToggleValue(ruleKey: string, enabled: boolean, uiValue?: Record<string, unknown> | null): Record<string, unknown> {
  return { ...(uiValue ?? {}), name: ruleKey, enabled };
}

/** Destination in Explore → Metrics for a rule; anomaly rules overlay `value` and `upper` recording rules. */
export function ruleMetricsHref(rule: Pick<Rule, 'source' | 'name' | 'expr' | 'anomaly'>): string {
  const value = rule.anomaly?.records?.value;
  const upper = rule.anomaly?.records?.upper;
  if (rule.source === 'anomaly' && value && upper) {
    const params = new URLSearchParams({ tab: 'metrics', query: value, upper });
    if (rule.anomaly?.unit) params.set('unit', rule.anomaly.unit);
    params.set('title', rule.anomaly?.title || rule.name);
    return `/explore?${params.toString()}`;
  }
  return `/explore?tab=metrics&query=${encodeURIComponent(rule.expr)}`;
}

/** Catalog entry link for adjusting an anomaly rule's parameters. */
export function anomalyCatalogHref(ruleKey: string): string {
  return `/settings/catalog?dir=${encodeURIComponent(anomalyRulesDir)}&key=${encodeURIComponent(ruleKey)}`;
}

/** Case-insensitive search across rule name, expression, and anomaly title/key. */
export function matchesRuleSearch(rule: Pick<Rule, 'name' | 'expr' | 'anomaly'>, needle: string): boolean {
  const q = needle.trim().toLowerCase();
  if (!q) return true;
  return (
    rule.name.toLowerCase().includes(q) ||
    rule.expr.toLowerCase().includes(q) ||
    (rule.anomaly?.title ?? '').toLowerCase().includes(q) ||
    (rule.anomaly?.rule ?? '').toLowerCase().includes(q)
  );
}

/** A custom rule as the catalog writes it. */
export interface RuleValue extends Record<string, unknown> {
  name: string;
  expr: string;
  for?: string;
  severity: string;
  labels?: Record<string, string>;
  summary?: string;
  description?: string;
  enabled: boolean;
}

/** The body of a save from an existing rule, for changes that touch one field (enable, disable). */
export function toInput(rule: Rule, changes: Partial<RuleInput> = {}): RuleInput {
  const { severity: _severity, ...labels } = rule.labels;
  return {
    name: rule.name,
    expr: rule.expr,
    for: rule.for,
    severity: rule.severity,
    labels,
    summary: rule.annotations.summary ?? '',
    description: rule.annotations.description ?? '',
    enabled: rule.enabled,
    ...changes,
  };
}

/** The catalog value of a form: empty optional fields are left out. */
export function toValue(input: RuleInput): RuleValue {
  const value: RuleValue = { name: input.name, expr: input.expr, severity: input.severity, enabled: input.enabled };
  if (input.for) value.for = input.for;
  if (Object.keys(input.labels).length) value.labels = input.labels;
  if (input.summary) value.summary = input.summary;
  if (input.description) value.description = input.description;
  return value;
}

/** What to write for a rule: the console layer over what the server file has, or null to restore. */
export function layerFor(entry: CatalogEntry<RuleValue> | undefined, value: RuleValue) {
  const below = entry?.below_value;
  if (!below) return value;
  // A field the file has and the form left empty is cleared on purpose, not left out.
  const full: RuleValue = { for: '', labels: {}, summary: '', description: '', ...value };
  return patchOver(below, full, 'name');
}

function useRefreshList() {
  const client = useQueryClient();
  return () => {
    void client.invalidateQueries({ queryKey: listKey });
    void client.invalidateQueries({ queryKey: ['catalog', rulesDir] });
    void client.invalidateQueries({ queryKey: ['catalog', anomalyRulesDir] });
    void client.invalidateQueries({ queryKey: ['catalog', anomalyProfilesDir] });
  };
}

export function useRulesRefresh() {
  return useRefreshList();
}

/** Puts an anomaly rule in shadow or takes it live, through its catalog entry like enabling it. */
export function useSetAnomalyMode() {
  const refresh = useRefreshList();
  const client = useQueryClient();
  return useMutation({
    mutationFn: async ({ rule, mode }: { rule: Rule; mode: 'active' | 'shadow' }) => {
      const key = rule.anomaly?.rule;
      if (!key) throw new Error('missing anomaly rule key');
      const path = `/catalog/${anomalyRulesDir}/entries/${encodeURIComponent(key)}`;
      const entry = await client.fetchQuery({
        queryKey: catalogKeys.entry(anomalyRulesDir, key),
        queryFn: () => api<CatalogEntry<Record<string, unknown>>>(path),
        staleTime: 0,
      });
      return api<unknown>(path, { method: 'PUT', body: { value: buildAnomalyModeValue(key, mode, entry.ui_value), base_version: entry.version } });
    },
    onSettled: refresh,
  });
}

/** Enables or disables a custom or anomaly rule via its catalog entry. */
export function useToggleRule() {
  const refresh = useRefreshList();
  const client = useQueryClient();
  return useMutation({
    mutationFn: async ({ rule, enabled }: { rule: Rule; enabled: boolean }) => {
      if (rule.source === 'anomaly') {
        const key = rule.anomaly?.rule;
        if (!key) throw new Error('missing anomaly rule key');
        const path = `/catalog/${anomalyRulesDir}/entries/${encodeURIComponent(key)}`;
        const entry = await client.fetchQuery({
          queryKey: catalogKeys.entry(anomalyRulesDir, key),
          queryFn: () => api<CatalogEntry<Record<string, unknown>>>(path),
          staleTime: 0,
        });
        const value = buildAnomalyToggleValue(key, enabled, entry.ui_value);
        return api<unknown>(path, { method: 'PUT', body: { value, base_version: entry.version } });
      }
      const path = `/catalog/${rulesDir}/entries/${encodeURIComponent(rule.name)}`;
      const entry = await client.fetchQuery({ queryKey: catalogKeys.entry(rulesDir, rule.name), queryFn: () => api<CatalogEntry<RuleValue>>(path), staleTime: 0 });
      const value = { ...(entry.effective as RuleValue), enabled };
      const layer = entry.below_value ? patchOver(entry.below_value, { ...entry.ui_value, name: rule.name, enabled } as RuleValue, 'name') : value;
      if (layer === null) return api<unknown>(`${path}/restore`, { method: 'POST', body: { base_version: entry.version } });
      return api<unknown>(path, { method: 'PUT', body: { value: layer, base_version: entry.version } });
    },
    onSettled: refresh,
  });
}
