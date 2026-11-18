import { ArrowLeft, LoaderCircle, PanelRight, Pause, Play, RotateCcw, TerminalSquare } from 'lucide-react';
import { useEffect, useRef, useState, type KeyboardEvent, type PointerEvent, type ReactNode } from 'react';
import { useTranslation } from 'react-i18next';
import { Link, useNavigate, useParams } from 'react-router';
import { formatClock, formatDuration } from '../../lib/format';
import { Button, EmptyState, IconButton, ToggleChips } from '../../ui';
import { ApiError } from '../../lib/api';
import { useTimezone } from '../incidents/time';
import { useRecording, useSession, useWindow, type Recording, type RecordingEvent, type TerminalSession, type TerminalTransfer } from './api';
import { EndReasonBadge, NotRecorded, TransferLine, useEndDetail } from './parts';
import { clockText } from './clock';
import { useXterm } from './xterm';

const speeds = ['1', '2', '4'] as const;

const finalCodes = new Set(['terminal.recording_purged', 'terminal.not_recorded', 'terminal.session_active', 'terminal.recording_forbidden', 'terminal.not_found', 'terminal.recording_damaged', 'auth.forbidden']);

/** Output goes to the terminal in pieces this big, so a rewind in between stops what is still to be written. */
const writeChunk = 128 << 10;

function concat(parts: Uint8Array[]): Uint8Array {
  const out = new Uint8Array(parts.reduce((sum, part) => sum + part.length, 0));
  let at = 0;
  for (const part of parts) {
    out.set(part, at);
    at += part.length;
  }
  return out;
}

/** A progress bar that can be dragged anywhere, or moved with the arrow keys; the fill is scaled, not resized, so it stays smooth. */
function Scrubber({ value, max, label, className = '', onStart, onMove, onEnd, onStep }: {
  value: number; max: number; label: string; className?: string;
  onStart: () => void; onMove: (ms: number) => void; onEnd: () => void; onStep: (ms: number) => void;
}) {
  const track = useRef<HTMLDivElement>(null);
  const dragging = useRef(false);
  const ratio = max > 0 ? Math.min(1, value / max) : 0;
  const at = (event: PointerEvent) => {
    const box = track.current?.getBoundingClientRect();
    return box && box.width > 0 ? Math.min(1, Math.max(0, (event.clientX - box.left) / box.width)) * max : 0;
  };
  function key(event: KeyboardEvent) {
    const big = event.shiftKey ? 30_000 : 5000;
    const to = event.key === 'ArrowRight' || event.key === 'ArrowUp' ? value + big : event.key === 'ArrowLeft' || event.key === 'ArrowDown' ? value - big
      : event.key === 'Home' ? 0 : event.key === 'End' ? max : null;
    if (to === null) return;
    event.preventDefault();
    onStep(Math.min(max, Math.max(0, to)));
  }
  return (
    <div
      ref={track} role="slider" tabIndex={0} aria-label={label} aria-valuemin={0} aria-valuemax={Math.round(max / 1000)} aria-valuenow={Math.round(value / 1000)} aria-valuetext={clockText(value)}
      onKeyDown={key}
      onPointerDown={event => { dragging.current = true; event.currentTarget.setPointerCapture(event.pointerId); onStart(); onMove(at(event)); }}
      onPointerMove={event => { if (dragging.current) onMove(at(event)); }}
      onPointerUp={() => { if (dragging.current) { dragging.current = false; onEnd(); } }}
      onPointerCancel={() => { if (dragging.current) { dragging.current = false; onEnd(); } }}
      className={`group relative flex h-6 cursor-pointer touch-none items-center rounded-sm outline-offset-2 ${className}`}
    >
      <div className="relative h-1 w-full overflow-hidden rounded-full bg-panel-2 motion-fast transition-transform group-hover:scale-y-150">
        <div className="absolute inset-0 origin-left rounded-full bg-accent" style={{ transform: `scaleX(${ratio})` }} />
      </div>
      <span
        aria-hidden className="motion-fast pointer-events-none absolute top-1/2 size-3 -translate-x-1/2 -translate-y-1/2 rounded-full bg-fg opacity-0 shadow transition-opacity group-hover:opacity-100 group-focus-visible:opacity-100 group-active:opacity-100"
        style={{ left: `${ratio * 100}%` }}
      />
    </div>
  );
}

