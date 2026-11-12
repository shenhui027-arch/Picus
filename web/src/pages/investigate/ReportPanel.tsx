import { ChevronRight, Loader, Sparkles } from 'lucide-react';
import { useState, type ReactNode } from 'react';
import { Link } from 'react-router';
import { useMe } from '../../lib/session';
import { Button, EmptyState, StatusPill, type Tone } from '../../ui';
import { Steps } from '../assistant/StepRow';
import type { Step } from '../assistant/types';
import { formatAgo, useTimezone } from '../incidents/time';
import {
  actionErrorMessage, isActive, useIncidentReports, useReport, useReview, useRunInvestigation, useSteps,
  type ActionKind, type AutoState, type Evidence, type HistoryEntry, type Report, type ReportStatus,
} from './api';
import { formatClock, formatSpan, formatWindow, useNow } from './format';
import { strings } from './strings';

const statusLabel: Record<ReportStatus, string> = {
  queued: strings.statusQueued,
  investigating: strings.statusInvestigating,
  pending: strings.statusPending,
  confirmed: strings.statusConfirmed,
  rejected: strings.statusRejected,
  inconclusive: strings.statusInconclusive,
  failed: strings.statusFailed,
  skipped: strings.statusSkipped,
};
const statusTone: Record<ReportStatus, Tone> = {
  queued: 'info',
  investigating: 'info',
  pending: 'warn',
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
  pending: 'ok',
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

const actionKind: Record<ActionKind, { tone: Tone; label: string }> = {
  readonly: { tone: 'ok', label: strings.actionReadonly },
  approval: { tone: 'bad', label: strings.actionApproval },
  ticket: { tone: 'warn', label: strings.actionTicket },
};

const stepStatus: Record<string, string> = { running: strings.stepRunning, ok: strings.stepOk, error: strings.stepError, denied: strings.stepDenied };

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
  const args = prettyArguments(step.arguments);
  return (
    <div className="flex flex-col gap-2">
      <p className="m-0 text-xs text-dim">
        <span className="font-mono text-muted">{step.name}</span> · {stepStatus[step.status] ?? step.status}
        {step.duration_ms > 0 && ` · ${formatSpan(step.duration_ms)}`}
        {step.truncated && ` · ${strings.truncated}`}
      </p>
      {args && <Block title={strings.argumentsTitle}>{args}</Block>}
      {step.error && <p role="alert" className="m-0 text-[13px] text-bad-text">{step.error}</p>}
      {step.result ? <Block title={strings.resultTitle}>{step.result}</Block> : <p className="m-0 text-[13px] text-dim">{strings.noResult}</p>}
    </div>
  );
}

type StepsQuery = ReturnType<typeof useSteps>;

/** The numbered evidence; each row opens onto the tool call it came from, or says plainly that the record is missing. */
function EvidenceList({ items, steps, onOpen }: { items: Evidence[]; steps: StepsQuery; onOpen: () => void }) {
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
            <button type="button" aria-expanded={expanded} onClick={() => toggle(index)} className="flex w-full items-start gap-2.5 rounded text-left hover:bg-panel-2/60">
              <span className="w-4 shrink-0 tabular-nums text-dim">{index + 1}</span>
              <span className="shrink-0 self-start rounded bg-panel-2 px-2 font-mono text-xs font-medium leading-[22px] text-code-fg">{item.tool}</span>
              <span className="min-w-0 flex-1 break-words">{item.finding}</span>
              {item.ref && <span className="shrink-0 font-mono text-[11px] leading-[22px] text-dim">{item.ref}</span>}
              <ChevronRight size={14} aria-hidden className={`mt-1 shrink-0 text-dim transition-transform ${expanded ? 'rotate-90' : ''}`} />
            </button>
            {expanded && (
              <div className="ml-[26px] border-l border-line pl-3">
                {steps.isPending && steps.fetchStatus !== 'idle' && <p className="m-0 text-[13px] text-dim">{strings.stepsLoading}</p>}
                {steps.isError && <p role="alert" className="m-0 text-[13px] text-bad-text">{strings.stepsFailed(steps.error.message)}</p>}
                {steps.data && (step ? <StepDetail step={step} /> : <p className="m-0 text-[13px] text-warn">{strings.stepMissing}</p>)}
              </div>
            )}
          </li>
        );
      })}
    </ol>
  );
}

