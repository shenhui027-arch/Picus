import { useQuery } from '@tanstack/react-query';
import { api } from '../../lib/api';

export type UsageDays = 7 | 14 | 30 | 90;
export const usageDaysOptions: UsageDays[] = [7, 14, 30, 90];
export type AiAnalyticsDays = 7 | 14 | 30;
export type UsageTab = 'token' | 'ai';
export type UsageMetric = 'tokens' | 'cost';
export type UsageKind = '' | 'chat' | 'investigation' | 'workflow' | 'compaction';
export type UsageSort = 'tokens' | 'cost' | 'duration' | 'steps' | 'cache_hit';

export interface CurrencyCost {
  currency: string;
  total_cost: number;
  input_cost: number;
  cache_read_cost: number;
  cache_write_cost: number;
  output_cost: number;
  thinking_cost: number;
  cache_savings: number | null;
}

export interface UsageCoverage {
  reported_calls: number;
  missing_calls: number;
  estimated_input_tokens: number;
  reported_ratio: number | null;
}

export interface DashboardTotals {
  usage_coverage?: UsageCoverage;
  runs: number;
  model_runs?: number;
  calls: number;
  errors: number;
  retries: number;
  limit_hits: number;
  compactions: number;
  rate_limited: number;
  error_code_reported: number;
  input: number;
  cache_read: number;
  cache_write: number;
  output: number;
  thinking: number;
  total_input: number;
  total_output: number;
  total_tokens: number;
  cache_hit_ratio: number | null;
  cache_reported_ratio: number | null;
  p50_ms: number | null;
  p95_ms: number | null;
  avg_tokens_per_run: number | null;
  avg_tokens_per_chat: number | null;
  avg_tokens_per_investigation: number | null;
}

export interface PricingCoverage {
  total_tokens: number;
  priced_tokens: number;
  unpriced_tokens: number;
  unmatched_tokens: number;
  ambiguous_tokens: number;
  priced_ratio: number | null;
  unpriced_models: string[];
  unmatched_models: string[];
  ambiguous_models: string[];
}

export interface DashboardDailyPoint {
  usage_coverage?: UsageCoverage;
  date: string;
  input: number;
  cache_read: number;
  cache_write: number;
  output: number;
  thinking: number;
  total_input: number;
  total_output: number;
  total_tokens: number;
  cache_hit_ratio: number | null;
  cache_reported_ratio: number | null;
  calls: number;
  errors: number;
  retries: number;
  limit_hits: number;
  rate_limited: number;
  p50_ms: number | null;
  p95_ms: number | null;
  costs_by_currency: CurrencyCost[];
}

export interface DashboardByKind {
  usage_coverage?: UsageCoverage;
  kind: string;
  runs: number;
  calls: number;
  errors: number;
  limit_hits: number;
  input: number;
  cache_read: number;
  cache_write: number;
  output: number;
  thinking: number;
  total_tokens: number;
  cache_hit_ratio: number | null;
  costs_by_currency: CurrencyCost[];
}

export interface DashboardModelCost {
  currency: string;
  total_cost: number | null;
  cache_savings: number | null;
}

export interface DashboardByModel {
  usage_coverage?: UsageCoverage;
  model: string;
  model_id: number | null;
  pricing_status: 'priced' | 'partial' | 'unpriced' | 'unmatched' | 'ambiguous';
  currency: string | null;
  input_price_per_m: number | null;
  output_price_per_m: number | null;
  runs: number;
  calls: number;
  errors: number;
  retries: number;
  rate_limited: number;
  input: number;
  cache_read: number;
  cache_write: number;
  output: number;
  thinking: number;
  total_tokens: number;
  avg_tokens_per_run: number | null;
  cache_hit_ratio: number | null;
  cache_reported_ratio: number | null;
  p50_ms: number | null;
  p95_ms: number | null;
  cost: DashboardModelCost | null;
  costs_by_currency?: CurrencyCost[];
}

