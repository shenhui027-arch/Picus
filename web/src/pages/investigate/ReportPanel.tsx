import type { TFunction } from 'i18next';
import { CheckCircle2, ChevronRight, ChevronUp, CircleCheck, CircleX, ExternalLink, HelpCircle, Loader, LoaderCircle, Network, Sparkles, Terminal, XCircle } from 'lucide-react';
import { useCallback, useEffect, useId, useMemo, useRef, useState, type ReactNode } from 'react';
import { Trans, useTranslation } from 'react-i18next';
import { Link, useLocation, useNavigate } from 'react-router';
import type { Coded } from '../../lib/coded';
import { formatAgo, formatClock, formatNumber } from '../../lib/format';
import { useMe } from '../../lib/session';
import { formatTokens } from '../../lib/tokens';
import {
  Ago,
  Badge,
  Button,
  EmptyState,
  Input,
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
  Tooltip,
  type Tone,
} from '../../ui';
import { prefersReducedMotion } from '../../ui/chart/theme';
import { cx } from '../../ui/cx';
import { ModelCalls } from '../assistant/ModelCalls';
import { failureText, retryParams } from '../assistant/retry';
import { useToolDisplayName } from '../assistant/toolDisplay';
import type { Step } from '../assistant/types';
import type { EvidenceItem } from '../evidence/EvidenceDrawer';
import { ReportFeedback } from '../feedback/FeedbackButtons';
import { useTimezone } from '../incidents/time';
import { CopyButton, Expand } from '../mcp/parts';
import { usePageBySource } from '../reports/api';
import { ReportLanguageBadge } from '../reports/ReportLanguageBadge';
import { KvBlock } from '../reports/blocks/CoreBlocks';
import { BlockFold, PageRenderContext, type RefSourceMeta } from '../reports/blocks/RichText';
import { TimelineBlock, TopologyBlock } from '../reports/blocks/VisualBlocks';
import { extractInlineRefs } from '../reports/format';
import type {
  EvidenceBlockData,
  KvBlockData,
  TimelineBlockData,
  TimelineEvent,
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
  useStepsById,
  useUnreview,
  type ActionKind,
  type ActionResult,
  type AutoState,
  type Evidence,
  type HistoryEntry,
  type ManualCauseInput,
  type Report,
  type ReportStatus,
} from './api';
import { draftRejectedDetail } from './draftProblems';
import { InvestigateCitationChip, InvestigateEvidenceContext, InvestigateRefChips } from './EvidenceChips';
import { formatSpan, formatWindow, useNow } from './format';
import { LogEvidence } from './LogEvidence';
import { pastCasesOf } from './pastCaseData';
import { PastCases } from './PastCases';
import { ProcessTurns } from './ProcessTurns';
import { RcaCandidates, RcaEvidence } from './RcaEvidence';
import { RelatedAlerts } from './Related';
import { reportAddress } from './reportAddress';
import { QuietMark, Truncated } from './Truncated';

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
      className={cx(
        'ui-reveal rounded-lg border px-3.5 py-2.5',
        retry ? 'border-warn/35 bg-warn-soft/20' : 'border-line bg-bg/45',
      )}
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
                <span aria-hidden className="size-1.5 rounded-full bg-bad" />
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
                <span title={call.name} className="shrink-0 font-medium text-muted">
                  {toolDisplay(call.name, call.kind === 'delegate')}
                </span>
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
              className="mt-0.5 self-start text-[11.5px] font-medium text-accent-fg hover:underline"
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
        <Button type="submit" size="sm" disabled={steer.isPending || clue.trim() === ''}>{t('steer.send')}</Button>
      </div>
      {steer.isError ? (
        <p role="alert" className="m-0 text-[13px] text-bad-text">{steer.error.message}</p>
      ) : sent > 0 && (
        <p key={sent} role="status" className="ui-reveal m-0 text-[13px] text-muted">{t('steer.sent')}</p>
      )}
    </form>
  );
}

const statusTone: Record<ReportStatus, Tone> = {
  queued: 'info',
  investigating: 'info',
  awaiting_review: 'warn',
  confirmed: 'ok',
  rejected: 'neutral',
  inconclusive: 'warn',
  failed: 'bad',
  skipped: 'neutral',
};

type FrameTone = 'ok' | 'neutral' | 'warn' | 'bad';
const frameTone: Record<ReportStatus, FrameTone> = {
  queued: 'neutral',
  investigating: 'neutral',
  awaiting_review: 'neutral',
  confirmed: 'ok',
  rejected: 'neutral',
  inconclusive: 'warn',
  failed: 'bad',
  skipped: 'neutral',
};
const frameStyle: Record<FrameTone, { box: string; head: string; icon: string; heading: string; rule: string }> = {
  ok: { box: 'border-ok-line bg-ok-soft/20', head: 'border-ok-line/80', icon: 'text-ok', heading: 'text-muted', rule: 'border-ok-line/60' },
  neutral: { box: 'border-line bg-panel', head: 'border-panel-2', icon: 'text-dim', heading: 'text-muted', rule: 'border-panel-2' },
  warn: { box: 'border-warn/40 bg-warn-soft/20', head: 'border-warn/35', icon: 'text-warn', heading: 'text-muted', rule: 'border-warn/35' },
  bad: { box: 'border-bad-line bg-bad-soft/40', head: 'border-bad-line', icon: 'text-bad', heading: 'text-muted', rule: 'border-bad-line' },
};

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

function Heading({ tone, children }: { tone: FrameTone; children: ReactNode }) {
  return <h3 className={`mb-1.5 text-xs font-semibold leading-[18px] ${frameStyle[tone].heading}`}>{children}</h3>;
}

function prettyArguments(value: unknown): string {
  if (value === null || value === undefined) return '';
  try {
    return JSON.stringify(value, null, 2);
  } catch {
    return String(value);
  }
}

function Block({ title, children }: { title: string; children: string }) {
  return (
    <div className="flex flex-col gap-1">
      <span className="text-xs text-dim">{title}</span>
      <pre className="m-0 max-h-60 overflow-auto whitespace-pre-wrap break-all rounded-lg border border-line bg-code-bg px-3 py-2 font-mono text-xs leading-[18px] text-code-fg">{children}</pre>
    </div>
  );
}

function StepDetail({ step }: { step: Step }) {
  const { t } = useTranslation('investigate');
  const args = prettyArguments(step.arguments);
  return (
    <div className="flex flex-col gap-2">
      <p className="m-0 text-xs text-dim">
        <span className="font-mono text-muted">{step.name}</span> · {t(`step.${step.status}`, { defaultValue: step.status })}
        {step.duration_ms > 0 && ` · ${formatSpan(step.duration_ms)}`}
        {step.truncated && ` · ${t('truncated')}`}
        {step.concluded && ` · ${t('concluded')}`}
      </p>
      {args && <Block title={t('arguments')}>{args}</Block>}
      <LogEvidence step={step} />
      <RcaEvidence step={step} />
      {step.error && <p role="alert" className="m-0 text-[13px] text-bad-text">{step.error}</p>}
      {step.result ? <Block title={t(step.concluded ? 'conclusion' : 'result')}>{step.result}</Block> : <p className="m-0 text-[13px] text-dim">{t('noResult')}</p>}
      {step.concluded && step.full_result && <Block title={t('detail')}>{step.full_result}</Block>}
    </div>
  );
}

