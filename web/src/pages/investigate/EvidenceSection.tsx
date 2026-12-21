import { useQuery } from '@tanstack/react-query';
import { ChevronRight } from 'lucide-react';
import { memo, useEffect, useRef, useState } from 'react';
import { useTranslation } from 'react-i18next';
import { Link } from 'react-router';
import { BlockError, Dialog, DialogContent, DialogTrigger, SkeletonRows, StatusDot, Tooltip, type Tone } from '../../ui';
import { prefersReducedMotion } from '../../ui/chart/theme';
import { cx } from '../../ui/cx';
import { useToolDisplayName } from '../assistant/toolDisplay';
import { EvidenceContent, EvidenceTitle } from '../evidence/EvidenceDrawer';
import { BlockFold } from '../reports/blocks/RichText';
import type { Evidence, Report } from './api';
import { InvestigateCitationChip } from './EvidenceChips';
import { LogEvidence } from './LogEvidence';
import { RcaEvidence, useSiteTimes } from './RcaEvidence';
import { evidenceQuery, evidenceRecord } from './reportEvidence';
import { QuietMark, Truncated } from './Truncated';

function StepDetail({ reportId, item }: { reportId: number; item: Evidence }) {
  const { t } = useTranslation('investigate');
  const record = useQuery(evidenceQuery(reportId, item.step_id));
  if (record.isPending) return <SkeletonRows rows={2} label={t('stepsLoading')} />;
  if (record.isError) return (
    <BlockError message={t('stepsFailed', { message: record.error.message })} retryLabel={t('retry')} onRetry={() => void record.refetch()} className="px-0 py-2" />
  );
  const { step, availability } = record.data;
  return (
    <EvidenceContent item={evidenceRecord(item.ref, step, item, undefined, availability)}>
      {availability !== 'summary' && <LogEvidence step={step} />}
      {availability !== 'summary' && <RcaEvidence step={step} />}
      {step.error && step.result && <p role="alert" className="m-0 text-[13px] text-bad-text">{step.error}</p>}
    </EvidenceContent>
  );
}

export type EvidenceState = 'abnormal' | 'normal' | 'empty' | 'unknown';
type EvidenceEntry = { item: Evidence; index: number; state: EvidenceState };

const evidenceTone: Record<EvidenceState, Tone> = {
  abnormal: 'bad',
  normal: 'ok',
  empty: 'neutral',
  unknown: 'neutral',
};