export interface DashboardByUser {
  usage_coverage?: UsageCoverage;
  key: string;
  username: string;
  actor_type: 'human' | 'system_investigation' | 'system_workflow' | 'system';
  runs: number;
  calls: number;
  errors: number;
  input: number;
  cache_read: number;
  cache_write: number;
  output: number;
  thinking: number;
  total_tokens: number;
  avg_tokens_per_run: number | null;
  cache_hit_ratio: number | null;
  costs_by_currency: CurrencyCost[];
}

export interface DashboardScatterModel {
  key: string;
  label: string;
  avg_tokens_per_run: number;
  cache_hit_ratio: number | null;
  total_tokens: number;
  calls: number;
  errors: number;
  p95_ms: number | null;
}

export interface DashboardScatterUser {
  key: string;
  label: string;
  actor_type: string;
  avg_tokens_per_run: number;
  cache_hit_ratio: number | null;
  total_tokens: number;
  runs: number;
  calls: number;
}

export interface DashboardSankey {
  nodes: { key: string; name: string; category: 'kind' | 'model' | 'token' }[];
  links: { source: string; target: string; value: number }[];
}

export interface UsageDashboardReport {
  days: number;
  tz: string;
  scope: 'all' | 'self';
  include_system: boolean;
  totals: DashboardTotals;
  prev_totals: DashboardTotals;
  costs_by_currency: CurrencyCost[];
  pricing_coverage: PricingCoverage;
  daily: DashboardDailyPoint[];
  by_kind: DashboardByKind[];
  by_model: DashboardByModel[];
  by_user: DashboardByUser[];
  scatter_models: DashboardScatterModel[];
  scatter_users: DashboardScatterUser[];
  sankey: DashboardSankey;
}

export interface UsageHeatmapCell {
  usage_coverage?: UsageCoverage;
  dow: number;
  hour: number;
  calls: number;
  tokens: number;
  errors: number;
  cache_hit_ratio: number | null;
}

export interface UsageHeatmapResponse {
  days: number;
  tz: string;
  scope: 'all' | 'self';
  cells: UsageHeatmapCell[];
}

export interface UsageRunItem {
  usage_coverage?: UsageCoverage;
  id: number;
  kind: string;
  status: string;
  stop_reason: string;
  username: string;
  actor_type: string;
  model_name: string;
  model_id: number | null;
  started_at: string;
  duration_ms: number;
  steps: number;
  tool_calls: number;
  input_tokens: number;
  cache_read_tokens: number;
  cache_write_tokens: number;
  output_tokens: number;
  thinking_tokens: number;
  total_tokens: number;
  cache_hit_ratio: number | null;
  errors: number;
  retries: number;
  rate_limited: number;
  cost: number | null;
  currency: string | null;
  pricing_status: DashboardByModel['pricing_status'];
  drill_url: string | null;
  title: string;
}

export interface UsageRunsResponse {
  items: UsageRunItem[];
  total: number;
  limit: number;
  offset: number;
  sort: UsageSort;
  tz: string;
  scope: 'all' | 'self';
}

export interface InvestigationAnalyticsTotals {
  total_reports: number;
  finished_reports: number;
  awaiting_review: number;
  confirmed: number;
  rejected: number;
  inconclusive: number;
  failed: number;
  skipped: number;
  limit_hits: number;
  confirm_rate: number | null;
  limit_or_fail_rate: number | null;
  rca_compared: number;
  rca_top_count: number;
  rca_top_rate: number | null;
  feedback_useful: number;
  feedback_not_useful: number;
  feedback_useful_rate: number | null;
  p50_duration_ms: number | null;
  p95_duration_ms: number | null;
  avg_steps: number | null;
  avg_tool_calls: number | null;
  total_tokens: number;
  pending_site_notes: number;
}

export interface InvestigationMTTRComparison {
  with_ai_count: number;
  with_ai_p50_ms: number | null;
  with_ai_p95_ms: number | null;
  with_ai_avg_ms: number | null;
  without_ai_count: number;
  without_ai_p50_ms: number | null;
  without_ai_p95_ms: number | null;
  without_ai_avg_ms: number | null;
  note: string;
}

export interface InvestigationScatterRun {
  report_id: number;
  incident_id: number;
  run_id: number;
  status: string;
  steps: number;
  duration_ms: number;
  total_tokens: number;
  tool_calls: number;
  rca_agreement: string;
  model_name: string;
  started_at: string;
  drill_url: string;
}

