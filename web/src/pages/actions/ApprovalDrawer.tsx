import { Bot, Check, CircleHelp, LoaderCircle, MessageSquare, PlugZap, ShieldAlert, Siren, TriangleAlert, UserX, Workflow, X } from 'lucide-react';
import { useEffect, useRef, useState, type ReactNode } from 'react';
import { useTranslation } from 'react-i18next';
import { Link, useNavigate } from 'react-router';
import { ApiError } from '../../lib/api';
import { formatClock, formatDateTime } from '../../lib/format';
import { useCanOperate, useMe, useTimezone } from '../../lib/session';
import { Ago, Button, ConfirmDialog, Dialog, DialogContent, DialogFooter, Drawer, EmptyState, Field, InfoTip, SkeletonRows, Spinner, StatusDot, Swap, Textarea, toast, Tooltip } from '../../ui';
import { useDevices, type Device } from '../devices/api';
import { formatSpan } from '../investigate/format';
import { clockText, useNow } from '../terminal/clock';
import { askOf, TerminalCard, TerminalChoiceFields, useRootBlock, useTerminalChoice } from '../terminal/ApprovalCard';
import { useWorkflowRun } from '../workflows/api';
import { inFlight, useApprove, useCancel, useReject, type ActionRequest } from './api';
import { canApproveActionRequest } from './changeApproval';
import { ChangeRunApprovalBlock } from './ChangeRunApprovalBlock';
import { McpArguments, McpCallBlock } from './McpCall';
import { endedEarly, isChangeGroup, isChangeRun, isMcp, isTerminal, onBehalfOf, riskOf, RiskBadge, SectionTitle, SourceTag, StatusBadge, StepsBlock, useActionName, useRequester } from './parts';

type StepState = 'done' | 'now' | 'bad' | 'warn' | 'stop' | 'todo';
/** A step says what happened on one line and when (or how long) on the next. */
interface Step { key: string; state: StepState; what: string; when: string }

/** Who withdrew a request when it was not its requester: the system, for the reason in `error_code`. */
const withdrawnBy: Record<string, string> = { requester_disabled: 'cancelledDisabled', workflow_run_cancelled: 'cancelledRun', workflow_deleted: 'cancelledDeleted' };

const stopped = (status: ActionRequest['status']) => status === 'rejected' || status === 'expired' || status === 'cancelled';

/** Request → approval → execution → result, each with who / when as far as the request has come. */
function useSteps(request: ActionRequest): Step[] {
  const { t } = useTranslation('actions', { keyPrefix: 'steps' });
  const timezone = useTimezone();
  const at = (value: string | null | undefined) => (value ? formatClock(value, timezone) : '');
  const { status } = request;
  const ran = status === 'succeeded' || status === 'failed' || status === 'unknown';
  // Approved, but the run could not start before its deadline: the approval stands, the run never happened.
  const missedDeadline = status === 'expired' && request.error_code === 'execute_deadline';
  const requester = useRequester();
  const span = request.started_at && request.finished_at ? t('took', { span: formatSpan(Date.parse(request.finished_at) - Date.parse(request.started_at)) }) : '';
  const name = request.decided_by_name || request.decided_by;
  const decider = request.self_approval ? t('selfDecided', { name }) : name;
  const terminal = isTerminal(request);
  // A call to an external service words the run steps for it; the rest is shared.
  const mcp = isMcp(request);
  // Never sent: an external call stopped by the checks made just before it (tool gone or changed, service off or
  // unreachable), or an Edge action that failed before its request was written (offline, refused for the protocol).
  const neverStarted = request.source !== 'managed' && status === 'failed' && (!request.started_at || (mcp ? notCalled : notSent).has(request.error_code));
  const tm = (key: string) => (mcp ? t(`mcp.${key}`, { defaultValue: t(key) }) : t(key));
  // A window cut short keeps its approval; it is cancelled only to close the request, and says why.
  const early = endedEarly(request);

  return [
    { key: 'request', state: 'done', what: requester(request), when: at(request.created_at) },
    {
      key: 'decide',
      state: status === 'pending' ? 'now' : status === 'rejected' ? 'bad' : stopped(status) && !missedDeadline && !early ? 'stop' : 'done',
      what: status === 'pending' ? t('waiting')
        : missedDeadline || early ? t('approvedBy', { name: decider })
        : status === 'expired' ? t('expired')
          : status === 'cancelled' ? t(withdrawnBy[request.error_code] ?? 'cancelled')
            : t(status === 'rejected' ? 'rejectedBy' : 'approvedBy', { name: decider }),
      when: status === 'pending' || (status === 'cancelled' && !early) ? '' : status === 'expired' && !missedDeadline ? at(request.expires_at) : at(request.decided_at),
    },
    {
      key: 'run',
      state: missedDeadline ? 'bad' : early ? 'done' : stopped(status) ? 'stop' : inFlight(status) ? 'now' : status === 'unknown' ? 'warn' : ran ? (neverStarted ? 'bad' : 'done') : 'todo',
      what: terminal ? (missedDeadline ? t('deadlinePassed') : inFlight(status) ? t('terminal.active') : early ? t('terminal.endedEarly') : ran ? (neverStarted ? t('terminal.notOpened') : t('terminal.ran')) : stopped(status) ? t('terminal.skipped') : t('terminal.afterApproval'))
        : missedDeadline ? t('deadlinePassed') : status === 'approved' ? tm('queued') : status === 'running' ? t('running') : status === 'unknown' ? tm('sent')
        : ran ? (neverStarted ? tm(refusedByVersion.has(request.error_code) ? 'notRun' : 'notSent') : tm('ran')) : stopped(status) ? t('skipped') : tm('afterApproval'),
      when: missedDeadline ? at(request.execute_by) : terminal && !early && status === 'approved' ? '' : at(request.started_at),
    },
    {
      key: 'result',
      state: status === 'succeeded' ? 'done' : status === 'failed' ? 'bad' : status === 'unknown' ? 'warn' : stopped(status) ? 'stop' : 'todo',
      what: early ? t(`terminal.reason.${request.error_code}`, { defaultValue: request.error_code })
        : status === 'succeeded' ? t(terminal ? 'terminal.expired' : 'succeeded')
        : status === 'unknown' ? t('unknownResult')
        : status === 'failed' ? (request.exit_code !== null && request.error_code === 'exit_nonzero' ? t('exitCode', { code: request.exit_code }) : t('failed'))
          : inFlight(status) ? t('pending') : '',
      when: request.source === 'managed' ? at(request.finished_at) : span,
    },
  ];
}

