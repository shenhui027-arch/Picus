import { useCallback } from 'react';
import { useTranslation } from 'react-i18next';
import { timelineLine } from '../incidents/timeline';
import { draftRejectedDetail } from '../investigate/draftProblems';

/**
 * Resolves backend-issued translation keys (`pages.*`, `investigate.systemGaps.*`,
 * `incidents.detail.timeline.code.*`) and status codes according to the current UI language,
 * falling back cleanly to literal strings for legacy snapshots.
 */
export function usePageLabels() {
  const { t: tReports } = useTranslation('reports');
  const { t: tInvestigate } = useTranslation('investigate', { useSuspense: false });
  const { t: tIncidents } = useTranslation('incidents', { useSuspense: false });

  const resolveLabel = useCallback(
    (key?: string, fallback?: string, params?: Record<string, unknown>): string => {
      if (!key) return fallback ?? '';
      if (key.startsWith('pages.')) {
        const translated = tReports(key, { ...(params ?? {}), defaultValue: '' });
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
    [tReports, tInvestigate, tIncidents],
  );

  const resolveTimelineEvent = useCallback(
    (event: {
      kind: string;
      label?: string;
      label_key?: string;
      label_params?: Record<string, unknown>;
    }): string => {
      if (event.label_key) {
        return resolveLabel(event.label_key, event.label, event.label_params);
      }
      if (event.label) return event.label;
      return tReports(`timeline.kinds.${event.kind}`, { defaultValue: event.kind });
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