/** Plays a recording into a read-only terminal. The clock is the animation frame; the terminal is only ever told what to show at that moment. */
function Player({ recording }: { recording: Recording }) {
  const { t } = useTranslation('terminal', { keyPrefix: 'replay' });
  const { header, events } = recording;
  const total = Math.max(header.duration_ms, events.length ? events[events.length - 1].at : 0);
  const handle = useXterm();
  const [playing, setPlaying] = useState(false);
  const [speed, setSpeed] = useState<(typeof speeds)[number]>('1');
  const [time, setTime] = useState(0);
  const timeRef = useRef(0);
  const cursor = useRef(0);
  const speedRef = useRef(1);
  const generation = useRef(0);
  const chain = useRef<Promise<void>>(Promise.resolve());
  const resume = useRef(false);
  const pending = useRef<number | null>(null);
  const scrubFrame = useRef(0);

  /** Hands the terminal what happened next, in order; a rewind in between cancels what is still waiting. */
  function enqueue(list: RecordingEvent[]) {
    if (list.length === 0) return;
    const mine = generation.current;
    chain.current = chain.current.then(async () => {
      const term = handle.term.current;
      if (!term) return;
      let batch: Uint8Array[] = [];
      const flush = async () => {
        if (batch.length === 0 || mine !== generation.current) return;
        const data = concat(batch);
        batch = [];
        for (let at = 0; at < data.length && mine === generation.current; at += writeChunk) {
          await new Promise<void>(done => term.write(data.subarray(at, at + writeChunk), done));
        }
      };
      for (const event of list) {
        if (mine !== generation.current) return;
        if (event.kind === 'o') batch.push(event.data);
        else {
          // Output before a resize has to be drawn at the old size, so it is written out first.
          await flush();
          if (mine === generation.current) term.resize(event.cols, event.rows);
        }
      }
      await flush();
    });
  }

  function rewind() {
    generation.current++;
    chain.current = chain.current.then(() => {
      const term = handle.term.current;
      if (!term) return;
      term.reset();
      term.resize(header.cols, header.rows);
    });
    cursor.current = 0;
  }

  /** Shows the terminal as it was at `to`: forward by playing the events in between, backward by starting over. */
  function seek(to: number) {
    const target = Math.min(total, Math.max(0, to));
    if (target < timeRef.current) rewind();
    let next = cursor.current;
    while (next < events.length && events[next].at <= target) next++;
    enqueue(events.slice(cursor.current, next));
    cursor.current = next;
    timeRef.current = target;
    setTime(target);
  }

  // A different recording starts from its beginning, at the size it was made in.
  useEffect(() => {
    timeRef.current = 0;
    rewind();
    setTime(0);
    setPlaying(false);
    // rewind reads the recording's header and the live terminal handle only.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [recording]);

  useEffect(() => {
    if (!playing) return;
    let frame = 0;
    let last = performance.now();
    const tick = (now: number) => {
      // A background tab stops frames; on return, time moves on a little rather than jumping to the end.
      const next = Math.min(total, timeRef.current + Math.min(now - last, 250) * speedRef.current);
      last = now;
      seek(next);
      if (next >= total) { setPlaying(false); return; }
      frame = requestAnimationFrame(tick);
    };
    frame = requestAnimationFrame(tick);
    return () => cancelAnimationFrame(frame);
    // seek works through refs; the loop restarts only when playing starts or stops.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [playing]);
  useEffect(() => () => cancelAnimationFrame(scrubFrame.current), []);

  function toggle() {
    if (playing) { setPlaying(false); return; }
    if (timeRef.current >= total) seek(0);
    setPlaying(true);
  }

  // Dragging asks for many positions a second; only the latest is shown, once per frame.
  function scrub(ms: number) {
    pending.current = ms;
    setTime(ms);
    if (scrubFrame.current) return;
    scrubFrame.current = requestAnimationFrame(() => {
      scrubFrame.current = 0;
      if (pending.current !== null) seek(pending.current);
      pending.current = null;
    });
  }

  const finished = !playing && time >= total && total > 0;
  return (
    <div className="flex min-h-0 flex-1 flex-col overflow-hidden rounded-[10px] border border-line bg-panel">
      <div className="flex min-h-0 flex-1 overflow-auto bg-code-bg p-3">
        <div ref={handle.container} className="m-auto" />
      </div>
      <div className="flex flex-wrap items-center gap-x-3 gap-y-1.5 border-t border-panel-2 px-3 py-2">
        <IconButton label={playing ? t('pause') : finished ? t('again') : t('play')} onClick={toggle} className="size-8 text-fg">
          {playing ? <Pause size={16} aria-hidden /> : finished ? <RotateCcw size={16} aria-hidden /> : <Play size={16} aria-hidden />}
        </IconButton>
        <span className="w-[5.5rem] shrink-0 text-xs tabular-nums text-muted">{clockText(time)} / {clockText(total)}</span>
        <Scrubber
          value={time} max={total} label={t('position')}
          className="order-first w-full basis-full sm:order-none sm:w-auto sm:min-w-[120px] sm:flex-1 sm:basis-auto"
          onStart={() => { resume.current = playing; setPlaying(false); }}
          onMove={scrub}
          onEnd={() => { if (resume.current && timeRef.current < total) setPlaying(true); resume.current = false; }}
          onStep={ms => { seek(ms); }}
        />
        <ToggleChips
          single aria-label={t('speed')} value={[speed]} options={speeds.map(value => ({ value, label: `${value}×` }))}
          className="ml-auto sm:ml-0"
          onChange={([next]) => { speedRef.current = Number(next); setSpeed(next); }}
        />
      </div>
    </div>
  );
}

function Meta({ session }: { session: TerminalSession }) {
  const { t } = useTranslation('terminal', { keyPrefix: 'replay.meta' });
  const timezone = useTimezone();
  const detail = useEndDetail()(session);
  const length = session.ended_at ? formatDuration(Date.parse(session.ended_at) - Date.parse(session.started_at)) : '';
  const items: [string, ReactNode][] = [
    [t('requester'), session.user_display_name || session.username],
    [t('approver'), session.approved_by || '—'],
    [t('loginUser'), <span key="u" className="font-mono text-xs">{session.login_user || '—'}</span>],
    [t('startedAt'), formatClock(session.started_at, timezone, true)],
    [t('length'), length || '—'],
    [t('endedBy'), <span key="e" className="inline-flex items-center gap-1.5"><EndReasonBadge reason={session.end_reason} />{detail && <span className="text-dim">{detail}</span>}</span>],
  ];
  return (
    <dl className="m-0 flex flex-wrap gap-x-6 gap-y-1.5 text-[13px] leading-5">
      {items.map(([label, value]) => (
        <div key={label} className="flex items-center gap-1.5"><dt className="text-dim">{label}</dt><dd className="m-0">{value}</dd></div>
      ))}
    </dl>
  );
}

/** The window's terminals and file transfers in the order they happened; the terminal being watched is marked. */
function WindowSide({ windowId, current }: { windowId: number; current: number }) {
  const { t } = useTranslation('terminal', { keyPrefix: 'replay.side' });
  const { t: rootT } = useTranslation('terminal');
  const timezone = useTimezone();
  const detail = useWindow(windowId);
  if (detail.isPending) return <p role="status" className="m-0 flex items-center gap-2 text-[13px] text-muted"><LoaderCircle size={14} aria-hidden className="animate-spin" />{t('loading')}</p>;
  if (detail.isError) {
    return (
      <div role="alert" className="flex flex-col items-start gap-2">
        <p className="m-0 text-[13px] text-bad">{detail.error.message}</p>
        <Button size="sm" onClick={() => void detail.refetch()}>{rootT('retry')}</Button>
      </div>
    );
  }
  const { sessions, transfers } = detail.data;
  type Entry = { at: number; key: string; session?: TerminalSession; index?: number; transfer?: TerminalTransfer };
  const entries: Entry[] = [
    ...sessions.map((session, index): Entry => ({ at: Date.parse(session.started_at), key: `s${session.id}`, session, index: index + 1 })),
    ...transfers.map((transfer): Entry => ({ at: Date.parse(transfer.started_at), key: `t${transfer.id}`, transfer })),
  ].sort((a, b) => a.at - b.at);
  return (
    <ol className="m-0 flex list-none flex-col gap-1 p-0">
      {entries.map(({ key, at, session, index, transfer }) => (
        <li key={key} className="flex min-w-0 items-center gap-2 text-[13px] leading-5">
          {session ? (
            <div className={`flex min-h-8 min-w-0 flex-1 items-center gap-2 rounded-md px-2 ${session.id === current ? 'bg-selected' : ''}`}>
              <TerminalSquare size={14} aria-hidden className="shrink-0 text-muted" />
              <span className="shrink-0 tabular-nums text-muted">{formatClock(at, timezone)}</span>
              <span className="min-w-0 flex-1 truncate">
                {session.id === current ? <span className="font-medium">{t('current', { n: index })}</span> : session.can_replay
                  ? <Link to={`/terminal/sessions/${session.id}`} className="motion-fast text-accent-fg transition-colors hover:text-accent-text">{t('terminal', { n: index })}</Link>
                  : <span className="text-muted">{t('terminal', { n: index })}</span>}
              </span>
              {!session.recorded ? <NotRecorded /> : session.status !== 'ended' && <span className="text-xs text-ok">{t('live')}</span>}
            </div>
          ) : transfer && (
            <div className="flex min-h-8 min-w-0 flex-1 items-center px-2">
              <TransferLine transfer={transfer} time={formatClock(at, timezone)} />
            </div>
          )}
        </li>
      ))}
    </ol>
  );
}

/** One finished session, played back: the terminal as it was, with a bar to drag through it. */
export function ReplayPage() {
  const { t } = useTranslation('terminal');
  const id = Number(useParams().id);
  const navigate = useNavigate();
  const session = useSession(id);
  const recording = useRecording(id);
  const [side, setSide] = useState(() => typeof window === 'undefined' || window.innerWidth >= 1024);
  // Answers that stay the same however often it is asked: back to the list; anything else can be tried again.
  const final = recording.error instanceof ApiError && finalCodes.has(recording.error.code ?? '');
  const windowId = session.data?.window_id ?? 0;
  return (
    <div className="flex min-h-full flex-col gap-3 px-4 py-4 sm:px-7 sm:py-5 lg:h-full lg:min-h-0">
      <header className="flex flex-col gap-2">
        <div className="flex items-center gap-2">
          <IconButton label={t('replay.back')} onClick={() => navigate('/terminal')} className="-ml-1.5"><ArrowLeft size={16} aria-hidden /></IconButton>
          <h1 className="min-w-0 flex-1 truncate text-xl font-semibold leading-7">{session.data ? <span className="font-mono">{session.data.device_name}</span> : t('replay.title')}</h1>
          {windowId > 0 && (
            <IconButton label={t(side ? 'replay.side.hide' : 'replay.side.show')} onClick={() => setSide(!side)} className={side ? 'text-fg' : ''}>
              <PanelRight size={16} aria-hidden />
            </IconButton>
          )}
        </div>
        {session.data && <div className="page-enter pl-[26px]"><Meta session={session.data} /></div>}
      </header>

      <div className="flex min-h-0 flex-1 flex-col gap-3 lg:flex-row">
      <div className="flex min-h-[320px] min-w-0 flex-1 flex-col gap-3 lg:min-h-0">
      {recording.isPending && (
        <p role="status" className="flex items-center gap-2 text-[13px] text-muted"><LoaderCircle size={14} aria-hidden className="animate-spin" />{t('replay.loading')}</p>
      )}
      {recording.isError && (
        <div className="rounded-[10px] border border-line bg-panel">
          <EmptyState
            tone={final ? 'neutral' : 'bad'}
            title={recording.error.message}
            action={<Button size="sm" onClick={() => (final ? navigate('/terminal') : void recording.refetch())}>{final ? t('replay.back') : t('retry')}</Button>}
          />
        </div>
      )}
      {recording.data && <div className="page-enter flex min-h-0 flex-1 flex-col"><Player recording={recording.data} /></div>}
      </div>
      {windowId > 0 && side && (
        <aside aria-label={t('replay.side.title')} className="ui-reveal w-full shrink-0 lg:h-full lg:w-[320px]">
          <div className="max-h-[320px] overflow-y-auto rounded-[10px] border border-line bg-panel p-3 lg:h-full lg:max-h-none">
            <h2 className="m-0 mb-2 text-xs font-medium text-muted">{t('replay.side.title')}</h2>
            <WindowSide windowId={windowId} current={id} />
          </div>
        </aside>
      )}
      </div>
    </div>
  );
}