/** The whole investigation, in order, so a person can replay how the agent got where it did. */
function Process({ steps, active }: { steps: StepsQuery; active: boolean }) {
  return (
    <div className="flex flex-col gap-2">
      {steps.isPending && <p className="m-0 text-[13px] text-dim">{strings.processLoading}</p>}
      {steps.isError && (
        <p role="alert" className="m-0 text-[13px] text-bad-text">
          {strings.processFailed(steps.error.message)} <button type="button" className="font-semibold underline" onClick={() => void steps.refetch()}>{strings.retry}</button>
        </p>
      )}
      {steps.data && steps.data.length === 0 && <p className="m-0 text-[13px] text-dim">{active ? strings.processEmptyRunning : strings.processEmpty}</p>}
      {steps.data && steps.data.length > 0 && <Steps steps={steps.data} parent={null} />}
    </div>
  );
}

function Gaps({ gaps }: { gaps: string[] }) {
  if (gaps.length === 0) return null;
  return (
    <div className="rounded-lg border border-warn/40 bg-warn-soft px-3 py-2.5 text-[13px] leading-5 text-warn">
      <strong className="font-semibold">{strings.gapsLead(gaps.length)}</strong>
      <ul className="m-0 mt-0.5 flex list-disc flex-col gap-0.5 pl-5">
        {gaps.map((gap, index) => <li key={index}>{gap}</li>)}
      </ul>
    </div>
  );
}

function Actions({ report, tone }: { report: Report; tone: FrameTone }) {
  const actions = report.actions ?? [];
  if (actions.length === 0) return null;
  return (
    <div>
      <Heading tone={tone}>{strings.suggestedActions}</Heading>
      <ul className="m-0 flex list-none flex-col gap-2 p-0 text-[13px] leading-[22px]">
        {actions.map((action, index) => (
          <li key={index} className="flex flex-wrap items-center gap-x-2.5 gap-y-1.5">
            <StatusPill tone={actionKind[action.kind]?.tone ?? 'neutral'}>{actionKind[action.kind]?.label ?? action.kind}</StatusPill>
            <span>{action.title}</span>
            {action.command && <code className="rounded bg-panel-2 px-2 font-mono text-xs leading-[22px] text-code-fg">{action.command}</code>}
          </li>
        ))}
      </ul>
      <p className="m-0 mt-2 text-xs text-dim">{strings.actionsNotice}</p>
    </div>
  );
}

/** A note field with confirm / cancel, shown before a person's review is recorded. */
function ReviewForm({ title, confirmLabel, pending, error, onSubmit, onCancel }: { title: string; confirmLabel: string; pending: boolean; error: string | null; onSubmit: (note: string) => void; onCancel: () => void }) {
  const [note, setNote] = useState('');
  return (
    <form
      className="flex flex-col gap-2 rounded-lg border border-line-strong bg-panel px-3 py-2.5 text-[13px]"
      onSubmit={event => {
        event.preventDefault();
        onSubmit(note.trim());
      }}
    >
      <p className="m-0">{title}</p>
      <input value={note} onChange={event => setNote(event.target.value)} maxLength={500} aria-label={strings.noteLabel} placeholder={strings.noteLabel} className="h-8 w-full rounded-lg border border-line-strong bg-bg px-2.5 text-[13px] text-fg placeholder:text-dim" />
      {error && <p role="alert" className="m-0 text-bad">{error}</p>}
      <div className="flex gap-2">
        <Button type="submit" variant="primary" size="sm" disabled={pending}>{confirmLabel}</Button>
        <Button size="sm" variant="ghost" onClick={onCancel}>{strings.cancel}</Button>
      </div>
    </form>
  );
}

