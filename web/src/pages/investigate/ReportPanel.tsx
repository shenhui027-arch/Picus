import { useQuery, useQueryClient } from '@tanstack/react-query';
import type { TFunction } from 'i18next';
import { ChevronLeft, ChevronRight, ChevronUp, CircleCheck, CircleX, ExternalLink, Loader, LoaderCircle, Network, Terminal } from 'lucide-react';
import { memo, Suspense, useCallback, useEffect, useId, useMemo, useRef, useState, type ReactNode } from 'react';
import { Trans, useTranslation } from 'react-i18next';
import { Link, useLocation, useNavigate } from 'react-router';
import { lazyRetry } from '../../app/ErrorBoundary';
import { PicusMark } from '../../app/PicusMark';
import type { Coded } from '../../lib/coded';
import { formatClock, formatPercent } from '../../lib/format';
import { useCanOperate, useIsAdmin, useTimezone } from '../../lib/session';
import { formatTokens } from '../../lib/tokens';
import {
  Ago,
  Badge,
  BlockError,
  Button,
  CopyButton,
  EmptyState,
  Expand,
  IconButton,
  Input,
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
  SkeletonRows,
  StatusDot,
  TagCell,
  Tooltip,
  type Tone,
} from '../../ui';
import { buttonClass } from '../../ui/Button';
import { prefersReducedMotion } from '../../ui/chart/theme';
import { cx } from '../../ui/cx';
import { ModelCalls } from '../assistant/ModelCalls';
import { failureText, retryParams } from '../assistant/retry';
import { useToolDisplayName } from '../assistant/toolDisplay';
import { EvidenceContent, type EvidenceItem } from '../evidence/EvidenceDrawer';
import { EvidenceReader } from '../evidence/EvidenceReader';
import { ReportFeedback } from '../feedback/FeedbackButtons';
import { usePageBySource } from '../reports/api';
import { ReportLanguageBadge } from '../reports/ReportLanguageBadge';
import { KvBlock, RefutationResult } from '../reports/blocks/CoreBlocks';
import { localizeSnapshotBlocks, PageBlockCard } from '../reports/blocks/PageView';
import { usePageLabels } from '../reports/labels';
import { Disclosure, FactList } from '../../../packages/ui/src/detail';
import { NextCheck } from './NextCheck';
import { investigationLabel, reportTone } from './reportTone';
import './investigation.css';
import { BlockFold, PageRenderContext, type RefSourceMeta } from '../reports/blocks/RichText';
import { TimelineBlock, TopologyBlock } from '../reports/blocks/VisualBlocks';
import { extractInlineRefs } from '../reports/format';
import type {
  EvidenceBlockData,
  KvBlockData,
  TimelineBlockData,
  TopologyBlockData,
} from '../reports/types';
import {
  fetchReportStep,
  fetchReportThinking,
  isActive,
  useIncidentReports,
  useLatestStep,
  useRecordRootCause,
  useReport,
  useReview,
  useRunInvestigation,
  useSteerInvestigation,
  useStepPages,
  useUnreview,
  type ActionKind,
  type ActionResult,
  type AutoState,
  type Evidence,
  type HistoryEntry,
  type ManualCauseInput,
  type Report,
} from './api';
import { CompareEvidence } from './CompareEvidence';
import { draftRejectedDetail } from './draftProblems';
import { CitedText, InvestigateCitationChip, InvestigateEvidenceContext, InvestigateRefChips } from './EvidenceChips';
import { formatSpan, formatWindow, useNow } from './format';
import { LogEvidence, parseStep } from './LogEvidence';
import { pastCasesOf } from './pastCaseData';
import { PastCases } from './PastCases';
import { CandidateLink, RcaCandidates, RcaEvidence, type CandidatesData } from './RcaEvidence';
import { RelatedAlerts } from './Related';
import { evidenceQuery, evidenceRecord, reportCitation } from './reportEvidence';
import { reportAddress } from './reportAddress';
import { QuietMark, Truncated } from './Truncated';

const ProcessTurns = lazyRetry(async () => ({ default: (await import('./ProcessTurns')).ProcessTurns }));

function useReason() {
  const { t } = useTranslation('investigate', { keyPrefix: 'reason' });
  const { t: tAssistant } = useTranslation('assistant');
  const { t: tLlm } = useTranslation('llm', { useSuspense: false });
  return (report: Report) => {
    const params = report.reason_params ?? {};
    const fallback = report.status === 'failed' ? t('failed.run_failed') : report.status === 'inconclusive' ? t('inconclusive.other') : '';
    const context = typeof params.variant === 'string' ? params.variant : undefined;
    const text = failureText(tLlm, tAssistant, report.reason_code, params, fallback, code => t(`${report.status}.${code}`, { ...params, context, defaultValue: fallback }));
    const requeued = params.requeued;
    return typeof requeued === 'number' && requeued > 0 && text ? text + t('requeued', { count: requeued }) : text;
  };
}

function systemGapText(gap: Coded, t: TFunction<'investigate'>): string {
  const params = gap.params ?? {};
  const clues = Array.isArray(params.clues) ? params.clues.join(t('systemGaps.clueSeparator')) : undefined;
  const detail = gap.code === 'draft_rejected' || gap.code === 'check_waived' ? draftRejectedDetail(params, t) : params.detail;
  return t(`systemGaps.${gap.code}`, { ...params, clues, detail, defaultValue: gap.code });
}

function admittedNote(report: Report, t: TFunction<'investigate'>): string {
  const params: Record<string, unknown> = report.reason_params ?? {};
  switch (params.admitted) {
    case 'impact_severity': {
      const path = (params.impact as { path?: unknown } | null | undefined)?.path;
      return t('group.admitted.impact_severity', { path: Array.isArray(path) ? path.join(' → ') : '' });
    }
    case 'impact_objects':
      return t('group.admitted.impact_objects', { objects: params.objects });
    case 'persist_after':
      return t('group.admitted.persist_after', { incident: params.persisted, minutes: params.persist_minutes });
    case 'escalated':
      return t('group.admitted.escalated', { report: params.escalated_from, incident: params.escalated_by });
  }
  return '';
}

function InvestigatingProgress({
  retry,
  pages,
  showProcess,
  onToggleProcess,
}: {
  retry: Report['retry'];
  pages: ReturnType<typeof useStepPages>;
  showProcess: boolean;
  onToggleProcess: () => void;
}) {
  const { t } = useTranslation('investigate');
  const { t: tAssistant } = useTranslation('assistant');
  const toolDisplay = useToolDisplayName();

  const allSteps = pages.data?.steps ?? [];
  const calls = allSteps.filter(step => step.kind === 'tool' || step.kind === 'delegate');
  const runningCalls = calls.filter(step => step.status === 'running');
  const completedCount = calls.filter(step => step.status !== 'running').length;
  const failedCount = calls.filter(step => step.status === 'error' || step.status === 'denied').length;
  const latestRunning = runningCalls[runningCalls.length - 1] ?? null;
  const recentCalls = calls.slice(-3);

  const primaryLabel = retry
    ? tAssistant('notices.model_retry', retryParams(retry))
    : latestRunning
      ? `${t('progress.runningStep', { name: toolDisplay(latestRunning.name, latestRunning.kind === 'delegate') })}${runningCalls.length > 1 ? ` (+${runningCalls.length - 1})` : ''}`
      : t('investigatingNote');

  return (
    <div
      key={retry ? `retry-${retry.attempt}` : 'working'}
      role="status"
      className={cx('ui-reveal', retry && 'text-warn')}
    >
      <div className="flex flex-wrap items-center gap-x-2.5 gap-y-1 text-[13px]">
        <LoaderCircle size={14} aria-hidden className={cx('shrink-0 animate-spin', retry ? 'text-warn' : 'text-accent-fg')} />
        <span className={cx('min-w-0 flex-1 truncate font-medium', retry ? 'text-warn' : 'text-fg')}>
          {primaryLabel}
        </span>
        {calls.length > 0 && (
          <span className="flex shrink-0 items-center gap-2 text-xs tabular-nums">
            <span className="text-muted">
              {t(pages.hasEarlier ? 'progress.loadedCompletedSteps' : 'progress.completedSteps', { count: completedCount })}
            </span>
            {failedCount > 0 && (
              <span className="inline-flex items-center gap-1 text-bad-text">
                <StatusDot tone="bad" size="xs" />
                {t('progress.failedSteps', { count: failedCount })}
              </span>
            )}
          </span>
        )}
      </div>

      {!retry && pages.error && !pages.data ? (
        <p className="m-0 mt-2 pl-[22px] text-xs text-bad-text">{t('stepsFailed', { message: pages.error.message })}</p>
      ) : !retry && calls.length === 0 && (
        <div className="mt-2 flex flex-wrap items-center justify-between gap-2 pl-[22px]">
          <span className="text-xs text-dim">{t(pages.isPending ? 'stepsLoading' : 'progress.noCalls')}</span>
          <span aria-hidden className="ui-skeleton h-1.5 w-28 rounded-full" />
        </div>
      )}

      {!showProcess && recentCalls.length > 0 && (
        <div className="mt-2 flex flex-col gap-1 border-t border-panel-2/80 pt-2 pl-[22px] text-xs">
          {recentCalls.map(call => {
            const callFailed = call.status === 'error' || call.status === 'denied';
            const callSummary = callFailed ? call.error || call.summary : call.summary;
            return (
              <div key={call.id} className="flex min-w-0 items-center gap-1.5">
                {call.status === 'running' ? (
                  <LoaderCircle size={11} aria-hidden className="shrink-0 animate-spin text-accent-fg" />
                ) : callFailed ? (
                  <CircleX size={11} aria-hidden className="shrink-0 text-bad" />
                ) : (
                  <CircleCheck size={11} aria-hidden className="shrink-0 text-ok" />
                )}
                <Tooltip content={call.name}>
                  <span className="shrink-0 font-medium text-muted">
                    {toolDisplay(call.name, call.kind === 'delegate')}
                  </span>
                </Tooltip>
                {callSummary && <span className="min-w-0 flex-1 truncate text-dim">{callSummary}</span>}
                {call.status !== 'running' && call.duration_ms >= 100 && (
                  <span className="shrink-0 font-mono tabular-nums text-dim">{formatSpan(call.duration_ms)}</span>
                )}
              </div>
            );
          })}
          {calls.length > 3 && (
            <button
              type="button"
              onClick={onToggleProcess}
              className="mt-0.5 self-start text-xs font-medium text-accent-fg hover:underline"
            >
              {t('progress.showAllProcess')}
            </button>
          )}
        </div>
      )}
    </div>
  );
}