type StepsQuery = ReturnType<typeof useStepsById>;
type EvidenceState = 'abnormal' | 'normal' | 'empty' | 'unknown';

const evidenceDot: Record<EvidenceState, string> = {
  abnormal: 'bg-bad',
  normal: 'bg-ok',
  empty: 'bg-line-strong',
  unknown: 'bg-warn',
};

function useReadableToolName() {
  const { t: tToolsets } = useTranslation('toolsets', { useSuspense: false });
  const { t: tReports } = useTranslation('reports', { useSuspense: false });
  return (tool: string): string => {
    const fromToolsets = tToolsets(`tools.${tool}.name`, { defaultValue: '' });
    if (fromToolsets) return fromToolsets;
    return tReports(`evidence.tools.${tool}`, { defaultValue: tool });
  };
}

function EvidenceRows({
  report,
  entries,
  steps,
  open,
  highlightedRef,
  onToggle,
}: {
  report: Report;
  entries: { item: Evidence; index: number; state: EvidenceState }[];
  steps: StepsQuery;
  open: Set<number>;
  highlightedRef: string | null;
  onToggle: (index: number) => void;
}) {
  const { t } = useTranslation('investigate');
  const readableTool = useReadableToolName();
  return (
    // From sm up the rows share columns, so every finding starts after the widest tool name.
    <ol className="m-0 flex list-none flex-col gap-1.5 p-0 text-[13px] leading-[22px] sm:grid sm:grid-cols-[auto_auto_auto_minmax(0,1fr)_auto] sm:gap-x-2">
      {entries.map(({ item, index, state }) => {
        const expanded = open.has(index);
        const step = steps.data?.find(candidate => candidate.id === item.step_id);
        const cleanFinding = extractInlineRefs(item.finding);
        const isHighlighted = highlightedRef !== null && item.ref === highlightedRef;
        const toolLabel = readableTool(item.tool);

        return (
          <li
            key={`${item.ref}-${index}`}
            id={`evidence-row-${index}`}
            className={cx(
              'flex flex-col gap-1.5 rounded-lg border px-2.5 py-1.5 sm:col-span-full sm:grid sm:grid-cols-subgrid sm:gap-x-2',
              isHighlighted ? 'border-accent-fg bg-selected/60' : 'border-panel-2 bg-bg/40',
            )}
          >
            <div className="flex w-full items-start gap-x-2 sm:col-span-full sm:grid sm:grid-cols-subgrid">
              <button
                type="button"
                aria-expanded={expanded}
                onClick={() => onToggle(index)}
                className="motion-fast flex min-w-0 flex-1 flex-wrap items-start gap-x-2 rounded text-left transition-colors hover:text-accent-fg sm:col-span-4 sm:grid sm:grid-cols-subgrid"
              >
                <span className={cx('mt-2 size-2 shrink-0 rounded-full', evidenceDot[state])} aria-hidden />
                <span className="w-4 shrink-0 font-mono text-xs tabular-nums text-dim">{index + 1}</span>
                <span
                  title={toolLabel !== item.tool ? item.tool : undefined}
                  className={cx(
                    'min-w-0 shrink self-start truncate rounded bg-panel-2 px-1.5 text-xs font-medium leading-[22px] text-code-fg sm:shrink-0 sm:text-center',
                    toolLabel === item.tool && 'font-mono',
                  )}
                >
                  {toolLabel}
                </span>
                <span className="order-last min-w-0 basis-full break-words pl-[26px] text-fg sm:order-none sm:flex-1 sm:basis-0 sm:pl-0">
                  {cleanFinding.clean || item.finding}
                  {item.origin === 'draft' && <QuietMark label={t('evidenceDraft')} hint={t('evidenceDraftHint')} />}
                  <Truncated report={report} field={`evidence[${index}].finding`} />
                </span>
              </button>
              <div className="flex shrink-0 items-center gap-1 pt-0.5">
                {item.ref && <InvestigateCitationChip code={item.ref} citedText={cleanFinding.clean || item.finding} />}
                <button
                  type="button"
                  aria-label={cleanFinding.clean || item.finding}
                  aria-expanded={expanded}
                  onClick={() => onToggle(index)}
                  className="motion-fast inline-flex size-5 items-center justify-center rounded text-dim transition-colors hover:text-fg"
                >
                  <ChevronRight size={14} aria-hidden className={`motion-base transition-transform ${expanded ? 'rotate-90' : ''}`} />
                </button>
              </div>
            </div>
            {item.source && (
              <Link to={item.source.link} className="motion-fast ml-[26px] self-start sm:col-span-full text-[12px] text-dim no-underline transition-colors hover:text-accent-fg">
                {t('evidenceSource', { title: item.source.title })}{item.source.heading && ` › ${item.source.heading}`}
              </Link>
            )}
            <div className="sm:col-span-full">
            <Expand open={expanded}>
              <div className="ml-[26px] border-l border-line pl-3 pt-1">
                {steps.isPending && steps.fetchStatus !== 'idle' && <p className="m-0 text-[13px] text-dim">{t('stepsLoading')}</p>}
                {steps.isError && (
                  <p role="alert" className="m-0 text-[13px] text-bad-text">
                    {t('stepsFailed', { message: steps.error.message })} <button type="button" className="font-semibold underline" onClick={() => void steps.refetch()}>{t('retry')}</button>
                  </p>
                )}
                {steps.data && (step ? <StepDetail step={step} /> : <p className="m-0 text-[13px] text-warn">{t('stepMissing')}</p>)}
              </div>
            </Expand>
            </div>
          </li>
        );
      })}
    </ol>
  );
}