function HistorySelect({ history, latestId, value, onChange }: { history: HistoryEntry[]; latestId: number; value: number; onChange: (id: number | null) => void }) {
  const timezone = useTimezone();
  return (
    <label className="inline-flex items-center gap-1.5 text-xs text-muted">
      {strings.historyCount(history.length)}
      <select
        value={value}
        onChange={event => onChange(Number(event.target.value) === latestId ? null : Number(event.target.value))}
        className="h-7 rounded-md border border-line-strong bg-bg px-1.5 text-xs text-fg"
      >
        {history.map(entry => (
          <option key={entry.id} value={entry.id}>
            {formatClock(entry.created_at, timezone, true)} · {statusLabel[entry.status] ?? entry.status} · {entry.trigger === 'auto' ? strings.triggerAuto : strings.triggerManual}{entry.id === latestId ? strings.latestMark : ''}
          </option>
        ))}
      </select>
    </label>
  );
}

function NeutralBox({ title, children }: { title: string; children: ReactNode }) {
  return (
    <section aria-label={strings.reportTitle} className={`rounded-[10px] border ${frameStyle.neutral.box}`}>
      <div className={`flex items-center gap-2 border-b px-4 py-3 ${frameStyle.neutral.head}`}>
        <Sparkles size={18} aria-hidden className={frameStyle.neutral.icon} />
        <h2 className="text-[15px] font-semibold leading-6">{title}</h2>
      </div>
      {children}
    </section>
  );
}

/** Says why there is nothing to start from, and where to fix it. */
function ModelHint({ admin }: { admin: boolean }) {
  return (
    <p className="m-0 text-[13px] leading-5 text-muted">
      {strings.noModel}
      {admin ? <>{strings.noModelHintAdminBefore}<Link to="/settings/models" className="font-semibold text-accent-fg hover:underline">{strings.modelsLinkLabel}</Link>{strings.noModelHintAdminAfter}</> : strings.noModelHintOther}
    </p>
  );
}

function RunButton({ report, auto, incidentId, canOperate, label, onStarted }: { report: Report | null; auto: AutoState; incidentId: string | number; canOperate: boolean; label: string; onStarted: () => void }) {
  const run = useRunInvestigation(incidentId);
  if (!canOperate) return null;
  const blocked = !auto.model_configured;
  return (
    <>
      <Button
        size="sm"
        variant={report ? 'secondary' : 'primary'}
        disabled={run.isPending || blocked}
        title={blocked ? strings.noModel : undefined}
        onClick={() => run.mutate(undefined, { onSuccess: onStarted })}
      >
        {label}
      </Button>
      {run.isError && <p role="alert" className="m-0 basis-full text-[13px] text-bad">{actionErrorMessage(run.error)}</p>}
    </>
  );
}