function SteerBox({ reportId }: { reportId: number }) {
  const { t } = useTranslation('investigate');
  const [clue, setClue] = useState('');
  const [sent, setSent] = useState(0);
  const steer = useSteerInvestigation(reportId);
  return (
    <form
      className="flex flex-col gap-1.5"
      onSubmit={event => {
        event.preventDefault();
        const content = clue.trim();
        if (content === '') return;
        steer.mutate(content, { onSuccess: () => { setClue(''); setSent(n => n + 1); } });
      }}
    >
      <div className="flex gap-2">
        <Input value={clue} onChange={event => setClue(event.target.value)} maxLength={2000} aria-label={t('steer.label')} placeholder={t('steer.placeholder')} />
        <Button type="submit" disabled={steer.isPending || clue.trim() === ''}>{t('steer.send')}</Button>
      </div>
      {steer.isError ? (
        <p role="alert" className="m-0 text-[13px] text-bad-text">{steer.error.message}</p>
      ) : sent > 0 && (
        <p key={sent} role="status" className="ui-reveal m-0 text-[13px] text-muted">{t('steer.sent')}</p>
      )}
    </form>
  );
}

const actionTone: Record<ActionKind, Tone> = { readonly: 'ok', approval: 'bad', ticket: 'warn' };

function agreementShown(report: Report): boolean {
  return report.rca_agreement === 'top' || report.rca_agreement === 'lower' || report.rca_agreement === 'outside';
}

function Agreement({ report }: { report: Report }) {
  const { t } = useTranslation('investigate');
  if (!agreementShown(report)) return null;
  const agreement = report.rca_agreement as 'top' | 'lower' | 'outside';
  const label = t(`agreement.${agreement}`);
  const hint = t(`agreement.${agreement}Hint`);
  const pick = agreement !== 'top' && report.rca_top_object ? t('agreement.topPick', { object: report.rca_top_object }) : '';
  return (
    <Tooltip content={pick ? <span className="flex flex-col gap-0.5"><span>{hint}</span><span>{pick}</span></span> : hint}>
      <span tabIndex={0} className="inline-flex rounded">
        <Badge tone={agreement === 'top' ? 'ok' : 'warn'}>{label}</Badge>
      </span>
    </Tooltip>
  );
}

function Heading({ children }: { children: ReactNode }) {
  return <h3 className="investigation-heading">{children}</h3>;
}

function StepDetail({ reportId, item }: { reportId: number; item: Evidence }) {
  const { t } = useTranslation('investigate');
  const record = useQuery(evidenceQuery(reportId, item.step_id));
  if (record.isPending) return <SkeletonRows rows={2} label={t('stepsLoading')} />;
  if (record.isError) return (
    <BlockError message={t('stepsFailed', { message: record.error.message })} retryLabel={t('retry')} onRetry={() => void record.refetch()} className="px-0 py-2" />
  );
  const { step, availability } = record.data;
  return (
    <EvidenceContent compact item={evidenceRecord(item.ref, step, item, undefined, availability)}>
      {availability !== 'summary' && <LogEvidence step={step} />}
      {availability !== 'summary' && <RcaEvidence step={step} />}
      {step.error && step.result && <p role="alert" className="m-0 text-[13px] text-bad-text">{step.error}</p>}
    </EvidenceContent>
  );
}

type EvidenceState = 'abnormal' | 'normal' | 'empty' | 'unknown';

const evidenceTone: Record<EvidenceState, Tone> = {
  abnormal: 'bad',
  normal: 'ok',
  empty: 'neutral',
  unknown: 'neutral',
};

function EvidenceRows({
  report,
  entries,
  open,
  highlightedRef,
  onToggle,
}: {
  report: Report;
  entries: { item: Evidence; index: number; state: EvidenceState }[];
  open: Set<number>;
  highlightedRef: { ref: string } | null;
  onToggle: (index: number) => void;
}) {
  const { t } = useTranslation('investigate');
  const readableTool = useToolDisplayName();
  const { t: tReports } = useTranslation('reports');
  const target = useRef<HTMLButtonElement>(null);
  useEffect(() => {
    // A cited row can mount after its group or the snapshot has finished loading.
    const button = target.current;
    if (!button) return;
    const frame = requestAnimationFrame(() => {
      button.focus({ preventScroll: true });
      button.scrollIntoView({ behavior: prefersReducedMotion() ? 'auto' : 'smooth', block: 'center' });
    });
    return () => cancelAnimationFrame(frame);
  }, [highlightedRef]);

  return (
    <ol className="investigation-evidence">
      {entries.map(({ item, index, state }) => {
        const expanded = open.has(index);
        const isHighlighted = item.ref === highlightedRef?.ref;
        const toolLabel = readableTool(item.tool);

        return (
          <li
            key={`${item.ref}-${index}`}
            id={`evidence-row-${index}`}
            className={cx('investigation-evidence-row', isHighlighted && 'bg-selected')}
          >
            <div className="investigation-evidence-meta">
              {item.ref && <InvestigateCitationChip code={item.ref} citedText={item.finding} />}
            </div>
            <button
              type="button"
              ref={isHighlighted ? target : undefined}
              aria-expanded={expanded}
              aria-controls={`evidence-detail-${index}`}
              onClick={() => onToggle(index)}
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
              <span className={cx('investigation-finding-text', !expanded && 'line-clamp-2 print:line-clamp-none')}>
                {item.finding || tReports('evidence.noFinding')}
              </span>
              <ChevronRight size={15} aria-hidden className={cx('motion-base mt-1 shrink-0 text-muted transition-transform', expanded && 'rotate-90')} />
            </button>
            <div className="col-span-full flex flex-wrap gap-1.5 pt-1 empty:hidden [&>span]:ml-0">
              {item.origin === 'draft' && <QuietMark label={t('evidenceDraft')} hint={t('evidenceDraftHint')} />}
              <Truncated report={report} field={`evidence[${index}].finding`} />
            </div>
            {item.source && (
              <Link to={item.source.link} target="_blank" rel="noreferrer" className="motion-fast col-span-full self-start text-xs text-muted no-underline transition-colors hover:text-accent-fg">
                {t('evidenceSource', { title: item.source.title })}{item.source.heading && ` › ${item.source.heading}`}
              </Link>
            )}
            <div className="col-span-full min-w-0">
              <Expand id={`evidence-detail-${index}`} open={expanded}>
                <div className="my-1 min-w-0 rounded-lg bg-bg px-2 py-2 @[540px]:px-3">
                  {expanded && (item.step_id > 0
                    ? <StepDetail reportId={report.id} item={item} />
                    : <p className="m-0 text-[13px] text-warn">{tReports('blocks.summaryOnly')} · {t('stepMissing')}</p>)}
                </div>
              </Expand>
            </div>
          </li>
        );
      })}
    </ol>
  );
}

const EvidenceSection = memo(function EvidenceSection({
  report,
  items,
  stateMap,
  open,
  highlightedRef,
  onToggle,
}: {
  report: Report;
  items: Evidence[];
  stateMap: Map<string, EvidenceState>;
  open: Set<number>;
  highlightedRef: { ref: string } | null;
  onToggle: (index: number) => void;
}) {
  const { t } = useTranslation('investigate');
  const indexed = items.map((item, index) => ({
    item,
    index,
    state: (stateMap.get(item.ref) ?? 'unknown') as EvidenceState,
  }));
  const primary = indexed.filter(e => e.state !== 'normal' && e.state !== 'empty');
  const normal = indexed.filter(e => e.state === 'normal');
  const empty = indexed.filter(e => e.state === 'empty');

  const targetState = highlightedRef && stateMap.get(highlightedRef.ref);

  return (
    <div className="flex flex-col gap-1">
      {primary.length > 0 && (
        <EvidenceRows
          report={report}
          entries={primary}
          open={open}
          highlightedRef={highlightedRef}
          onToggle={onToggle}
        />
      )}
      {normal.length > 0 && (
        <BlockFold
          borderless
          title={t('panel.normalEvidence', { count: normal.length })}
          tone="ok"
          openRequest={targetState === 'normal' ? highlightedRef : null}
        >
          <EvidenceRows
            report={report}
            entries={normal}
            open={open}
            highlightedRef={highlightedRef}
            onToggle={onToggle}
          />
        </BlockFold>
      )}
      {empty.length > 0 && (
        <BlockFold
          borderless
          title={t('panel.emptyEvidence', { count: empty.length })}
          openRequest={targetState === 'empty' ? highlightedRef : null}
        >
          <EvidenceRows
            report={report}
            entries={empty}
            open={open}
            highlightedRef={highlightedRef}
            onToggle={onToggle}
          />
        </BlockFold>
      )}
    </div>
  );
});

