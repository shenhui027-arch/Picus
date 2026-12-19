import { useState } from 'react';
import { useTranslation } from 'react-i18next';
import { Button, Input, Textarea } from '../../ui';
import { RefutationResult } from '../reports/blocks/CoreBlocks';
import type { ManualCauseInput, Report } from './api';
import { InvestigateCitationChip } from './EvidenceChips';
import { useSiteTimes } from './RcaEvidence';
import { Truncated } from './Truncated';

type ReviewProps = {
  report: Report;
  cited: string[];
  systemGaps: string[];
  decision: 'confirm' | 'reject' | 'manual';
  pending: boolean;
  error: string | null;
  onSubmit: (input: ManualCauseInput) => void;
  onCancel: () => void;
};

export function ReviewForm({ report, cited, systemGaps, decision, pending, error, onSubmit, onCancel }: ReviewProps) {
  const { t } = useTranslation('investigate');
  const siteTimes = useSiteTimes();
  const [note, setNote] = useState('');
  const [rootCause, setRootCause] = useState('');
  const [object, setObject] = useState('');
  const manual = decision === 'manual';
  const canSubmit = !pending && (!manual || Boolean(rootCause.trim()));
  const evidence = (report.evidence ?? []).map((item, index) => ({ ...item, index }));
  const citedEvidence = evidence.filter(item => cited.includes(item.ref));
  const examples = citedEvidence.length ? citedEvidence : evidence.slice(0, 3);
  const gaps = report.gaps ?? [];
  const checks = report.refutation_checks ?? [];
  const hasCause = Boolean(report.root_cause?.trim());

  return (
    <form
      className="flex min-h-0 min-w-0 flex-col gap-3 text-[13px] leading-5 [overflow-wrap:anywhere]"
      onSubmit={event => {
        event.preventDefault();
        if (canSubmit) onSubmit({ root_cause: rootCause.trim(), object: object.trim(), note: note.trim() });
      }}
    >
      {manual ? (
        <>
          <Textarea data-autofocus required value={rootCause} onChange={event => setRootCause(event.target.value)} maxLength={2000} aria-label={t('review.manualCause')} placeholder={t('review.manualCause')} />
          <Input value={object} onChange={event => setObject(event.target.value)} maxLength={200} aria-label={t('review.manualObject')} placeholder={t('review.manualObject')} />
        </>
      ) : (
        <div className="review-details ui-scroll" tabIndex={0} role="region" aria-label={t('evidence')}>
          <div className="rounded-lg bg-panel-2 px-3 py-2.5">
            {report.object && <code className="mb-1 block text-xs text-code-fg">{report.object}<Truncated report={report} field="object" /></code>}
            <p className="m-0 whitespace-pre-wrap font-medium">
              {siteTimes(hasCause ? report.root_cause : report.no_fault)}
              <Truncated report={report} field={hasCause ? 'root_cause' : 'no_fault'} />
            </p>
          </div>
          <section>
            <h3 className="mb-1 font-semibold">
              {t(citedEvidence.length ? 'review.cited' : 'evidence')}
              <span className="ms-2 text-xs font-normal tabular-nums text-muted">{examples.length} / {evidence.length}</span>
              <Truncated report={report} field="evidence" />
            </h3>
            {!examples.length && <p className="m-0 text-warn">{t('noEvidence')}</p>}
            {examples.map(item => (
              <div key={item.index} className="flex items-baseline gap-2 py-0.5">
                <span className="shrink-0 whitespace-nowrap"><InvestigateCitationChip code={item.ref} /></span>
                <span className="min-w-0 whitespace-pre-wrap">
                  {item.origin === 'draft' && <span className="me-1 text-warn">{t('evidenceDraft')}</span>}
                  {siteTimes(item.finding)}<Truncated report={report} field={`evidence[${item.index}].finding`} />
                </span>
              </div>
            ))}
          </section>
          {(checks.length > 0 || report.refutation) && (
            <section>
              <h3 className="mb-1 font-semibold">{t('panel.refutationChecks')}</h3>
              {checks.length ? checks.map((check, index) => (
                <div className="flex items-start gap-2 py-0.5" key={index}>
                  <RefutationResult result={check.result === 'held' ? 'pass' : check.result === 'refuted' ? 'fail' : 'unknown'} />
                  <span className="min-w-0">{siteTimes(check.check)} {check.refs?.join(' ')}</span>
                </div>
              )) : <p className="m-0 whitespace-pre-wrap">{siteTimes(report.refutation)}<Truncated report={report} field="refutation" /></p>}
            </section>
          )}
          {(gaps.length > 0 || systemGaps.length > 0) && (
            <section>
              <h3 className="mb-1 font-semibold text-warn">
                {t('panel.gapsFold', { count: gaps.length + systemGaps.length })}
                <Truncated report={report} field="gaps" />
              </h3>
              <ul className="m-0 flex list-disc flex-col gap-1 pl-5 marker:text-warn">
                {gaps.map((gap, index) => <li key={index}>{siteTimes(gap)}<Truncated report={report} field={`gaps[${index}]`} /></li>)}
                {systemGaps.map((gap, index) => <li key={`system-${index}`}>{gap}</li>)}
              </ul>
            </section>
          )}
          {Boolean(report.actions?.length) && (
            <section>
              <h3 className="mb-1 font-semibold">{t('panel.suggestions')}<Truncated report={report} field="actions" /></h3>
              <ul className="m-0 flex list-disc flex-col gap-1 pl-5 text-muted">
                {report.actions?.map((action, index) => (
                  <li key={index}>{action.title}<Truncated report={report} field={`actions[${index}].title`} /></li>
                ))}
              </ul>
            </section>
          )}
        </div>
      )}
      <Textarea className="shrink-0 resize-none" rows={2} value={note} onChange={event => setNote(event.target.value)} maxLength={500} aria-label={t('review.note')} placeholder={t('review.note')} />
      {error && <p role="alert" className="m-0 text-bad">{error}</p>}
      <div className="flex shrink-0 flex-wrap justify-end gap-2">
        <Button disabled={pending} onClick={onCancel}>{t('review.cancel')}</Button>
        <Button type="submit" variant={decision === 'reject' ? 'danger' : 'primary'} loading={pending} disabled={!canSubmit}>
          {t(manual ? 'review.manualSubmit' : decision === 'reject' ? 'review.rejectSubmit' : 'review.confirmSubmit')}
        </Button>
      </div>
    </form>
  );
}