function ReportView({ report, history, auto, incidentId, onPick }: { report: Report; history: HistoryEntry[]; auto: AutoState; incidentId: string | number; onPick: (id: number | null) => void }) {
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
  const steps = useSteps(report.id, wantSteps || showProcess, active);
  const [reviewing, setReviewing] = useState<'confirm' | 'reject' | null>(null);
  const confirm = useReview(report.id, 'confirm');
  const reject = useReview(report.id, 'reject');
  const review = reviewing === 'reject' ? reject : confirm;

  const evidence = report.evidence ?? [];
  const gaps = report.gaps ?? [];
  const startedAt = report.started_at ?? report.created_at;
  const finishedAt = report.finished_at ?? report.created_at;
  const hasRootCause = (status === 'pending' || status === 'confirmed' || status === 'rejected') && report.root_cause !== '';
  const complete = status === 'pending' || status === 'confirmed' || status === 'rejected';
  const ran = !active && status !== 'skipped';
  const absolute = (iso: string) => formatClock(iso, timezone, true);
  const window = formatWindow(report.window_start, report.window_end, timezone);
  const title = status === 'skipped' ? strings.noAutoTitle : strings.reportTitle;

  const startRun = <RunButton report={report} auto={auto} incidentId={incidentId} canOperate={canOperate} label={status === 'skipped' ? strings.startButton : strings.rerunButton} onStarted={() => onPick(null)} />;

  return (
    <section aria-label={strings.reportTitle} className={`rounded-[10px] border ${style.box}`}>
      <header className={`flex flex-wrap items-center gap-x-3 gap-y-2 border-b px-4 py-3 ${style.head}`}>
        {active ? <Loader size={18} aria-hidden className="animate-spin text-accent-fg" /> : <Sparkles size={18} aria-hidden className={style.icon} />}
        <h2 className="text-[15px] font-semibold leading-6">{title}</h2>
        {status !== 'skipped' && <StatusPill tone={statusTone[status]}>{statusLabel[status]}</StatusPill>}
        {ran && (evidence.length > 0 || gaps.length > 0) && <span className="text-xs text-muted">{strings.evidenceGapCount(evidence.length, gaps.length)}</span>}
        {active && <span className="text-xs text-muted">{(status === 'queued' ? strings.waited : strings.investigated)(formatSpan(now - new Date(status === 'queued' ? report.created_at : startedAt).getTime()))}</span>}
        {ran && (
          <span className="text-xs text-dim sm:ml-auto" title={absolute(finishedAt)}>
            {strings.runSummary(formatSpan(report.duration_ms), report.tool_calls, formatAgo(finishedAt))}
          </span>
        )}
        {canOperate && (
          <span className={`flex flex-wrap items-center gap-2 ${ran ? '' : 'ml-auto'}`}>
            {status === 'pending' && (
              <>
                <Button size="sm" disabled={reviewing === 'reject'} onClick={() => { reject.reset(); setReviewing('reject'); }}>{strings.rejectButton}</Button>
                <Button size="sm" variant="primary" disabled={reviewing === 'confirm'} onClick={() => { confirm.reset(); setReviewing('confirm'); }}>{strings.confirmButton}</Button>
              </>
            )}
            {status !== 'skipped' && !active && startRun}
          </span>
        )}
      </header>

      <div className="flex flex-col gap-3.5 px-4 pb-4 pt-3.5">
        {reviewing && status === 'pending' && (
          <ReviewForm
            title={reviewing === 'confirm' ? strings.confirmPrompt : strings.rejectPrompt}
            confirmLabel={reviewing === 'confirm' ? strings.confirmSubmit : strings.rejectSubmit}
            pending={review.isPending}
            error={review.isError ? actionErrorMessage(review.error) : null}
            onSubmit={note => review.mutate(note, { onSuccess: () => setReviewing(null) })}
            onCancel={() => setReviewing(null)}
          />
        )}

        {status === 'confirmed' && report.reviewed_at && (
          <p className="m-0 text-[13px] text-muted">
            <span className="text-fg">{report.reviewed_by_name || strings.someone}</span> {strings.confirmedBy(absolute(report.reviewed_at))}{report.review_note && strings.noteSuffix(report.review_note)}
          </p>
        )}
        {status === 'rejected' && report.reviewed_at && (
          <p className="m-0 text-[13px] text-muted">
            <span className="text-fg">{report.reviewed_by_name || strings.someone}</span> {strings.rejectedBy(absolute(report.reviewed_at))}{report.review_note && strings.noteSuffix(report.review_note)}
          </p>
        )}

        {status === 'skipped' && (
          <>
            <p className="m-0 text-[13px] leading-5 text-muted">{report.reason || strings.skippedFallback}</p>
            {!auto.model_configured && <ModelHint admin={admin} />}
            {canOperate && <div className="flex flex-wrap items-center gap-2">{startRun}</div>}
          </>
        )}

        {status === 'queued' && <p className="m-0 text-[13px] text-muted">{strings.queuedNote}</p>}
        {status === 'investigating' && <p className="m-0 text-[13px] text-muted">{strings.investigatingNote}</p>}

        {(status === 'inconclusive' || status === 'failed') && report.reason && <p className={`m-0 text-[13px] leading-5 ${status === 'failed' ? 'text-bad-text' : ''}`}>{report.reason}</p>}

        {hasRootCause && (
          <div className={status === 'rejected' ? 'opacity-70' : ''}>
            <Heading tone={tone}>{status === 'rejected' ? strings.rejectedRootCause : strings.rootCause}</Heading>
            <p className="m-0 text-base leading-6">{report.root_cause}</p>
            {(window || report.object) && (
              <p className="m-0 mt-1.5 flex flex-wrap gap-x-7 gap-y-1 text-xs text-muted">
                {window && <span>{strings.windowLabel} <span className="font-mono text-code-fg">{window}</span></span>}
                {report.object && <span>{strings.objectLabel} <span className="font-mono text-code-fg">{report.object}</span></span>}
              </p>
            )}
          </div>
        )}

        {evidence.length > 0 && (
          <div className={status === 'rejected' ? 'opacity-70' : ''}>
            <Heading tone={tone}>{complete ? strings.evidence : strings.evidenceCollected}</Heading>
            <EvidenceList items={evidence} steps={steps} onOpen={() => setWantSteps(true)} />
          </div>
        )}
        {ran && evidence.length === 0 && !complete && <p className="m-0 text-[13px] text-dim">{strings.noEvidence}</p>}

        {ran && <Gaps gaps={gaps} />}
        {ran && status !== 'failed' && <Actions report={report} tone={tone} />}

        {status !== 'skipped' && (
          <div className="flex flex-col gap-2">
            <div className="flex flex-wrap items-center gap-x-4 gap-y-1.5">
              <button type="button" aria-expanded={showProcess} onClick={() => setShowProcess(value => !value)} className="inline-flex items-center gap-1 text-[13px] font-medium text-accent-fg hover:underline">
                <ChevronRight size={14} aria-hidden className={`transition-transform ${showProcess ? 'rotate-90' : ''}`} />{strings.viewProcess}
              </button>
              {history.length > 1 && <HistorySelect history={history} latestId={history[0]?.id ?? report.id} value={report.id} onChange={onPick} />}
              {report.model_name && <span className="text-xs text-dim sm:ml-auto">{strings.modelName(report.model_name)}</span>}
            </div>
            {showProcess && <Process steps={steps} active={active} />}
          </div>
        )}
        {status === 'skipped' && history.length > 1 && <HistorySelect history={history} latestId={history[0]?.id ?? report.id} value={report.id} onChange={onPick} />}

        {(complete || status === 'inconclusive') && <p className={`m-0 border-t pt-2.5 text-xs leading-[18px] text-muted ${style.rule}`}>{strings.candidateNotice}</p>}
      </div>
    </section>
  );
}