function Process({ reportId, pages, active }: { reportId: number; pages: ReturnType<typeof useStepPages>; active: boolean }) {
  const { t } = useTranslation('investigate');
  const steps = pages.data?.steps;
  const earlier = pages.data ? Math.max(0, pages.data.total - pages.data.steps.length) : 0;
  return (
    <div className="flex flex-col gap-2">
      {pages.isPending && <SkeletonRows rows={2} label={t('processLoading')} />}
      {pages.error && (
        <BlockError message={t('processFailed', { message: pages.error.message })} retryLabel={t('retry')} onRetry={pages.retry} className="px-0 py-2" />
      )}
      {pages.hasEarlier && (
        <button
          type="button"
          disabled={pages.loadingEarlier}
          onClick={pages.loadEarlier}
          className="motion-fast inline-flex items-center gap-1.5 self-start rounded-md px-1.5 py-0.5 text-[13px] font-medium text-accent-fg transition-colors hover:bg-panel-2 disabled:opacity-60"
        >
          {pages.loadingEarlier ? <Loader size={14} aria-hidden className="animate-spin" /> : <ChevronUp size={14} aria-hidden />}
          {t('processEarlier', { count: earlier })}
        </button>
      )}
      {steps && steps.length === 0 && <p className="m-0 text-[13px] text-dim">{active ? t('processEmptyRunning') : t('processEmpty')}</p>}
      {steps && steps.length > 0 && (
        <Suspense fallback={<SkeletonRows rows={2} label={t('processLoading')} />}>
          <ProcessTurns steps={steps} active={active} loadStep={id => fetchReportStep(reportId, id)} loadThinking={id => fetchReportThinking(reportId, id)} />
        </Suspense>
      )}
      {steps && !active && !pages.hasEarlier && (
        <div className="flex text-xs text-dim">
          <ModelCalls steps={steps} />
        </div>
      )}
    </div>
  );
}

function GapsFold({ report, gaps, open, onOpenChange }: { report: Report; gaps: string[]; open: boolean; onOpenChange: (value: boolean) => void }) {
  const { t } = useTranslation('investigate');
  const system = report.system_gaps ?? [];
  const total = gaps.length + system.length;
  const preview = gaps[0] ?? (system[0] ? systemGapText(system[0], t) : '');
  return (
    <Disclosure
      className="investigation-gaps"
      title={t('panel.gapsFold', { count: total })}
      summary={!open ? preview : undefined}
      open={open}
      onOpenChange={onOpenChange}
    >
      <div className="text-[13px] leading-5 text-fg">
        <Truncated report={report} field="gaps" />
        <ul className="m-0 flex list-disc flex-col gap-1.5 pl-5 marker:text-warn">
          {gaps.map((gap, index) => <li key={index} className="whitespace-pre-wrap"><CitedText text={gap} /><Truncated report={report} field={`gaps[${index}]`} /></li>)}
          {system.map((gap, index) => <li key={`system-${index}`}>{systemGapText(gap, t)}</li>)}
        </ul>
      </div>
    </Disclosure>
  );
}

const resultTone: Record<string, Tone> = {
  succeeded: 'ok', failed: 'bad', unknown: 'warn', pending: 'info', approved: 'info', running: 'info',
  rejected: 'neutral', expired: 'neutral', cancelled: 'neutral',
};

function ActionOutcome({ result }: { result: ActionResult }) {
  const { t } = useTranslation('investigate', { keyPrefix: 'actions.result' });
  const [open, setOpen] = useState(false);
  const timezone = useTimezone();
  const status = t(`status.${result.status}`, { defaultValue: '' });
  const reason = result.error_code ? t(`reason.${result.error_code}`, { defaultValue: result.error_code }) : '';
  const output = [result.error_text, result.output].filter(Boolean).join('\n');
  return (
    <div className="flex min-w-0 flex-col gap-1">
      <span className="flex flex-wrap items-center gap-x-2 gap-y-1 text-xs text-muted">
        <Link to={`/approvals?scope=all&id=${result.id}`} className="font-mono text-accent-fg hover:underline">#{result.id}</Link>
        <Badge tone={resultTone[result.status] ?? 'neutral'}>{status || result.status}</Badge>
        {status && reason && <span>{reason}</span>}
        {result.exit_code !== undefined && result.exit_code !== null && <span>{t('exitCode', { code: result.exit_code })}</span>}
        {result.finished_at && <time dateTime={result.finished_at}>{t('finishedAt', { time: formatClock(result.finished_at, timezone, true) })}</time>}
        {result.device && <span className="font-mono text-code-fg">{result.device}</span>}
      </span>
      {output && (
        <div className="flex flex-col gap-1 text-xs">
          <button type="button" aria-expanded={open} onClick={() => setOpen(value => !value)} className="inline-flex w-fit items-center gap-1 text-dim hover:text-fg">
            <ChevronRight size={12} aria-hidden className={`motion-base transition-transform ${open ? 'rotate-90' : ''}`} />
            {t(result.output_cut ? 'outputTail' : 'output')}
          </button>
          <Expand open={open}>
            {open && <EvidenceReader compact text={output} title={t(result.output_cut ? 'outputTail' : 'output')} />}
          </Expand>
        </div>
      )}
    </div>
  );
}

function Actions({ report }: { report: Report }) {
  const { t } = useTranslation('investigate', { keyPrefix: 'actions' });
  const actions = report.status === 'failed' ? [] : report.actions ?? [];
  const results = report.action_results ?? [];
  const linked = new Set(actions.map(action => action.request_id).filter(id => id !== undefined));
  const unlinked = results.filter(result => !linked.has(result.id));
  if (actions.length === 0 && unlinked.length === 0) return null;
  return (
    <div id="inv-actions" tabIndex={-1} className="investigation-section">
      <Heading>{t('title')}<Truncated report={report} field="actions" />
        {actions.some(action => action.request_id == null) && <span className="ms-2 inline-block text-xs font-normal text-muted">{t('notice')}</span>}
      </Heading>
      <ul className="investigation-actions m-0 list-none p-0 text-[14px] leading-[22px]">
        {actions.map((action, index) => {
          const result = action.request_id === undefined ? undefined : results.find(item => item.id === action.request_id);
          const commandTruncated = report.truncated_fields?.includes(`actions[${index}].command`) ?? false;
          return (
            <li key={index} className="investigation-action">
              <TagCell>
                <Badge tone={actionTone[action.kind] ?? 'neutral'}>{t(`kind.${action.kind}`, { defaultValue: action.kind })}</Badge>
              </TagCell>
              <div className="flex min-w-0 flex-wrap items-baseline gap-x-2.5 gap-y-1">
                <span className="min-w-0 flex-[1_1_220px] whitespace-pre-wrap font-medium text-fg">
                  <CitedText text={action.title} />
                  <Truncated report={report} field={`actions[${index}].title`} />
                </span>
                {action.request_id != null && !result && (
                  <Link to={`/approvals?scope=all&id=${action.request_id}`} className="shrink-0 text-xs text-accent-fg hover:underline">
                    {t('filed')} <span className="font-mono">#{action.request_id}</span>
                  </Link>
                )}
              </div>
              {action.command && (
                <div className="investigation-command">
                  <Terminal size={13} aria-hidden className="mt-0.5 shrink-0 text-dim" />
                  <div className="min-w-0 flex-1 overflow-x-auto [scrollbar-width:thin]">
                    <code className="block whitespace-pre-wrap font-mono text-xs leading-[18px] text-code-fg">{action.command}</code>
                  </div>
                  <span className="shrink-0">
                    <CopyButton text={action.command} label={t('copyCommand', { title: action.title })} disabled={commandTruncated} />
                  </span>
                </div>
              )}
              {commandTruncated && <p className="m-0 text-xs text-dim">{t('commandTruncated')}</p>}
              {result && <ActionOutcome result={result} />}
            </li>
          );
        })}
        {unlinked.map(result => (
          <li key={`request-${result.id}`} className="col-span-full flex flex-col gap-1">
            <span className="font-mono text-xs text-code-fg">{result.action}</span>
            <ActionOutcome result={result} />
          </li>
        ))}
      </ul>
      {results.length > 0 && <p className="m-0 mt-2 text-xs text-dim">{t('noticeFiled')}</p>}
    </div>
  );
}