function EvidenceRows({
  report,
  entries,
  highlightedRef,
}: {
  report: Report;
  entries: EvidenceEntry[];
  highlightedRef: { ref: string } | null;
}) {
  const { t } = useTranslation('investigate');
  const readableTool = useToolDisplayName();
  const { t: tReports } = useTranslation('reports');
  const siteTimes = useSiteTimes();
  const target = useRef<HTMLButtonElement>(null);
  const [inspecting, setInspecting] = useState<number | null>(null);
  useEffect(() => {
    // A cited row can mount after its group or the snapshot has finished loading.
    const button = target.current;
    if (!button) return;
    const frame = requestAnimationFrame(() => {
      button.focus({ preventScroll: true });
      setInspecting(Number(button.value));
      button.scrollIntoView({ behavior: prefersReducedMotion() ? 'auto' : 'smooth', block: 'center' });
    });
    return () => cancelAnimationFrame(frame);
  }, [highlightedRef]);

  return (
    <ol className="investigation-evidence">
      {entries.map(({ item, index, state }) => {
        const isHighlighted = item.ref === highlightedRef?.ref;
        const toolLabel = readableTool(item.tool);
        const findingText = siteTimes(item.finding);

        return (
          <li
            key={`${item.ref}-${index}`}
            id={`evidence-row-${index}`}
            className={cx('investigation-evidence-row', isHighlighted && 'bg-selected')}
          >
            <div className="investigation-evidence-meta">
              {item.ref && <InvestigateCitationChip code={item.ref} citedText={findingText} />}
            </div>
            <Dialog open={inspecting === index} onOpenChange={open => setInspecting(open ? index : null)}>
              <DialogTrigger asChild>
                <button
                  type="button"
                  value={index}
                  ref={isHighlighted ? target : undefined}
                  className="investigation-evidence-toggle"
                >
                  <span className="flex min-w-0 flex-wrap items-center gap-x-2 text-[13px] font-medium leading-[22px] text-muted">
                    <Tooltip content={tReports('evidence.state.' + state)}>
                      <span className="inline-flex items-center gap-1 text-xs">
                        <StatusDot tone={evidenceTone[state]} size="sm" />
                        <span className={state === 'abnormal' ? 'text-bad-text' : 'sr-only'}>{tReports('evidence.state.' + state)}</span>
                      </span>
                    </Tooltip>
                    <Tooltip content={item.tool} disabled={toolLabel === item.tool}>
                      <span className={cx('min-w-0', toolLabel === item.tool && 'font-mono')}>{toolLabel}</span>
                    </Tooltip>
                  </span>
                  <span className="investigation-finding-text line-clamp-2 print:line-clamp-none">
                    {findingText || tReports('evidence.noFinding')}
                  </span>
                  <ChevronRight size={15} aria-hidden className="shrink-0 text-dim" />
                </button>
              </DialogTrigger>
              <DialogContent size="xl" className="investigation-dialog" title={<EvidenceTitle item={item} />}>
                <div className="investigation-dialog-body ui-scroll">
                  {item.step_id > 0 ? <StepDetail reportId={report.id} item={item} /> : (
                    <>
                      <p>{findingText}</p>
                      <p className="mt-2 text-[13px] text-warn">{tReports('blocks.summaryOnly')} · {t('stepMissing')}</p>
                    </>
                  )}
                </div>
              </DialogContent>
            </Dialog>
            <div className="col-span-full flex flex-wrap gap-1.5 pt-1 empty:hidden [&>span]:ml-0">
              {item.origin === 'draft' && <QuietMark label={t('evidenceDraft')} hint={t('evidenceDraftHint')} />}
              <Truncated report={report} field={`evidence[${index}].finding`} />
            </div>
            {item.source && (
              <Link to={item.source.link} target="_blank" rel="noreferrer" className="motion-fast col-span-full self-start text-xs text-muted no-underline transition-colors hover:text-accent-fg">
                {t('evidenceSource', { title: item.source.title })}{item.source.heading && ` › ${item.source.heading}`}
              </Link>
            )}
          </li>
        );
      })}
    </ol>
  );
}

export const EvidenceSection = memo(function EvidenceSection({
  report,
  items,
  stateMap,
  highlightedRef,
}: {
  report: Report;
  items: Evidence[];
  stateMap: Map<string, EvidenceState>;
  highlightedRef: { ref: string } | null;
}) {
  const { t } = useTranslation('investigate');
  const primary: EvidenceEntry[] = [];
  const normal: EvidenceEntry[] = [];
  const empty: EvidenceEntry[] = [];
  items.forEach((item, index) => {
    const state = stateMap.get(item.ref) ?? 'unknown';
    const group = state === 'normal' ? normal : state === 'empty' ? empty : primary;
    // Citations and truncation markers refer to the original evidence index.
    group.push({ item, index, state });
  });

  const targetState = highlightedRef && stateMap.get(highlightedRef.ref);

  return (
    <div className="flex flex-col gap-1">
      {primary.length > 0 && (
        <EvidenceRows report={report} entries={primary} highlightedRef={highlightedRef} />
      )}
      {normal.length > 0 && (
        <BlockFold
          borderless
          title={t('panel.normalEvidence', { count: normal.length })}
          tone="ok"
          openRequest={targetState === 'normal' ? highlightedRef : null}
        >
          <EvidenceRows report={report} entries={normal} highlightedRef={highlightedRef} />
        </BlockFold>
      )}
      {empty.length > 0 && (
        <BlockFold
          borderless
          title={t('panel.emptyEvidence', { count: empty.length })}
          openRequest={targetState === 'empty' ? highlightedRef : null}
        >
          <EvidenceRows report={report} entries={empty} highlightedRef={highlightedRef} />
        </BlockFold>
      )}
    </div>
  );
});
