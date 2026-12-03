import type { TFunction } from 'i18next';

/** The RCA fields that scope a verdict without candidates; shared by the tool result and the report's ranking block. */
export interface RcaVerdictData {
  verdict?: string;
  alert_metric?: string; // the triggering metric when identified: error_rate or latency
  observed_metrics?: string[]; // the alert object's own metrics observed and judged normal
  missing_metrics?: string[]; // the alert object's own metrics without samples sufficient to judge
  note?: string;
}

type Translate = TFunction<'investigate', 'rca'>;

const metrics = ['error_rate', 'latency'] as const;

const pick = (list: string[] | undefined) => metrics.filter(metric => list?.includes(metric));

/** The one-line verdict for no_anomaly or insufficient_evidence, scoped to what was observed or missing; null otherwise. `t` is the investigate:rca translator. */
export function rcaVerdictText(data: RcaVerdictData, t: Translate): string | null {
  if (data.verdict === 'no_anomaly') {
    const observed = pick(data.observed_metrics);
    if (observed.length === metrics.length) return t('noAnomalyObserved.both');
    if (observed.length === 1) return t(`noAnomalyObserved.${observed[0]}`);
    return t('noAnomaly');
  }
  if (data.verdict === 'insufficient_evidence') {
    const missing = pick(data.missing_metrics);
    if (missing.length === 0) return t('reason.insufficient_evidence');
    return t('insufficientMetric', { metric: t(`metricName.${missing.length === metrics.length ? 'both' : missing[0]}`) });
  }
  return null;
}

/** The server's scoping note under a no_anomaly verdict; null when there is nothing to add. */
export function rcaVerdictNote(data: RcaVerdictData): string | null {
  if (data.verdict !== 'no_anomaly') return null;
  return data.note?.trim() || null;
}
