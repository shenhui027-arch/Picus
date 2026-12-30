import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { api, ApiError } from '../../lib/api';
import { anomalyRulesDir, type RuleInput } from './api';

export type DraftPreferredKind = 'auto' | 'custom' | 'anomaly';
export type BacktestWindow = '6h' | '24h' | '7d';

export interface BacktestFiringWindow {
  start: string;
  end: string;
  duration_seconds: number;
  peak: number | null;
  labels: Record<string, string>;
}

export interface BacktestResult {
  valid: boolean;
  issues: string[];
  generated_promql: string;
  recording_rules?: string[];
  window: string;
  prometheus_available: boolean;
  prometheus_unavailable?: boolean;
  firing_count: number;
  short_burst_count?: number;
  firing_windows_limit?: number;
  firing_windows_truncated?: boolean;
  evaluated_points?: number;
  unknown_points?: number;
  warmup_points?: number;
  left_boundary_unknown_count?: number;
  evaluation_interval_seconds?: number;
  evaluation_interval_estimated?: boolean;
  firing_windows: BacktestFiringWindow[];
  series_count: number;
  cardinality_risk: 'low' | 'medium' | 'high' | string;
  noise_grade: 'low' | 'medium' | 'high' | 'unknown' | string;
  summary: string;
}

export interface AIDraftRequest {
  prompt: string;
  preferred_kind?: DraftPreferredKind;
  window?: BacktestWindow;
  language?: string;
}

export interface AIDraftResponse {
  kind: 'custom' | 'anomaly';
  explanation: string;
  recommendation: string;
  recommended_mode?: 'shadow' | 'active' | string;
  rule_draft: Record<string, unknown>;
  backtest: BacktestResult;
  discovered_metrics: string[];
  issues: string[];
}

export interface BacktestRequest {
  kind: 'custom' | 'anomaly';
  window: BacktestWindow;
  rule: Record<string, unknown>;
}

export interface NoiseRecommendation {
  action: string;
  title: string;
  reason: string;
  backtest_kind: 'custom' | 'anomaly';
  candidate_patch: Record<string, unknown>;
}

export interface NoisyRuleDiagnosis {
  rule_key: string;
  rule_name: string;
  source: 'anomaly' | 'custom' | 'builtin' | string;
  severity: string;
  noise_score: number;
  noise_grade: 'high' | 'medium' | 'low' | string;
  firings_7d: number;
  firings_30d: number;
  avg_minutes_30d: number | null;
  investigated_30d: number;
  no_fault_30d: number;
  false_alarm_ratio: number;
  diagnosis: string;
  recommendations: NoiseRecommendation[];
}

export interface NoiseDiagnoseResponse {
  items: NoisyRuleDiagnosis[];
  total: number;
  coverage: {
    status: 'not_configured' | 'unavailable' | 'partial' | 'no_data' | 'insufficient' | 'quiet' | 'noisy';
    first_firing: string | null;
    last_firing: string | null;
    firings: number;
    observed_rules: number;
    assessed_rules: number;
    minimum_firings: number;
    gaps: ('history_unconfigured' | 'incidents' | 'shadow' | 'rules_unconfigured' | 'rules')[];
  };
  summary: string;
  llm_enriched: boolean;
  llm_error?: 'unavailable' | 'model_changed' | 'failed';
}

export type ProposalDomain = 'alert_rule' | 'anomaly_rule' | 'alert_policy' | 'silence' | 'redaction';
export type ProposalStatus = 'pending' | 'approved' | 'rejected' | 'applied' | 'failed' | 'uncertain';

export interface ConfigProposal {
  id: number;
  domain: ProposalDomain | string;
  entry_key: string;
  title: string;
  summary: string;
  payload: unknown;
  base_version?: number;
  payload_sha256?: string;
  submitter_evidence?: { validation?: unknown; backtest?: unknown };
  execution_id?: string;
  execution_started_at?: string;
  receipt?: string;
  conflict?: { base_version: number; latest_version: number; reload_required?: boolean; changed_fields?: string[] };
  validation: unknown;
  backtest: unknown;
  status: ProposalStatus | string;
  source: 'mcp' | 'copilot' | string;
  proposed_by: string;
  reviewed_by: string | null;
  reviewed_at: string | null;
  review_note: string;
  apply_error: string;
  created_at: string;
}

export interface ConfigProposalList {
  items: ConfigProposal[];
  total: number;
  pending_count: number;
}

export interface ProposeConfigRequest {
  domain: ProposalDomain;
  entry_key?: string;
  title: string;
  summary: string;
  payload: unknown;
  window?: BacktestWindow;
  source?: 'mcp' | 'copilot';
}

export type ProposalFilter = 'pending' | 'uncertain' | '';
export const proposalsQueryKey = (status: ProposalFilter = '') => ['config-proposals', status] as const;

