import { ArrowLeft, History, LoaderCircle, PlugZap, TerminalSquare, TriangleAlert, Unplug } from 'lucide-react';
import { useEffect, useRef, useState, type ReactNode } from 'react';
import { useTranslation } from 'react-i18next';
import { Link, useNavigate, useParams } from 'react-router';
import { formatClock } from '../../lib/format';
import { Button, ConfirmDialog, IconButton, Tooltip } from '../../ui';
import { useApproval } from '../actions/api';
import { useTimezone } from '../incidents/time';
import { connectUrl } from './api';
import { TerminalWho, useEndDetail } from './parts';
import { clockText, useNow } from './clock';
import { useXterm } from './xterm';

type Phase = 'confirm' | 'connecting' | 'live' | 'ended';

/** What the server tells the browser when the shell is up. */
interface Ready { session_id: number; device_name: string; login_user: string; shell: string; expires_at: string; idle_timeout_seconds: number }
interface Ending { reason: string; detail: string }

/** The last two minutes of a session read as a warning. */
const warnAt = 120_000;

function Card({ children, label }: { children: ReactNode; label: string }) {
  return (
    <section aria-label={label} className="page-enter flex w-[min(440px,calc(100%-2rem))] flex-col gap-4 rounded-[10px] border border-line-strong bg-panel p-5 shadow-2xl shadow-black/60">
      {children}
    </section>
  );
}

/** Before anything is opened: what connecting costs, and the one button that does it. */
function ConfirmCard({ requestID, onConnect, pending }: { requestID: number; onConnect: () => void; pending: boolean }) {
  const { t } = useTranslation('terminal');
  const request = useApproval(requestID);
  const timezone = useTimezone();
  const now = useNow(1000);
  const data = request.data;
  const valid = data?.action === 'terminal.open';
  const deadline = data?.execute_by ? Date.parse(data.execute_by) : null;

  let body: ReactNode;
  if (request.isPending) {
    body = <p role="status" className="flex items-center gap-2 text-[13px] text-muted"><LoaderCircle size={14} aria-hidden className="animate-spin" />{t('open.loading')}</p>;
  } else if (request.isError) {
    body = (
      <>
        <p role="alert" className="text-[13px] text-bad">{request.error.message}</p>
        <div className="flex gap-2"><Button onClick={() => void request.refetch()}>{t('retry')}</Button><Link to="/approvals" className="inline-flex h-[34px] items-center text-[13px] text-accent-fg hover:text-accent-text">{t('open.toApprovals')}</Link></div>
      </>
    );
  } else if (!data || !valid || !data.can_open) {
    body = (
      <>
        <p role="alert" className="text-[13px] leading-5 text-muted">{valid && data ? t(`open.unavailable.${data.status}`, { defaultValue: t('open.unavailable.other') }) : t('open.notTerminal')}</p>
        <div><Link to="/approvals" className="inline-flex h-[34px] items-center rounded-lg border border-line-strong px-3 text-[13px] font-medium hover:bg-panel-2">{t('open.toApprovals')}</Link></div>
      </>
    );
  } else {
    body = (
      <>
        <p className="flex gap-2 rounded-lg border border-warn/40 bg-warn-soft px-3 py-2 text-[13px] leading-5">
          <TriangleAlert size={15} aria-hidden className="mt-0.5 shrink-0 text-warn" />
          <span>{t('open.consequence')}</span>
        </p>
        <TerminalWho user={data.params.user} shell={data.params.shell} privileged={data.params.privileged === 'true'} />
        <dl className="m-0 grid grid-cols-[max-content_minmax(0,1fr)] gap-x-4 gap-y-1 text-[13px] leading-5">
          <dt className="text-muted">{t('open.device')}</dt><dd className="m-0 break-all font-mono text-xs leading-5">{data.device_name}</dd>
          <dt className="text-muted">{t('open.duration')}</dt><dd className="m-0">{t('open.minutes', { count: Number(data.params.minutes) || 0 })}</dd>
          {deadline !== null && (
            <>
              <dt className="text-muted">{t('open.deadline')}</dt>
              <dd className="m-0 tabular-nums">{formatClock(data.execute_by as string, timezone)} <span className={deadline - now < warnAt ? 'text-warn' : 'text-dim'}>· {t('open.left', { time: clockText(deadline - now) })}</span></dd>
            </>
          )}
        </dl>
        <Button variant="primary" size="lg" disabled={pending} onClick={onConnect}>
          {pending ? <LoaderCircle size={15} aria-hidden className="animate-spin" /> : <PlugZap size={15} aria-hidden />}
          {t('open.connect')}
        </Button>
      </>
    );
  }
  return (
    <Card label={t('open.title')}>
      <div className="flex items-center gap-2.5">
        <span className="grid size-9 shrink-0 place-items-center rounded-lg bg-accent-soft text-accent-fg"><TerminalSquare size={18} aria-hidden /></span>
        <h1 className="text-[15px] font-semibold leading-6">{t('open.title')}</h1>
      </div>
      {body}
    </Card>
  );
}

