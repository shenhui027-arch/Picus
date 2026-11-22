import type { TFunction } from 'i18next';
import { ChevronRight, ChevronUp, Loader, Sparkles } from 'lucide-react';
import { useEffect, useId, useMemo, useRef, useState, type ReactNode } from 'react';
import { Trans, useTranslation } from 'react-i18next';
import { Link, useLocation } from 'react-router';
import type { Coded } from '../../lib/coded';
import { formatAgo, formatClock } from '../../lib/format';
import { useMe } from '../../lib/session';
import { formatTokens } from '../../lib/tokens';
import { Badge, Button, EmptyState, Input, Select, SelectContent, SelectItem, SelectTrigger, SelectValue, Tooltip, type Tone } from '../../ui';
import { ModelCalls } from '../assistant/ModelCalls';
import { failureText, retryParams } from '../assistant/retry';
import { ProcessTurns } from './ProcessTurns';
import type { Step } from '../assistant/types';
import { useTimezone } from '../incidents/time';
import { ReportFeedback } from '../feedback/FeedbackButtons';
import { CopyButton, Expand } from '../mcp/parts';
import {
  fetchReportStep, fetchReportThinking, isActive, useIncidentReports, useReport, useReview, useLatestStep, useRunInvestigation, useSteerInvestigation, useStepPages, useStepsById, useUnreview,
  type ActionKind, type ActionResult, type AutoState, type Evidence, type HistoryEntry, type Report, type ReportStatus,
} from './api';
import { formatSpan, formatWindow, useNow } from './format';
import { LogEvidence } from './LogEvidence';
import { PastCases } from './PastCases';
import { draftRejectedDetail } from './draftProblems';
import { pastCasesOf } from './pastCaseData';
import { RcaCandidates, RcaEvidence } from './RcaEvidence';
import { RelatedAlerts } from './Related';
import { QuietMark, Truncated } from './Truncated';

/**
 * Why a report has no conclusion, from its reason code and params (a code with several wordings names
 * one in `variant`); a model failure as the assistant words one, with what its retries came to. A code
 * this console does not know reads as the status's general reason.
 */
function useReason() {
  const { t } = useTranslation('investigate', { keyPrefix: 'reason' });
  const { t: tAssistant } = useTranslation('assistant');
  // Not suspended on: the general reason stands in until the model reasons have loaded.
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

/** A gap the platform added, in the reader's language. */
function systemGapText(gap: Coded, t: TFunction<'investigate'>): string {
  const params = gap.params ?? {};
  const clues = Array.isArray(params.clues) ? params.clues.join(t('systemGaps.clueSeparator')) : undefined;
  const detail = gap.code === 'draft_rejected' || gap.code === 'check_waived' ? draftRejectedDetail(params, t) : params.detail;
  return t(`systemGaps.${gap.code}`, { ...params, clues, detail, defaultValue: gap.code });
}

/**
 * Which rule let an automatic investigation in when the group's severity alone did not (the server's
 * `admitted` reason param): reaching an entry service, spanning many objects, or a low-severity
 * incident staying unresolved. "" otherwise.
 */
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

/** What a running investigation is doing: waiting to send its model call again, or gathering evidence. */
function Investigating({ retry }: { retry: Report['retry'] }) {
  const { t } = useTranslation('investigate');
  const { t: tAssistant } = useTranslation('assistant');
  return (
    <p key={retry ? `retry-${retry.attempt}` : 'working'} role="status" className="ui-reveal m-0 text-[13px] text-muted">
      {retry ? tAssistant('notices.model_retry', retryParams(retry)) : t('investigatingNote')}
    </p>
  );
}

/** A clue for the running investigation: taken after its current tool calls, before the model is asked again. */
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
  awaiting_review: 'ok',
  confirmed: 'ok',
  rejected: 'neutral',
  inconclusive: 'warn',
  failed: 'bad',
  skipped: 'neutral',
};
const frameStyle: Record<FrameTone, { box: string; head: string; icon: string; heading: string; rule: string }> = {
  ok: { box: 'border-ok-line bg-ok-soft/30', head: 'border-ok-line', icon: 'text-ok', heading: 'text-ok', rule: 'border-ok-line' },
  neutral: { box: 'border-line bg-panel', head: 'border-panel-2', icon: 'text-dim', heading: 'text-muted', rule: 'border-panel-2' },
  warn: { box: 'border-warn/40 bg-warn-soft/30', head: 'border-warn/40', icon: 'text-warn', heading: 'text-muted', rule: 'border-warn/40' },
  bad: { box: 'border-bad-line bg-bad-soft/50', head: 'border-bad-line', icon: 'text-bad', heading: 'text-muted', rule: 'border-bad-line' },
};