export function useAlertAiDraft() {
  return useMutation({
    mutationFn: (req: AIDraftRequest) => api<AIDraftResponse>('/alert-rules/ai-draft', { method: 'POST', body: req }),
  });
}

export function useAlertBacktest() {
  return useMutation({
    mutationFn: (req: BacktestRequest) => api<BacktestResult>('/alert-rules/backtest', { method: 'POST', body: req }),
  });
}

export function useNoiseDiagnose() {
  return useMutation({
    mutationFn: (req: { limit: number } & ({ use_ai?: false } | { use_ai: true; model_id: number; language: string })) =>
      api<NoiseDiagnoseResponse>('/alert-rules/noise-diagnose', { method: 'POST', body: req }),
    retry: false,
  });
}

export function useConfigProposals(status: ProposalFilter = 'pending', enabled = true) {
  return useQuery({
    queryKey: proposalsQueryKey(status),
    queryFn: () => {
      const qs = status ? `?status=${encodeURIComponent(status)}` : '';
      return api<ConfigProposalList>(`/config-proposals${qs}`);
    },
    enabled,
    refetchInterval: 30_000,
    retry: false,
  });
}

export function useCreateConfigProposal() {
  const client = useQueryClient();
  return useMutation({
    mutationFn: (req: ProposeConfigRequest) => api<ConfigProposal>('/config-proposals', { method: 'POST', body: req }),
    onSuccess: () => {
      void client.invalidateQueries({ queryKey: ['config-proposals'] });
    },
  });
}

export function useApproveConfigProposal() {
  const client = useQueryClient();
  return useMutation({
    mutationFn: ({ id, review_note }: { id: number; review_note?: string }) =>
      api<ConfigProposal>(`/config-proposals/${id}/approve`, { method: 'POST', body: { review_note: review_note ?? '' } }),
    onSuccess: () => {
      void client.invalidateQueries({ queryKey: ['config-proposals'] });
      void client.invalidateQueries({ queryKey: ['alert-rules'] });
      void client.invalidateQueries({ queryKey: ['catalog'] });
    },
  });
}

export function useReconcileConfigProposal() {
  const client = useQueryClient();
  return useMutation({
    mutationFn: ({ id, execution_id, note }: { id: number; execution_id: string; note?: string }) =>
      api<ConfigProposal & { can_confirm_missing?: boolean }>(`/config-proposals/${id}/reconcile`, {
        method: 'POST',
        body: note === undefined ? { execution_id } : { execution_id, resolution: 'failed', note },
      }),
    retry: false,
    onSettled: () => {
      void client.invalidateQueries({ queryKey: ['config-proposals'] });
      void client.invalidateQueries({ queryKey: ['alert-rules'] });
      void client.invalidateQueries({ queryKey: ['catalog'] });
    },
  });
}

export function useRejectConfigProposal() {
  const client = useQueryClient();
  return useMutation({
    mutationFn: ({ id, review_note }: { id: number; review_note?: string }) =>
      api<ConfigProposal>(`/config-proposals/${id}/reject`, { method: 'POST', body: { review_note: review_note ?? '' } }),
    onSuccess: () => {
      void client.invalidateQueries({ queryKey: ['config-proposals'] });
    },
  });
}

/** Converts an AI-drafted custom PromQL rule into RuleEditor seed values. */
export function customDraftToRuleInput(draft: Record<string, unknown>): Partial<RuleInput> {
  const annotations = (draft.annotations && typeof draft.annotations === 'object' ? draft.annotations : {}) as Record<string, unknown>;
  const rawLabels = (draft.labels && typeof draft.labels === 'object' ? draft.labels : {}) as Record<string, unknown>;
  const labels: Record<string, string> = {};
  for (const [k, v] of Object.entries(rawLabels)) {
    if (k !== 'severity' && typeof v === 'string') labels[k] = v;
  }
  return {
    name: typeof draft.name === 'string' ? draft.name : '',
    expr: typeof draft.expr === 'string' ? draft.expr : '',
    for: typeof draft.for === 'string' ? draft.for : '5m',
    severity: typeof draft.severity === 'string' && draft.severity ? draft.severity : 'warning',
    labels,
    summary: typeof draft.summary === 'string' ? draft.summary : (typeof annotations.summary === 'string' ? annotations.summary : ''),
    description: typeof draft.description === 'string' ? draft.description : (typeof annotations.description === 'string' ? annotations.description : ''),
    enabled: draft.enabled !== false,
  };
}

/** Extracts the entry key for an anomaly rule draft. */
export function extractAnomalyKey(draft: Record<string, unknown>): string {
  return typeof draft.name === 'string' ? draft.name.trim() : '';
}