/** After the session is over, however it ended; the shell is gone and this request cannot be opened again. */
function EndedCard({ ending, sessionID }: { ending: Ending; sessionID: number | null }) {
  const { t } = useTranslation('terminal');
  const navigate = useNavigate();
  const detail = useEndDetail()({ end_reason: ending.reason, end_detail: ending.detail });
  return (
    <Card label={t('ended.label')}>
      <div className="flex items-start gap-2.5">
        <span className="grid size-9 shrink-0 place-items-center rounded-lg bg-panel-2 text-muted"><Unplug size={18} aria-hidden /></span>
        <div className="min-w-0">
          <h1 className="text-[15px] font-semibold leading-6">{t(`endText.${ending.reason}`, { defaultValue: ending.reason })}</h1>
          {detail && <p className="mt-0.5 break-words text-[13px] leading-5 text-muted">{detail}</p>}
        </div>
      </div>
      <div className="flex justify-end gap-2">
        <Button variant={sessionID ? 'secondary' : 'primary'} onClick={() => navigate('/terminal')}>{t('ended.back')}</Button>
        {sessionID !== null && <Button variant="primary" onClick={() => navigate(`/terminal/sessions/${sessionID}`)}><History size={14} aria-hidden />{t('ended.replay')}</Button>}
      </div>
    </Card>
  );
}

/**
 * The live terminal of an approved request. Nothing connects until the person presses Connect: opening
 * uses up the approval and a closed session cannot be rejoined, so it must be a decision, not a side effect of the page loading.
 */