const actionTone: Record<ActionKind, Tone> = { readonly: 'ok', approval: 'bad', ticket: 'warn' };

function agreementShown(report: Report): boolean {
  return report.rca_agreement === 'top' || report.rca_agreement === 'lower' || report.rca_agreement === 'outside';
}

/** How the root cause stands to the algorithm's first candidate: quiet when they agree, marked when they do not. */
function Agreement({ report }: { report: Report }) {
  const { t } = useTranslation('investigate');
  if (!agreementShown(report)) return null;
  const agreement = report.rca_agreement as 'top' | 'lower' | 'outside';
  const label = t(`agreement.${agreement}`);
  const hint = t(`agreement.${agreement}Hint`);
  // Named here so the algorithm's pick is still known once the run's process has been purged.
  const pick = agreement !== 'top' && report.rca_top_object ? t('agreement.topPick', { object: report.rca_top_object }) : '';
  return (
    <Tooltip content={pick ? <span className="flex flex-col gap-0.5"><span>{hint}</span><span>{pick}</span></span> : hint}>
      {agreement === 'top' ? <span>{label}</span> : <span><Badge tone="warn">{label}</Badge></span>}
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

/** What one tool call was sent and what the model actually read back: the proof behind a piece of evidence. */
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

/** The numbered evidence; each row opens onto the tool call it came from, or says plainly that the record is missing. */
function EvidenceList({ report, items, steps, onOpen }: { report: Report; items: Evidence[]; steps: StepsQuery; onOpen: () => void }) {
  const { t } = useTranslation('investigate');
  const [open, setOpen] = useState<Set<number>>(new Set());
  const toggle = (index: number) => {
    onOpen();
    setOpen(current => {
      const next = new Set(current);
      if (!next.delete(index)) next.add(index);
      return next;
    });
  };
  return (
    <ol className="m-0 flex list-none flex-col gap-1.5 p-0 text-[13px] leading-[22px]">
      {items.map((item, index) => {
        const expanded = open.has(index);
        const step = steps.data?.find(candidate => candidate.id === item.step_id);
        return (
          <li key={`${item.ref}-${index}`} className="flex flex-col gap-1.5">
            <button type="button" aria-expanded={expanded} onClick={() => toggle(index)} className="motion-fast flex w-full flex-wrap items-start gap-x-2.5 rounded text-left transition-colors hover:bg-panel-2/60 sm:flex-nowrap">
              <span className="w-4 shrink-0 tabular-nums text-dim">{index + 1}</span>
              <span className="min-w-0 shrink self-start truncate rounded bg-panel-2 px-2 font-mono text-xs font-medium leading-[22px] text-code-fg sm:shrink-0">{item.tool}</span>
              {/* Narrow screens: the finding goes under the tool name, at full width. */}
              <span className="order-last min-w-0 basis-full break-words pl-[26px] sm:order-none sm:flex-1 sm:basis-0 sm:pl-0">{item.finding}{item.origin === 'draft' && <QuietMark label={t('evidenceDraft')} hint={t('evidenceDraftHint')} />}<Truncated report={report} field={`evidence[${index}].finding`} /></span>
              <span aria-hidden className="flex-1 sm:hidden" />
              {item.ref && <span className="shrink-0 font-mono text-[11px] leading-[22px] text-dim">{item.ref}</span>}
              <ChevronRight size={14} aria-hidden className={`motion-base mt-1 shrink-0 text-dim transition-transform ${expanded ? 'rotate-90' : ''}`} />
            </button>
            {item.source && (
              <Link to={item.source.link} className="motion-fast ml-[26px] self-start text-[12px] text-dim no-underline transition-colors hover:text-accent-fg">
                {t('evidenceSource', { title: item.source.title })}{item.source.heading && ` › ${item.source.heading}`}
              </Link>
            )}
            <Expand open={expanded}>
              <div className="ml-[26px] border-l border-line pl-3">
                {steps.isPending && steps.fetchStatus !== 'idle' && <p className="m-0 text-[13px] text-dim">{t('stepsLoading')}</p>}
                {steps.isError && (
                  <p role="alert" className="m-0 text-[13px] text-bad-text">
                    {t('stepsFailed', { message: steps.error.message })} <button type="button" className="font-semibold underline" onClick={() => void steps.refetch()}>{t('retry')}</button>
                  </p>
                )}
                {steps.data && (step ? <StepDetail step={step} /> : <p className="m-0 text-[13px] text-warn">{t('stepMissing')}</p>)}
              </div>
            </Expand>
          </li>
        );
      })}
    </ol>
  );
}

/** The investigation in order, so a person can replay how the agent got where it did: the newest page, older ones on request. */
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
      {/* The calls of the whole run, once all of it is on the page. */}
      {steps && !active && !pages.hasEarlier && (
        <div className="flex text-xs text-dim">
          <ModelCalls steps={steps} />
        </div>
      )}
    </div>
  );
}