function EvidenceSection({
  report,
  items,
  stateMap,
  steps,
  open,
  highlightedRef,
  onToggle,
}: {
  report: Report;
  items: Evidence[];
  stateMap: Map<string, EvidenceState>;
  steps: StepsQuery;
  open: Set<number>;
  highlightedRef: string | null;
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

  const normalHasOpen = normal.some(e => open.has(e.index));
  const emptyHasOpen = empty.some(e => open.has(e.index));

  return (
    <div className="flex flex-col gap-2">
      {primary.length > 0 && (
        <EvidenceRows
          report={report}
          entries={primary}
          steps={steps}
          open={open}
          highlightedRef={highlightedRef}
          onToggle={onToggle}
        />
      )}
      {normal.length > 0 && (
        <BlockFold
          key={normalHasOpen ? 'normal-open' : 'normal'}
          title={t('panel.normalEvidence', { count: normal.length })}
          count={normal.length}
          tone="ok"
          defaultOpen={normalHasOpen}
        >
          <EvidenceRows
            report={report}
            entries={normal}
            steps={steps}
            open={open}
            highlightedRef={highlightedRef}
            onToggle={onToggle}
          />
        </BlockFold>
      )}
      {empty.length > 0 && (
        <BlockFold
          key={emptyHasOpen ? 'empty-open' : 'empty'}
          title={t('panel.emptyEvidence', { count: empty.length })}
          count={empty.length}
          defaultOpen={emptyHasOpen}
        >
          <EvidenceRows
            report={report}
            entries={empty}
            steps={steps}
            open={open}
            highlightedRef={highlightedRef}
            onToggle={onToggle}
          />
        </BlockFold>
      )}
    </div>
  );
}

function Process({ reportId, pages, active }: { reportId: number; pages: ReturnType<typeof useStepPages>; active: boolean }) {
  const { t } = useTranslation('investigate');
  const steps = pages.data?.steps;
  const earlier = pages.data ? Math.max(0, pages.data.total - pages.data.steps.length) : 0;
  return (
    <div className="flex flex-col gap-2">
      {pages.isPending && <p className="m-0 text-[13px] text-dim">{t('processLoading')}</p>}
      {pages.error && (
        <p role="alert" className="m-0 text-[13px] text-bad-text">
          {t('processFailed', { message: pages.error.message })} <button type="button" className="font-semibold underline" onClick={pages.retry}>{t('retry')}</button>
        </p>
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
      {steps && steps.length > 0 && <ProcessTurns steps={steps} active={active} loadStep={id => fetchReportStep(reportId, id)} loadThinking={id => fetchReportThinking(reportId, id)} />}
      {steps && !active && !pages.hasEarlier && (
        <div className="flex text-xs text-dim">
          <ModelCalls steps={steps} />
        </div>
      )}
    </div>
  );
}

function GapsFold({ report, gaps, open = false }: { report: Report; gaps: string[]; open?: boolean }) {
  const { t } = useTranslation('investigate');
  const system = report.system_gaps ?? [];
  const total = gaps.length + system.length;
  if (total === 0) return null;
  const preview = gaps[0] ?? (system[0] ? systemGapText(system[0], t) : '');
  return (
    <BlockFold
      title={t('panel.gapsFold', { count: total })}
      count={total}
      badge={preview ? <span className="hidden max-w-[340px] truncate text-xs font-normal text-warn/85 md:inline">{preview}</span> : undefined}
      tone="warn"
      defaultOpen={open}
    >
      <div className="text-[13px] leading-5 text-warn">
        <Truncated report={report} field="gaps" />
        <ul className="m-0 flex list-disc flex-col gap-1 pl-5">
          {gaps.map((gap, index) => <li key={index}>{gap}<Truncated report={report} field={`gaps[${index}]`} /></li>)}
          {system.map((gap, index) => <li key={`system-${index}`}>{systemGapText(gap, t)}</li>)}
        </ul>
      </div>
    </BlockFold>
  );
}

const resultTone: Record<string, Tone> = {
  succeeded: 'ok', failed: 'bad', unknown: 'warn', pending: 'info', approved: 'info', running: 'info',
  rejected: 'neutral', expired: 'neutral', cancelled: 'neutral',
};

function ActionOutcome({ result }: { result: ActionResult }) {
  const { t } = useTranslation('investigate', { keyPrefix: 'actions.result' });
  const [open, setOpen] = useState(false);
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
        {result.device && <span className="font-mono text-code-fg">{result.device}</span>}
      </span>
      {output && (
        <div className="flex flex-col gap-1 text-xs">
          <button type="button" aria-expanded={open} onClick={() => setOpen(value => !value)} className="inline-flex w-fit items-center gap-1 text-dim hover:text-fg">
            <ChevronRight size={12} aria-hidden className={`motion-base transition-transform ${open ? 'rotate-90' : ''}`} />
            {t(result.output_cut ? 'outputTail' : 'output')}
          </button>
          <Expand open={open}>
            <pre className="m-0 max-h-48 overflow-auto whitespace-pre-wrap break-all rounded bg-panel-2 px-2 py-1.5 font-mono text-code-fg">{output}</pre>
          </Expand>
        </div>
      )}
    </div>
  );
}

function Actions({ report, tone }: { report: Report; tone: FrameTone }) {
  const { t } = useTranslation('investigate', { keyPrefix: 'actions' });
  const actions = report.actions ?? [];
  const results = report.action_results ?? [];
  const linked = new Set(actions.map(action => action.request_id).filter(id => id !== undefined));
  const unlinked = results.filter(result => !linked.has(result.id));
  if (actions.length === 0 && unlinked.length === 0) return null;
  return (
    <div>
      <Heading tone={tone}>{t('title')}<Truncated report={report} field="actions" /></Heading>
      <ul className="m-0 flex list-none flex-col gap-2 p-0 text-[13px] leading-[22px]">
        {actions.map((action, index) => {
          const result = action.request_id === undefined ? undefined : results.find(item => item.id === action.request_id);
          const commandTruncated = report.truncated_fields?.includes(`actions[${index}].command`) ?? false;
          return (
            <li key={index} className="flex flex-col gap-2 rounded-lg border border-panel-2 bg-bg/40 px-3 py-2.5">
              <div className="flex flex-wrap items-start justify-between gap-x-2.5 gap-y-1.5">
                <div className="flex min-w-0 flex-1 flex-wrap items-center gap-2">
                  <Badge tone={actionTone[action.kind] ?? 'neutral'}>{t(`kind.${action.kind}`, { defaultValue: action.kind })}</Badge>
                  <span className="min-w-0 flex-1 break-words font-medium leading-5 text-fg">
                    {action.title}
                    <Truncated report={report} field={`actions[${index}].title`} />
                  </span>
                </div>
                <div className="shrink-0">
                  {!action.request_id
                    ? <span className="inline-flex rounded border border-dashed border-line px-1.5 py-px text-[11.5px] leading-5 text-dim">{t('manual')}</span>
                    : !result && <Link to={`/approvals?scope=all&id=${action.request_id}`} className="text-xs text-accent-fg hover:underline">{t('filed')} <span className="font-mono">#{action.request_id}</span></Link>}
                </div>
              </div>
              {action.command && (
                <div className="flex items-start gap-2 rounded-md border border-line bg-code-bg px-2.5 py-2">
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
          <li key={`request-${result.id}`} className="flex flex-col gap-1">
            <span className="font-mono text-xs text-code-fg">{result.action}</span>
            <ActionOutcome result={result} />
          </li>
        ))}
      </ul>
      <p className="m-0 mt-2 text-xs text-dim">{t(results.length > 0 ? 'noticeFiled' : 'notice')}</p>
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
      className="ui-reveal flex flex-col gap-2 rounded-lg border border-line-strong bg-panel px-3 py-2.5 text-[13px]"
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
      <Input value={note} onChange={event => setNote(event.target.value)} maxLength={500} aria-label={t('note')} placeholder={t('note')} />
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
  return (
    <div className="flex max-w-full flex-wrap items-center gap-x-2 gap-y-1 text-xs text-muted">
      <span id={labelID} className="shrink-0">{t('historyCount', { count: history.length })}</span>
      <div className="w-[340px] min-w-0 max-w-full">
        <Select value={String(value)} onValueChange={next => onChange(Number(next) === latestId ? null : Number(next))}>
          <SelectTrigger aria-labelledby={labelID}><SelectValue /></SelectTrigger>
          <SelectContent>
            {history.map(entry => (
              <SelectItem key={entry.id} value={String(entry.id)}>
                {formatClock(entry.created_at, timezone, true)} · {t(`status.${entry.status}`, { defaultValue: entry.status })} · {t(`trigger.${entry.trigger}`)}{entry.id === latestId ? t('latestMark') : ''}
              </SelectItem>
            ))}
          </SelectContent>
        </Select>
      </div>
    </div>
  );
}

function NeutralBox({ title, children }: { title: string; children: ReactNode }) {
  const { t } = useTranslation('investigate');
  return (
    <section id="investigation" aria-label={t('title')} className={`scroll-mt-4 rounded-[10px] border ${frameStyle.neutral.box}`}>
      <div className={`flex items-center gap-2 border-b px-4 py-3 ${frameStyle.neutral.head}`}>
        <Sparkles size={18} aria-hidden className={frameStyle.neutral.icon} />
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

function RunButton({ report, incidentId, canOperate, label, onStarted }: { report: Report | null; incidentId: string | number; canOperate: boolean; label: string; onStarted: () => void }) {
  const run = useRunInvestigation(incidentId);
  if (!canOperate) return null;
  return (
    <>
      <Button size="sm" variant={report ? 'secondary' : 'primary'} disabled={run.isPending} onClick={() => run.mutate(undefined, { onSuccess: onStarted })}>
        {label}
      </Button>
      {run.isError && <p role="alert" className="ui-reveal m-0 basis-full text-[13px] text-bad">{run.error.message}</p>}
    </>
  );
}

function shortHeadline(text: string, maxRunes = 40): string {
  const clean = extractInlineRefs(text).clean.split(/[。\n]/)[0].trim();
  const chars = [...clean];
  if (chars.length <= maxRunes) return clean;
  return `${chars.slice(0, maxRunes - 1).join('')}…`;
}

function ReportView({ report, history, auto, incidentId, onPick, joinedAfter = 0 }: { report: Report; history: HistoryEntry[]; auto: AutoState; incidentId: string | number; onPick: (id: number | null) => void; joinedAfter?: number }) {
  const { t } = useTranslation('investigate');
  const { t: tReports } = useTranslation('reports');
  const { t: tEvidence } = useTranslation('evidence', { useSuspense: false });
  const reasonOf = useReason();
  const me = useMe();
  const timezone = useTimezone();
  const role = me.data?.role;
  const canOperate = role === 'admin' || role === 'operator';
  const admin = role === 'admin';
  const status = report.status;
  const active = isActive(status);
  const tone = frameTone[status];
  const style = frameStyle[tone];
  const now = useNow(active);

  const [wantSteps, setWantSteps] = useState(false);
  const [showProcess, setShowProcess] = useState(false);
  const [showFullConclusion, setShowFullConclusion] = useState(false);
  const [openGaps, setOpenGaps] = useState(false);
  const [openEvidence, setOpenEvidence] = useState<Set<number>>(() => new Set());
  const [highlightedRef, setHighlightedRef] = useState<string | null>(null);

  const evidence = useMemo(() => report.evidence ?? [], [report.evidence]);
  const ran = !active && status !== 'skipped';
  const pageQuery = usePageBySource('report', report.id, ran);
  const candidates = useLatestStep(report.id, 'get_rca_candidates', report.run_id !== null && ran);
  const similar = useLatestStep(report.id, 'similar_incidents', report.run_id !== null && ran);
  const pastCases = useMemo(() => pastCasesOf(similar.data), [similar.data]);
  const unreview = useUnreview(report.id);
  const evidenceIds = useMemo(() => [...new Set(evidence.map(item => item.step_id).filter(id => id > 0))].sort((a, b) => a - b), [evidence]);
  const steps = useStepsById(report.id, evidenceIds, wantSteps || ran);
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
  const startedAt = report.started_at ?? report.created_at;
  const finishedAt = report.finished_at ?? report.created_at;
  const hasRootCause = (status === 'awaiting_review' || status === 'confirmed' || status === 'rejected') && report.root_cause !== '';
  const complete = status === 'awaiting_review' || status === 'confirmed' || status === 'rejected';
  const noFault = complete ? report.no_fault ?? '' : '';
  const absolute = (iso: string) => formatClock(iso, timezone, true);
  const retrying = status === 'queued' && report.reason_code === 'retry_scheduled';
  const timeWindow = formatWindow(report.window_start, report.window_end, timezone);
  const title = status === 'skipped' ? t('noAutoTitle') : t('title');
  const reason = reasonOf(report);
  const admitted = status === 'skipped' ? '' : admittedNote(report, t);

  const snapshotBlocks = pageQuery.detail?.snapshot.blocks ?? [];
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
        for (const ref of row.refs?.length ? row.refs : [row.ref]) map.set(ref, s);
      }
    }
    return map;
  }, [snapshotEvidenceBlock]);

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
      onInspectRef: (ref: string) => {
        const idx = evidence.findIndex(item => item.ref === ref);
        if (idx < 0) return;
        setWantSteps(true);
        setHighlightedRef(ref);
        setOpenEvidence(prev => new Set(prev).add(idx));
        requestAnimationFrame(() => {
          document.getElementById(`evidence-row-${idx}`)?.scrollIntoView({ behavior: prefersReducedMotion() ? 'auto' : 'smooth', block: 'nearest' });
        });
      },
    };
  }, [evidence, evidenceStateMap, pageQuery.detail]);

  const resolveEvidence = useCallback(
    (ref: string, citedText?: string): EvidenceItem | null => {
      const ev = evidence.find(item => item.ref === ref);
      const step =
        steps.data?.find(candidate => (ev && candidate.id === ev.step_id) || candidate.ref === ref) ??
        pages.data?.steps.find(candidate => candidate.ref === ref);

      if (!step && !ev) return null;

      if (step) {
        const inlineResult =
          step.concluded && step.full_result
            ? step.full_result
            : step.result || undefined;
        const needsFetch =
          step.id > 0 && (!inlineResult || (step.concluded === true && !step.full_result));
        const facts =
          (step.redacted ?? 0) > 0
            ? [
                {
                  label: tEvidence('drawer.factLabels.redacted'),
                  value: tEvidence('drawer.redacted', { count: step.redacted }),
                },
              ]
            : undefined;

        return {
          ref,
          tool: step.name,
          args: step.arguments,
          at: step.started_at,
          durationMs: step.duration_ms,
          status: step.status,
          summary: ev?.finding || step.summary || step.error || '',
          result: inlineResult,
          loadFull: needsFetch
            ? async () => {
                const full = await fetchReportStep(report.id, step.id);
                if (full.concluded && full.full_result) return full.full_result;
                return full.result || full.error || '';
              }
            : undefined,
          facts,
          citedText: citedText || ev?.finding,
        };
      }

      const fallbackEv = ev!;
      return {
        ref: fallbackEv.ref,
        tool: fallbackEv.tool,
        args: null,
        at: report.finished_at ?? report.created_at,
        durationMs: 0,
        status: 'ok',
        summary: fallbackEv.finding,
        loadFull:
          fallbackEv.step_id > 0
            ? async () => {
                const full = await fetchReportStep(report.id, fallbackEv.step_id);
                if (full.concluded && full.full_result) return full.full_result;
                return full.result || full.error || '';
              }
            : undefined,
        citedText: citedText || fallbackEv.finding,
      };
    },
    [evidence, pages.data?.steps, report.created_at, report.finished_at, report.id, steps.data, tEvidence],
  );

  const toggleEvidenceRow = (index: number) => {
    setWantSteps(true);
    setOpenEvidence(current => {
      const next = new Set(current);
      if (!next.delete(index)) next.add(index);
      return next;
    });
  };

  const checksList = report.refutation_checks ?? [];
  const checkCountValue = checksList.length > 0 ? checksList.length : report.refutation ? 1 : 0;
  const primaryEvidenceRefs = useMemo(
    () =>
      evidence
        .filter(item => evidenceStateMap.get(item.ref) === 'abnormal')
        .map(item => item.ref)
        .filter(Boolean)
        .slice(0, 4),
    [evidence, evidenceStateMap],
  );
  const scrollToSection = (sectionId: string, expandGaps = false) => {
    if (expandGaps) setOpenGaps(true);
    requestAnimationFrame(() => {
      document.getElementById(sectionId)?.scrollIntoView({ behavior: prefersReducedMotion() ? 'auto' : 'smooth', block: 'nearest' });
    });
  };

  // Timeline fallback when snapshot hasn't loaded or doesn't exist yet
  const fallbackTimelineData: TimelineBlockData | null = useMemo(() => {
    if (snapshotTimelineBlock?.data) return snapshotTimelineBlock.data as TimelineBlockData;
    const events: TimelineEvent[] = [];
    const pushIso = (iso: string | null, kind: string) => {
      if (!iso) return;
      const ms = Date.parse(iso);
      if (!Number.isNaN(ms)) events.push({ at: ms, kind });
    };
    pushIso(report.window_start, 'onset');
    pushIso(report.window_end, 'window_end');
    pushIso(report.started_at, 'investigation_started');
    pushIso(report.finished_at, 'investigation_finished');
    if (events.length === 0) return null;
    events.sort((a, b) => a.at - b.at);
    return { events, total: events.length, omitted: 0 };
  }, [snapshotTimelineBlock, report.window_start, report.window_end, report.started_at, report.finished_at]);

  const conclusionFullText = hasRootCause ? report.root_cause : noFault;
  const conclusionHeadline = useMemo(() => {
    if (report.headline && report.headline.trim()) return report.headline.trim();
    if (conclusionFullText) return shortHeadline(conclusionFullText, 40);
    return '';
  }, [report.headline, conclusionFullText]);

  const hasLongConclusion =
    Boolean(conclusionFullText) &&
    (conclusionFullText.trim() !== conclusionHeadline ||
      Boolean(report.truncated_fields?.includes(hasRootCause ? 'root_cause' : 'no_fault')));

  const topologyData = (snapshotTopologyBlock?.data ?? null) as TopologyBlockData | null;
  const impactKvData: KvBlockData | null = useMemo(() => {
    if (snapshotImpactBlock?.data) return snapshotImpactBlock.data as KvBlockData;
    const pairs: NonNullable<KvBlockData['pairs']> = [];
    if (report.object) pairs.push({ key: t('object'), text: report.object });
    if (timeWindow) pairs.push({ key: t('window'), text: timeWindow });
    if (report.rca_top_object && report.rca_agreement !== 'top') {
      pairs.push({ key: t('panel.algorithmTop'), text: report.rca_top_object });
    }
    return pairs.length > 0 ? { pairs } : null;
  }, [snapshotImpactBlock, report.object, report.rca_top_object, report.rca_agreement, timeWindow, t]);

  const hasRightRail = ran && (Boolean(topologyData?.nodes?.length) || Boolean(impactKvData?.pairs?.length));

  const startRun = <RunButton report={report} incidentId={incidentId} canOperate={canOperate} label={status === 'skipped' ? t('start') : t('rerun')} onStarted={() => onPick(null)} />;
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

  const inputTokens = report.input_tokens ?? 0;
  const outputTokens = report.output_tokens ?? 0;
  const hasTokenUsage = inputTokens > 0 || outputTokens > 0;
  const runSummary = ran ? t(hasTokenUsage ? 'runSummaryTokens' : 'runSummary', {
    span: formatSpan(report.duration_ms),
    count: report.tool_calls,
    input: formatTokens(inputTokens),
    output: formatTokens(outputTokens),
    ago: formatAgo(finishedAt),
  }) : '';
  const cacheHit = inputTokens > 0 && report.cache_read_tokens != null
    ? t('runCacheHitRate', { rate: formatNumber(report.cache_read_tokens / inputTokens, { style: 'percent', maximumFractionDigits: 1 }) })
    : '';
  const runUsage = [runSummary, cacheHit].filter(Boolean).join(' · ');

  return (
    <InvestigateEvidenceContext.Provider value={resolveEvidence}>
      <PageRenderContext.Provider value={refContext}>
        <section id="investigation" aria-label={t('title')} className={`scroll-mt-4 rounded-[10px] border ${style.box}`}>
        <header className={`flex flex-wrap items-center gap-x-3 gap-y-2 border-b px-4 py-2.5 ${style.head}`}>
          {active ? <Loader size={17} aria-hidden className="animate-spin text-accent-fg" /> : <Sparkles size={17} aria-hidden className={style.icon} />}
          <h2 className="text-[15px] font-semibold leading-6">{title}</h2>
          {status !== 'skipped' && <Badge tone={statusTone[status]}>{t(retrying ? 'status.retrying' : `status.${status}`)}</Badge>}
          {report.mode === 'algorithm_only' && <><Badge tone="neutral">{t('algorithmOnly')}</Badge><ModelHint admin={admin} /></>}
          <ReportLanguageBadge language={pageQuery.detail?.language ?? pageQuery.summary?.language} variant="detail" />
          {(report.model_retries ?? 0) > 0 && status !== 'queued' && <span className="text-xs text-muted">{t('attempt', { n: (report.model_retries ?? 0) + 1 })}</span>}
          {active && <span className="text-xs text-muted">{t(status === 'queued' ? 'waited' : 'investigated', { span: formatSpan(now - new Date(status === 'queued' ? report.created_at : startedAt).getTime()) })}</span>}
          {ran && (
            <Tooltip content={`${absolute(finishedAt)} · ${runUsage}`}>
              <span className="text-xs text-dim">
                <Ago at={finishedAt} timezone={timezone} className="text-dim" />
              </span>
            </Tooltip>
          )}
          <span className="ml-auto flex flex-wrap items-center gap-2">
            {pageQuery.summary && (
              <Link to={pageQuery.summary.path} className="inline-flex items-center gap-1 rounded-md px-2 py-1 text-xs font-medium text-accent-fg hover:bg-panel-2/60 hover:underline">
                <span>{t('panel.openSnapshot')}</span>
                <ExternalLink size={12} aria-hidden />
              </Link>
            )}
            {(complete || status === 'inconclusive') && <ReportFeedback reportId={report.id} />}
            {canOperate && (
              <>
                {status === 'awaiting_review' && (
                  <>
                    <Button size="sm" disabled={reviewing === 'reject'} onClick={() => { reject.reset(); setReviewing('reject'); }}>
                      {t(noFault ? 'review.rejectNoFaultButton' : 'review.rejectButton')}
                    </Button>
                    <Button size="sm" variant="primary" disabled={reviewing === 'confirm'} onClick={() => { confirm.reset(); setReviewing('confirm'); }}>
                      {t(noFault ? 'review.confirmNoFaultButton' : 'review.confirmButton')}
                    </Button>
                  </>
                )}
                {canRecord && (
                  <Button size="sm" disabled={reviewing === 'manual'} onClick={() => { record.reset(); setReviewing('manual'); }}>
                    {t('review.manualButton')}
                  </Button>
                )}
                {status !== 'skipped' && !active && startRun}
              </>
            )}
          </span>
        </header>

        <div className="flex flex-col gap-3.5 px-4 pb-4 pt-3.5">
          {reviewing && status === 'awaiting_review' && (
            <ReviewForm
              title={reviewing === 'confirm' ? t('review.confirmPrompt') : t(noFault ? 'review.rejectNoFaultPrompt' : 'review.rejectPrompt')}
              confirmLabel={reviewing === 'confirm' ? t('review.confirmSubmit') : t('review.rejectSubmit')}
              pending={review.isPending}
              error={review.isError ? review.error.message : null}
              onSubmit={({ note }) => review.mutate(note, { onSuccess: () => setReviewing(null) })}
              onCancel={() => setReviewing(null)}
            />
          )}

          {reviewing === 'manual' && canRecord && (
            <ReviewForm manual title={t('review.manualButton')} confirmLabel={t('review.manualSubmit')}
              pending={record.isPending} error={record.isError ? record.error.message : null}
              onSubmit={input => record.mutate(input, { onSuccess: () => setReviewing(null) })}
              onCancel={() => setReviewing(null)}
            />
          )}
          {status === 'confirmed' && report.reviewed_at && reviewedBy(report.manual_root_cause ? 'manualBy' : 'confirmedBy')}
          {status === 'rejected' && report.reviewed_at && reviewedBy(noFault ? 'rejectedNoFaultBy' : 'rejectedBy')}

          {status === 'skipped' && (
            <>
              <p className="m-0 text-[13px] leading-5 text-muted">{reason || t('skippedFallback')}</p>
              {canOperate && <div className="flex flex-wrap items-center gap-3">{!auto.model_configured && <ModelHint admin={admin} />}{startRun}</div>}
            </>
          )}

          {admitted && <p className="m-0 text-[13px] leading-5 text-muted">{admitted}</p>}
          {status === 'queued' && (
            <p className="m-0 text-[13px] text-muted">
              {retrying
                ? t(report.reason_params?.cause === 'interrupted' ? 'retryNote.interrupted' : 'retryNote.model', {
                    attempt: report.reason_params?.attempt, max: report.reason_params?.max, time: report.retry_at ? absolute(report.retry_at) : '',
                  })
                : t(report.reason_code === 'converging' ? 'convergingNote' : 'queuedNote')}
            </p>
          )}
          {joinedAfter > 0 && !active && (
            <div className="ui-reveal flex flex-wrap items-center gap-x-3 gap-y-2 rounded-lg border border-warn/30 bg-warn-soft px-3 py-2">
              <p className="m-0 min-w-0 flex-1 text-[13px] leading-5 text-fg">{t('group.joinedAfter', { count: joinedAfter })}</p>
              <RunButton report={report} incidentId={incidentId} canOperate={canOperate} label={t('rerun')} onStarted={() => onPick(null)} />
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

          {ran ? (
            <div className="grid grid-cols-1 items-start gap-4 lg:grid-cols-12">
              <div className={cx('flex min-w-0 flex-col gap-3.5', hasRightRail ? 'lg:col-span-8' : 'lg:col-span-12')}>
                {(hasRootCause || noFault) && (
                  <div
                    className={cx(
                      'flex flex-col gap-2 rounded-lg border border-l-[3px] px-3.5 py-3',
                      status === 'rejected'
                        ? 'border-line border-l-dim bg-panel-2/40 opacity-75'
                        : noFault
                          ? 'border-info/30 border-l-info bg-info-soft/30'
                          : 'border-ok-line/70 border-l-ok bg-ok-soft/25',
                    )}
                  >
                    <div className="flex flex-wrap items-center gap-2 text-xs">
                      <Badge tone={status === 'rejected' ? 'neutral' : hasRootCause ? 'ok' : 'info'}>
                        {hasRootCause
                          ? t(report.manual_root_cause ? 'review.manualRecorded' : status === 'rejected' ? 'rejectedRootCause' : 'rootCause')
                          : t(status === 'rejected' ? 'rejectedNoFault' : 'noFault')}
                      </Badge>
                      {report.object && (
                        <span className="rounded bg-panel-2 px-1.5 py-px font-mono text-[11.5px] font-semibold text-fg">
                          {report.object}
                          <Truncated report={report} field="object" />
                        </span>
                      )}
                      {hasRootCause && !report.manual_root_cause && <Agreement report={report} />}
                      {noFault && report.rca_top_object && (
                        <span className="font-mono text-[11px] text-muted">
                          {t('noFaultRuledOut')} {report.rca_top_object}
                        </span>
                      )}
                      <span className="ml-auto flex flex-wrap items-center gap-2">
                        {!report.manual_root_cause && primaryEvidenceRefs.length > 0 && (
                          <InvestigateRefChips
                            refs={primaryEvidenceRefs}
                            citedText={conclusionHeadline || conclusionFullText}
                            maxVisible={3}
                          />
                        )}
                        {timeWindow && <span className="font-mono text-[11px] text-dim">{timeWindow}</span>}
                      </span>
                    </div>

                    <p className="m-0 text-[15px] font-semibold leading-6 text-fg">
                      {conclusionHeadline}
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
                          <p className="m-0 border-l border-line pl-3 text-[13px] leading-5 text-muted">
                            {conclusionFullText}
                          </p>
                        </Expand>
                      </div>
                    )}
                  </div>
                )}

                {(status === 'inconclusive' || status === 'failed') && reason && (
                  <div className={cx('rounded-lg border border-l-[3px] px-3.5 py-2.5 text-[13px] leading-5', status === 'failed' ? 'border-bad-line border-l-bad bg-bad-soft/40 text-bad-text' : 'border-warn/35 border-l-warn bg-warn-soft/35 text-fg')}>
                    {reason}
                  </div>
                )}

                <div className="flex flex-wrap items-center gap-x-3 gap-y-1.5 rounded-lg border border-panel-2 bg-bg/45 px-3.5 py-2 text-xs">
                  <button
                    type="button"
                    disabled={evidence.length === 0}
                    onClick={() => scrollToSection('inv-evidence')}
                    title={evidence.length > 0 ? t('panel.jumpToEvidence') : undefined}
                    className="motion-fast -mx-1.5 inline-flex items-center gap-1.5 rounded px-1.5 py-0.5 text-muted transition-colors hover:bg-panel-2/70 hover:text-fg disabled:cursor-default disabled:hover:bg-transparent disabled:hover:text-muted"
                  >
                    <span className="text-dim">{t('panel.statEvidence')}</span>
                    <span className="font-mono font-semibold tabular-nums text-fg">{evidence.length}</span>
                  </button>
                  <span aria-hidden className="text-line-strong">·</span>
                  <button
                    type="button"
                    disabled={gapCount === 0}
                    onClick={() => scrollToSection('inv-gaps', true)}
                    title={gapCount > 0 ? t('panel.jumpToGaps') : undefined}
                    className={cx(
                      'motion-fast -mx-1.5 inline-flex items-center gap-1.5 rounded px-1.5 py-0.5 transition-colors disabled:cursor-default disabled:hover:bg-transparent',
                      gapCount > 0 ? 'text-warn hover:bg-warn-soft/35 hover:brightness-110' : 'text-dim',
                    )}
                  >
                    {gapCount > 0 && <span aria-hidden className="size-1.5 rounded-full bg-warn" />}
                    <span>{t('panel.statGaps')}</span>
                    <span className="font-mono font-semibold tabular-nums">{gapCount}</span>
                  </button>
                  <span aria-hidden className="text-line-strong">·</span>
                  <button
                    type="button"
                    disabled={checkCountValue === 0}
                    onClick={() => scrollToSection('inv-checks')}
                    title={checkCountValue > 0 ? t('panel.jumpToChecks') : undefined}
                    className="motion-fast -mx-1.5 inline-flex items-center gap-1.5 rounded px-1.5 py-0.5 text-muted transition-colors hover:bg-panel-2/70 hover:text-fg disabled:cursor-default disabled:hover:bg-transparent disabled:hover:text-muted"
                  >
                    <span className="text-dim">{t('panel.statChecks')}</span>
                    <span className="font-mono font-semibold tabular-nums text-fg">{checkCountValue}</span>
                  </button>
                  <span className="ml-auto inline-flex items-center gap-1.5 text-dim">
                    <span>{t('panel.statDuration')}</span>
                    <span className="font-mono tabular-nums text-muted">{formatSpan(report.duration_ms)}</span>
                  </span>
                </div>

                {status !== 'failed' && <Actions report={report} tone={tone} />}

                {fallbackTimelineData && (fallbackTimelineData.events?.length ?? 0) > 0 && (
                  <div className="rounded-lg border border-panel-2 bg-bg/35 px-3.5 py-2.5">
                    <Heading tone={tone}>{t('panel.faultTimeline')}</Heading>
                    <TimelineBlock data={fallbackTimelineData} />
                  </div>
                )}

                {report.run_id !== null && (
                  candidates.isError ? (
                    <p role="alert" className="m-0 text-[13px] text-bad-text">
                      {t('rca.loadFailed', { message: candidates.error.message })} <button type="button" className="font-semibold underline" onClick={() => void candidates.refetch()}>{t('retry')}</button>
                    </p>
                  ) : (
                    <div className={status === 'rejected' ? 'opacity-70' : ''}>
                      <RcaCandidates report={report} step={candidates.data} headingClass={style.heading} />
                    </div>
                  )
                )}

                {checksList.length > 0 ? (
                  <div id="inv-checks" className="scroll-mt-4">
                    <Heading tone={tone}>{t('panel.refutationChecks')}</Heading>
                    <ul className="m-0 flex list-none flex-col gap-1.5 p-0">
                      {checksList.map((c, idx) => {
                        const result = c.result === 'held' ? 'pass' : c.result === 'refuted' ? 'fail' : 'unknown';
                        const Icon = result === 'pass' ? CheckCircle2 : result === 'fail' ? XCircle : HelpCircle;
                        const iconColor = result === 'pass' ? 'text-ok' : result === 'fail' ? 'text-bad' : 'text-warn';
                        const label = tReports(`checklist.${result}`);
                        return (
                          <li key={idx} className="flex items-start gap-2 rounded-md border border-panel-2/80 bg-bg/40 px-2.5 py-1.5 text-[13px] leading-5">
                            <Tooltip content={label}>
                              <span tabIndex={0} className="mt-0.5 inline-flex shrink-0 rounded-full outline-offset-2">
                                <Icon size={15} aria-label={label} className={iconColor} />
                              </span>
                            </Tooltip>
                            <span className={cx('min-w-0 flex-1 break-words', result === 'unknown' ? 'text-muted' : 'text-fg')}>
                              {c.check}
                            </span>
                            <InvestigateRefChips refs={c.refs} citedText={c.check} className="mt-0.5 shrink-0" />
                          </li>
                        );
                      })}
                    </ul>
                  </div>
                ) : report.refutation ? (
                  <div id="inv-checks" className="scroll-mt-4">
                    <BlockFold title={t('rca.refutation')} count={1}>
                      <div className="flex flex-wrap items-start gap-2 text-xs leading-5 text-muted">
                        <span className="min-w-0 flex-1 break-words">{extractInlineRefs(report.refutation).clean}</span>
                        <InvestigateRefChips
                          refs={extractInlineRefs(report.refutation).refs}
                          citedText={extractInlineRefs(report.refutation).clean}
                        />
                        <Truncated report={report} field="refutation" />
                      </div>
                    </BlockFold>
                  </div>
                ) : null}

                {evidence.length > 0 && (
                  <div id="inv-evidence" className={cx('scroll-mt-4', status === 'rejected' && 'opacity-70')}>
                    <Heading tone={tone}>
                      {complete ? t('evidence') : t('evidenceCollected')}
                      <span className="ml-1.5 font-mono font-normal text-dim">({evidence.length})</span>
                      <Truncated report={report} field="evidence" />
                    </Heading>
                    <EvidenceSection
                      report={report}
                      items={evidence}
                      stateMap={evidenceStateMap}
                      steps={steps}
                      open={openEvidence}
                      highlightedRef={highlightedRef}
                      onToggle={toggleEvidenceRow}
                    />
                  </div>
                )}
                {evidence.length === 0 && !complete && <p className="m-0 text-[13px] text-dim">{t('noEvidence')}</p>}

                <RelatedAlerts reportId={report.id} canOperate={canOperate} heading={text => <Heading tone={tone}>{text}</Heading>} />

                {report.trace_resume?.filter(entry => !entry.expires_at || Date.parse(entry.expires_at) > Date.now()).map(entry => (
                  <div key={`${entry.repo}:${entry.direction}`} className="flex items-center gap-2 text-xs text-muted">
                    <span>{t('traceResume.row', { repo: entry.repo, direction: t(`traceResume.${entry.direction}`), looked: entry.looked, planned: entry.planned })}</span>
                    <CopyButton text={t('traceResume.sentence', { repo: entry.repo, cursor: entry.cursor })} label={t('traceResume.copy')} showText={false} />
                  </div>
                ))}

                <div id="inv-gaps" className="scroll-mt-4">
                  <GapsFold report={report} gaps={gaps} open={openGaps} />
                </div>

                {similar.isError ? (
                  <p role="alert" className="m-0 text-[13px] text-bad-text">
                    {t('pastCases.loadFailed', { message: similar.error.message })} <button type="button" className="font-semibold underline" onClick={() => void similar.refetch()}>{t('retry')}</button>
                  </p>
                ) : pastCases.length > 0 && (
                  <BlockFold title={t('pastCases.title')} count={pastCases.length}>
                    <PastCases cases={pastCases} />
                  </BlockFold>
                )}
              </div>

              {hasRightRail && (
                <aside className="flex min-w-0 flex-col gap-3.5 lg:sticky lg:top-4 lg:col-span-4">
                  {topologyData?.nodes && topologyData.nodes.length > 0 ? (
                    <div className="rounded-lg border border-panel-2 bg-bg/45 p-3">
                      <Heading tone={tone}>{tReports('blocks.defaultTitle.topology')}</Heading>
                      <TopologyBlock data={topologyData} />
                    </div>
                  ) : report.object ? (
                    <div className="flex items-center justify-between gap-2 rounded-lg border border-panel-2 bg-bg/45 px-3 py-2.5 text-xs">
                      <span className="truncate font-mono text-muted">{report.object}</span>
                      <Link to={`/topology?incident=${incidentId}`} className="inline-flex shrink-0 items-center gap-1 font-medium text-accent-fg hover:underline">
                        <Network size={13} aria-hidden />
                        <span>{t('panel.viewTopology')}</span>
                      </Link>
                    </div>
                  ) : null}

                  {impactKvData?.pairs && impactKvData.pairs.length > 0 && (
                    <div className="rounded-lg border border-panel-2 bg-bg/45 p-3">
                      <Heading tone={tone}>{t('panel.impactTitle')}</Heading>
                      <KvBlock data={impactKvData} />
                    </div>
                  )}
                </aside>
              )}
            </div>
          ) : null}

          {status !== 'skipped' && (
            <div className="flex flex-col gap-2">
              <div className="flex flex-wrap items-center gap-x-4 gap-y-1.5">
                <button type="button" aria-expanded={showProcess} onClick={() => setShowProcess(value => !value)} className="inline-flex items-center gap-1 text-[13px] font-medium text-accent-fg hover:underline">
                  <ChevronRight size={14} aria-hidden className={`motion-base transition-transform ${showProcess ? 'rotate-90' : ''}`} />
                  {t('viewProcess')}
                  {ran && (report.tool_calls > 0 || hasTokenUsage) && (
                    <span className="ml-1 font-mono text-xs font-normal text-dim">
                      · {runUsage}
                    </span>
                  )}
                </button>
                {history.length > 1 && <HistorySelect history={history} latestId={history[0]?.id ?? report.id} value={report.id} onChange={onPick} />}
                {report.model_name && <span className="text-xs text-dim sm:ml-auto">{t('modelName', { name: report.model_name })}</span>}
              </div>
              <Expand open={showProcess}>{purged ? <p className="m-0 text-[13px] text-dim">{t('processPurged')}</p> : <Process reportId={report.id} pages={pages} active={active} />}</Expand>
            </div>
          )}
          {status === 'skipped' && history.length > 1 && <HistorySelect history={history} latestId={history[0]?.id ?? report.id} value={report.id} onChange={onPick} />}

          {(complete || status === 'inconclusive') && <p className={`m-0 border-t pt-2.5 text-xs leading-[18px] text-muted ${style.rule}`}>{t('candidateNotice')}</p>}
        </div>
      </section>
      </PageRenderContext.Provider>
    </InvestigateEvidenceContext.Provider>
  );
}

export function ReportPanel({ incidentId, reportId = null }: { incidentId: string | number; reportId?: number | null }) {
  const { t } = useTranslation('investigate');
  const location = useLocation();
  const { hash } = location;
  const navigate = useNavigate();
  const me = useMe();
  const reports = useIncidentReports(incidentId);
  const scope = `${incidentId}:${reportId ?? ''}`;
  const [view, setView] = useState<{ scope: string; id: number | null }>({ scope, id: reportId });
  if (view.scope !== scope) setView({ scope, id: reportId });
  const scrolledRef = useRef<string | null>(null);
  // The address names the report on screen, so a refresh or a copied link opens the same one.
  const setViewId = (id: number | null) => {
    setView({ scope, id });
    const next = reportAddress(location.search, hash, id);
    // The reader is already at the report: do not scroll the page under them.
    scrolledRef.current = `${incidentId}:${id ?? ''}:${next.hash === '#investigation' ? next.hash : ''}`;
    void navigate(next, { replace: true, state: location.state, preventScrollReset: true });
  };
  const latestId = reports.data?.report?.id ?? null;
  const hasReport = (id: number | null): id is number =>
    id !== null && !!reports.data && (latestId === id || reports.data.history.some(entry => entry.id === id));
  const rawViewId = view.scope === scope ? view.id : reportId;
  const validViewId = hasReport(rawViewId) ? rawViewId : null;
  const picked = validViewId !== null && validViewId !== latestId ? validViewId : null;
  const older = useReport(picked);
  const role = me.data?.role;
  const canOperate = role === 'admin' || role === 'operator';

  const hasHash = hash === '#investigation';
  const reportOwned = hasReport(reportId);
  const shouldScroll = hasHash || reportOwned;
  const readyToScroll = !reports.isPending && (picked === null || !older.isPending);

  useEffect(() => {
    if (!shouldScroll) {
      if (!reports.isPending) scrolledRef.current = null;
      return;
    }
    if (!readyToScroll) return;
    const key = `${incidentId}:${reportOwned ? reportId : ''}:${hasHash ? hash : ''}`;
    if (scrolledRef.current === key) return;
    const target = document.getElementById('investigation');
    if (!target) return;
    scrolledRef.current = key;
    target.scrollIntoView({ behavior: prefersReducedMotion() ? 'auto' : 'smooth', block: 'start' });
  }, [hasHash, hash, incidentId, readyToScroll, reportId, reportOwned, reports.isPending, shouldScroll]);

  const failure = (message: string, retry: () => void) => (
    <NeutralBox title={t('title')}>
      <EmptyState tone="bad" title={t('loadFailed')} action={<Button onClick={retry}>{t('retry')}</Button>}>{message}</EmptyState>
    </NeutralBox>
  );

  if (reports.isPending) return <NeutralBox title={t('title')}><Loading text={t('loading')} /></NeutralBox>;
  if (reports.isError) return failure(reports.error.message, () => void reports.refetch());
  const { report, history, auto, group } = reports.data;

  if (picked !== null) {
    if (older.isError) return failure(older.error.message, () => void older.refetch());
    if (!older.data) return <NeutralBox title={t('title')}><Loading text={t('loadingOlder')} /></NeutralBox>;
    return <ReportView key={older.data.id} report={older.data} history={history} auto={auto} incidentId={incidentId} onPick={setViewId} />;
  }

  if (!reportOwned && validViewId === null && (group?.covered_by || group?.joined_late)) {
    const covered = (group.covered_by ?? group.joined_late)!;
    return (
      <NeutralBox title={t('title')}>
        <div className="flex flex-col items-start gap-2.5 px-4 py-4">
          <p className="m-0 text-[13px] leading-5 text-muted">
            <Trans t={t} i18nKey={group.covered_by ? 'group.coveredBy' : 'group.joinedLate'} values={{ group: group.group_id, incident: covered.incident_id }}
              components={{ link: <Link to={`/incidents/${covered.incident_id}`} className="text-fg underline decoration-line-strong underline-offset-2 hover:decoration-fg" /> }} />
            <span className="text-dim"> · {t(`status.${covered.status}`, { defaultValue: covered.status })}</span>
          </p>
          {canOperate && <RunButton report={report} incidentId={incidentId} canOperate label={t('startOwn')} onStarted={() => setViewId(null)} />}
        </div>
      </NeutralBox>
    );
  }

  if (!report) {
    return (
      <NeutralBox title={t('title')}>
        <div className="flex flex-col items-start gap-2.5 px-4 py-4">
          <p className="m-0 text-[13px] leading-5 text-muted">{auto.model_configured ? t('neverInvestigated') : t('noModel')}</p>
          {canOperate && (
            <div className="flex flex-wrap items-center gap-3">
              {!auto.model_configured && <ModelHint admin={role === 'admin'} />}
              <RunButton report={null} incidentId={incidentId} canOperate label={t('start')} onStarted={() => setViewId(null)} />
            </div>
          )}
        </div>
      </NeutralBox>
    );
  }
  return <ReportView key={report.id} report={report} history={history} auto={auto} incidentId={incidentId} onPick={setViewId} joinedAfter={group?.joined_after ?? 0} />;
}