/**
 * Normalizes a flat or nested anomaly rule draft into the catalog entry shape accepted by
 * PUT /api/v1/catalog/anomaly-rules/entries/{key}, forcing the chosen mode (`shadow` | `active`).
 */
export function buildAnomalyCatalogPayload(
  draft: Record<string, unknown>,
  mode: 'shadow' | 'active',
): Record<string, unknown> {
  const name = extractAnomalyKey(draft);
  const category = typeof draft.category === 'string' && draft.category.trim() ? draft.category.trim() : 'saturation';
  const form = typeof draft.form === 'string' && draft.form.trim() ? draft.form.trim() : 'service';
  const title = typeof draft.title === 'string' && draft.title.trim() ? draft.title.trim() : name;

  let signalObj: { expr: string; by: string[]; unit: string };
  if (typeof draft.signal === 'string') {
    const by = Array.isArray(draft.by) ? draft.by.filter((x): x is string => typeof x === 'string' && !!x.trim()) : ['service'];
    const unit = typeof draft.unit === 'string' && draft.unit.trim() ? draft.unit.trim() : 'number';
    signalObj = { expr: draft.signal.trim(), by, unit };
  } else if (draft.signal && typeof draft.signal === 'object') {
    const raw = draft.signal as Record<string, unknown>;
    const by = Array.isArray(raw.by)
      ? raw.by.filter((x): x is string => typeof x === 'string' && !!x.trim())
      : Array.isArray(draft.by)
        ? draft.by.filter((x): x is string => typeof x === 'string' && !!x.trim())
        : ['service'];
    const unit = typeof raw.unit === 'string' && raw.unit.trim()
      ? raw.unit.trim()
      : typeof draft.unit === 'string' && draft.unit.trim()
        ? draft.unit.trim()
        : 'number';
    signalObj = { expr: typeof raw.expr === 'string' ? raw.expr.trim() : '', by, unit };
  } else {
    signalObj = { expr: '', by: ['service'], unit: 'number' };
  }

  const detect: Record<string, unknown> = {
    ...(draft.detect && typeof draft.detect === 'object' ? (draft.detect as Record<string, unknown>) : {}),
  };
  if (typeof draft.for === 'string' && draft.for.trim()) detect.for = draft.for.trim();
  if (typeof draft.ratio === 'number' && Number.isFinite(draft.ratio)) detect.ratio = draft.ratio;
  if (typeof draft.absolute_min === 'number' && Number.isFinite(draft.absolute_min)) detect.absolute_min = draft.absolute_min;

  const payload: Record<string, unknown> = {
    name,
    category,
    form,
    title,
    signal: signalObj,
    enabled: true,
    mode,
  };
  if (form === 'component' && typeof draft.family === 'string' && draft.family.trim()) {
    payload.family = draft.family.trim();
  }
  if (typeof draft.severity === 'string' && draft.severity.trim()) payload.severity = draft.severity.trim();
  if (Object.keys(detect).length > 0) payload.detect = detect;
  if (draft.volume && typeof draft.volume === 'object') payload.volume = draft.volume;
  if (category === 'growth' && draft.growth && typeof draft.growth === 'object') {
    payload.growth = draft.growth;
  } else if (category !== 'growth' && typeof draft.weekly === 'boolean') {
    payload.weekly = draft.weekly;
  }
  if (typeof draft.summary === 'string' && draft.summary.trim()) payload.summary = draft.summary.trim();
  if (typeof draft.description === 'string' && draft.description.trim()) payload.description = draft.description.trim();
  return payload;
}

/** A new draft has no reviewed base version. Never overwrite a namesake, including file defaults at version zero. */
export async function createAnomalyDraft({ draft, mode, note }: { draft: Record<string, unknown>; mode: 'shadow' | 'active'; note?: string }) {
  const key = extractAnomalyKey(draft);
  if (!key) throw new ApiError(400, 'Missing anomaly rule name', 'alertrules.name_required');
  const path = `/catalog/${anomalyRulesDir}/entries/${encodeURIComponent(key)}`;
  try {
    await api(path);
  } catch (error) {
    if (!(error instanceof ApiError && error.status === 404 && error.code === 'catalog.entry_not_found')) throw error;
    const value = buildAnomalyCatalogPayload(draft, mode);
    return api<unknown>(path, {
      method: 'PUT',
      body: { value, base_version: 0, note: note ?? `AI copilot (${mode})` },
    });
  }
  throw new ApiError(409, 'Rule name already exists', 'alertrules.name_taken');
}

export function useSaveAnomalyDraft() {
  const client = useQueryClient();
  return useMutation({
    mutationFn: createAnomalyDraft,
    onSettled: () => {
      void client.invalidateQueries({ queryKey: ['alert-rules'] });
      void client.invalidateQueries({ queryKey: ['catalog', anomalyRulesDir] });
    },
  });
}