/** The incident page's root-cause report: whatever state the investigation is in, shown as it is. */
export function ReportPanel({ incidentId }: { incidentId: string | number }) {
  const me = useMe();
  const reports = useIncidentReports(incidentId);
  const [viewId, setViewId] = useState<number | null>(null);
  const latestId = reports.data?.report?.id ?? null;
  const picked = viewId !== null && viewId !== latestId ? viewId : null;
  const older = useReport(picked);
  const role = me.data?.role;
  const canOperate = role === 'admin' || role === 'operator';

  const failure = (message: string, retry: () => void) => (
    <NeutralBox title={strings.reportTitle}>
      <EmptyState tone="bad" title={strings.loadFailed} action={<Button onClick={retry}>{strings.retry}</Button>}>{message}</EmptyState>
    </NeutralBox>
  );

  if (reports.isPending) return <NeutralBox title={strings.reportTitle}><p role="status" className="px-4 py-3.5 text-[13px] text-muted">{strings.loading}</p></NeutralBox>;
  if (reports.isError) return failure(reports.error.message, () => void reports.refetch());
  const { report, history, auto } = reports.data;

  if (picked !== null) {
    if (older.isError) return failure(older.error.message, () => void older.refetch());
    if (!older.data) return <NeutralBox title={strings.reportTitle}><p role="status" className="px-4 py-3.5 text-[13px] text-muted">{strings.loadingOlder}</p></NeutralBox>;
    return <ReportView key={older.data.id} report={older.data} history={history} auto={auto} incidentId={incidentId} onPick={setViewId} />;
  }

  if (!report) {
    return (
      <NeutralBox title={strings.reportTitle}>
        <div className="flex flex-col items-start gap-2.5 px-4 py-4">
          <p className="m-0 text-[13px] leading-5 text-muted">{strings.neverInvestigated}</p>
          {!auto.model_configured && <ModelHint admin={role === 'admin'} />}
          {canOperate && (
            <div className="flex flex-wrap items-center gap-2">
              <RunButton report={null} auto={auto} incidentId={incidentId} canOperate label={strings.startButton} onStarted={() => setViewId(null)} />
            </div>
          )}
        </div>
      </NeutralBox>
    );
  }
  return <ReportView key={report.id} report={report} history={history} auto={auto} incidentId={incidentId} onPick={setViewId} />;
}