function ReviewForm({ title, confirmLabel, pending, error, manual = false, onSubmit, onCancel }: { title: string; confirmLabel: string; pending: boolean; error: string | null; manual?: boolean; onSubmit: (input: ManualCauseInput) => void; onCancel: () => void }) {
  const { t } = useTranslation('investigate', { keyPrefix: 'review' });
  const [note, setNote] = useState('');
  const [rootCause, setRootCause] = useState('');
  const [object, setObject] = useState('');
  return (
    <form
      className="ui-reveal flex flex-col gap-2 border-t border-line pt-3 text-[13px]"
      onSubmit={event => {
        event.preventDefault();
        if (!manual || rootCause.trim()) {
          onSubmit({ root_cause: rootCause.trim(), object: object.trim(), note: note.trim() });
        }
      }}
    >
      <p className="m-0">{title}</p>
      {manual && (
        <>
          <Input autoFocus required value={rootCause} onChange={event => setRootCause(event.target.value)} maxLength={2000} aria-label={t('manualCause')} placeholder={t('manualCause')} />
          <Input value={object} onChange={event => setObject(event.target.value)} maxLength={200} aria-label={t('manualObject')} placeholder={t('manualObject')} />
        </>
      )}
      <Input autoFocus={!manual} value={note} onChange={event => setNote(event.target.value)} maxLength={500} aria-label={t('note')} placeholder={t('note')} />
      {error && <p role="alert" className="m-0 text-bad">{error}</p>}
      <div className="flex gap-2">
        <Button type="submit" variant="primary" size="sm" disabled={pending || (manual && !rootCause.trim())}>{confirmLabel}</Button>
        <Button type="button" size="sm" variant="ghost" onClick={onCancel}>{t('cancel')}</Button>
      </div>
    </form>
  );
}

function HistorySelect({ history, latestId, value, onChange }: { history: HistoryEntry[]; latestId: number; value: number; onChange: (id: number | null) => void }) {
  const { t } = useTranslation('investigate');
  const timezone = useTimezone();
  const labelID = useId();
  const index = history.findIndex(entry => entry.id === value);
  const pick = (id: number) => onChange(id === latestId ? null : id);
  return (
    <nav aria-labelledby={labelID} className="flex flex-wrap items-center gap-x-2 gap-y-1 text-xs text-muted">
      <span id={labelID}>{t('historyCount', { count: history.length })}</span>
      <div className="flex min-w-0 max-w-full flex-[0_1_392px] items-center gap-1">
        <IconButton label={t('historyOlder')} disabled={index < 0 || index >= history.length - 1}
          onClick={() => pick(history[index + 1].id)}><ChevronLeft size={15} aria-hidden /></IconButton>
        <Select value={String(value)} onValueChange={next => pick(Number(next))}>
          <SelectTrigger aria-labelledby={labelID} className="flex-1">
            <SelectValue>{index >= 0 ? `#${value} · ${formatClock(history[index].created_at, timezone, true)} · ${t(`trigger.${history[index].trigger}`)}` : undefined}</SelectValue>
          </SelectTrigger>
          <SelectContent>
            {history.map(entry => (
              <SelectItem key={entry.id} value={String(entry.id)} textValue={`#${entry.id}`}>
                #{entry.id} · {formatClock(entry.created_at, timezone, true)} · {t(investigationLabel(entry.status, entry.reason_code), { defaultValue: entry.status })} · {t(`trigger.${entry.trigger}`)}{entry.id === latestId ? t('latestMark') : ''}
              </SelectItem>
            ))}
          </SelectContent>
        </Select>
        <IconButton label={t('historyNewer')} disabled={index <= 0}
          onClick={() => pick(history[index - 1].id)}><ChevronRight size={15} aria-hidden /></IconButton>
      </div>
      {value !== latestId && (
        <button type="button" className="min-h-7 text-accent-fg hover:underline" onClick={() => onChange(null)}>
          {t('historyLatest', { id: latestId })}
        </button>
      )}
    </nav>
  );
}

function ReportFacts({ reportId, incidentId, groupId }: { reportId: number; incidentId: number | string; groupId?: number }) {
  const { t } = useTranslation('investigate');
  return (
    <FactList layout="inline" className="text-xs" facts={[
      ...(groupId ? [{ label: t('group.faultGroup'), value: `#${groupId}` }] : []),
      { label: t('panel.report'), value: `#${reportId}` },
      { label: t('panel.linkedIncident'), value: `#${incidentId}` },
    ]} />
  );
}

function NeutralBox({ title, children }: { title: string; children: ReactNode }) {
  return (
    <section id="investigation" aria-label={title} className="investigation">
      <div className="investigation-header">
        <PicusMark size={20} className="text-accent-fg" />
        <h2 className="text-[15px] font-semibold leading-6">{title}</h2>
      </div>
      {children}
    </section>
  );
}

function Loading({ text }: { text: string }) {
  return (
    <div role="status" className="flex flex-col gap-2.5 px-4 py-3.5">
      <p className="m-0 text-[13px] text-muted">{text}</p>
      <div aria-hidden className="flex flex-col gap-2">
        <span className="ui-skeleton h-3.5 w-2/3 rounded" />
        <span className="ui-skeleton h-3.5 w-1/2 rounded" />
      </div>
    </div>
  );
}

function ModelHint({ admin }: { admin: boolean }) {
  const { t } = useTranslation('investigate');
  if (!admin) return null;
  return <Link to="/settings/models" className="text-[13px] font-semibold text-accent-fg hover:underline">{t('modelsLink')}</Link>;
}

function RunButton({ secondary, incidentId, canOperate, label, onStarted }: { secondary?: boolean; incidentId: string | number; canOperate: boolean; label: string; onStarted: () => void }) {
  const run = useRunInvestigation(incidentId);
  if (!canOperate) return null;
  return (
    <>
      <Button size="sm" variant={secondary ? 'secondary' : 'primary'} disabled={run.isPending} onClick={() => run.mutate(undefined, { onSuccess: onStarted })}>
        {label}
      </Button>
      {run.isError && <p role="alert" className="ui-reveal m-0 basis-full text-[13px] text-bad">{run.error.message}</p>}
    </>
  );
}

// Fetch secondary records only when the reader approaches the end of the report.
function RelatedRecords({ report, canOperate }: { report: Report; canOperate: boolean }) {
  const { t } = useTranslation('investigate');
  const anchor = useRef<HTMLDivElement>(null);
  const [visible, setVisible] = useState(() => typeof IntersectionObserver === 'undefined');
  useEffect(() => {
    if (visible || !anchor.current) return;
    const observer = new IntersectionObserver(([entry]) => {
      if (entry.isIntersecting) setVisible(true);
    }, { rootMargin: '320px 0px' });
    observer.observe(anchor.current);
    return () => observer.disconnect();
  }, [visible]);
  const similar = useLatestStep(report.id, 'similar_incidents', visible && report.run_id !== null);
  const pastCases = useMemo(() => pastCasesOf(similar.data), [similar.data]);
  if (!visible) return <div ref={anchor} aria-hidden className="h-px" />;
  return (
    <>
      <RelatedAlerts reportId={report.id} canOperate={canOperate} heading={text => <Heading>{text}</Heading>} />
      {similar.isError ? (
        <BlockError message={t('pastCases.loadFailed', { message: similar.error.message })} retryLabel={t('retry')} onRetry={() => void similar.refetch()} className="px-0 py-2" />
      ) : pastCases.length > 0 && (
        <BlockFold borderless title={t('pastCases.title')} count={pastCases.length}>
          <PastCases cases={pastCases} />
        </BlockFold>
      )}
    </>
  );
}

function shortHeadline(text: string, maxRunes = 40): string {
  const clean = extractInlineRefs(text).clean.split(/(?<=。)|\n/)[0].trim();
  const chars = [...clean];
  if (chars.length <= maxRunes) return clean;
  return `${chars.slice(0, maxRunes - 1).join('')}…`;
}