// An Edge action that failed before its request was written: started_at only says the platform took it up.
const notSent = new Set(['device_offline', 'edge_outdated', 'server_outdated', 'request_not_sent']);
// Refused for the protocol: either before sending or by the Edge itself, so it did not run, sent or not.
const refusedByVersion = new Set(['edge_outdated', 'server_outdated']);
const notCalled = new Set(['server_disabled', 'server_changed', 'tool_disabled', 'tool_gone', 'tool_changed', 'unreachable', 'no_executor']);

const stepStyles: Record<StepState, string> = {
  done: 'border-ok-line',
  now: 'border-accent bg-selected',
  bad: 'border-bad-line bg-bad-soft',
  warn: 'border-warn/40 bg-warn-soft',
  stop: 'border-line opacity-60',
  todo: 'border-line',
};

function StepIcon({ state, spinning }: { state: StepState; spinning: boolean }) {
  if (spinning) return <LoaderCircle size={13} aria-hidden className="animate-spin text-accent-fg" />;
  if (state === 'done') return <Check size={13} aria-hidden className="text-ok" />;
  if (state === 'bad') return <X size={13} aria-hidden className="text-bad" />;
  if (state === 'warn') return <CircleHelp size={13} aria-hidden className="text-warn" />;
  return <StatusDot size="xs" tone={state === 'now' ? 'accent' : 'neutral'} />;
}

function Steps({ request }: { request: ActionRequest }) {
  const { t } = useTranslation('actions', { keyPrefix: 'steps' });
  const steps = useSteps(request);
  return (
    <ol className="m-0 grid list-none grid-cols-2 gap-2 p-0 sm:grid-cols-4">
      {steps.map((step, index) => (
        <li
          key={step.key} aria-current={step.state === 'now' ? 'step' : undefined}
          className={`motion-base flex min-w-0 flex-col gap-1 rounded-lg border px-2.5 py-2 transition-[background-color,border-color,opacity] ${stepStyles[step.state]}`}
        >
          <span className="flex items-center gap-1.5 text-[13px] font-medium">
            <span className="grid size-4 place-items-center"><StepIcon state={step.state} spinning={step.key === 'run' && request.status === 'running'} /></span>
            <span className="tabular-nums text-dim">{index + 1}</span>
            {t(step.key === 'run' && isTerminal(request) ? 'run.terminalTitle' : step.key === 'run' && isMcp(request) ? 'run.mcpTitle' : `${step.key}.title`)}
          </span>
          <Swap token={`${step.what}|${step.when}`} className="flex min-h-8 flex-col pl-[22px] text-xs leading-4">
            <span className="break-words text-muted">{step.what}</span>
            {step.when && <span className="tabular-nums text-dim">{step.when}</span>}
          </Swap>
        </li>
      ))}
    </ol>
  );
}

function Fact({ label, children }: { label: string; children: ReactNode }) {
  return (
    <div className="min-w-0 rounded-lg border border-line px-3 py-2.5">
      <dt className="text-xs text-muted">{label}</dt>
      <dd className="m-0 mt-0.5 break-words text-[13px] leading-5">{children}</dd>
    </div>
  );
}

/** Why the Edge refused, from the code it answered with; a code nobody translated shows as it came. */
function useRefusal(): (code: string) => string {
  const { t } = useTranslation('actions', { keyPrefix: 'refused' });
  const { t: tp } = useTranslation('actions', { keyPrefix: 'params' });
  return code => {
    const [key, param] = code.split(':');
    if (key === 'invalid_params' && param) return t('invalid_params', { param: tp(`${param}.label`, { defaultValue: param }) });
    return t(key, { defaultValue: code || '—' });
  };
}

interface Outcome { tone: 'bad' | 'warn' | 'neutral'; title?: string; text: string; detail?: string }

