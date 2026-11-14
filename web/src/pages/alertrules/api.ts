import { keepPreviousData, useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { api } from '../../lib/api';

export type RuleSource = 'builtin' | 'custom' | 'external';
export type RuleState = 'inactive' | 'pending' | 'firing' | 'disabled' | 'unknown';

export interface Rule {
  /** Stable and unique across sources; the row identity. */
  key: string;
  /** The stored id of a custom rule; null for the others. */
  id: number | null;
  source: RuleSource;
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
  incidents: { id: number; title: string }[];
  updated_at: string | null;
  updated_by: string;
}

/** A custom rule Prometheus has but the database does not: it has no id to edit, switch or delete by. */
export function isUnsaved(rule: Pick<Rule, 'source' | 'id'>): boolean {
  return rule.source === 'custom' && rule.id === null;
}

export interface SeverityLevel {
  value: string;
  incident_severity: string;
}

export interface RuleList {
  items: Rule[];
  total: number;
  editable: boolean;
  readonly_reason: '' | 'not_configured' | 'external_source';
  severities: SeverityLevel[];
  /** Why the live state could not be read; the rules themselves are still listed. */
  load_error: { code: string; message: string; params?: Record<string, unknown> } | null;
}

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

function useRefreshList() {
  const client = useQueryClient();
  return () => client.invalidateQueries({ queryKey: listKey });
}

export function useSaveRule(id: number | null) {
  const refresh = useRefreshList();
  return useMutation({
    mutationFn: (input: RuleInput) => api<unknown>(id === null ? '/alert-rules' : `/alert-rules/${id}`, { method: id === null ? 'POST' : 'PUT', body: input }),
    // A reload that failed still changed nothing, but the list is cheap to re-read and shows the truth either way.
    onSettled: refresh,
  });
}

export function useDeleteRule() {
  const refresh = useRefreshList();
  return useMutation({
    mutationFn: (id: number) => api<void>(`/alert-rules/${id}`, { method: 'DELETE' }),
    onSettled: refresh,
  });
}

/** Enables or disables a custom rule: the whole rule is saved again with the one field changed. */
export function useToggleRule() {
  const refresh = useRefreshList();
  return useMutation({
    mutationFn: ({ rule, enabled }: { rule: Rule; enabled: boolean }) =>
      api<unknown>(`/alert-rules/${rule.id}`, { method: 'PUT', body: toInput(rule, { enabled }) }),
    onSettled: refresh,
  });
}