function ReportView({
  report, history, latestId, auto, incidentId, onPick, onCurrent, groupNote, joinedAfter = 0, recurredAfter = 0, notDelivered = 0,
}: {
  report: Report;
  history: HistoryEntry[];
  latestId?: number;
  auto: AutoState;
  incidentId: string | number;
  onPick: (id: number | null) => void;
  onCurrent: () => void;
  groupNote?: ReactNode;
  joinedAfter?: number;
  recurredAfter?: number;
  notDelivered?: number;
}) {
  const { t } = useTranslation('investigate');
  const { t: tReports } = useTranslation('reports');
  const reasonOf = useReason();
  const timezone = useTimezone();
  const historical = latestId !== report.id;
  const { state } = useLocation();
  const canOperate = useCanOperate() && !historical;
  const admin = useIsAdmin();
  const status = report.status;
  const active = isActive(status);
  const now = useNow(active);

  const client = useQueryClient();
  const [showProcess, setShowProcess] = useState(false);
  const [showFullConclusion, setShowFullConclusion] = useState(false);
  const [openGaps, setOpenGaps] = useState<boolean>();
  const [openEvidence, setOpenEvidence] = useState<Set<number>>(() => new Set());
  const [highlightedRef, setHighlightedRef] = useState<{ ref: string } | null>(null);

  const evidence = useMemo(() => report.evidence ?? [], [report.evidence]);
  const ran = !active && status !== 'skipped';
  const pageQuery = usePageBySource('report', report.id, ran);
  const candidates = useLatestStep(report.id, 'get_rca_candidates', report.run_id !== null && ran);
  const ranking = useMemo(() => candidates.data && !candidates.isError && report.run_id !== null
    ? parseStep<CandidatesData>(candidates.data) : null, [candidates.data, candidates.isError, report.run_id]);
  const unreview = useUnreview(report.id);
  const purged = report.process_purged_at != null;
  const pages = useStepPages(report.id, report.run_id, (showProcess || status === 'investigating') && !purged, active);
  const [reviewing, setReviewing] = useState<'confirm' | 'reject' | 'manual' | null>(null);
  const confirm = useReview(report.id, 'confirm');
  const reject = useReview(report.id, 'reject');
  const record = useRecordRootCause(report.id);
  const review = reviewing === 'reject' ? reject : confirm;
  const canRecord = status === 'inconclusive' || status === 'failed';

  const gaps = report.gaps ?? [];
  const gapCount = gaps.length + (report.system_gaps?.length ?? 0);
  const gapsExpanded = openGaps ?? ((status === 'awaiting_review' || status === 'inconclusive') && gapCount <= 3);
  const startedAt = report.started_at ?? report.created_at;
  const finishedAt = report.finished_at ?? report.created_at;
  const complete = status === 'awaiting_review' || status === 'confirmed' || status === 'rejected';
  const hasRootCause = complete && Boolean(report.root_cause?.trim());
  const noFault = complete && !hasRootCause ? report.no_fault?.trim() ?? '' : '';
  const hasFinding = hasRootCause || Boolean(noFault);
  const needsReview = hasFinding && status === 'awaiting_review';
  const showReview = canOperate && !reviewing && (canRecord || needsReview);
  const absolute = (iso: string) => formatClock(iso, timezone, true);
  const retrying = status === 'queued' && report.reason_code === 'retry_scheduled';
  const investigated = report.reason_params?.investigated;
  const timeWindow = formatWindow(report.window_start, report.window_end, timezone);
  const reportTarget = (
    <FactList className="investigation-target" layout="inline" facts={[
      ...(typeof investigated === 'number' && investigated > 0 && investigated !== report.incident_id ? [
        { label: t('panel.linkedIncident'), value: '#' + report.incident_id },
        {
          label: t('panel.investigatedIncident'),
          value: <Link state={state} to={`/incidents/${investigated}`} className="text-accent-fg hover:underline">#{investigated}</Link>,
        },
      ] : []),
      ...(timeWindow ? [{ label: t('window'), value: timeWindow }] : []),
      ...(report.trigger ? [{ label: t('panel.trigger'), value: t(`trigger.${report.trigger}`) }] : []),
    ]} />
  );
  const title = status === 'skipped' ? t('noAutoTitle') : ran ? t('panel.resultTitle') : t('panel.investigation');
  const reason = reasonOf(report);
  const admitted = status === 'skipped' ? '' : admittedNote(report, t);

  const snapshot = pageQuery.detail?.snapshot;
  const { resolveLabel } = usePageLabels(snapshot?.timezone);
  const snapshotBlocks = snapshot?.blocks ?? [];
  const charts = useMemo(() => {
    if (!snapshot?.blocks) return [];
    // Older charts use the adjacent metric rollups to localize their series.
    const inputs = snapshot.blocks.filter(block => block.type === 'chart' || block.type === 'sparkline' || block.type === 'stats');
    return localizeSnapshotBlocks(inputs, snapshot.warnings, resolveLabel, tReports)
      .filter(block => block.type === 'chart' || block.type === 'sparkline');
  }, [snapshot, resolveLabel, tReports]);
  const snapshotEvidenceBlock = snapshotBlocks.find(b => b.type === 'evidence');
  const snapshotTimelineBlock = snapshotBlocks.find(b => b.type === 'timeline');
  const snapshotTopologyBlock = snapshotBlocks.find(b => b.type === 'topology');
  const snapshotImpactBlock = snapshotBlocks.find(b => b.type === 'kv');

  const evidenceStateMap = useMemo(() => {
    const map = new Map<string, EvidenceState>();
    const data = (snapshotEvidenceBlock?.data ?? {}) as EvidenceBlockData;
    for (const row of data.rows ?? []) {
      const s = row.state;
      if (s === 'abnormal' || s === 'normal' || s === 'empty' || s === 'unknown') {
        for (const ref of [row.ref, ...(row.refs ?? [])]) {
          if (ref === row.ref || !map.has(ref)) map.set(ref, s);
        }
      }
    }
    return map;
  }, [snapshotEvidenceBlock]);

  const evidenceByRef = useMemo(() => new Map(evidence.map(item => [item.ref, item])), [evidence]);
  const refContext = useMemo(() => {
    const sources = new Map<string, RefSourceMeta>();
    for (const src of pageQuery.detail?.snapshot.sources ?? []) {
      sources.set(src.ref, { kind: src.kind });
    }
    for (const item of evidence) {
      sources.set(item.ref, {
        kind: item.tool,
        finding: item.finding,
        state: evidenceStateMap.get(item.ref),
      });
    }
    return {
      sources,
      investigation: true,
      timezone: pageQuery.detail?.snapshot.timezone,
      onInspectRef: (ref: string) => {
        const idx = evidence.findIndex(item => item.ref === ref);
        if (idx < 0) return;
        setHighlightedRef({ ref });
        setOpenEvidence(prev => new Set(prev).add(idx));
      },
    };
  }, [evidence, evidenceStateMap, pageQuery.detail]);

  const resolveEvidence = useCallback(
    (ref: string, citedText?: string): EvidenceItem | null => {
      const ev = evidenceByRef.get(ref);
      if (ev) return reportCitation(client, report.id, ev, citedText);
      const preview = pages.data?.steps.find(step => step.ref === ref);
      if (!preview) return null;
      return {
        ...evidenceRecord(ref, preview, undefined, citedText),
        loadFull: async () => evidenceRecord(ref, await fetchReportStep(report.id, preview.id), undefined, citedText),
      };
    },
    [client, evidenceByRef, pages.data?.steps, report.id],
  );

  const toggleEvidenceRow = useCallback((index: number) => {
    setHighlightedRef(null);
    setOpenEvidence(current => {
      const next = new Set(current);
      if (!next.delete(index)) next.add(index);
      return next;
    });
  }, []);

  const checksList = report.refutation_checks ?? [];
  const refutation = useMemo(() => extractInlineRefs(report.refutation ?? ''), [report.refutation]);
  const hasChecks = checksList.length > 0 || Boolean(report.refutation);
  const suggestionCount = status === 'failed' ? 0 : report.actions?.length ?? 0;
  const hasActions = Boolean(suggestionCount || report.action_results?.length);
  const readOnlyJump = status === 'inconclusive' && !pageQuery.isPending && report.actions?.some(item => item.kind === 'readonly');
  const showActionJump = hasActions && (!readOnlyJump || report.action_results?.length || report.actions?.some(item => item.kind !== 'readonly'));
  const scrollToSection = (sectionId: string, expandGaps = false) => {
    if (expandGaps) setOpenGaps(true);
    requestAnimationFrame(() => {
      const section = document.getElementById(sectionId);
      section?.focus({ preventScroll: true });
      section?.scrollIntoView({ behavior: prefersReducedMotion() ? 'auto' : 'smooth', block: 'nearest' });
    });
  };

  // A query window is not evidence of when the fault started.
  const timeline = snapshotTimelineBlock?.data as TimelineBlockData | undefined;

  const conclusionFullText = hasRootCause ? report.root_cause : noFault;
  const cited = useMemo(
    () => extractInlineRefs([report.headline, conclusionFullText].filter(Boolean).join(' ')).refs,
    [report.headline, conclusionFullText],
  );
  const conclusionHeadline = useMemo(() => {
    const headline = extractInlineRefs(report.headline ?? '').clean;
    if (headline) return headline;
    if (conclusionFullText) return shortHeadline(conclusionFullText, 100);
    return '';
  }, [report.headline, conclusionFullText]);

  const conclusionBody = report.manual_root_cause ? conclusionFullText : extractInlineRefs(conclusionFullText ?? '').clean;
  const hasLongConclusion =
    Boolean(conclusionFullText) &&
    (conclusionBody !== conclusionHeadline ||
      Boolean(report.truncated_fields?.includes(hasRootCause ? 'root_cause' : 'no_fault')));

  const topologyData = (snapshotTopologyBlock?.data ?? null) as TopologyBlockData | null;
  const impactKvData: KvBlockData | null = useMemo(() => {
    // The canonical impact block repeats the report object and the agreement badge.
    const data = snapshotImpactBlock?.data as KvBlockData | undefined;
    const pairs = (data?.pairs ?? []).filter(pair =>
      !(pair.field?.pick === 'object' && report.object) && !(pair.field?.pick === 'agreement' && agreementShown(report)),
    );
    if (report.rca_top_object && !noFault && report.rca_agreement !== 'top') {
      pairs.push({ key: t('panel.algorithmTopLabel'), text: report.rca_top_object });
    }
    return pairs.length > 0 ? { pairs } : null;
  }, [snapshotImpactBlock, report, noFault, t]);

  const hasTopology = Boolean(topologyData?.nodes?.length);
  const hasTimeline = Boolean(timeline?.events?.length);

  const showGapJump = gapCount > 0 && !gapsExpanded;
  const rankedCandidates = ranking?.verdict === 'candidates' ? ranking.candidates ?? [] : [];
  const refuted = checksList.some(check => check.result === 'refuted');
  const showSectionLinks = rankedCandidates.length > 0 || hasTimeline || evidence.length > 4 || showActionJump || hasChecks || showGapJump || showReview;
  const runLabel = auto.model_configured === false ? t('panel.runAlgorithm') : status === 'skipped' ? t('start') : t('rerun');
  const startRun = <RunButton secondary incidentId={incidentId} canOperate={canOperate} label={runLabel} onStarted={onCurrent} />;
  const reviewedBy = (key: 'confirmedBy' | 'rejectedBy' | 'rejectedNoFaultBy' | 'manualBy') => (
    <p className="m-0 text-[13px] text-muted">
      <Trans
        t={t} i18nKey={`review.${key}`} values={{ name: report.reviewed_by_name || t('review.someone'), when: absolute(report.reviewed_at as string) }}
        components={{ name: <span className="text-fg" /> }}
      />
      {report.review_note && t('review.noteSuffix', { note: report.review_note })}
      {canOperate && (
        <button
          type="button" disabled={unreview.isPending} onClick={() => unreview.mutate()}
          className="ml-2 text-[12px] text-accent-fg hover:underline disabled:opacity-60"
        >{t('review.undo')}</button>
      )}
      {unreview.isError && <span role="alert" className="ml-2 text-[12px] text-bad">{unreview.error.message}</span>}
    </p>
  );

  const reportMeta = (
    <>
      {admitted && <p className="m-0 text-[13px] leading-5 text-muted">{admitted}</p>}
      {latestId && history.length > 1 && <HistorySelect history={history} latestId={latestId} value={report.id} onChange={onPick} />}
    </>
  );
  const inputTokens = report.input_tokens ?? 0;
  const outputTokens = report.output_tokens ?? 0;
  const hasTokenUsage = inputTokens > 0 || outputTokens > 0;
  const runSummary = hasTokenUsage ? t('tokenUsage', {
    input: formatTokens(inputTokens),
    output: formatTokens(outputTokens),
  }) : '';
  const cacheHit = inputTokens > 0 && report.cache_read_tokens != null
    ? t('runCacheHitRate', { rate: formatPercent(report.cache_read_tokens / inputTokens) })
    : '';
  const runUsage = [runSummary, cacheHit].filter(Boolean).join(' · ');

  return (
    <InvestigateEvidenceContext.Provider value={resolveEvidence}>
      <PageRenderContext.Provider value={refContext}>
        <section id="investigation" aria-label={title} className="investigation">
        <header className="investigation-header">
          <PicusMark size={20} className="text-accent-fg" />
          <h2 className="text-[15px] font-semibold leading-6">
            {title} <span className="text-[13px] font-normal tabular-nums text-muted">#{report.id}</span>
          </h2>
          {status !== 'skipped' && <Badge tone={reportTone[status]}>{t(retrying ? 'status.retrying' : investigationLabel(status, report.reason_code))}</Badge>}
          {historical && <Badge tone="neutral">{t(latestId ? 'historyReadOnly' : 'panel.readOnly')}</Badge>}
          {report.mode === 'algorithm_only' && report.reason_code !== 'no_model' && <Badge tone="neutral">{t('algorithmOnly')}</Badge>}
          <ReportLanguageBadge language={pageQuery.detail?.language ?? pageQuery.summary?.language} variant="detail" />
          {(report.model_retries ?? 0) > 0 && status !== 'queued' && <span className="text-xs text-muted">{t('attempt', { n: (report.model_retries ?? 0) + 1 })}</span>}
          {active && <span className="text-xs text-muted">{t(status === 'queued' ? 'waited' : 'investigated', { span: formatSpan(now - new Date(status === 'queued' ? report.created_at : startedAt).getTime()) })}</span>}
          <div className="investigation-tools">
            {pageQuery.summary && (
              <Link to={pageQuery.summary.path} className="inline-flex items-center gap-1 rounded-md px-2 py-1 text-xs font-medium text-accent-fg hover:bg-panel-2/60 hover:underline">
                <span>{t('panel.openSnapshot')}</span>
                <ExternalLink size={12} aria-hidden />
              </Link>
            )}
            {!historical && (complete || status === 'inconclusive') && <ReportFeedback reportId={report.id} />}
            {canOperate && status !== 'skipped' && !active && !joinedAfter && !recurredAfter && !notDelivered && startRun}
          </div>
          <div className="investigation-runtime">
            {reportTarget}
            {ran && <Ago at={finishedAt} timezone={timezone} />}
            {report.mode === 'algorithm_only' && status !== 'skipped' && !(canRecord && reason) && <ModelHint admin={admin} />}
          </div>
        </header>
        <div className="investigation-body">
          {!ran && groupNote}
          {!ran && reportMeta}
          {status === 'skipped' && (
            <>
              <p className="m-0 text-[13px] leading-5 text-muted">{reason || t('skippedFallback')}</p>
              {canOperate && <div className="flex flex-wrap items-center gap-3">{!auto.model_configured && <ModelHint admin={admin} />}{startRun}</div>}
            </>
          )}

          {status === 'queued' && (
            <p className="m-0 text-[13px] text-muted">
              {retrying
                ? t(report.reason_params?.cause === 'interrupted' ? 'retryNote.interrupted' : 'retryNote.model', {
                    attempt: report.reason_params?.attempt, max: report.reason_params?.max, time: report.retry_at ? absolute(report.retry_at) : '',
                  })
                : t(report.reason_code === 'converging' ? 'convergingNote' : 'queuedNote')}
            </p>
          )}
          {(joinedAfter > 0 || recurredAfter > 0 || notDelivered > 0) && !active && (
            <div className="ui-reveal flex flex-wrap items-center gap-x-3 gap-y-2 rounded-lg border border-warn/30 bg-warn-soft px-3 py-2">
              <p className="m-0 min-w-0 flex-1 text-[13px] leading-5 text-fg">
                {[
                  notDelivered > 0 && t('group.notDelivered', { count: notDelivered }),
                  recurredAfter > 0 && t('group.recurredAfter', { count: recurredAfter }),
                  joinedAfter > 0 && t('group.joinedAfter', { count: joinedAfter }),
                ].filter(Boolean).join(t('group.separator'))}
              </p>
              <RunButton secondary incidentId={incidentId} canOperate={canOperate} label={runLabel} onStarted={onCurrent} />
            </div>
          )}
          {status === 'investigating' && (
            <InvestigatingProgress
              retry={report.retry}
              pages={pages}
              showProcess={showProcess}
              onToggleProcess={() => setShowProcess(true)}
            />
          )}
          {(status === 'investigating' || retrying) && canOperate && <SteerBox reportId={report.id} />}

          {ran && (
            <>
                {hasFinding && (
                  <div className="investigation-finding" data-state={status}>
                    <div className="flex flex-wrap items-center gap-2 text-xs">
                      <h3 className="text-[14px] font-semibold">
                        {status === 'awaiting_review' ? t(hasRootCause ? 'panel.candidate' : 'panel.possibleNoFault') : hasRootCause
                          ? t(report.manual_root_cause ? 'review.manualRecorded' : status === 'rejected' ? 'rejectedRootCause' : 'rootCause')
                          : t(status === 'rejected' ? 'rejectedNoFault' : 'noFault')}
                      </h3>
                      {hasRootCause && !report.manual_root_cause && <Agreement report={report} />}
                      {noFault && report.rca_top_object && (
                        <span className="font-mono text-xs text-muted">
                          {t('noFaultRuledOut')} {report.rca_top_object}
                        </span>
                      )}
                    </div>

                    <p className="investigation-headline">
                      {conclusionHeadline}
                      {!report.manual_root_cause && <InvestigateRefChips refs={cited} citedText={conclusionFullText} maxVisible={3} className="ms-1.5" />}
                      <Truncated report={report} field={hasRootCause ? 'root_cause' : 'no_fault'} />
                    </p>

                    {hasLongConclusion && (
                      <div className="flex flex-col gap-1">
                        <button
                          type="button"
                          aria-expanded={showFullConclusion}
                          onClick={() => setShowFullConclusion(prev => !prev)}
                          className="motion-fast inline-flex w-fit items-center gap-1 text-xs font-medium text-accent-fg hover:underline"
                        >
                          <ChevronRight size={13} aria-hidden className={cx('motion-base transition-transform', showFullConclusion && 'rotate-90')} />
                          {showFullConclusion ? t('panel.collapseConclusion') : t('panel.expandConclusion')}
                        </button>
                        <Expand open={showFullConclusion}>
                          <p className="mt-1 whitespace-pre-wrap text-[14px] leading-[22px] text-fg">
                            {report.manual_root_cause ? conclusionFullText : <CitedText text={conclusionFullText} />}
                          </p>
                        </Expand>
                      </div>
                    )}
                  </div>
                )}

                {status === 'confirmed' && report.reviewed_at && reviewedBy(report.manual_root_cause ? 'manualBy' : 'confirmedBy')}
                {status === 'rejected' && report.reviewed_at && reviewedBy(noFault ? 'rejectedNoFaultBy' : 'rejectedBy')}
                {canRecord && reason && (
                  <div className="investigation-reason">
                    {status === 'inconclusive' && (
                      <h3 className="investigation-headline">{t(report.reason_code === 'no_model' ? 'outcome.noAnalysis' : 'outcome.undetermined')}</h3>
                    )}
                    <p className={status === 'failed' ? 'investigation-headline text-bad-text' : 'text-[13px] leading-5 text-muted'}>
                      {report.reason_code === 'no_model' && auto.model_configured
                        ? [t('outcome.noModel'), t('outcome.configured')].join(' ') : reason}
                    </p>
                    {report.mode === 'algorithm_only' && !auto.model_configured && <ModelHint admin={admin} />}
                  </div>
                )}

                {status === 'inconclusive' && !pageQuery.isPending && (
                  <NextCheck
                    blocks={snapshotBlocks}
                    onReadOnly={readOnlyJump ? () => scrollToSection('inv-actions') : undefined}
                  />
                )}
                {complete && !hasFinding && <p className="text-muted">{t('panel.missingConclusion')}</p>}
                {groupNote}
                {reportMeta}
                <div className="investigation-context">
                  {(report.object || hasTopology || impactKvData) && (
                    <div className="investigation-scope">
                      {report.object && (
                        <span className="min-w-0 text-muted">
                          {t('object')} <code className="text-code-fg">{report.object}</code><Truncated report={report} field="object" />
                        </span>
                      )}
                      {impactKvData && <KvBlock data={impactKvData} />}
                      {hasTopology ? (
                        <button type="button" onClick={() => scrollToSection('inv-topology')} className="investigation-link">
                          <Network size={13} aria-hidden />{t('panel.viewTopology')}
                        </button>
                      ) : report.object && (
                        <Link to={`/topology?incident=${incidentId}`} className="investigation-link">
                          <Network size={13} aria-hidden />{t('panel.viewTopology')}
                        </Link>
                      )}
                    </div>
                  )}
                  {showSectionLinks && (
                    <nav className="investigation-summary" aria-label={t('panel.contents')}>
                      {showGapJump && <button type="button" onClick={() => scrollToSection('inv-gaps', true)}>{t('panel.jumpToGaps')}</button>}
                      {evidence.length > 0 && <button type="button" onClick={() => scrollToSection('inv-evidence')}>{t('panel.jumpToEvidence')}</button>}
                      <CandidateLink items={rankedCandidates} onClick={() => scrollToSection('inv-candidates')} />
                      {hasChecks && (
                        <button type="button" onClick={() => scrollToSection('inv-checks')}>
                          {refuted ? <strong className="font-medium text-warn">{t('rca.refuted')}</strong> : t('panel.jumpToChecks')}
                        </button>
                      )}
                      {showActionJump && (
                        <button type="button" onClick={() => scrollToSection('inv-actions')}>
                          {suggestionCount ? t('panel.suggestions') : t('actions.title')}
                          {suggestionCount > 0 && <span>{suggestionCount}</span>}
                        </button>
                      )}
                      {hasTimeline && <button type="button" onClick={() => scrollToSection('inv-timeline')}>{t('panel.faultTimeline')}</button>}
                      {showReview && (
                        <button type="button" onClick={() => scrollToSection('inv-review')}>
                          {t(canRecord ? 'panel.jumpToRecord' : 'panel.jumpToReview')}
                        </button>
                      )}
                    </nav>
                  )}
                </div>

                {gapCount > 0 && (
                  <div id="inv-gaps" tabIndex={-1} className="scroll-mt-4">
                    <GapsFold report={report} gaps={gaps} open={gapsExpanded} onOpenChange={setOpenGaps} />
                  </div>
                )}

                {evidence.length > 0 && (
                  <div id="inv-evidence" tabIndex={-1} className="investigation-section">
                    <div className="mb-1 flex flex-wrap items-center justify-between gap-x-2">
                      <Heading>
                        {complete ? t('evidence') : t('evidenceCollected')}
                        <span className="ml-2 text-xs font-normal tabular-nums text-muted">{evidence.length}</span>
                        <Truncated report={report} field="evidence" />
                      </Heading>
                      <CompareEvidence items={evidence} reportId={report.id} />
                    </div>
                    {/* A snapshot can move a row into a collapsed group. Mount its controls only in their final group. */}
                    {ran && pageQuery.isPending && !pageQuery.isError ? (
                      <SkeletonRows rows={Math.min(evidence.length, 4)} label={t('stepsLoading')} className="[--row-height:33px]" />
                    ) : (
                      <EvidenceSection
                        report={report}
                        items={evidence}
                        stateMap={evidenceStateMap}
                        open={openEvidence}
                        highlightedRef={highlightedRef}
                        onToggle={toggleEvidenceRow}
                      />
                    )}
                  </div>
                )}
                {evidence.length === 0 && <p className="m-0 text-[13px] text-dim">{t('noEvidence')}</p>}

                {checksList.length > 0 ? (
                  <div id="inv-checks" tabIndex={-1} className="investigation-section">
                    <Heading>
                      {t('panel.refutationChecks')}
                      <span className="ml-2 text-xs font-normal tabular-nums text-muted">{checksList.length}</span>
                    </Heading>
                    <ul className="m-0 flex list-none flex-col p-0">
                      {checksList.map((c, idx) => {
                        const result = c.result === 'held' ? 'pass' : c.result === 'refuted' ? 'fail' : 'unknown';
                        return (
                          <li key={idx} className="flex items-start gap-2 border-b border-line py-2 text-[13px] leading-5 last:border-0">
                            <RefutationResult result={result} />
                            <span className={cx('min-w-0 flex-1 whitespace-pre-wrap', result === 'unknown' ? 'text-muted' : 'text-fg')}>
                              <CitedText text={c.check} />
                            </span>
                            <InvestigateRefChips refs={c.refs} citedText={c.check} className="mt-0.5 shrink-0" />
                          </li>
                        );
                      })}
                    </ul>
                  </div>
                ) : report.refutation ? (
                  <div id="inv-checks" tabIndex={-1} className="investigation-section">
                    <BlockFold borderless title={t('rca.refutation')}>
                      <div className="flex flex-wrap items-start gap-2 text-xs leading-5 text-muted">
                        <span className="min-w-0 flex-1 whitespace-pre-wrap"><CitedText text={report.refutation} /></span>
                        <InvestigateRefChips
                          refs={refutation.refs}
                          citedText={refutation.clean}
                        />
                        <Truncated report={report} field="refutation" />
                      </div>
                    </BlockFold>
                  </div>
                ) : null}

                <Actions report={report} />

                {report.run_id !== null && (
                  candidates.isError ? (
                    <BlockError message={t('rca.loadFailed', { message: candidates.error.message })} retryLabel={t('retry')} onRetry={() => void candidates.refetch()} className="px-0 py-2" />
                  ) : ranking && <RcaCandidates report={report} data={ranking} />
                )}

                {showReview && (
                  <div id="inv-review" tabIndex={-1} className="investigation-review">
                    <h3 className="mr-1 text-[14px] font-semibold">{t('review.title')}</h3>
                    {canRecord ? (
                      <Button size="sm" onClick={() => { record.reset(); setReviewing('manual'); }}>
                        {t('review.manualButton')}
                      </Button>
                    ) : (
                      <>
                        <Button size="sm" variant="primary" onClick={() => { confirm.reset(); setReviewing('confirm'); }}>
                          {t(noFault ? 'review.confirmNoFaultButton' : 'review.confirmButton')}
                        </Button>
                        <Button size="sm" onClick={() => { reject.reset(); setReviewing('reject'); }}>
                          {t(noFault ? 'review.rejectNoFaultButton' : 'review.rejectButton')}
                        </Button>
                      </>
                    )}
                  </div>
                )}
                {canOperate && needsReview && (reviewing === 'confirm' || reviewing === 'reject') && (
                  <ReviewForm
                    title={reviewing === 'confirm' ? t('review.confirmPrompt') : t(noFault ? 'review.rejectNoFaultPrompt' : 'review.rejectPrompt')}
                    confirmLabel={reviewing === 'confirm' ? t('review.confirmSubmit') : t('review.rejectSubmit')}
                    pending={review.isPending}
                    error={review.isError ? review.error.message : null}
                    onSubmit={({ note }) => review.mutate(note, { onSuccess: () => setReviewing(null) })}
                    onCancel={() => setReviewing(null)}
                  />
                )}

                {canOperate && reviewing === 'manual' && canRecord && (
                  <ReviewForm manual title={t('review.manualButton')} confirmLabel={t('review.manualSubmit')}
                    pending={record.isPending} error={record.isError ? record.error.message : null}
                    onSubmit={input => record.mutate(input, { onSuccess: () => setReviewing(null) })}
                    onCancel={() => setReviewing(null)}
                  />
                )}

                {pageQuery.isError && (
                  <BlockError message={t('panel.snapshotFailed')} retryLabel={t('retry')} onRetry={pageQuery.refetch} className="px-0 py-2" />
                )}
                {charts.map(block => (
                  <PageBlockCard key={block.key} block={block} compact spanCols={null} />
                ))}

                {timeline && hasTimeline && (
                  <div id="inv-timeline" tabIndex={-1} className="investigation-section">
                    <Heading>
                      {t('panel.faultTimeline')}
                      {report.finished_at && <span className="ms-2 inline-block text-xs font-normal tabular-nums text-muted">{t('panel.snapshotAt', { time: absolute(report.finished_at) })}</span>}
                    </Heading>
                    <TimelineBlock data={timeline} />
                  </div>
                )}

                {hasTopology && topologyData && (
                  <div id="inv-topology" tabIndex={-1} className="investigation-section">
                    <Heading>{tReports('blocks.defaultTitle.topology')}</Heading>
                    <TopologyBlock data={topologyData} />
                  </div>
                )}
                <RelatedRecords report={report} canOperate={canOperate} />

                {report.trace_resume?.filter(entry => !entry.expires_at || Date.parse(entry.expires_at) > Date.now()).map(entry => (
                  <div key={`${entry.repo}:${entry.direction}`} className="flex items-center gap-2 text-xs text-muted">
                    <span>{t('traceResume.row', { repo: entry.repo, direction: t(`traceResume.${entry.direction}`), looked: entry.looked, planned: entry.planned })}</span>
                    <CopyButton text={t('traceResume.sentence', { repo: entry.repo, cursor: entry.cursor })} label={t('traceResume.copy')} showText={false} />
                  </div>
                ))}

            </>
          )}

          {status !== 'skipped' && (
            <div className="flex flex-col gap-2 border-t border-line pt-3">
              <div className="flex flex-wrap items-center gap-x-4 gap-y-1.5">
                <button type="button" aria-expanded={showProcess} onClick={() => setShowProcess(value => !value)} className="inline-flex min-w-0 flex-wrap items-center gap-1 text-left text-[13px] font-medium text-accent-fg hover:underline">
                  <ChevronRight size={14} aria-hidden className={`motion-base transition-transform ${showProcess ? 'rotate-90' : ''}`} />
                  {t('viewProcess')}
                  {ran && runUsage && (
                    <span className="ml-1 text-xs font-normal tabular-nums text-muted">
                      · {runUsage}
                    </span>
                  )}
                </button>
                {ran && report.tool_calls > 0 && <span className="text-xs text-muted">{t('panel.calls', { count: report.tool_calls })}</span>}
                {ran && <span className="text-xs text-muted">{t('panel.statDuration')} {formatSpan(report.duration_ms)}</span>}
                {report.model_name && <span className="text-xs text-dim sm:ml-auto">{t('modelName', { name: report.model_name })}</span>}
              </div>
              <Expand open={showProcess}>{purged ? <p className="m-0 text-[13px] text-dim">{t('processPurged')}</p> : <Process reportId={report.id} pages={pages} active={active} />}</Expand>
            </div>
          )}
        </div>
      </section>
      </PageRenderContext.Provider>
    </InvestigateEvidenceContext.Provider>
  );
}

