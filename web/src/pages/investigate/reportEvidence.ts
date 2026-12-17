import type { QueryClient } from '@tanstack/react-query';
import i18n from '../../i18n';
import { api } from '../../lib/api';
import type { Step } from '../assistant/types';
import type { EvidenceItem } from '../evidence/EvidenceDrawer';
import type { Evidence } from './api';

export interface EvidenceRecord {
  step: Pick<Step, 'id' | 'ref' | 'name' | 'arguments' | 'duration_ms' | 'status' | 'summary' |
    'result' | 'full_result' | 'concluded' | 'redacted' | 'truncated'> & { started_at?: string; error?: string };
  availability: 'full' | 'truncated' | 'summary';
}

// The report and the archived call are the identity, even when two refs reuse the same call.
// Only keep the payload while the reader is open. Concurrent drawers share an in-flight request.
export const evidenceQuery = (reportId: number, stepId: number) => ({
  queryKey: ['investigate', 'evidence', reportId, stepId],
  queryFn: async () => {
    const record = await api<EvidenceRecord>(`/investigations/${reportId}/evidence/${stepId}`);
    if (record?.step?.id !== stepId || !['full', 'truncated', 'summary'].includes(record.availability)) {
      throw new Error(i18n.t('investigate:stepMissing'));
    }
    return record;
  },
  retry: false,
  staleTime: Infinity,
  gcTime: 0,
});

export function evidenceRecord(ref: string, step: EvidenceRecord['step'], item?: Evidence, citedText?: string, availability?: EvidenceRecord['availability']): EvidenceItem {
  // A trace search returns a JSON object. Some older records repeat the finding in the result field.
  const summaryOnly = availability === 'summary' || (step.name === 'query_traces' && !step.full_result &&
    !step.truncated && step.status === 'ok' && !!step.summary && step.result === step.summary && !step.result.trimStart().startsWith('{'));
  return {
    ref, stepId: step.id, tool: step.name, args: step.arguments, at: step.started_at ?? '',
    durationMs: step.duration_ms, status: step.status, redacted: step.redacted,
    truncated: availability ? availability === 'truncated' : step.truncated,
    summaryOnly,
    summary: item?.finding || step.summary || step.error || '',
    result: summaryOnly ? undefined : step.full_result || (step.concluded ? undefined : step.result) || step.error || undefined,
    conclusion: step.concluded ? step.result : undefined,
    citedText: citedText || item?.finding,
    source: item?.source,
  };
}

export function reportCitation(client: QueryClient, reportId: number, item: Evidence, citedText?: string): EvidenceItem {
  return {
    ref: item.ref, stepId: item.step_id, tool: item.tool, args: null, status: 'unknown', at: '', durationMs: 0,
    summary: item.finding, citedText: citedText || item.finding, source: item.source, summaryOnly: !item.step_id,
    loadFull: item.step_id > 0 ? async () => {
      const { step, availability } = await client.fetchQuery(evidenceQuery(reportId, item.step_id));
      return evidenceRecord(item.ref, step, item, citedText, availability);
    } : undefined,
  };
}