/** The model's gaps, then those the platform added. */
function Gaps({ report, gaps }: { report: Report; gaps: string[] }) {
  const { t } = useTranslation('investigate');
  const system = report.system_gaps ?? [];
  if (gaps.length + system.length === 0) return null;
  return (
    <div className="rounded-lg border border-warn/40 bg-warn-soft px-3 py-2.5 text-[13px] leading-5 text-warn">
      <strong className="font-semibold">{t('gapsLead', { count: gaps.length + system.length })}</strong><Truncated report={report} field="gaps" />
      <ul className="m-0 mt-0.5 flex list-disc flex-col gap-0.5 pl-5">
        {gaps.map((gap, index) => <li key={index}>{gap}<Truncated report={report} field={`gaps[${index}]`} /></li>)}
        {system.map((gap, index) => <li key={`system-${index}`}>{systemGapText(gap, t)}</li>)}
      </ul>
    </div>
  );
}

const resultTone: Record<string, Tone> = {
  succeeded: 'ok', failed: 'bad', unknown: 'warn', pending: 'info', approved: 'info', running: 'info',
  rejected: 'neutral', expired: 'neutral', cancelled: 'neutral',
};

/** What became of an approval request the investigation filed: status and reason, exit code, the end of the output. */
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
  // Requests the run filed that no suggestion points at are listed after the suggestions.
  const linked = new Set(actions.map(action => action.request_id).filter(id => id !== undefined));
  const unlinked = results.filter(result => !linked.has(result.id));
  if (actions.length === 0 && unlinked.length === 0) return null;
  return (
    <div>
      <Heading tone={tone}>{t('title')}<Truncated report={report} field="actions" /></Heading>
      <ul className="m-0 flex list-none flex-col gap-2 p-0 text-[13px] leading-[22px]">
        {actions.map((action, index) => {
          const result = action.request_id === undefined ? undefined : results.find(item => item.id === action.request_id);
          return (
            <li key={index} className="flex flex-col gap-1">
              <span className="flex flex-wrap items-center gap-x-2.5 gap-y-1.5">
                <Badge tone={actionTone[action.kind] ?? 'neutral'}>{t(`kind.${action.kind}`, { defaultValue: action.kind })}</Badge>
                <span>{action.title}<Truncated report={report} field={`actions[${index}].title`} /></span>
                {action.command && <code className="min-w-0 max-w-full break-all rounded bg-panel-2 px-2 font-mono text-xs leading-[22px] text-code-fg">{action.command}</code>}
                <Truncated report={report} field={`actions[${index}].command`} />
                {/* Filed for approval, or words only: nobody is asked to approve those, a person does them. */}
                {!action.request_id
                  ? <span className="rounded border border-dashed border-line px-1.5 text-xs leading-5 text-dim">{t('manual')}</span>
                  : !result && <Link to={`/approvals?scope=all&id=${action.request_id}`} className="text-xs text-accent-fg hover:underline">{t('filed')} <span className="font-mono">#{action.request_id}</span></Link>}
              </span>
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

/** A note field with confirm / cancel, shown before a person's review is recorded. */
function ReviewForm({ title, confirmLabel, pending, error, onSubmit, onCancel }: { title: string; confirmLabel: string; pending: boolean; error: string | null; onSubmit: (note: string) => void; onCancel: () => void }) {
  const { t } = useTranslation('investigate', { keyPrefix: 'review' });
  const [note, setNote] = useState('');
  return (
    <form
      className="ui-reveal flex flex-col gap-2 rounded-lg border border-line-strong bg-panel px-3 py-2.5 text-[13px]"
      onSubmit={event => {
        event.preventDefault();
        onSubmit(note.trim());
      }}
    >
      <p className="m-0">{title}</p>
      <Input value={note} onChange={event => setNote(event.target.value)} maxLength={500} aria-label={t('note')} placeholder={t('note')} />
      {error && <p role="alert" className="m-0 text-bad">{error}</p>}
      <div className="flex gap-2">
        <Button type="submit" variant="primary" size="sm" disabled={pending}>{confirmLabel}</Button>
        <Button size="sm" variant="ghost" onClick={onCancel}>{t('cancel')}</Button>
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

/** What the box shows while a report is on its way. */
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

/** Where to fix a missing default model; the reason itself is already on screen. */
function ModelHint({ admin }: { admin: boolean }) {
  const { t } = useTranslation('investigate');
  if (!admin) return null;
  return <Link to="/settings/models" className="text-[13px] font-semibold text-accent-fg hover:underline">{t('modelsLink')}</Link>;
}

function RunButton({ report, auto, incidentId, canOperate, label, onStarted }: { report: Report | null; auto: AutoState; incidentId: string | number; canOperate: boolean; label: string; onStarted: () => void }) {
  const { t } = useTranslation('investigate');
  const run = useRunInvestigation(incidentId);
  if (!canOperate) return null;
  const blocked = !auto.model_configured;
  const button = (
    <Button size="sm" variant={report ? 'secondary' : 'primary'} disabled={run.isPending || blocked} onClick={() => run.mutate(undefined, { onSuccess: onStarted })}>
      {label}
    </Button>
  );
  return (
    <>
      {blocked ? <Tooltip content={t('noModel')}><span tabIndex={0} className="inline-flex [&>button]:pointer-events-none">{button}</span></Tooltip> : button}
      {run.isError && <p role="alert" className="ui-reveal m-0 basis-full text-[13px] text-bad">{run.error.message}</p>}
    </>
  );
}

function ReportView({ report, history, auto, incidentId, onPick, joinedAfter = 0 }: { report: Report; history: HistoryEntry[]; auto: AutoState; incidentId: string | number; onPick: (id: number | null) => void; joinedAfter?: number }) {
  const { t } = useTranslation('investigate');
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
  const evidence = useMemo(() => report.evidence ?? [], [report.evidence]);
  // Never the whole run at once: the candidates call once it is over, the calls evidence points at when a row opens, the process a page at a time.
  const candidates = useLatestStep(report.id, 'get_rca_candidates', report.run_id !== null && !active && status !== 'skipped');
  const similar = useLatestStep(report.id, 'similar_incidents', report.run_id !== null && !active && status !== 'skipped');
  const pastCases = useMemo(() => pastCasesOf(similar.data), [similar.data]);
  const unreview = useUnreview(report.id);
  const evidenceIds = useMemo(() => [...new Set(evidence.map(item => item.step_id).filter(id => id > 0))].sort((a, b) => a - b), [evidence]);
  const steps = useStepsById(report.id, evidenceIds, wantSteps);
  // A process deleted after the retention period is not asked for.
  const purged = report.process_purged_at != null;
  const pages = useStepPages(report.id, report.run_id, showProcess && !purged, active);
  const [reviewing, setReviewing] = useState<'confirm' | 'reject' | null>(null);
  const confirm = useReview(report.id, 'confirm');
  const reject = useReview(report.id, 'reject');
  const review = reviewing === 'reject' ? reject : confirm;

  const gaps = report.gaps ?? [];
  const gapCount = gaps.length + (report.system_gaps?.length ?? 0);
  const startedAt = report.started_at ?? report.created_at;
  const finishedAt = report.finished_at ?? report.created_at;
  const hasRootCause = (status === 'awaiting_review' || status === 'confirmed' || status === 'rejected') && report.root_cause !== '';
  const complete = status === 'awaiting_review' || status === 'confirmed' || status === 'rejected';
  const noFault = complete ? report.no_fault ?? '' : '';
  const ran = !active && status !== 'skipped';
  const absolute = (iso: string) => formatClock(iso, timezone, true);
  // Queued again after the model was briefly unavailable, or the server stopped under the run.
  const retrying = status === 'queued' && report.reason_code === 'retry_scheduled';
  const window = formatWindow(report.window_start, report.window_end, timezone);
  const title = status === 'skipped' ? t('noAutoTitle') : t('title');
  const reason = reasonOf(report);
  const admitted = status === 'skipped' ? '' : admittedNote(report, t);

  const startRun = <RunButton report={report} auto={auto} incidentId={incidentId} canOperate={canOperate} label={status === 'skipped' ? t('start') : t('rerun')} onStarted={() => onPick(null)} />;
  const reviewedBy = (key: 'confirmedBy' | 'rejectedBy' | 'rejectedNoFaultBy') => (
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

  return (
    <section id="investigation" aria-label={t('title')} className={`scroll-mt-4 rounded-[10px] border ${style.box}`}>
      <header className={`flex flex-wrap items-center gap-x-3 gap-y-2 border-b px-4 py-3 ${style.head}`}>
        {active ? <Loader size={18} aria-hidden className="animate-spin text-accent-fg" /> : <Sparkles size={18} aria-hidden className={style.icon} />}
        <h2 className="text-[15px] font-semibold leading-6">{title}</h2>
        {status !== 'skipped' && <Badge tone={statusTone[status]}>{t(retrying ? 'status.retrying' : `status.${status}`)}</Badge>}
        {(report.model_retries ?? 0) > 0 && status !== 'queued' && <span className="text-xs text-muted">{t('attempt', { n: (report.model_retries ?? 0) + 1 })}</span>}
        {ran && (evidence.length > 0 || gapCount > 0) && <span className="text-xs text-muted">{t('evidenceGapCount', { evidence: evidence.length, gaps: gapCount })}</span>}
        {active && <span className="text-xs text-muted">{t(status === 'queued' ? 'waited' : 'investigated', { span: formatSpan(now - new Date(status === 'queued' ? report.created_at : startedAt).getTime()) })}</span>}
        {ran && (
          <Tooltip content={absolute(finishedAt)}>
            <span className="text-xs text-dim sm:ml-auto">
              {t((report.input_tokens ?? 0) + (report.output_tokens ?? 0) > 0 ? 'runSummaryTokens' : 'runSummary', {
                span: formatSpan(report.duration_ms),
                count: report.tool_calls,
                input: formatTokens(report.input_tokens ?? 0),
                output: formatTokens(report.output_tokens ?? 0),
                ago: formatAgo(finishedAt),
              })}
            </span>
          </Tooltip>
        )}
        {(complete || status === 'inconclusive') && <ReportFeedback reportId={report.id} />}
        {canOperate && (
          <span className={`flex flex-wrap items-center gap-2 ${ran ? '' : 'ml-auto'}`}>
            {status === 'awaiting_review' && (
              <>
                <Button size="sm" disabled={reviewing === 'reject'} onClick={() => { reject.reset(); setReviewing('reject'); }}>{t(noFault ? 'review.rejectNoFaultButton' : 'review.rejectButton')}</Button>
                <Button size="sm" variant="primary" disabled={reviewing === 'confirm'} onClick={() => { confirm.reset(); setReviewing('confirm'); }}>{t(noFault ? 'review.confirmNoFaultButton' : 'review.confirmButton')}</Button>
              </>
            )}
            {status !== 'skipped' && !active && startRun}
          </span>
        )}
      </header>

      <div className="flex flex-col gap-3.5 px-4 pb-4 pt-3.5">
        {reviewing && status === 'awaiting_review' && (
          <ReviewForm
            title={reviewing === 'confirm' ? t('review.confirmPrompt') : t(noFault ? 'review.rejectNoFaultPrompt' : 'review.rejectPrompt')}
            confirmLabel={reviewing === 'confirm' ? t('review.confirmSubmit') : t('review.rejectSubmit')}
            pending={review.isPending}
            error={review.isError ? review.error.message : null}
            onSubmit={note => review.mutate(note, { onSuccess: () => setReviewing(null) })}
            onCancel={() => setReviewing(null)}
          />
        )}

        {status === 'confirmed' && report.reviewed_at && reviewedBy('confirmedBy')}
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
          <p className="m-0 text-[13px] leading-5 text-muted">{t('group.joinedAfter', { count: joinedAfter })}</p>
        )}
        {status === 'investigating' && <Investigating retry={report.retry} />}
        {(status === 'investigating' || retrying) && canOperate && <SteerBox reportId={report.id} />}

        {(status === 'inconclusive' || status === 'failed') && reason && <p className={`m-0 text-[13px] leading-5 ${status === 'failed' ? 'text-bad-text' : ''}`}>{reason}</p>}

        {hasRootCause && (
          <div className={status === 'rejected' ? 'opacity-70' : ''}>
            <Heading tone={tone}>{status === 'rejected' ? t('rejectedRootCause') : t('rootCause')}</Heading>
            <p className="m-0 text-base leading-6">{report.root_cause}<Truncated report={report} field="root_cause" /></p>
            {(window || report.object || agreementShown(report)) && (
              <p className="m-0 mt-1.5 flex flex-wrap items-center gap-x-7 gap-y-1 text-xs text-muted">
                {window && <span>{t('window')} <span className="font-mono text-code-fg">{window}</span></span>}
                {report.object && <span>{t('object')} <span className="font-mono text-code-fg">{report.object}</span><Truncated report={report} field="object" /></span>}
                <Agreement report={report} />
              </p>
            )}
          </div>
        )}

        {noFault && (
          <div className={status === 'rejected' ? 'opacity-70' : ''}>
            <Heading tone={tone}>{status === 'rejected' ? t('rejectedNoFault') : t('noFault')}</Heading>
            <p className="m-0 text-base leading-6">{noFault}<Truncated report={report} field="no_fault" /></p>
            {(window || report.rca_top_object) && (
              <p className="m-0 mt-1.5 flex flex-wrap items-center gap-x-7 gap-y-1 text-xs text-muted">
                {window && <span>{t('window')} <span className="font-mono text-code-fg">{window}</span></span>}
                {report.rca_top_object && <span>{t('noFaultRuledOut')} <span className="font-mono text-code-fg">{report.rca_top_object}</span></span>}
              </p>
            )}
          </div>
        )}

        {ran && report.run_id !== null && (
          candidates.isError ? (
            <p role="alert" className="m-0 text-[13px] text-bad-text">
              {t('rca.loadFailed', { message: candidates.error.message })} <button type="button" className="font-semibold underline" onClick={() => void candidates.refetch()}>{t('retry')}</button>
            </p>
          ) : (
            <div className={status === 'rejected' ? 'opacity-70' : ''}><RcaCandidates report={report} step={candidates.data} headingClass={style.heading} /></div>
          )
        )}

        {evidence.length > 0 && (
          <div className={status === 'rejected' ? 'opacity-70' : ''}>
            <Heading tone={tone}>{complete ? t('evidence') : t('evidenceCollected')}<Truncated report={report} field="evidence" /></Heading>
            <EvidenceList report={report} items={evidence} steps={steps} onOpen={() => setWantSteps(true)} />
          </div>
        )}
        {ran && evidence.length === 0 && !complete && <p className="m-0 text-[13px] text-dim">{t('noEvidence')}</p>}

        {similar.isError ? (
          <p role="alert" className="m-0 text-[13px] text-bad-text">
            {t('pastCases.loadFailed', { message: similar.error.message })} <button type="button" className="font-semibold underline" onClick={() => void similar.refetch()}>{t('retry')}</button>
          </p>
        ) : pastCases.length > 0 && (
          <div>
            <Heading tone={tone}>{t('pastCases.title')}</Heading>
            <PastCases cases={pastCases} />
          </div>
        )}

        {ran && <RelatedAlerts reportId={report.id} canOperate={canOperate} heading={text => <Heading tone={tone}>{text}</Heading>} />}
        {ran && <Gaps report={report} gaps={gaps} />}
        {ran && report.trace_resume?.filter(entry => !entry.expires_at || Date.parse(entry.expires_at) > Date.now()).map(entry => (
          <div key={`${entry.repo}:${entry.direction}`} className="flex items-center gap-2 text-xs text-muted">
            <span>{t('traceResume.row', { repo: entry.repo, direction: t(`traceResume.${entry.direction}`), looked: entry.looked, planned: entry.planned })}</span>
            <CopyButton text={t('traceResume.sentence', { repo: entry.repo, cursor: entry.cursor })} label={t('traceResume.copy')} showText={false} />
          </div>
        ))}
        {ran && status !== 'failed' && <Actions report={report} tone={tone} />}

        {status !== 'skipped' && (
          <div className="flex flex-col gap-2">
            <div className="flex flex-wrap items-center gap-x-4 gap-y-1.5">
              <button type="button" aria-expanded={showProcess} onClick={() => setShowProcess(value => !value)} className="inline-flex items-center gap-1 text-[13px] font-medium text-accent-fg hover:underline">
                <ChevronRight size={14} aria-hidden className={`motion-base transition-transform ${showProcess ? 'rotate-90' : ''}`} />{t('viewProcess')}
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
  );
}

/** The incident page's root-cause report: whatever state the investigation is in, shown as it is. */
export function ReportPanel({ incidentId, reportId = null }: { incidentId: string | number; reportId?: number | null }) {
  const { t } = useTranslation('investigate');
  const { hash } = useLocation();
  const me = useMe();
  const reports = useIncidentReports(incidentId);
  const scope = `${incidentId}:${reportId ?? ''}`;
  const [view, setView] = useState<{ scope: string; id: number | null }>({ scope, id: reportId });
  if (view.scope !== scope) setView({ scope, id: reportId });
  const setViewId = (id: number | null) => setView({ scope, id });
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
  const scrolledRef = useRef<string | null>(null);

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
    const reduced = window.matchMedia('(prefers-reduced-motion: reduce)').matches;
    target.scrollIntoView({ behavior: reduced ? 'auto' : 'smooth', block: 'start' });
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

  // Another member's investigation, newer than this incident's own, covers it; or it ran without it (joined too late).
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
          {canOperate && <RunButton report={report} auto={auto} incidentId={incidentId} canOperate label={t('startOwn')} onStarted={() => setViewId(null)} />}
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
              <RunButton report={null} auto={auto} incidentId={incidentId} canOperate label={t('start')} onStarted={() => setViewId(null)} />
            </div>
          )}
        </div>
      </NeutralBox>
    );
  }
  return <ReportView key={report.id} report={report} history={history} auto={auto} incidentId={incidentId} onPick={setViewId} joinedAfter={group?.joined_after ?? 0} />;
}