export function ReportPanel({ incidentId }: { incidentId: string | number }) {
  const { t } = useTranslation('investigate');
  const location = useLocation();
  const { hash } = location;
  const ids = new URLSearchParams(location.search).getAll('report');
  const reportId = ids.length === 1 && /^[1-9]\d*$/.test(ids[0]) && Number.isSafeInteger(Number(ids[0])) ? Number(ids[0]) : null;
  const invalidLink = ids.length > 0 && reportId === null;
  const navigate = useNavigate();
  const reports = useIncidentReports(incidentId);
  const scrolledRef = useRef<string | null>(null);
  // The address names the report on screen, so a refresh or a copied link opens the same one.
  const setViewId = (id: number | null) => {
    const next = reportAddress(location.search, hash, id);
    // The reader is already at the report: do not scroll the page under them.
    scrolledRef.current = `${incidentId}:${id ?? ''}:${next.hash === '#investigation' ? next.hash : ''}`;
    void navigate(next, { replace: invalidLink, state: location.state, preventScrollReset: true });
  };
  // A running group report can move to another incident. Its old URL still names that report.
  const picked = reports.data && reportId !== reports.data.report?.id ? reportId : null;
  const selected = useReport(picked);
  const canOperate = useCanOperate();
  const admin = useIsAdmin();

  const hasHash = hash === '#investigation';
  const shouldScroll = hasHash || ids.length > 0;
  const readyToScroll = !reports.isPending && (picked === null || !selected.isPending);

  useEffect(() => {
    if (!shouldScroll) {
      if (!reports.isPending) scrolledRef.current = null;
      return;
    }
    if (!readyToScroll) return;
    const key = `${incidentId}:${reportId ?? ''}:${hasHash ? hash : ''}`;
    if (scrolledRef.current === key) return;
    const target = document.getElementById('investigation');
    if (!target) return;
    scrolledRef.current = key;
    target.scrollIntoView({ behavior: prefersReducedMotion() ? 'auto' : 'smooth', block: 'start' });
  }, [hasHash, hash, incidentId, readyToScroll, reportId, reports.isPending, shouldScroll]);

  const title = reportId === null ? t('panel.investigation') : t('panel.reportTitle', { id: reportId });
  const failure = (message: string, retry: () => void) => (
    <NeutralBox title={title}>
      <EmptyState tone="bad" title={t('loadFailed')} action={
        <div className="flex flex-wrap items-center justify-center gap-2">
          {reportId !== null && <Button onClick={() => setViewId(null)}>{t('panel.showCurrent')}</Button>}
          <Button onClick={retry}>{t('retry')}</Button>
        </div>
      }>{message}</EmptyState>
    </NeutralBox>
  );

  if (invalidLink) {
    return (
      <NeutralBox title={title}>
        <EmptyState tone="bad" title={t('panel.invalidLink')}
          action={<Button onClick={() => setViewId(null)}>{t('panel.showCurrent')}</Button>} />
      </NeutralBox>
    );
  }
  if (reports.isError) return failure(reports.error.message, () => void reports.refetch());
  if (picked !== null && selected.isError) return failure(selected.error.message, () => void selected.refetch());
  if (reports.isPending || (picked !== null && selected.isPending)) {
    return <NeutralBox title={title}><Loading text={t('loading')} /></NeutralBox>;
  }
  const { history, auto, group } = reports.data;
  const report = picked === null ? reports.data.report : selected.data;
  if ((reportId !== null && report?.id !== reportId) || (report && (!Number.isSafeInteger(report.incident_id) || report.incident_id <= 0))) {
    return failure(t('panel.invalidReport'), () => void (picked === null ? reports : selected).refetch());
  }
  if (report && report.incident_id !== Number(incidentId)) {
    return (
      <NeutralBox title={t('panel.reportTitle', { id: report.id })}>
        <div className="investigation-body items-start">
          <p role="status">{t('panel.linkedElsewhere', { incident: report.incident_id })}</p>
          <div className="flex flex-wrap items-center gap-3">
            <Link className={buttonClass({ size: 'sm', variant: 'primary' })} state={location.state}
              to={`/incidents/${report.incident_id}?report=${report.id}#investigation`}>
              {t('panel.openLinked', { id: report.incident_id })}
            </Link>
            {reportId !== null && <button type="button" className="investigation-link" onClick={() => setViewId(null)}>{t('panel.showCurrent')}</button>}
          </div>
        </div>
      </NeutralBox>
    );
  }

  const covered = group?.covered_by ?? group?.not_shown ?? group?.joined_late;
  const coverKey = group?.covered_by ? 'group.coveredBy' : group?.not_shown ? 'group.notShown' : 'group.joinedLate';
  // A later group investigation that didn't see this incident cannot replace its own findings.
  const showGroup = !report || report.status === 'skipped' || (group?.covered_by && report.status !== 'awaiting_review');
  if (reportId === null && group && covered && showGroup) {
    return (
      <NeutralBox title={t('group.reportTitle')}>
        <div className="investigation-body items-start">
          <div className="flex flex-col gap-1.5">
            <p className="investigation-headline">{t(coverKey, { id: incidentId })}</p>
            <div className="flex flex-wrap items-center gap-2 text-[13px]">
              <ReportFacts groupId={group.group_id} reportId={covered.report_id} incidentId={covered.incident_id} />
              <Badge tone={reportTone[covered.status]}>{t(investigationLabel(covered.status, covered.reason_code))}</Badge>
            </div>
          </div>
          <div className="flex flex-wrap items-center gap-2">
            <Link className={buttonClass({ size: 'sm', variant: 'primary' })} state={location.state}
              to={`/incidents/${covered.incident_id}?report=${covered.report_id}#investigation`}>
              {t('group.viewReport', { id: covered.report_id })}
            </Link>
            {report && (
              <button type="button" className="investigation-link" onClick={() => setViewId(report.id)}>
                {t('group.viewOwn', { id: incidentId, report: report.id })}
              </button>
            )}
            <RunButton secondary incidentId={incidentId} canOperate={canOperate} label={t('startOwn', { id: incidentId })} onStarted={() => setViewId(null)} />
          </div>
          {canOperate && <p className="m-0 text-xs leading-5 text-muted">{t('group.ownHint', { id: incidentId })}</p>}
        </div>
      </NeutralBox>
    );
  }

  if (!report) {
    return (
      <NeutralBox title={t('panel.investigation')}>
        <div className="investigation-body items-start">
          <p className="m-0 text-[13px] leading-5 text-muted">{auto.model_configured ? t('neverInvestigated') : t('noModel')}</p>
          {canOperate && (
            <div className="flex flex-wrap items-center gap-3">
              {!auto.model_configured && <ModelHint admin={admin} />}
              <RunButton incidentId={incidentId} canOperate label={t(auto.model_configured ? 'start' : 'panel.runAlgorithm')} onStarted={() => setViewId(null)} />
            </div>
          )}
        </div>
      </NeutralBox>
    );
  }
  const coverage = picked === null ? group : null;
  // A pinned report may fall outside the incident history returned by the server.
  const entries = [...history];
  if (reports.data.report && !entries.some(entry => entry.id === reports.data.report?.id)) entries.unshift(reports.data.report);
  if (picked !== null && !entries.some(entry => entry.id === report.id)) entries.push(report);
  return (
    <ReportView
      key={report.id} report={report} history={entries} latestId={reports.data.report?.id} auto={auto} incidentId={incidentId}
      onPick={id => setViewId(covered && id === null && reports.data.report ? reports.data.report.id : id)}
      onCurrent={() => setViewId(null)}
      groupNote={covered && covered.report_id !== report.id && (
        <div className="flex flex-wrap items-center gap-x-2 text-xs text-muted">
          <span>{t(coverKey, { id: incidentId })}</span>
          <Link state={location.state} className="investigation-link"
            to={`/incidents/${covered.incident_id}?report=${covered.report_id}#investigation`}>
            {t('group.viewReport', { id: covered.report_id })}
          </Link>
        </div>
      )}
      joinedAfter={coverage?.joined_after} recurredAfter={coverage?.recurred_after} notDelivered={coverage?.not_delivered}
    />
  );
}
