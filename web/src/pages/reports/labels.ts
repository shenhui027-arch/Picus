import { useCallback } from 'react';
import { useTranslation } from 'react-i18next';
import type { i18n as i18nInstance } from 'i18next';
import { formatDateTime } from '../../lib/format';
import { timelineLine } from '../incidents/timeline';
import { labelVisualLength } from '../../ui/chart/buildOption';
import { draftRejectedDetail } from '../investigate/draftProblems';
import { formatMetricValue } from './format';
import type { EvidenceRowData, ResolvedHeader, SnapshotWarning } from './types';

/** Only a version's review status can confirm an investigation finding. */
export function investigationVerdictKey(verdict: ResolvedHeader['verdict'], status?: string) {
  if (verdict === 'inconclusive' || status === 'inconclusive') return 'table.values.inconclusive';
  if (verdict !== 'root_cause' && verdict !== 'no_fault') return undefined;
  const cause = verdict === 'root_cause';
  if (status === 'confirmed') return cause ? 'detail.confirmedCause' : 'detail.confirmedNoFault';
  if (status === 'rejected') return cause ? 'detail.rejectedRootCause' : 'detail.rejectedNoFault';
  if (status === 'awaiting_review') return cause ? 'detail.pendingCause' : 'detail.pendingNoFault';
  return cause ? 'detail.candidate' : 'detail.possibleNoFault';
}

export function useEvidenceToolLabel() {
  const { t } = useTranslation('toolsets');
  const { t: tReports } = useTranslation('reports');
  return (tool: string) => t(`tools.${tool}.name`, {
    defaultValue: tReports(`evidence.tools.${tool}`, { defaultValue: tool.replaceAll('_', ' ') }),
  });
}

export function formatVerificationNotice(t: ReturnType<typeof useTranslation>['t'], code: string): string {
  return t(`warnings.${code}`, { defaultValue: t('warnings.generic') });
}

export function useEvidenceFinding() {
  const { t } = useTranslation('reports');
  const { resolveLabel } = usePageLabels();
  return (row: EvidenceRowData): string => {
    if (row.finding_key) {
      return resolveLabel(row.finding_key, row.finding, row.finding_params);
    }
    if (row.finding) return row.finding;
    if (row.observation) {
      const { label_key, label, label_params, value, unit, pick } = row.observation;
      return t(pick === 'series.last' ? 'evidence.latest' : 'evidence.observation', {
        label: resolveLabel(label_key, label, label_params),
        value: formatMetricValue(value, unit),
      });
    }
    const counts = row.observed_counts ?? legacyEvidenceCounts(row);
    if (counts) {
      return ['series', 'logLines', 'errorLines', 'traces', 'errorTraces', 'restarts']
        .flatMap(key => counts[key] === undefined ? [] : [
          t(`evidence.counts.${key}`, { count: counts[key], value: formatMetricValue(counts[key], 'count') }),
        ]).join(' · ');
    }
    return t(row.state === 'empty' ? 'blocks.missingData' : 'evidence.noFinding');
  };
}

function legacyEvidenceCounts(row: EvidenceRowData): Record<string, number> | undefined {
  const summary = row.summary ?? '';
  if (row.tool === 'query_promql') {
    const match = /^(\d+)\s*条序列/.exec(summary);
    if (match) return { series: Number(match[1]) };
  }
  if (row.tool === 'log_stats') {
    const match = /^共\s*(\d+)\s*行(?:，\s*error\s*(\d+)\s*行)?/.exec(summary);
    if (match) return { logLines: Number(match[1]), ...(match[2] === undefined ? {} : { errorLines: Number(match[2]) }) };
  }
  if (row.tool === 'query_traces') {
    const match = /^(\d+)\s*条调用链(?:，其中\s*(\d+)\s*条含错误)?/.exec(summary);
    if (match) return { traces: Number(match[1]), ...(match[2] === undefined ? {} : { errorTraces: Number(match[2]) }) };
  }
  return undefined;
}

/** Preserve all distinct evidence references, including namespaced refs from merged reports. */
export function extractEvidenceRefText(text: string): { text: string; refs?: string[] } {
  const refs = new Set<string>();
  const clean = text.replace(/\s*\[((?:m\d+:)?E\d+)\]/g, (_, ref: string) => {
    refs.add(ref);
    return '';
  });
  return refs.size ? { text: clean.trim(), refs: [...refs] } : { text };
}

// Older publication receipts exposed diagnostics to the model. Strip copied diagnostics
// from stored conclusions while retaining the surrounding report prose.
export function cleanReportConclusion(text: string, warnings?: SnapshotWarning[]): string {
  const diagnostic = /\b(?:number_unverified|number_conflict|interpolation_invalid|template_data_missing|template_fallback|text_truncated|measurement could not be matched to unique evidence|written measurement conflicts with its source|kept up to \d+ characters|[\w-]+ has no compatible data; used general-analysis)\b/gi;
  let cleaned = text;
  for (const { hint } of warnings ?? []) {
    if (hint) cleaned = cleaned.replaceAll(hint, '');
  }
  cleaned = cleaned.replace(diagnostic, '');
  if (cleaned === text) return text;
  return cleaned.replace(/[ \t]*[（(\[][\s:：,，.。;；—–-]*[）)\]]/g, '')
    .replace(/[ \t]{2,}/g, ' ').replace(/[\s:：,，;；—–-]+$/g, '').trim();
}