/** How a run ended when it did not simply succeed: failed (and why), result unknown, or never started in time. */
function useOutcome(request: ActionRequest): Outcome | null {
  const { t } = useTranslation('actions', { keyPrefix: 'failure' });
  const refusal = useRefusal();
  if (isMcp(request)) {
    const code = request.error_code;
    const text = (key: string, fallback: string) => t(`mcp.${key}`, { defaultValue: fallback });
    if (request.status === 'unknown') return { tone: 'warn', title: t('mcp.unknownTitle'), text: text(code === 'interrupted' ? 'interrupted' : 'no_answer', t('interrupted')) };
    if (request.status === 'expired' && code === 'execute_deadline') return { tone: 'neutral', text: t('execute_deadline') };
    if (request.status !== 'failed') return null;
    return { tone: 'bad', text: text(code, t('unknown')), detail: request.error_text || undefined };
  }
  if (request.status === 'unknown') {
    return { tone: 'warn', title: t('unknownTitle'), text: t(request.error_code === 'interrupted' ? 'interrupted' : 'no_answer') };
  }
  if (request.status === 'expired' && request.error_code === 'execute_deadline') return { tone: 'neutral', text: t('execute_deadline') };
  if (request.status !== 'failed') return null;
  switch (request.error_code) {
    case 'device_offline':
    case 'edge_outdated':
    case 'server_outdated':
    case 'request_not_sent':
      return { tone: 'bad', text: t(request.error_code) };
    case 'timeout': return { tone: 'bad', text: t('timeout') };
    case 'edge_refused': return { tone: 'bad', text: t('edge_refused', { reason: refusal(request.error_text) }) };
    case 'exit_nonzero': return { tone: 'bad', text: t('exit_nonzero', { code: request.exit_code ?? '?' }) };
    case 'unit_not_authorized': return { tone: 'bad', text: t('unit_not_authorized') };
    default: return { tone: 'bad', text: request.error_text || t('unknown') };
  }
}

const outcomeStyles = {
  bad: 'border-bad-line bg-bad-soft text-bad-text',
  warn: 'border-warn/40 bg-warn-soft text-fg',
  neutral: 'border-line bg-panel-2/50 text-muted',
};

/** The run's output as a terminal shows it; it follows the end while the request is still running. */
function Output({ request }: { request: ActionRequest }) {
  const { t } = useTranslation('actions', { keyPrefix: 'output' });
  const box = useRef<HTMLPreElement>(null);
  const outcome = useOutcome(request);
  const terminal = isTerminal(request);
  const mcp = isMcp(request);
  useEffect(() => {
    const element = box.current;
    if (element && inFlight(request.status)) element.scrollTop = element.scrollHeight;
  }, [request.output, request.status]);

  // A terminal session has no output to keep here (it is recorded and replayed from the terminal page); only a failure to open is shown.
  if ((!request.started_at && !outcome) || (terminal && !outcome)) return null;
  return (
    <section className="ui-reveal">
      <SectionTitle aside={request.output_truncated && <span className="text-xs text-warn">{t('truncated')}</span>}>{t(terminal ? 'terminalTitle' : mcp ? 'mcpTitle' : 'title')}</SectionTitle>
      {outcome && (
        <div role="alert" className={`mb-2 flex gap-2 rounded-lg border px-3 py-2 text-[13px] leading-5 ${outcomeStyles[outcome.tone]}`}>
          {outcome.tone === 'warn' && <TriangleAlert size={15} aria-hidden className="mt-0.5 shrink-0 text-warn" />}
          <div className="min-w-0">
            {outcome.title && <p className="m-0 font-semibold">{outcome.title}</p>}
            <p className={`m-0 ${outcome.title ? 'text-muted' : ''}`}>{outcome.text}</p>
            {outcome.detail && <p className="m-0 mt-1 whitespace-pre-wrap break-words font-mono text-xs text-muted">{outcome.detail}</p>}
          </div>
        </div>
      )}
      {!terminal && request.output_hidden && request.started_at && <p className="m-0 rounded-lg border border-dashed border-line px-3 py-2 text-[13px] text-dim">{t('hidden')}</p>}
      {!terminal && !request.output_hidden && (request.output || request.status === 'running') && (
        <pre
          ref={box} tabIndex={0} aria-label={t('title')}
          className={`m-0 max-h-[360px] overflow-auto rounded-lg border border-line bg-code-bg px-3.5 py-3 font-mono text-xs leading-5 text-code-fg ${mcp ? 'whitespace-pre-wrap break-words' : 'whitespace-pre'}`}
        >
          {/* The Edge starts each command's output with a "$ argv" line; those read as headings. */}
          {request.output.replace(/\n$/, '').split('\n').map((line, index) => (
            <span key={index} className={!mcp && line.startsWith('$ ') ? 'text-accent-text' : undefined}>{line}{'\n'}</span>
          ))}
          {request.status === 'running' && <span aria-hidden className="inline-flex gap-1 align-middle text-dim"><span className="chat-dot" /><span className="chat-dot" /><span className="chat-dot" /></span>}
          {request.output_truncated && <span className="mt-1 block text-warn">{t('truncatedMark')}</span>}
        </pre>
      )}
    </section>
  );
}

/** The device a request is for, from the device list (its address, system and terminal scope); undefined while loading or once removed. */
function useDeviceOf(request: ActionRequest): Device | undefined {
  const devices = useDevices();
  return devices.data?.items.find(device => device.id === request.device_id);
}