export interface InvestigationContextPartDay {
  date: string;
  system: number;
  tools: number;
  prefetch: number;
  history: number;
  tool_results: number;
  thinking: number;
  sample_runs: number;
}

export interface InvestigationTopTool {
  tool: string;
  calls: number;
  ok: number;
  errors: number;
  denied: number;
  truncated: number;
  error_rate: number | null;
  denied_rate: number | null;
  truncated_rate: number | null;
  p50_ms: number | null;
  p95_ms: number | null;
}

export interface InvestigationAnalyticsReport {
  days: number;
  tz: string;
  totals: InvestigationAnalyticsTotals;
  by_status: { status: string; count: number }[];
  rca_agreement: { agreement: string; count: number }[];
  mttr_comparison: InvestigationMTTRComparison;
  scatter_runs: InvestigationScatterRun[];
  context_parts_daily: InvestigationContextPartDay[];
  top_tools: InvestigationTopTool[];
  feedback_daily: { date: string; useful: number; not_useful: number }[];
}

export interface UsageQueryParams {
  days: UsageDays;
  tz: string;
  kind: UsageKind;
  model: string;
  user: string;
  includeSystem: boolean;
}

function buildFilterSearchParams(params: UsageQueryParams): URLSearchParams {
  const sp = new URLSearchParams();
  sp.set('days', String(params.days));
  if (params.tz) sp.set('tz', params.tz);
  if (params.kind) sp.set('kind', params.kind);
  if (params.model) sp.set('model', params.model);
  if (params.user) sp.set('user', params.user);
  sp.set('include_system', params.includeSystem ? 'true' : 'false');
  return sp;
}

export function useUsageDashboard(params: UsageQueryParams, enabled = true) {
  const sp = buildFilterSearchParams(params).toString();
  return useQuery({
    queryKey: ['usage', 'dashboard', sp],
    queryFn: ({ signal }) => api<UsageDashboardReport>(`/llm/usage/dashboard?${sp}`, { signal }),
    enabled,
    staleTime: 30_000,
    retry: false,
  });
}

export function useUsageHeatmap(params: UsageQueryParams, enabled = true) {
  const sp = buildFilterSearchParams(params).toString();
  return useQuery({
    queryKey: ['usage', 'heatmap', sp],
    queryFn: ({ signal }) => api<UsageHeatmapResponse>(`/llm/usage/heatmap?${sp}`, { signal }),
    enabled,
    staleTime: 30_000,
    retry: false,
  });
}

export function useUsageRuns(
  params: UsageQueryParams & { date: string; sort: UsageSort; limit: number; offset: number },
  enabled = true,
) {
  const sp = buildFilterSearchParams(params);
  if (params.date) sp.set('date', params.date);
  sp.set('sort', params.sort);
  sp.set('limit', String(params.limit));
  sp.set('offset', String(params.offset));
  const qs = sp.toString();
  return useQuery({
    queryKey: ['usage', 'runs', qs],
    queryFn: ({ signal }) => api<UsageRunsResponse>(`/llm/usage/runs?${qs}`, { signal }),
    enabled,
    staleTime: 30_000,
    retry: false,
  });
}

export function useInvestigationAnalytics(days: AiAnalyticsDays, tz: string, enabled = true) {
  const sp = new URLSearchParams({ days: String(days), tz });
  const qs = sp.toString();
  return useQuery({
    queryKey: ['investigations', 'analytics', qs],
    queryFn: ({ signal }) => api<InvestigationAnalyticsReport>(`/investigations/analytics?${qs}`, { signal }),
    enabled,
    staleTime: 30_000,
    retry: false,
  });
}

// --- Pure formatting & honest aggregation helpers ---

// A call can report just one side. Keep every known subtotal even at 0% full coverage.
export function reportedTokens(value: number, coverage?: UsageCoverage): number | null {
  return value === 0 && coverage?.missing_calls ? null : value;
}