export function OpenPage() {
  const { t } = useTranslation('terminal');
  const requestID = Number(useParams().requestId);
  const navigate = useNavigate();
  const handle = useXterm({ fit: true, interactive: true });
  const [phase, setPhase] = useState<Phase>('confirm');
  const [ready, setReady] = useState<Ready | null>(null);
  const [ending, setEnding] = useState<Ending | null>(null);
  const [leaving, setLeaving] = useState(false);
  const socket = useRef<WebSocket | null>(null);
  const phaseRef = useRef<Phase>('confirm');
  const closing = useRef(false);
  // Only keys count as activity to the server, so only keys reset the idle clock; output does not.
  const lastKey = useRef(Date.now());
  const now = useNow(1000);

  function go(next: Phase) {
    phaseRef.current = next;
    setPhase(next);
  }

  function finish(reason: string, detail = '') {
    if (phaseRef.current === 'ended') return;
    setEnding({ reason, detail });
    go('ended');
    handle.term.current?.blur();
  }

  function connect() {
    const term = handle.term.current;
    const fit = handle.fit.current;
    if (!term || !fit || socket.current) return;
    fit.fit();
    go('connecting');
    const ws = new WebSocket(connectUrl(requestID, term.cols, term.rows));
    ws.binaryType = 'arraybuffer';
    socket.current = ws;
    ws.onmessage = event => {
      if (typeof event.data !== 'string') {
        handle.term.current?.write(new Uint8Array(event.data as ArrayBuffer));
        return;
      }
      try {
        const message = JSON.parse(event.data) as { type: string } & Partial<Ready> & Partial<Ending>;
        if (message.type === 'ready') {
          setReady(message as Ready);
          lastKey.current = Date.now();
          go('live');
          handle.term.current?.focus();
        } else if (message.type === 'end') {
          finish(message.reason ?? 'edge_closed', message.detail ?? '');
        }
      } catch {
        // A frame that is not JSON is not one of ours.
      }
    };
    ws.onclose = () => finish(closing.current ? 'client_closed' : 'connection_lost');
    ws.onerror = () => undefined;
  }

  // Keys and size changes go to the shell as the page learns of them.
  useEffect(() => {
    const term = handle.term.current;
    if (!term) return;
    const encoder = new TextEncoder();
    const send = (data: Uint8Array<ArrayBuffer> | string) => {
      const ws = socket.current;
      if (ws && ws.readyState === WebSocket.OPEN && phaseRef.current === 'live') ws.send(data);
    };
    let timer = 0;
    const subscriptions = [
      term.onData(data => { lastKey.current = Date.now(); send(encoder.encode(data)); }),
      term.onBinary(data => send(Uint8Array.from(data, char => char.charCodeAt(0)))),
      term.onResize(() => {
        window.clearTimeout(timer);
        timer = window.setTimeout(() => send(JSON.stringify({ type: 'resize', cols: term.cols, rows: term.rows })), 150);
      }),
    ];
    return () => {
      window.clearTimeout(timer);
      subscriptions.forEach(subscription => subscription.dispose());
    };
  }, [handle.term]);

  // Leaving the page ends the session; a browser's own prompt is the only brake there is on closing the tab.
  useEffect(() => {
    if (phase !== 'live' && phase !== 'connecting') return;
    const warn = (event: BeforeUnloadEvent) => { event.preventDefault(); event.returnValue = ''; };
    window.addEventListener('beforeunload', warn);
    return () => window.removeEventListener('beforeunload', warn);
  }, [phase]);
  useEffect(() => () => {
    closing.current = true;
    socket.current?.close(1000);
  }, []);

  const live = phase === 'live';
  const remaining = ready ? Date.parse(ready.expires_at) - now : 0;
  const idleLeft = ready ? Math.max(0, ready.idle_timeout_seconds * 1000 - (now - lastKey.current)) : 0;
  const request = useApproval(requestID).data;
  const device = ready?.device_name ?? request?.device_name ?? '';

  return (
    <div className="flex h-full min-h-0 flex-col">
      <div className="flex h-11 shrink-0 items-center gap-3 border-b border-panel-2 bg-panel px-3">
        <IconButton label={t('bar.back')} onClick={() => navigate('/terminal')} disabled={live}><ArrowLeft size={16} aria-hidden /></IconButton>
        <span className="flex min-w-0 items-center gap-2 text-[13px]">
          <span className={`size-2 shrink-0 rounded-full motion-base transition-colors ${live ? 'bg-ok' : phase === 'connecting' ? 'bg-warn' : 'bg-line-strong'}`} aria-hidden />
          <span className="truncate font-mono text-xs font-medium">{device || t('bar.pending')}</span>
          {ready && <span className="hidden shrink-0 text-xs text-muted sm:inline">{t('bar.loginAs', { user: ready.login_user })}</span>}
        </span>
        <span className="flex-1" />
        {live && (
          <span role="timer" aria-label={t('bar.remaining')} className={`motion-base text-xs tabular-nums transition-colors ${remaining <= warnAt ? 'font-semibold text-warn' : 'text-muted'}`}>
            {t('bar.left', { time: clockText(remaining) })}
          </span>
        )}
        {live && ready && (
          <Tooltip content={t('bar.idleHint')}>
            <span tabIndex={0} className={`motion-base text-xs tabular-nums transition-colors ${idleLeft <= warnAt ? 'font-semibold text-warn' : 'text-dim'}`}>{t('bar.idle', { time: clockText(idleLeft) })}</span>
          </Tooltip>
        )}
        {(live || phase === 'connecting') && (
          <Button size="sm" variant="danger" disabled={!live} onClick={() => setLeaving(true)}><Unplug size={13} aria-hidden />{t('bar.disconnect')}</Button>
        )}
      </div>

      <div className="relative min-h-0 flex-1 bg-code-bg">
        <div className={`motion-slow absolute inset-0 p-3 transition-opacity ${phase === 'ended' ? 'opacity-40' : ''}`} onClick={() => handle.term.current?.focus()}>
          <div ref={handle.container} className="size-full" />
        </div>
        <div
          inert={phase === 'live' || phase === 'connecting' ? true : undefined} aria-hidden={phase === 'live' || phase === 'connecting'}
          className={`motion-base absolute inset-0 grid place-items-center bg-code-bg/60 transition-opacity ${phase === 'live' || phase === 'connecting' ? 'pointer-events-none opacity-0' : ''}`}
        >
          {phase === 'ended' && ending
            ? <EndedCard ending={ending} sessionID={ready?.session_id ?? null} />
            : <ConfirmCard requestID={requestID} onConnect={connect} pending={phase === 'connecting'} />}
        </div>
      </div>

      <ConfirmDialog
        open={leaving} onOpenChange={setLeaving} title={t('bar.confirmTitle')} confirm={t('bar.disconnect')}
        onConfirm={() => { setLeaving(false); closing.current = true; socket.current?.close(1000); }}
      >
        {t('bar.confirmText')}
      </ConfirmDialog>
    </div>
  );
}