/** Approving a terminal: the request as a card, then what the approver may change, then the note. */
function TerminalApproveDialog({ request, open, onClose }: { request: ActionRequest; open: boolean; onClose: () => void }) {
  const { t } = useTranslation('actions', { keyPrefix: 'approve' });
  const { t: te } = useTranslation('actions', { keyPrefix: 'errors' });
  const approve = useApprove(request.id);
  const device = useDeviceOf(request);
  const rootBlock = useRootBlock()(device);
  const state = useTerminalChoice(request, !rootBlock);
  const stale = request.status !== 'pending';
  const [note, setNote] = useState('');
  return (
    <Dialog open={open} onOpenChange={next => { if (!next && !approve.isPending) onClose(); }}>
      <DialogContent size="lg" title={t('terminalTitle')}>
        <TerminalCard request={request} device={device} choice={state} />
        <TerminalChoiceFields state={state} rootBlock={askOf(request).root ? rootBlock : ''} />
        <Field label={t('note')}>{control => <Textarea {...control} rows={2} maxLength={500} value={note} onChange={event => setNote(event.target.value)} />}</Field>
        {stale && <p role="alert" className="ui-reveal text-[13px] text-warn">{te('not_pending')}</p>}
        {approve.isError && <p role="alert" className="ui-reveal text-[13px] text-bad">{approve.error.message}</p>}
        <DialogFooter>
          <Button disabled={approve.isPending} onClick={onClose}>{t('cancel')}</Button>
          <Button
            variant="primary" disabled={approve.isPending || state.limitBad || stale}
            onClick={() => approve.mutate({ note: note.trim(), terminal: state.choice }, { onSuccess: () => { toast({ title: t('terminalDone'), tone: 'ok' }); onClose(); } })}
          >
            {approve.isPending ? <Spinner /> : state.root && <ShieldAlert size={14} aria-hidden />}
            {state.root ? t('approveRoot') : t('terminalConfirm')}
          </Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}

function ApproveDialog({ request, open, onClose }: { request: ActionRequest; open: boolean; onClose: () => void }) {
  if (isTerminal(request)) return <TerminalApproveDialog request={request} open={open} onClose={onClose} />;
  return <ActionApproveDialog request={request} open={open} onClose={onClose} />;
}

function ActionApproveDialog({ request, open, onClose }: { request: ActionRequest; open: boolean; onClose: () => void }) {
  const { t } = useTranslation('actions', { keyPrefix: 'approve' });
  const { t: tc } = useTranslation('actions', { keyPrefix: 'change' });
  const { t: te } = useTranslation('actions', { keyPrefix: 'errors' });
  const actionLabel = useActionName();
  const name = actionLabel(request.action);
  const approve = useApprove(request.id);
  const call = request.mcp;
  const group = isChangeGroup(request);
  const groupSteps = request.change?.group ?? [];
  const stale = request.status !== 'pending';
  const configChanged = approve.error instanceof ApiError && approve.error.code === 'actions.config_changed';
  const [note, setNote] = useState('');
  return (
    <Dialog open={open} onOpenChange={next => { if (!next && !approve.isPending) onClose(); }}>
      <DialogContent
        size="lg"
        title={call ? t('mcpTitle', { tool: call.tool }) : group ? tc('groupConfirm') : t('title', { name })}
        description={call ? t('mcpConsequence', { server: call.server, tool: call.tool }) : group ? tc('groupConfirmDesc', { count: groupSteps.length }) : t('consequence', { device: request.device_name })}
      >
        {group ? (
          groupSteps.length > 0 && (
            <ul className="m-0 flex max-h-48 list-none flex-col divide-y divide-panel-2 overflow-y-auto rounded-lg border border-line bg-bg/50 p-0 text-xs">
              {groupSteps.map(item => (
                <li key={`${item.step_id}-${item.seq}`} className="flex flex-wrap items-center gap-2 px-3 py-2">
                  <span className="tabular-nums text-dim">#{item.seq}</span>
                  <code className="font-mono text-fg">{item.device_name}</code>
                  <span className="font-medium text-fg">{actionLabel(item.action)}</span>
                  <code className="ml-auto font-mono text-[11px] text-dim">{item.action}</code>
                </li>
              ))}
            </ul>
          )
        ) : !call && <StepsBlock steps={request.steps} />}
        {call && <McpArguments call={call} className="max-h-[240px]" />}
        <Field label={t('note')}>{control => <Textarea {...control} rows={2} maxLength={500} value={note} onChange={event => setNote(event.target.value)} />}</Field>
        {stale && !configChanged && <p role="alert" className="ui-reveal text-[13px] text-warn">{te('not_pending')}</p>}
        {approve.isError && <p role="alert" className="ui-reveal text-[13px] text-bad">{approve.error.message}</p>}
        <DialogFooter>
          <Button disabled={approve.isPending} onClick={onClose}>{t('cancel')}</Button>
          <Button
            variant="primary" disabled={approve.isPending || stale || configChanged}
            onClick={() => approve.mutate({ note: note.trim() }, { onSuccess: () => { toast({ title: t('done', { name }), tone: 'ok' }); onClose(); } })}
          >
            {approve.isPending && <Spinner />}
            {t('confirm')}
          </Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}

function RejectDialog({ request, open, onClose }: { request: ActionRequest; open: boolean; onClose: () => void }) {
  const { t } = useTranslation('actions', { keyPrefix: 'reject' });
  const { t: te } = useTranslation('actions', { keyPrefix: 'errors' });
  const name = useActionName()(request.action);
  const reject = useReject(request.id);
  const stale = request.status !== 'pending';
  const configChanged = reject.error instanceof ApiError && reject.error.code === 'actions.config_changed';
  const [note, setNote] = useState('');
  const [missing, setMissing] = useState(false);
  function submit() {
    if (!note.trim()) { setMissing(true); return; }
    reject.mutate(note.trim(), { onSuccess: () => { toast({ title: t('done', { name }) }); onClose(); } });
  }
  return (
    <Dialog open={open} onOpenChange={next => { if (!next && !reject.isPending) onClose(); }}>
      <DialogContent title={t('title', { name })}>
        <Field label={t('reason')} error={missing && !note.trim() ? t('reasonRequired') : undefined}>
          {control => <Textarea {...control} data-autofocus autoFocus rows={3} maxLength={500} value={note} onChange={event => setNote(event.target.value)} />}
        </Field>
        {stale && !configChanged && <p role="alert" className="ui-reveal text-[13px] text-warn">{te('not_pending')}</p>}
        {reject.isError && <p role="alert" className="ui-reveal text-[13px] text-bad">{reject.error.message}</p>}
        <DialogFooter>
          <Button disabled={reject.isPending} onClick={onClose}>{t('cancel')}</Button>
          <Button variant="danger" disabled={reject.isPending || stale || configChanged} onClick={submit}>{reject.isPending && <Spinner />}{t('confirm')}</Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}

/** A disabled button that still says why on hover and focus. */
function Blocked({ reason, children }: { reason: string; children: ReactNode }) {
  return <Tooltip content={reason}><span tabIndex={0} className="inline-flex rounded-lg [&>button]:pointer-events-none">{children}</span></Tooltip>;
}

type Decision = 'approve' | 'reject' | 'cancel';

/** The decision dialogs. They live outside the footer, so they can animate out after the request has moved on and the footer is gone. */
function Decisions({ request, dialog, onClose }: { request: ActionRequest; dialog: { which: Decision; key: number; open: boolean } | null; onClose: () => void }) {
  const { t } = useTranslation('actions', { keyPrefix: 'decide' });
  const cancel = useCancel(request.id);
  if (!dialog) return null;
  return (
    <>
      <ApproveDialog key={`a${dialog.key}`} request={request} open={dialog.open && dialog.which === 'approve'} onClose={onClose} />
      <RejectDialog key={`r${dialog.key}`} request={request} open={dialog.open && dialog.which === 'reject'} onClose={onClose} />
      <ConfirmDialog
        open={dialog.open && dialog.which === 'cancel'} onOpenChange={next => { if (!next) onClose(); }} title={t('cancelTitle')} confirm={t('cancel')}
        pending={cancel.isPending}
        onConfirm={() => cancel.mutate(undefined, { onSuccess: () => { toast({ title: t('cancelled') }); onClose(); }, onError: error => toast({ title: error.message, tone: 'bad' }) })}
      >
        {t('cancelText')}
      </ConfirmDialog>
    </>
  );
}

function Footer({ request, onOpen }: { request: ActionRequest; onOpen: (which: Decision) => void }) {
  const { t } = useTranslation('actions', { keyPrefix: 'decide' });
  const { t: td } = useTranslation('actions', { keyPrefix: 'drawer' });
  const { t: tc } = useTranslation('actions', { keyPrefix: 'change' });
  const canOperate = useCanOperate();
  const me = useMe().data;
  const open = onOpen;
  const navigate = useNavigate();
  const terminal = isTerminal(request);
  const changeRun = isChangeRun(request);
  const { t: tm } = useTranslation('actions', { keyPrefix: 'mcp' });
  const managedAdminRequired = request.source === 'managed' && me?.role !== 'admin';
  const canDecide = !managedAdminRequired && canApproveActionRequest(request, me?.username);
  const blocked = !canDecide && (managedAdminRequired ? t('managedAdminRequired')
    : changeRun && me?.username === request.requested_by ? tc('selfBlocked') : canOperate ? t('needsOther') : t('readOnly'));

  // Once decided, the bar stays and says where the request went, so the drawer does not jump while it runs.
  if (request.status !== 'pending') {
    return (
      <>
        <Swap token={request.status} className="flex h-8 flex-1 items-center gap-2 text-[13px]">
          {terminal && request.status === 'approved' ? <Check size={14} aria-hidden className="text-ok" />
            : inFlight(request.status) ? <LoaderCircle size={14} aria-hidden className="animate-spin text-accent-fg" />
            : request.status === 'succeeded' ? <Check size={14} aria-hidden className="text-ok" />
              : request.status === 'unknown' ? <CircleHelp size={14} aria-hidden className="text-warn" />
                : <X size={14} aria-hidden className={request.status === 'failed' ? 'text-bad' : 'text-dim'} />}
          <span className="text-muted">{terminal ? t(endedEarly(request) ? 'afterTerminal.endedEarly' : `afterTerminal.${request.status}`, { defaultValue: t(`after.${request.status}`) }) : t(`after.${request.status}`)}</span>
          {request.status === 'approved' && !terminal && !isMcp(request) && <InfoTip>{td('queuedHint')}</InfoTip>}
        </Swap>
        {/* Approved but not started yet: it can still be withdrawn. */}
        {request.status === 'approved' && request.can_cancel && <Button variant="ghost" onClick={() => open('cancel')}>{t('cancel')}</Button>}
        {request.can_open && <Button variant="primary" onClick={() => navigate(`/terminal/w/${request.id}`)}><PlugZap size={14} aria-hidden />{t('openTerminal')}</Button>}
      </>
    );
  }

  return (
    <>
      {request.can_cancel && <Button variant="ghost" onClick={() => open('cancel')}>{t('cancel')}</Button>}
      {canDecide && isMcp(request) ? <span className="min-w-0 flex-1 text-xs leading-4 text-muted">{tm('consequence')}</span> : <span className="flex-1" />}
      {canDecide ? (
        <>
          <Button variant="danger" onClick={() => open('reject')}>{t('reject')}</Button>
          <Button variant="primary" onClick={() => open('approve')}>{t(terminal ? 'approveTerminal' : 'approve')}</Button>
        </>
      ) : blocked && (
        changeRun ? (
          <span className="text-xs text-dim">{blocked}</span>
        ) : (
          <>
            <span className="hidden text-xs text-dim sm:inline">{blocked}</span>
            <Blocked reason={blocked}><Button variant="primary" disabled>{t(terminal ? 'approveTerminal' : 'approve')}</Button></Blocked>
          </>
        )
      )}
    </>
  );
}

/**
 * Where a workflow's request came from: the run (a link to it) and the version of the definition it
 * ran (a link that opens that version read-only), and who wrote that definition.
 */
function WorkflowOrigin({ runID, author }: { runID: number; author: string }) {
  const { t } = useTranslation('actions', { keyPrefix: 'drawer' });
  const run = useWorkflowRun(runID);
  const link = 'motion-fast inline-flex items-center gap-1 text-accent-fg transition-colors hover:text-accent-text';
  const data = run.data;
  return (
    <p className="m-0 mt-2 flex flex-wrap items-center gap-x-3 gap-y-1 text-xs text-muted">
      {data ? (
        <>
          <Link to={`/workflows/${data.workflow_id}/runs/${runID}`} className={link}><Workflow size={13} aria-hidden />{t('fromWorkflowRun', { id: runID, name: data.workflow_name })}</Link>
          <Link to={`/workflows/${data.workflow_id}?version=${data.version}`} className={link}>{t('workflowVersion', { version: data.version })}</Link>
        </>
      ) : (
        <span className="inline-flex items-center gap-1"><Workflow size={13} aria-hidden />{t('fromWorkflowRunPlain', { id: runID })}</span>
      )}
      {author && <span>{t('workflowAuthor', { name: author })}</span>}
    </p>
  );
}

/** Where an AI candidate came from: the conversation it was raised in, or the automatic investigation (through its incident). */
function AiOrigin({ request }: { request: ActionRequest }) {
  const { t } = useTranslation('actions', { keyPrefix: 'drawer' });
  const link = 'motion-fast inline-flex items-center gap-1 text-accent-fg transition-colors hover:text-accent-text';
  if (request.origin_kind === 'conversation' && request.origin_id !== null) {
    return <p className="m-0 mt-2 text-xs"><Link to={`/assistant/${request.origin_id}`} className={link}><MessageSquare size={13} aria-hidden />{t('fromConversation')}</Link></p>;
  }
  if (request.origin_kind === 'investigation') {
    return (
      <p className="m-0 mt-2 text-xs text-muted">
        {request.incident_id !== null
          ? <Link to={`/incidents/${request.incident_id}`} className={link}><Siren size={13} aria-hidden />{t('fromInvestigationOf', { id: request.incident_id })}</Link>
          : t('fromInvestigation')}
      </p>
    );
  }
  return null;
}

/** Why it was asked for; an AI reason cut to fit opens to its whole text. */
function Reason({ request, className = '' }: { request: ActionRequest; className?: string }) {
  const { t } = useTranslation('actions', { keyPrefix: 'drawer' });
  const [whole, setWhole] = useState(false);
  const full = request.reason_full;
  return (
    <>
      <p className={`m-0 whitespace-pre-line break-words text-[13px] leading-[22px] ${className}`}>{whole && full ? full : request.reason}</p>
      {full && (
        <button type="button" onClick={() => setWhole(!whole)} aria-expanded={whole} className="motion-fast mt-1 text-xs text-accent-fg transition-colors hover:text-accent-text">
          {t(whole ? 'shortReason' : 'fullReason')}
        </button>
      )}
    </>
  );
}

function WindowCountdown({ deadline }: { deadline: number }) {
  const { t } = useTranslation('actions');
  const now = useNow(1000);
  return <span className={`tabular-nums ${deadline - now < 300_000 ? 'text-warn' : 'text-dim'}`}> · {t('drawer.openLeft', { time: clockText(deadline - now) })}</span>;
}

function Body({ request, detailError, onRetry }: { request: ActionRequest; detailError?: Error | null; onRetry?: () => void }) {
  const { t } = useTranslation('actions');
  const ai = request.source === 'ai';
  const behalf = onBehalfOf(request);
  const terminal = isTerminal(request);
  const call = request.mcp;
  const group = isChangeGroup(request);
  const managed = request.source === 'managed';
  const device = useDeviceOf(request);
  const terminalRestrictions = terminal ? [
    request.record === false ? { key: 'recording', label: t('drawer.recording'), value: t('drawer.notRecorded') } : null,
    request.max_transfers ? { key: 'transfer', label: t('drawer.transferLimit'), value: t('drawer.transferMax', { count: request.max_transfers }) } : null,
  ].filter((item): item is { key: string; label: string; value: string } => item !== null) : [];
  const decidedTerminal = request.status !== 'pending' && request.status !== 'rejected' && request.granted_upload !== undefined;
  const terminalRoot = decidedTerminal ? !!request.granted_root : askOf(request).root;
  return (
    <div key={request.id} className="ui-swap flex flex-col gap-5 px-5 py-4">
      {request.status === 'pending' && request.no_approver && (
        <div role="note" className="ui-reveal flex gap-2.5 rounded-lg border border-warn/40 bg-warn-soft px-3.5 py-3">
          <UserX size={16} aria-hidden className="mt-0.5 shrink-0 text-warn" />
          <div className="min-w-0">
            <p className="m-0 text-[13px] font-semibold leading-5">{t('drawer.noApproverTitle')}</p>
            <p className="m-0 mt-0.5 text-[13px] leading-5 text-muted">{t('drawer.noApproverText')}</p>
          </div>
        </div>
      )}
      {request.change && <ChangeRunApprovalBlock request={request} />}
      {terminal ? (
        terminalRestrictions.length === 1 ? (
          <div className={`motion-base overflow-hidden rounded-xl border bg-panel transition-colors ${terminalRoot ? 'border-bad-line' : 'border-line'}`}>
            <TerminalCard request={request} device={device} reason={false} className="rounded-none border-0" />
            <div className="flex flex-wrap items-center gap-x-2 gap-y-1 border-t border-line bg-panel-2/40 px-4 py-2 text-xs text-muted">
              <span className="text-dim">{terminalRestrictions[0].label}</span>
              <span className="font-medium text-fg">{terminalRestrictions[0].value}</span>
            </div>
          </div>
        ) : (
          <TerminalCard request={request} device={device} reason={false} />
        )
      ) : call ? (
        <McpCallBlock call={call} />
      ) : !group && !managed ? (
        <section>
          <SectionTitle>{t('drawer.commands')}</SectionTitle>
          <StepsBlock steps={request.steps} />
        </section>
      ) : null}

      {terminal ? (
        terminalRestrictions.length > 1 && (
          <dl className="m-0 grid grid-cols-1 gap-2.5 sm:grid-cols-2">
            {/* A window approved while recording was still a choice may not be recorded. */}
            {terminalRestrictions.map(item => <Fact key={item.key} label={item.label}>{item.value}</Fact>)}
          </dl>
        )
      ) : (
        <dl className="m-0 grid grid-cols-[repeat(auto-fit,minmax(180px,1fr))] gap-2.5">
          {!call && !group && <Fact label={t('drawer.where')}>{t('drawer.whereText', { device: request.device_name })}</Fact>}
          <Fact label={t('drawer.impact')}>{t(`catalog.${request.action}.impact`, { defaultValue: '—' })}</Fact>
          {managed
            ? <Fact label="SHA-256">{request.params.sha256}</Fact>
            : <Fact label={t('drawer.undo')}>{t(`catalog.${request.action}.undo`, { defaultValue: '—' })}</Fact>}
        </dl>
      )}

      <section>
        {ai ? (
          <div className="rounded-lg border border-mark bg-selected px-3.5 py-3">
            <h3 className="m-0 mb-1 flex items-center gap-1.5 text-[13px] font-semibold">
              <Bot size={14} aria-hidden className="text-accent-fg" />{t(call ? 'mcp.context' : 'drawer.aiReason')}
              <span className="ml-auto text-xs font-medium text-accent-text">{t('drawer.aiCandidate')}</span>
            </h3>
            {request.reason_hidden
              ? <p className="m-0 text-[13px] leading-[22px] text-dim">{t('mcp.contextHidden')}</p>
              : <Reason request={request} className="text-code-fg" />}
            <AiOrigin request={request} />
            {behalf && <p className="m-0 mt-1 text-xs text-muted">{t('drawer.onBehalf', { name: behalf })}</p>}
          </div>
        ) : (
          <>
            <SectionTitle>
              <span className="inline-flex items-center gap-0.5">
                {t('drawer.reason')}
                {request.origin_kind === 'workflow' && <span className="-my-1"><InfoTip>{t('drawer.workflowReason')}</InfoTip></span>}
              </span>
            </SectionTitle>
            {managed ? <p className="m-0 text-[13px] leading-[22px] text-muted">{t(`managed.trigger.${request.params.trigger}`)}</p> : <Reason request={request} />}
            {request.origin_kind === 'workflow' && request.origin_id !== null && <WorkflowOrigin runID={request.origin_id} author={request.origin_author ?? ''} />}
          </>
        )}
        {request.decision_note && (
          <p className="m-0 mt-2 text-[13px] leading-5 text-muted">
            <span className="text-dim">{t(request.status === 'rejected' ? 'drawer.rejectNote' : 'drawer.approveNote', { name: request.decided_by_name || request.decided_by })}</span>
            {request.decision_note}
          </p>
        )}
      </section>

      <section>
        <SectionTitle>{t('drawer.progress')}</SectionTitle>
        <Steps request={request} />
      </section>

      <Output request={request} />
      {detailError && (
        <div role="alert" className="ui-reveal flex flex-wrap items-center justify-between gap-2 rounded-lg border border-bad-line bg-bad-soft px-3 py-2 text-[13px] text-bad-text">
          <span>{t('drawer.detailFailed', { message: detailError.message })}</span>
          {onRetry && <Button size="sm" onClick={onRetry}>{t('retry')}</Button>}
        </div>
      )}
    </div>
  );
}

/** One request in full: what will run, where, why, how far it got and what it printed. */
export function ApprovalDrawer({ open, id, request, loading, error, onRetry, onClose }: {
  open: boolean; id?: number | null; request: ActionRequest | null; loading?: boolean; error?: Error | null; onRetry?: () => void; onClose: () => void;
}) {
  const { t } = useTranslation('actions');
  const name = useActionName();
  const timezone = useTimezone();
  const requester = useRequester();
  const [dialog, setDialog] = useState<{ which: Decision; key: number; open: boolean; id: number } | null>(null);
  const shown = dialog && request && dialog.id === request.id ? dialog : null;
  // The footer belongs to a request that was pending while it was open here; it stays after the decision (see Footer).
  const [footerFor, setFooterFor] = useState<number | null>(null);
  const decidable = request?.status === 'pending' || (request?.status === 'approved' && (request.can_cancel || request.can_open));
  if (request && decidable && footerFor !== request.id) setFooterFor(request.id);
  const withFooter = !!request && footerFor === request.id;
  const terminal = request ? isTerminal(request) : false;
  const deadline = request?.execute_by ? Date.parse(request.execute_by) : null;
  return (
    <Drawer
      open={open} onClose={onClose} width="w-[min(680px,100vw)]"
      title={request ? name(request.action) : id ? `#${id}` : ''}
      meta={request && (
        <div className="flex flex-col gap-1.5">
          <span className="flex flex-wrap items-center gap-1.5">
            <Swap token={request.status}><StatusBadge status={request.status} action={request.action} errorCode={request.error_code} /></Swap>
            <RiskBadge risk={riskOf(request)} />
            <SourceTag request={request} />
          </span>
          <span className="flex flex-wrap items-center gap-x-1.5 text-[13px] text-muted">
            <span>{t('drawer.requestedBy', { name: requester(request) })}</span>
            <span aria-hidden className="text-dim">·</span>
            <Ago at={request.created_at} timezone={timezone} className="whitespace-nowrap tabular-nums text-muted" />
            {request.incident_id !== null && (
              <>
                <span aria-hidden className="text-dim">·</span>
                <Link to={`/incidents/${request.incident_id}`} className="motion-fast inline-flex items-center gap-1 text-accent-fg transition-colors hover:text-accent-text">
                  <Siren size={13} aria-hidden />{t('drawer.incident', { id: request.incident_id })}
                </Link>
              </>
            )}
            {request.status === 'approved' && request.execute_by && (
              <>
                <span aria-hidden className="text-dim">·</span>
                <span className="text-xs text-dim">
                  {t(terminal ? 'drawer.windowEnds' : 'drawer.executeBy')}{' '}
                  <Tooltip content={formatDateTime(request.execute_by, timezone)}>
                    <time tabIndex={0} dateTime={request.execute_by} className="tabular-nums text-muted">{formatClock(request.execute_by, timezone, true)}</time>
                  </Tooltip>
                  {terminal && deadline !== null && <WindowCountdown deadline={deadline} />}
                </span>
              </>
            )}
            {request.status === 'pending' && request.expires_at && (
              <>
                <span aria-hidden className="text-dim">·</span>
                <span className="text-xs text-dim">
                  {t('drawer.expires')}{' '}
                  <Tooltip content={formatDateTime(request.expires_at, timezone)}>
                    <time tabIndex={0} dateTime={request.expires_at} className="tabular-nums text-muted">{formatClock(request.expires_at, timezone, true)}</time>
                  </Tooltip>
                </span>
              </>
            )}
          </span>
        </div>
      )}
      footer={request && withFooter ? <Footer request={request} onOpen={which => setDialog({ which, key: Date.now(), open: true, id: request.id })} /> : undefined}
    >
      {request ? (
        <>
          <Body request={request} detailError={error} onRetry={onRetry} />
          <Decisions request={request} dialog={shown} onClose={() => setDialog(dialog && { ...dialog, open: false })} />
        </>
      ) : loading ? (
        <SkeletonRows rows={4} label={t('propose.loading')} />
      ) : error ? (
        error instanceof ApiError && error.status === 404
          ? <EmptyState title={t('errors.not_found')} />
          : <EmptyState tone="bad" title={t('drawer.failed')} action={onRetry && <Button size="sm" onClick={onRetry}>{t('retry')}</Button>}>{error.message}</EmptyState>
      ) : null}
    </Drawer>
  );
}
