import { useQuery, useQueryClient } from '@tanstack/react-query';
import type { TFunction } from 'i18next';
import { ChevronLeft, ChevronRight, Box, CircleCheck, Ellipsis, ExternalLink, History, LoaderCircle, Network, SearchCheck, Sparkles, Terminal } from 'lucide-react';
import { createPortal } from 'react-dom';
import { memo, useCallback, useEffect, useId, useMemo, useRef, useState, type ReactNode } from 'react';
import { Trans, useTranslation } from 'react-i18next';
import { Link, useLocation, useNavigate } from 'react-router';
import { PicusMark } from '../../app/PicusMark';
import { incidentTopologyHref } from '../telemetry/links';
import type { Coded } from '../../lib/coded';
import { formatClock } from '../../lib/format';
import { useCanOperate, useIsAdmin, useTimezone } from '../../lib/session';
import {
  Ago,
  Badge,
  BlockError,
  Button,
  ConfirmDialog,
  CopyButton,
  Dialog,
  DialogContent,
  DialogTrigger,
  EmptyState,
  Expand,
  IconButton,
  Input,
  Popover,
  PopoverContent,
  PopoverTrigger,
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
  SkeletonRows,
  StatusDot,
  TagCell,
  Tooltip,
  useKept,
  type Tone,
} from '../../ui';
import { buttonClass } from '../../ui/Button';
import { prefersReducedMotion } from '../../ui/chart/theme';
import { cx } from '../../ui/cx';
import type { Step } from '../assistant/types';
import { failureText } from '../assistant/retry';
import { useToolDisplayName } from '../assistant/toolDisplay';
import { EvidenceContent, EvidenceTitle, type EvidenceItem } from '../evidence/EvidenceDrawer';
import { EvidenceReader } from '../evidence/EvidenceReader';
import { ReportFeedback } from '../feedback/FeedbackButtons';
import { usePageBySource } from '../reports/api';
import { ReportLanguageBadge } from '../reports/ReportLanguageBadge';
import { KvBlock, RefutationResult } from '../reports/blocks/CoreBlocks';
import { localizeSnapshotBlocks, PageBlockCard } from '../reports/blocks/PageView';
import { isChartBlockDegraded } from '../reports/blocks/dashLayout';
import { usePageLabels } from '../reports/labels';
import { Disclosure, FactList } from '../../../packages/ui/src/detail';
import { InvestigationProcess } from './InvestigationProcess';
import { ReviewForm } from './ReviewForm';
import { NextCheck } from './NextCheck';
import { investigationLabel, reportTone } from './reportTone';
import './investigation.css';
import { BlockFold, PageRenderContext, type RefSourceMeta } from '../reports/blocks/RichText';
import { TimelineBlock, TopologyBlock } from '../reports/blocks/VisualBlocks';
import { extractInlineRefs, formatMetricValue } from '../reports/format';
import type {
  EvidenceBlockData,
  KvBlockData,
  TimelineBlockData,
  TopologyBlockData,
} from '../reports/types';
import {
  fetchReportStep,
  isActive,
  useIncidentReports,
  useLatestStep,
  useRecordRootCause,
  useReport,
  useReview,
  useRunInvestigation,
  useSteerInvestigation,
  useUnreview,
  type ActionKind,
  type ActionResult,
  type AutoState,
  type Evidence,
  type HistoryEntry,
  type Report,
} from './api';
import { CompareEvidence } from './CompareEvidence';
import { draftRejectedDetail } from './draftProblems';
import { CitedText, InvestigateCitationChip, InvestigateEvidenceContext, InvestigateRefChips } from './EvidenceChips';
import { formatSpan, formatWindow, useNow } from './format';
import { LogEvidence, parseStep } from './LogEvidence';
import { pastCasesOf } from './pastCaseData';
import { PastCases } from './PastCases';
import { CandidateLink, RcaCandidates, RcaEvidence, useSiteTimes, type CandidatesData } from './RcaEvidence';
import { RelatedAlerts } from './Related';
import { evidenceQuery, evidenceRecord, reportCitation } from './reportEvidence';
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
    case 'escalated':
      return t('group.admitted.escalated', { report: params.escalated_from, incident: params.escalated_by });
  }
  return '';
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
  const { t: tReports } = useTranslation('reports');
  if (report.rca_agreement === 'no_candidates') return <Badge tone="neutral">{tReports('agreement.no_candidates')}</Badge>;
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
    <EvidenceContent item={evidenceRecord(item.ref, step, item, undefined, availability)}>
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
  highlightedRef,
}: {
  report: Report;
  entries: { item: Evidence; index: number; state: EvidenceState }[];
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

const EvidenceSection = memo(function EvidenceSection({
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

function GapsFold({ report, gaps, open, onOpenChange }: { report: Report; gaps: string[]; open: boolean; onOpenChange: (value: boolean) => void }) {
  const { t } = useTranslation('investigate');
  const siteTimes = useSiteTimes();
  const system = report.system_gaps ?? [];
  const total = gaps.length + system.length;
  const preview = siteTimes(gaps[0]) ?? (system[0] ? systemGapText(system[0], t) : '');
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
          {gaps.map((gap, index) => <li key={index} className="whitespace-pre-wrap"><CitedText text={siteTimes(gap) ?? ''} /><Truncated report={report} field={`gaps[${index}]`} /></li>)}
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

function HistorySelect({ history, latestId, value, onChange }: { history: HistoryEntry[]; latestId: number; value: number; onChange: (id: number | null) => void }) {
  const { t } = useTranslation('investigate');
  const timezone = useTimezone();
  const labelID = useId();
  const index = history.findIndex(entry => entry.id === value);
  const pick = (id: number) => onChange(id === latestId ? null : id);
  return (
    <div className="investigation-history">
      <span className="sr-only" id={labelID}>{t('historyCount', { count: history.length })}</span>
      <IconButton label={t('historyOlder')} disabled={index < 0 || index >= history.length - 1}
        onClick={() => pick(history[index + 1].id)}><ChevronLeft size={15} aria-hidden /></IconButton>
      <Select value={String(value)} onValueChange={next => pick(Number(next))}>
        <SelectTrigger aria-labelledby={labelID} className="h-7 w-auto gap-1 px-2 bg-transparent">
          <History size={13} aria-hidden className="shrink-0 text-muted" />
          <SelectValue>#{value}</SelectValue>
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

function RunButton({ incidentId, label, repeat, onStarted }: {
  incidentId: string | number; label: string; repeat: boolean; onStarted: () => void;
}) {
  const { t } = useTranslation('investigate');
  const [confirming, setConfirming] = useState(false);
  const run = useRunInvestigation(incidentId);
  const start = () => {
    if (run.isPending) return;
    run.mutate(undefined, { onSuccess: () => { setConfirming(false); onStarted(); } });
  };
  return (
    <>
      <Button size="sm" variant="secondary" loading={run.isPending} aria-haspopup={repeat ? 'dialog' : undefined}
        onClick={() => repeat ? setConfirming(true) : start()}>
        <SearchCheck size={15} aria-hidden />{label}
      </Button>
      {repeat && <ConfirmDialog open={confirming} onOpenChange={open => {
        if (!run.isPending) { setConfirming(open); run.reset(); }
      }} title={label} confirm={t('start')} tone="primary" pending={run.isPending} onConfirm={start} error={run.error?.message}>
        {t('panel.repeatHint', { id: incidentId })}
      </ConfirmDialog>}
      {!repeat && run.isError && <p role="alert" className="m-0 max-w-64 text-xs text-bad-text">{run.error.message}</p>}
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

function ConclusionBody({ text, preview, manual }: { text: string; preview?: string; manual?: boolean }) {
  const { t } = useTranslation('investigate');
  const [expanded, setExpanded] = useState(false);
  const [clipped, setClipped] = useState(false);
  const body = useRef<HTMLParagraphElement>(null);
  useEffect(() => {
    const el = body.current;
    if (!el || expanded || !preview) return;
    const measure = () => setClipped(el.scrollHeight > el.clientHeight + 1);
    measure();
    const observer = new ResizeObserver(measure);
    observer.observe(el);
    return () => observer.disconnect();
  }, [preview, expanded]);

  return (
    <div>
      {(expanded || preview) && (
        <p ref={body} className={cx('m-0 whitespace-pre-wrap text-[13px] leading-5 text-muted', !expanded && 'line-clamp-3 print:line-clamp-none')}>
          {!expanded ? preview : manual ? text : <CitedText text={text} />}
        </p>
      )}
      {(!preview || clipped || expanded) && (
        <button type="button" aria-expanded={expanded} onClick={() => setExpanded(value => !value)} className="investigation-link">
          <ChevronRight size={13} aria-hidden className={cx('motion-base transition-transform', expanded && 'rotate-90')} />
          {t(expanded ? 'panel.collapseConclusion' : 'panel.expandConclusion')}
        </button>
      )}
    </div>
  );
}

function ReportView({
  report, history, latestId, auto, incidentId, onPick, runAction, actionHost, groupNote, joinedAfter = 0, recurredAfter = 0, notDelivered = 0,
}: {
  report: Report;
  history: HistoryEntry[];
  latestId?: number;
  auto: AutoState;
  incidentId: string | number;
  onPick: (id: number | null) => void;
  runAction: ReactNode;
  actionHost?: HTMLElement | null;
  groupNote?: ReactNode;
  joinedAfter?: number;
  recurredAfter?: number;
  notDelivered?: number;
}) {
  const { t } = useTranslation('investigate');
  const { t: tReports } = useTranslation('reports');
  const reasonOf = useReason();
  const timezone = useTimezone();
  const siteTimes = useSiteTimes();
  const historical = latestId !== report.id;
  const { state, search } = useLocation();
  const mapHref = incidentTopologyHref(incidentId, new URLSearchParams(search));
  const canOperate = useCanOperate() && !historical;
  const admin = useIsAdmin();
  const status = report.status;
  const active = isActive(status);
  const now = useNow(active);

  const client = useQueryClient();
  const [processSteps, setProcessSteps] = useState<Step[]>();
  const [toolsOpen, setToolsOpen] = useState(false);
  const [openGaps, setOpenGaps] = useState<boolean>();
  const [highlightedRef, setHighlightedRef] = useState<{ ref: string } | null>(null);

  const evidence = useMemo(() => report.evidence ?? [], [report.evidence]);
  const ran = !active && status !== 'skipped';
  const pageQuery = usePageBySource('report', report.id, ran);
  const candidates = useLatestStep(report.id, 'get_rca_candidates', report.run_id !== null && ran);
  const ranking = useMemo(() => candidates.data && !candidates.isError && report.run_id !== null
    ? parseStep<CandidatesData>(candidates.data) : null, [candidates.data, candidates.isError, report.run_id]);
  const unreview = useUnreview(report.id);
  const [openReview, setReviewing] = useState<'confirm' | 'reject' | 'manual' | null>(null);
  const reviewing = useKept(openReview);
  const confirm = useReview(report.id, 'confirm');
  const reject = useReview(report.id, 'reject');
  const record = useRecordRootCause(report.id);
  const review = reviewing === 'reject' ? reject : confirm;
  const canRecord = status === 'inconclusive' || status === 'failed';

  const gaps = report.gaps ?? [];
  const gapCount = gaps.length + (report.system_gaps?.length ?? 0);
  const gapsExpanded = openGaps ?? (status === 'inconclusive' && gapCount <= 3);
  const startedAt = report.started_at ?? report.created_at;
  const finishedAt = report.finished_at ?? report.created_at;
  const complete = status === 'awaiting_review' || status === 'confirmed' || status === 'rejected';
  const hasRootCause = complete && Boolean(report.root_cause?.trim());
  const noFault = complete && !hasRootCause ? report.no_fault?.trim() ?? '' : '';
  const hasFinding = hasRootCause || Boolean(noFault);
  const needsReview = hasFinding && status === 'awaiting_review';
  const showReview = canOperate && (canRecord || needsReview);
  const decisionPending = reviewing === 'manual' ? record.isPending : review.isPending;
  const confirmLabel = t(noFault ? 'review.confirmNoFaultButton' : 'review.confirmButton');
  const rejectLabel = t(noFault ? 'review.rejectNoFaultButton' : 'review.rejectButton');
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
      ...(!hasFinding && timeWindow ? [{ label: t('window'), value: timeWindow }] : []),
    ]} />
  );
  const title = status === 'skipped' ? t('noAutoTitle') : report.mode === 'algorithm_only' ? t('panel.investigation') : t('panel.resultTitle');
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
      // Use the version of the displayed snapshot, not the incident / investigation ID.
      exportMeta: pageQuery.detail ? {
        reportId: pageQuery.detail.id, version: pageQuery.detail.version,
        reportTitle: pageQuery.detail.title, object: pageQuery.detail.object,
        timezone: pageQuery.detail.snapshot.timezone,
      } : undefined,
      timezone: pageQuery.detail?.snapshot.timezone,
      onInspectRef: (ref: string) => {
        if (evidenceByRef.has(ref)) setHighlightedRef({ ref });
      },
    };
  }, [evidence, evidenceByRef, evidenceStateMap, pageQuery.detail]);

  const resolveEvidence = useCallback(
    (ref: string, citedText?: string): EvidenceItem | null => {
      const ev = evidenceByRef.get(ref);
      if (ev) return reportCitation(client, report.id, ev, citedText);
      const preview = !report.process_purged_at && processSteps?.find(step => step.ref === ref);
      if (!preview) return null;
      return {
        ...evidenceRecord(ref, preview, undefined, citedText),
        loadFull: async () => evidenceRecord(ref, await fetchReportStep(report.id, preview.id), undefined, citedText),
      };
    },
    [client, evidenceByRef, processSteps, report.id, report.process_purged_at],
  );

  const checksList = report.refutation_checks ?? [];
  const refutation = useMemo(() => extractInlineRefs(report.refutation ?? ''), [report.refutation]);
  const hasChecks = checksList.length > 0 || Boolean(report.refutation);
  const suggestionCount = status === 'failed' ? 0 : report.actions?.length ?? 0;
  const hasActions = Boolean(suggestionCount || report.action_results?.length);
  const readOnlyJump = status === 'inconclusive' && !pageQuery.isPending && report.actions?.some(item => item.kind === 'readonly');
  const showActionJump = hasActions && (!readOnlyJump || report.action_results?.length || report.actions?.some(item => item.kind !== 'readonly'));
  const scrollToSection = (sectionId: string, expandGaps = false) => {
    setToolsOpen(false);
    if (expandGaps) setOpenGaps(true);
    requestAnimationFrame(() => {
      const section = document.getElementById(sectionId);
      section?.focus({ preventScroll: true });
      section?.scrollIntoView({ behavior: prefersReducedMotion() ? 'auto' : 'smooth', block: 'nearest' });
    });
  };

  // A query window is not evidence of when the fault started.
  const timeline = snapshotTimelineBlock?.data as TimelineBlockData | undefined;

  const conclusionFullText = siteTimes(hasRootCause ? report.root_cause : noFault) ?? '';
  const cited = useMemo(
    () => extractInlineRefs([report.headline, conclusionFullText].filter(Boolean).join(' ')).refs,
    [report.headline, conclusionFullText],
  );
  const conclusionBody = report.manual_root_cause ? conclusionFullText : extractInlineRefs(conclusionFullText ?? '').clean;
  const headline = extractInlineRefs(siteTimes(report.headline) ?? '').clean;
  const first = [...conclusionBody.split(/(?<=。)|\n/)[0].trim()];
  const conclusionHeadline = headline || (first.length > 100 ? first.slice(0, 99).join('') + '…' : first.join(''));
  const showBody = Boolean(conclusionBody && conclusionBody !== conclusionHeadline);

  const topologyData = (snapshotTopologyBlock?.data ?? null) as TopologyBlockData | null;
  const impactKvData: KvBlockData | null = useMemo(() => {
    // The canonical impact block repeats the report object and the agreement badge.
    const data = snapshotImpactBlock?.data as KvBlockData | undefined;
    const pairs = (data?.pairs ?? []).filter(pair =>
      !(pair.field?.pick === 'object' && report.object) && !(pair.field?.pick === 'agreement' && hasRootCause && !report.manual_root_cause && (agreementShown(report) || report.rca_agreement === 'no_candidates')),
    );
    if (report.rca_top_object && !noFault && report.rca_agreement !== 'top') {
      pairs.push({ key: t('panel.algorithmTopLabel'), text: report.rca_top_object });
    }
    return pairs.length > 0 ? { pairs } : null;
  }, [snapshotImpactBlock, report, hasRootCause, noFault, t]);

  const hasTopology = Boolean(topologyData?.nodes?.length);
  const hasTimeline = Boolean(timeline?.events?.length);

  const showGapJump = gapCount > 0;
  const rankedCandidates = ranking?.verdict === 'candidates' ? ranking.candidates ?? [] : [];
  const refuted = checksList.some(check => check.result === 'refuted');
  const showSectionLinks = hasTimeline || evidence.length > 0 || showActionJump || hasChecks || showGapJump || showReview;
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
      {reportTarget}
      {report.mode === 'algorithm_only' && status !== 'skipped' && !(canRecord && reason) && <ModelHint admin={admin} />}
    </>
  );

  const impactInlinePairs = hasFinding && impactKvData && (impactKvData.pairs?.length ?? 0) > 0 && (impactKvData.pairs?.length ?? 0) <= 2
    ? impactKvData.pairs ?? []
    : [];
  const restCharts = charts.slice(1);
  const fullRestCharts = restCharts.filter(block => !isChartBlockDegraded(block));
  const degradedRestCharts = restCharts.filter(block => isChartBlockDegraded(block));

  return (
    <InvestigateEvidenceContext.Provider value={resolveEvidence}>
      <PageRenderContext.Provider value={refContext}>
        <section id="investigation" aria-label={title} className="investigation">
        {status === 'skipped' ? (
          <div className="flex flex-wrap items-center gap-x-3 gap-y-1.5 px-4 py-2.5 text-[13px]">
            <Sparkles size={15} aria-hidden className="shrink-0 text-accent-fg" />
            <h2 className="m-0 shrink-0 text-[13px] font-semibold text-fg">{title}</h2>
            <span className="min-w-0 flex-1 text-muted">{reason || t('skippedFallback')}</span>
            {canOperate && !auto.model_configured && <ModelHint admin={admin} />}
            {latestId && history.length > 1
              ? <HistorySelect history={history} latestId={latestId} value={report.id} onChange={onPick} />
              : <span className="text-xs tabular-nums text-muted">#{report.id}</span>}
            {runAction}
            <Popover open={toolsOpen} onOpenChange={setToolsOpen}>
              <PopoverTrigger asChild>
                <IconButton label={t('panel.more')} tooltip={false}><Ellipsis size={17} aria-hidden /></IconButton>
              </PopoverTrigger>
              <PopoverContent align="end" className="investigation-popover" aria-label={t('panel.more')}>
                <div className="flex flex-wrap items-center gap-x-3 text-xs text-muted">
                  {report.trigger && <span>{t('panel.trigger')} · {t(`trigger.${report.trigger}`)}</span>}
                  <Ago at={startedAt} timezone={timezone} />
                </div>
                {groupNote}
                {reportMeta}
              </PopoverContent>
            </Popover>
          </div>
        ) : (
        <>
        <header className="investigation-header">
          <div className="investigation-title">
            <Sparkles size={17} aria-hidden className="shrink-0 text-accent-fg" />
            <h2 className="text-sm font-semibold">{title}</h2>
            <Badge tone={reportTone[status]}>{t(retrying ? 'status.retrying' : investigationLabel(status, report.reason_code))}</Badge>
            {historical && <Badge tone="neutral">{t(latestId ? 'historyReadOnly' : 'panel.readOnly')}</Badge>}
            {report.mode === 'algorithm_only' && report.reason_code !== 'no_model' && <Badge tone="neutral">{t('algorithmOnly')}</Badge>}
            <ReportLanguageBadge language={pageQuery.detail?.language ?? pageQuery.summary?.language} />
            {(report.model_retries ?? 0) > 0 && status !== 'queued' && <span className="text-xs text-muted">{t('attempt', { n: (report.model_retries ?? 0) + 1 })}</span>}
            {active && <span className="text-xs text-muted">{t(status === 'queued' ? 'waited' : 'investigated', { span: formatSpan(now - new Date(status === 'queued' ? report.created_at : startedAt).getTime()) })}</span>}
          </div>
          <div className="investigation-tools">
            {ran && <InvestigationProcess report={report} onStepsChange={setProcessSteps} />}
            {latestId && history.length > 1
              ? <HistorySelect history={history} latestId={latestId} value={report.id} onChange={onPick} />
              : <span className="text-xs tabular-nums text-muted">#{report.id}</span>}
            {historical && latestId && (
              <button type="button" className="investigation-link" onClick={() => onPick(null)}>{t('historyLatest', { id: latestId })}</button>
            )}
            {runAction}
            <Popover open={toolsOpen} onOpenChange={setToolsOpen}>
              <PopoverTrigger asChild>
                <IconButton label={t('panel.more')} tooltip={false}><Ellipsis size={17} aria-hidden /></IconButton>
              </PopoverTrigger>
              <PopoverContent align="end" className="investigation-popover" aria-label={t('panel.more')}>
                <div className="flex flex-wrap items-center gap-x-3 text-xs text-muted">
                  {report.trigger && <span>{t('panel.trigger')} · {t(`trigger.${report.trigger}`)}</span>}
                  <Ago at={ran ? finishedAt : startedAt} timezone={timezone} />
                </div>
                {pageQuery.summary && (
                  <Link to={pageQuery.summary.path} className="investigation-link">
                    {t('panel.openSnapshot')}<ExternalLink size={13} aria-hidden />
                  </Link>
                )}
                {ran && showSectionLinks && (
                  <nav className="investigation-summary" aria-label={t('panel.contents')}>
                    {showGapJump && <button type="button" onClick={() => scrollToSection('inv-gaps', true)}>{t('panel.jumpToGaps')}</button>}
                    {evidence.length > 0 && <button type="button" onClick={() => scrollToSection('inv-evidence')}>{t('panel.jumpToEvidence')}</button>}
                    {hasChecks && (
                      <button type="button" onClick={() => scrollToSection('inv-checks')}>
                        {t('panel.jumpToChecks')}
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
                {!historical && (complete || status === 'inconclusive') && <ReportFeedback reportId={report.id} />}
              </PopoverContent>
            </Popover>
          </div>
        </header>
        <div className="investigation-body">
          {!ran && groupNote}
          {!ran && reportMeta}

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
            </div>
          )}
          {status === 'investigating' && <InvestigationProcess report={report} />}
          {(status === 'investigating' || retrying) && canOperate && <SteerBox reportId={report.id} />}

          {ran && (
            <>
                {hasFinding && (
                  <div className="investigation-finding" data-state={status}>
                    <div className="investigation-badges">
                      <h3>
                        <Badge tone={status === 'awaiting_review' ? 'accent' : reportTone[status]}>
                          {status === 'awaiting_review' ? t(hasRootCause ? 'panel.candidate' : 'panel.possibleNoFault') : hasRootCause
                            ? t(report.manual_root_cause ? 'review.manualRecorded' : status === 'rejected' ? 'rejectedRootCause' : 'rootCause')
                            : t(status === 'rejected' ? 'rejectedNoFault' : 'noFault')}
                        </Badge>
                      </h3>
                      {report.object && (
                        <span className="investigation-object">
                          <span className="sr-only">{t('object')} </span>
                          <Box size={13} aria-hidden /><code>{report.object}</code><Truncated report={report} field="object" />
                        </span>
                      )}
                      {hasRootCause && !report.manual_root_cause && <Agreement report={report} />}
                      {noFault && report.rca_top_object && (
                        <span className="font-mono text-xs text-muted">{t('noFaultRuledOut')} {report.rca_top_object}</span>
                      )}
                      {impactInlinePairs.map((pair, idx) => {
                        const pairLabel = pair.label_key ? resolveLabel(pair.label_key) : pair.key;
                        const pairValue = pair.text ?? (pair.field
                          ? (pair.field.state === 'missing' || pair.field.value == null ? '' : formatMetricValue(pair.field.value, pair.field.unit))
                          : '');
                        if (!pairValue) return null;
                        return (
                          <span key={`${pairLabel ?? 'kv'}-${idx}`} className="inline-flex items-baseline gap-1 text-xs text-muted">
                            {pairLabel && <span>{pairLabel}</span>}
                            <span className="font-medium text-fg tabular-nums">{pairValue}</span>
                          </span>
                        );
                      })}
                      {timeWindow && (
                        <span className="ms-auto text-xs tabular-nums text-muted">
                          <span className="sr-only">{t('window')} </span>{timeWindow}
                        </span>
                      )}
                    </div>
                    <p className="investigation-headline">
                      {conclusionHeadline || conclusionBody || conclusionFullText}
                      {!report.manual_root_cause && <InvestigateRefChips refs={cited} citedText={conclusionFullText} maxVisible={3} className="ms-1.5" />}
                      <Truncated report={report} field={hasRootCause ? 'root_cause' : 'no_fault'} />
                    </p>
                    {showBody && <ConclusionBody text={conclusionFullText} manual={report.manual_root_cause}
                      preview={headline && report.run_id != null ? conclusionBody : undefined} />}
                  </div>
                )}

                {status === 'confirmed' && report.reviewed_at && reviewedBy(report.manual_root_cause ? 'manualBy' : 'confirmedBy')}
                {status === 'rejected' && report.reviewed_at && reviewedBy(noFault ? 'rejectedNoFaultBy' : 'rejectedBy')}
                {canRecord && reason && (
                  <div className="investigation-reason" data-state={status}>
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
                {(showReview || (!actionHost && (hasTopology || report.object)) || (!hasFinding && report.object) || rankedCandidates.length > 0 || refuted) && (
                  <div id={showReview ? 'inv-review' : undefined} tabIndex={showReview ? -1 : undefined} className="investigation-review">
                    {showReview && (canRecord ? (
                      <Button size="sm" aria-haspopup="dialog" onClick={() => { record.reset(); setReviewing('manual'); }}>
                        {t('review.manualButton')}
                      </Button>
                    ) : (
                      <>
                        <Button size="sm" variant="primary" aria-haspopup="dialog" onClick={() => { confirm.reset(); setReviewing('confirm'); }}>
                          <CircleCheck size={14} aria-hidden />{confirmLabel}
                        </Button>
                        <Button size="sm" aria-haspopup="dialog" onClick={() => { reject.reset(); setReviewing('reject'); }}>
                          {rejectLabel}
                        </Button>
                        <span className="text-xs text-muted">{t('review.hint')}</span>
                      </>
                    ))}
                    {!hasFinding && report.object && <code className="investigation-object">{report.object}<Truncated report={report} field="object" /></code>}
                    <CandidateLink items={rankedCandidates} onClick={() => scrollToSection('inv-candidates')} />
                    {refuted && (
                      <button type="button" className="text-xs font-medium text-warn hover:underline" onClick={() => scrollToSection('inv-checks')}>
                        {t('rca.refuted')}
                      </button>
                    )}
                    {!actionHost && (hasTopology ? (
                      <Button size="sm" className="investigation-topology" onClick={() => scrollToSection('inv-topology')}>
                        <Network size={14} aria-hidden />{t('panel.viewTopology')}
                      </Button>
                    ) : report.object && (
                      <Link to={mapHref} className={cx(buttonClass({ size: 'sm' }), 'investigation-topology')}>
                        <Network size={14} aria-hidden />{t('panel.viewTopology')}
                      </Link>
                    ))}
                  </div>
                )}
                {showReview && reviewing && (reviewing === 'manual' ? canRecord : needsReview) && (
                  <Dialog open={openReview !== null} onOpenChange={open => { if (!open && !decisionPending) setReviewing(null); }}>
                    <DialogContent
                      size="lg"
                      className="investigation-review-dialog"
                      title={reviewing === 'manual' ? t('review.manualButton') : reviewing === 'confirm' ? confirmLabel : rejectLabel}
                      description={reviewing === 'manual' ? undefined : reviewing === 'confirm' ? t('review.confirmPrompt') : t(noFault ? 'review.rejectNoFaultPrompt' : 'review.rejectPrompt')}
                    >
                      <ReviewForm
                        report={report}
                        cited={cited}
                        systemGaps={report.system_gaps?.map(gap => systemGapText(gap, t)) ?? []}
                        decision={reviewing}
                        pending={decisionPending}
                        error={(reviewing === 'manual' ? record.error : review.error)?.message ?? null}
                        onSubmit={input => {
                          const onSuccess = () => setReviewing(null);
                          if (reviewing === 'manual') record.mutate(input, { onSuccess });
                          else review.mutate(input.note, { onSuccess });
                        }}
                        onCancel={() => setReviewing(null)}
                      />
                    </DialogContent>
                  </Dialog>
                )}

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
                        highlightedRef={highlightedRef}
                      />
                    )}
                  </div>
                )}
                {evidence.length === 0 && <p className="m-0 text-[13px] text-dim">{t('noEvidence')}</p>}

                {charts[0] && <PageBlockCard key={charts[0].key} block={charts[0]} compact spanCols={null} />}
                {impactKvData && impactInlinePairs.length === 0 && <KvBlock data={impactKvData} />}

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
                  ) : ranking && <RcaCandidates report={report} data={ranking} messages={candidates.data?.rca_messages} />
                )}

                {pageQuery.isError && (
                  <BlockError message={t('panel.snapshotFailed')} retryLabel={t('retry')} onRetry={pageQuery.refetch} className="px-0 py-2" />
                )}
                {fullRestCharts.length > 0 && (
                  <div className="grid grid-cols-1 gap-3 @[720px]:grid-cols-2">
                    {fullRestCharts.map((block, idx) => (
                      <div key={block.key} className={cx('min-w-0', fullRestCharts.length % 2 === 1 && idx === fullRestCharts.length - 1 && '@[720px]:col-span-2')}>
                        <PageBlockCard block={block} compact spanCols={null} />
                      </div>
                    ))}
                  </div>
                )}
                {degradedRestCharts.map(block => (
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
                    <div className="mb-1 flex flex-wrap items-baseline justify-between gap-x-3">
                      <Heading>
                        {tReports('blocks.defaultTitle.topology')}
                        {report.finished_at && <span className="ms-2 inline-block text-xs font-normal tabular-nums text-muted">{t('panel.snapshotAt', { time: absolute(report.finished_at) })}</span>}
                      </Heading>
                      <Link to={mapHref} className="inline-flex items-center gap-1 text-xs font-medium text-accent-fg hover:underline">
                        {t('panel.openMap')}<ExternalLink size={12} aria-hidden />
                      </Link>
                    </div>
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

        </div>
        </>
        )}
      </section>
      </PageRenderContext.Provider>
    </InvestigateEvidenceContext.Provider>
  );
}

export function ReportPanel({ incidentId, actionHost }: { incidentId: string | number; actionHost?: HTMLElement | null }) {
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
  // Render exactly one action. The selected report owns its scope and permission;
  // the incident toolbar only supplies the position, and cannot start a second run.
  const repeat = !!report && report.status !== 'skipped';
  const own = reportId === null && covered && showGroup;
  const runAction = picked !== null || report?.status === 'investigating' ? null : report?.status === 'queued' ? (
    <Button size="sm" onClick={() => document.getElementById('investigation')?.scrollIntoView({ block: 'start' })}>
      <LoaderCircle size={14} className="motion-safe:animate-spin" aria-hidden />
      {t('status.queued')}
    </Button>
  ) : canOperate ? (
    <RunButton incidentId={incidentId} repeat={repeat}
      label={own ? t('startOwn', { id: incidentId }) : !auto.model_configured ? t('panel.runAlgorithm') : t(repeat ? 'panel.repeatAI' : 'panel.startAI')}
      onStarted={() => setViewId(null)} />
  ) : null;
  const action = actionHost && runAction ? createPortal(runAction, actionHost) : runAction;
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
            {action}
          </div>
          {canOperate && <p className="m-0 text-xs leading-5 text-muted">{t('group.ownHint', { id: incidentId })}</p>}
        </div>
      </NeutralBox>
    );
  }

  if (!report) {
    return (
      <section id="investigation" aria-label={t('panel.investigation')} className="investigation flex flex-wrap items-center gap-x-3 gap-y-2 px-4 py-2.5 text-[13px]">
        <Sparkles size={15} aria-hidden className="shrink-0 text-accent-fg" />
        <h2 className="m-0 shrink-0 text-[13px] font-semibold text-fg">{t('panel.investigation')}</h2>
        <span className="min-w-0 flex-1 text-muted">{auto.model_configured ? t('neverInvestigated') : t('noModel')}</span>
        {canOperate && !auto.model_configured && <ModelHint admin={admin} />}
        {canOperate && action}
      </section>
    );
  }
  const coverage = picked === null ? group : null;
  // A pinned report may fall outside the incident history returned by the server.
  const entries = [...history];
  if (reports.data.report && !entries.some(entry => entry.id === reports.data.report?.id)) entries.unshift(reports.data.report);
  if (picked !== null && !entries.some(entry => entry.id === report.id)) entries.push(report);
  return (
    <ReportView
      key={`${report.id}:${report.run_id}`} report={report} history={entries} latestId={reports.data.report?.id} auto={auto} incidentId={incidentId}
      onPick={id => setViewId(covered && id === null && reports.data.report ? reports.data.report.id : id)}
      actionHost={actionHost}
      runAction={report.status === 'skipped' || report.status === 'queued' ? action : runAction}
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