export function formatCoverage(ratio: number | null) {
  if (ratio === null) return '—';
  const rounded = Math.round(ratio * 100);
  if (rounded === 100 && ratio < 1) return '<100%';
  if (rounded === 0 && ratio > 0) return '>0%';
  return formatPct(ratio, 0);
}

export function formatCompactTokens(value: number | null | undefined): string {
  if (value === null || value === undefined || !Number.isFinite(value)) return '—';
  const abs = Math.abs(value);
  if (abs >= 1_000_000_000) return `${(value / 1_000_000_000).toFixed(2).replace(/\.?0+$/, '')}B`;
  if (abs >= 1_000_000) return `${(value / 1_000_000).toFixed(2).replace(/\.?0+$/, '')}M`;
  if (abs >= 1_000) return `${(value / 1_000).toFixed(1).replace(/\.0$/, '')}k`;
  return String(Math.round(value));
}

export function formatMs(value: number | null | undefined): string {
  if (value === null || value === undefined || !Number.isFinite(value)) return '—';
  if (value >= 60_000) return `${(value / 60_000).toFixed(1).replace(/\.0$/, '')}m`;
  if (value >= 1_000) return `${(value / 1_000).toFixed(2).replace(/\.?0+$/, '')}s`;
  return `${Math.round(value)}ms`;
}

export function formatBytes(value: number | null | undefined): string {
  if (value === null || value === undefined || !Number.isFinite(value)) return '—';
  if (value >= 1024 * 1024) return `${(value / (1024 * 1024)).toFixed(1).replace(/\.0$/, '')} MB`;
  if (value >= 1024) return `${(value / 1024).toFixed(1).replace(/\.0$/, '')} KB`;
  return `${Math.round(value)} B`;
}

export function formatPct(ratio: number | null | undefined, digits = 1): string {
  if (ratio === null || ratio === undefined || !Number.isFinite(ratio)) return '—';
  return `${(ratio * 100).toFixed(digits).replace(/\.0+$/, '')}%`;
}

export function computeDeltaRatio(current: number | null | undefined, prev: number | null | undefined): number | null {
  if (
    current === null || current === undefined || !Number.isFinite(current) ||
    prev === null || prev === undefined || !Number.isFinite(prev) ||
    prev <= 0
  ) {
    return null;
  }
  return (current - prev) / prev;
}

const CURRENCY_SYMBOL: Record<string, string> = {
  CNY: '¥',
  USD: '$',
  EUR: '€',
};

export function formatCurrencyCost(amount: number | null | undefined, currency: string | null | undefined): string {
  if (amount === null || amount === undefined || !Number.isFinite(amount) || !currency) return '—';
  const symbol = CURRENCY_SYMBOL[currency] ?? `${currency} `;
  const abs = Math.abs(amount);
  const digits = abs === 0 ? 2 : abs < 0.01 ? 4 : abs < 10 ? 3 : 2;
  return `${symbol}${amount.toFixed(digits)}`;
}

/** Formats per-currency totals strictly separated; never sums across different currencies. */
export function formatCurrencyList(costs: readonly CurrencyCost[] | undefined | null): string | null {
  if (!costs || costs.length === 0) return null;
  return costs.map(c => formatCurrencyCost(c.total_cost, c.currency)).join(' + ');
}

export function formatSavingsList(costs: readonly CurrencyCost[] | undefined | null): string | null {
  if (!costs || costs.length === 0) return null;
  const parts = costs
    .filter((c): c is CurrencyCost & { cache_savings: number } => c.cache_savings !== null && Number.isFinite(c.cache_savings) && c.cache_savings !== 0)
    .map(c => formatCurrencyCost(c.cache_savings, c.currency));
  return parts.length > 0 ? parts.join(' + ') : null;
}

export function shortDateLabel(ymd: string): string {
  return ymd.length >= 10 ? ymd.slice(5) : ymd;
}

export function medianOf(values: number[]): number {
  if (values.length === 0) return 0;
  const sorted = [...values].sort((a, b) => a - b);
  const mid = Math.floor(sorted.length / 2);
  return sorted.length % 2 === 1 ? sorted[mid] : (sorted[mid - 1] + sorted[mid]) / 2;
}