export function legacySignalLabel(
  label: string,
  resolve: (key: string, fallback?: string, params?: Record<string, unknown>) => string,
): string {
  const match = /^(?<prefix>.* · )?(?:(?<quantile>P\d+(?:\.\d+)?) )?(?<signal>错误率|延迟|序列)(?<suffix>(?: · | #).*)?$/.exec(label);
  if (!match?.groups) return label;
  const { prefix = '', quantile, signal, suffix = '' } = match.groups;
  const key = signal === '错误率' ? 'errorRate' : signal === '序列' ? 'series' : quantile ? 'quantileLatency' : 'latency';
  return resolve(`pages.signals.${key}`, label, { prefix, quantile, suffix });
}

export function formatReportLabelParams(key: string, params: Record<string, unknown> | undefined, timezone: string | undefined) {
  if ((key === 'pages.metrics.incident_peak' || key === 'pages.metrics.latest_alert_value') &&
      typeof params?.at === 'string' && Number.isFinite(Date.parse(params.at))) {
    return { ...params, at: formatDateTime(params.at, timezone, { dateStyle: 'short', timeStyle: 'short' }) };
  }
  return params;
}

/**
 * Resolves backend-issued translation keys (`pages.*`, `investigate.systemGaps.*`,
 * `incidents.detail.timeline.code.*`) and status codes according to the current UI language,
 * falling back cleanly to literal strings for legacy snapshots.
 */
export function usePageLabels(timezone?: string, i18n?: i18nInstance) {
  const { t: tReports } = useTranslation('reports', { i18n });
  const { t: tInvestigate } = useTranslation('investigate', { useSuspense: false, i18n });
  const { t: tIncidents } = useTranslation('incidents', { useSuspense: false, i18n });

  const resolveLabel = useCallback(
    (key?: string, fallback?: string, params?: Record<string, unknown>): string => {
      if (!key) return fallback ?? '';
      if (key.startsWith('pages.')) {
        const translated = tReports(key, { ...formatReportLabelParams(key, params, timezone), defaultValue: '' });
        return translated || fallback || key;
      }
      if (key.startsWith('investigate.systemGaps.')) {
        const code = key.slice('investigate.systemGaps.'.length);
        const p = params ?? {};
        const clues = Array.isArray(p.clues)
          ? p.clues.join(tInvestigate('systemGaps.clueSeparator', { defaultValue: '; ' }))
          : undefined;
        const detail =
          code === 'draft_rejected' || code === 'check_waived'
            ? draftRejectedDetail(p, tInvestigate)
            : p.detail;
        const translated = tInvestigate(`systemGaps.${code}`, {
          ...p,
          clues,
          detail,
          defaultValue: '',
        });
        return translated || fallback || code;
      }
      if (key.startsWith('incidents.detail.timeline.code.')) {
        const code = key.slice('incidents.detail.timeline.code.'.length);
        return timelineLine(
          {
            id: 0,
            at: '',
            kind: 'system',
            actor: '',
            code,
            params: params ?? undefined,
            text: fallback ?? '',
          },
          tIncidents,
        );
      }
      const translated = tReports(key, { ...(params ?? {}), defaultValue: '' });
      return translated || fallback || key;
    },
    [tReports, tInvestigate, tIncidents, timezone],
  );

  const resolveTimelineEvent = useCallback(
    (event: {
      kind: string;
      label?: string;
      label_key?: string;
      label_params?: Record<string, unknown>;
    }, fallback?: string): string => {
      if (event.label_key) {
        const label = resolveLabel(event.label_key, event.label, event.label_params);
        if (fallback === undefined || (label && label !== event.label_key)) return label;
      }
      if (event.label && event.label !== event.label_key) return event.label;
      return tReports(`timeline.kinds.${event.kind}`, { defaultValue: fallback ?? event.kind });
    },
    [resolveLabel, tReports],
  );

  const resolveSliceLabel = useCallback(
    (key?: string, label?: string): string => {
      if (key === 'pass' || key === 'warn' || key === 'fail' || key === 'nodata') {
        const insp = tReports(`pages.inspection.${key}`, { defaultValue: '' });
        if (insp) return insp;
        return tReports(`table.values.${key}`, { defaultValue: label || key });
      }
      if (key) {
        return tReports(`table.values.${key}`, { defaultValue: label || key });
      }
      return label || '—';
    },
    [tReports],
  );

  return { resolveLabel, resolveTimelineEvent, resolveSliceLabel };
}

/** Columns kept on one line in report tables, when every cell in them is short enough to. */
const NOWRAP_TABLE_COLS = new Set([
  'at',
  'finished_at',
  'due',
  'kind',
  'type',
  'status',
  'previous_status',
  'change',
  'owner',
  'object',
  'severity',
  'level',
  'postmortem',
]);
/** Visual length (CJK counts 2) past which a cell wraps even in a one-line column. */
const NOWRAP_MAX_LENGTH = 24;

/** 1-based indexes of the columns to keep on one line, as the space-separated data-nowrap-cols value. */
export function nowrapTableColumns(columns: { key: string }[] | undefined, rows: Record<string, unknown>[] | undefined): string {
  return (columns ?? [])
    .map((col, idx) => {
      if (!NOWRAP_TABLE_COLS.has(col.key)) return '';
      const long = (rows ?? []).some(row => {
        const value = row[col.key];
        return typeof value === 'string' && labelVisualLength(value) > NOWRAP_MAX_LENGTH;
      });
      return long ? '' : String(idx + 1);
    })
    .filter(Boolean)
    .join(' ');
}
