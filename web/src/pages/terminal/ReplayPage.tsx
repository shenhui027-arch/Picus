import { AlertTriangle, ArrowLeft, FastForward, PanelRight, Pause, Play, RadioTower, RotateCcw, Search, TerminalSquare } from 'lucide-react';
import {
  useEffect,
  useMemo,
  useReducer,
  useRef,
  useState,
  type KeyboardEvent,
  type MutableRefObject,
  type PointerEvent,
  type ReactNode,
} from 'react';
import { useTranslation } from 'react-i18next';
import { Link, useNavigate, useParams, useSearchParams } from 'react-router';
import { ApiError } from '../../lib/api';
import { formatClock, formatDuration } from '../../lib/format';
import {
  Badge,
  BlockError,
  Button,
  EmptyState,
  IconButton,
  SkeletonRows,
  Tabs,
  TabsContent,
  TabsList,
  TabsTrigger,
  ToggleChips,
  Tooltip,
} from '../../ui';
import { useTimezone } from '../../lib/session';
import { cx } from '../../ui/cx';
import {
  isBroadcasting,
  useChangeDetail,
  useRecording,
  useSession,
  useSessionChangeId,
  useWindow,
  type Recording,
  type RecordingEvent,
  type TerminalSession,
  type TerminalTransfer,
} from './api';
import { clockText } from './clock';
import { EndReasonBadge, NotRecorded, TransferLine, useEndDetail } from './parts';
import {
  activeCommandIdAt,
  buildSessionTimeline,
  buildTimeline,
  computeOverflowScale,
  computeReplayFontSize,
  firstOutputAt,
  type SessionCommandItem,
} from './replayModel';
import { FindBar } from './workspace/FindBar';
import { useTerminalSettings } from './workspace/settings';
import { schemeById } from './workspace/themes';
import { replayFontFamily, useXterm } from './xterm';

const speeds = ['1', '2', '4', '8'] as const;

const finalCodes = new Set([
  'terminal.recording_purged',
  'terminal.not_recorded',
  'terminal.session_active',
  'terminal.recording_forbidden',
  'terminal.not_found',
  'terminal.recording_damaged',
  'auth.forbidden',
]);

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

function measureCharWidthRatio(fontFamily: string): number {
  if (typeof document === 'undefined') return 0.602;
  const canvas = document.createElement('canvas');
  const ctx = canvas.getContext('2d');
  if (!ctx) return 0.602;
  ctx.font = `100px ${fontFamily}`;
  const width = ctx.measureText('MMMMMMMMMM').width / 1000;
  return Number.isFinite(width) && width > 0 ? Math.min(0.85, Math.max(0.45, width)) : 0.602;
}

interface IdleBand {
  startRatio: number;
  endRatio: number;
}

interface ScrubberMarker {
  id: number;
  ratio: number;
  failed: boolean;
  gap: boolean;
  label: string;
}

/** A progress bar that can be dragged anywhere, or moved with the arrow keys; the fill is scaled, not resized, so it stays smooth. */
function Scrubber({
  value,
  max,
  label,
  idleBands = [],
  markers = [],
  className = '',
  onStart,
  onMove,
  onEnd,
  onStep,
}: {
  value: number;
  max: number;
  label: string;
  idleBands?: IdleBand[];
  markers?: ScrubberMarker[];
  className?: string;
  onStart: () => void;
  onMove: (ms: number) => void;
  onEnd: () => void;
  onStep: (ms: number) => void;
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
    const to =
      event.key === 'ArrowRight' || event.key === 'ArrowUp'
        ? value + big
        : event.key === 'ArrowLeft' || event.key === 'ArrowDown'
          ? value - big
          : event.key === 'Home'
            ? 0
            : event.key === 'End'
              ? max
              : null;
    if (to === null) return;
    event.preventDefault();
    onStep(Math.min(max, Math.max(0, to)));
  }
  return (
    <div
      ref={track}
      role="slider"
      tabIndex={0}
      aria-label={label}
      aria-valuemin={0}
      aria-valuemax={Math.round(max / 1000)}
      aria-valuenow={Math.round(value / 1000)}
      aria-valuetext={clockText(value)}
      onKeyDown={key}
      onPointerDown={event => {
        dragging.current = true;
        event.currentTarget.setPointerCapture(event.pointerId);
        onStart();
        onMove(at(event));
      }}
      onPointerMove={event => {
        if (dragging.current) onMove(at(event));
      }}
      onPointerUp={() => {
        if (dragging.current) {
          dragging.current = false;
          onEnd();
        }
      }}
      onPointerCancel={() => {
        if (dragging.current) dragging.current = false;
      }}
      className={`group relative flex h-6 cursor-pointer touch-none items-center rounded-sm outline-offset-2 ${className}`}
    >
      <div className="relative h-1.5 w-full overflow-hidden rounded-full bg-panel-2 motion-fast transition-transform group-hover:scale-y-125">
        {idleBands.map((band, index) => (
          <span
            key={index}
            aria-hidden
            className="absolute inset-y-0 bg-dim/35"
            style={{ left: `${band.startRatio * 100}%`, width: `${Math.max(0.4, (band.endRatio - band.startRatio) * 100)}%` }}
          />
        ))}
        <div className="absolute inset-0 origin-left rounded-full bg-accent" style={{ transform: `scaleX(${ratio})` }} />
      </div>
      {markers.map(marker => (
        <span
          key={marker.id}
          aria-hidden
          className={cx(
            'pointer-events-none absolute top-0.5 size-1.5 -translate-x-1/2 rounded-full',
            marker.gap ? 'bg-warn' : marker.failed ? 'bg-bad' : 'bg-ok',
          )}
          style={{ left: `${marker.ratio * 100}%` }}
        />
      ))}
      <span
        aria-hidden
        className="motion-fast pointer-events-none absolute top-1/2 size-3 -translate-x-1/2 -translate-y-1/2 rounded-full bg-fg opacity-0 shadow transition-opacity group-hover:opacity-100 group-focus-visible:opacity-100 group-active:opacity-100"
        style={{ left: `${ratio * 100}%` }}
      />
    </div>
  );
}

/** Plays a recording into a read-only terminal with responsive scaling, search, idle compression and command markers. */
function Player({
  recording,
  commandItems,
  initialOffsetMs = null,
  seekRef,
  onActiveCommandChange,
}: {
  recording: Recording;
  commandItems: SessionCommandItem[];
  initialOffsetMs?: number | null;
  seekRef: MutableRefObject<((realMs: number) => void) | null>;
  onActiveCommandChange: (id: number | null) => void;
}) {
  const { t } = useTranslation('terminal', { keyPrefix: 'replay' });
  const { settings } = useTerminalSettings();
  const scheme = schemeById(settings.scheme);
  const { header, events, broadcasts } = recording;
  const total = Math.max(header.duration_ms, events.length ? events[events.length - 1].at : 0);

  const stageRef = useRef<HTMLDivElement>(null);
  const [stageSize, setStageSize] = useState({ width: 0, height: 0 });
  const [termSize, setTermSize] = useState({ width: 0, height: 0 });
  const [dims, setDims] = useState({ cols: header.cols, rows: header.rows });

  const charRatio = useMemo(() => measureCharWidthRatio(replayFontFamily(settings)), [settings.font]);
  const fitFontSize = computeReplayFontSize(
    stageSize.width - 24,
    stageSize.height - 24,
    dims.cols,
    dims.rows,
    settings.fontSize,
    charRatio,
    1.2,
  );
  const handle = useXterm({ settings, fontSize: fitFontSize });
  const cssScale = computeOverflowScale(stageSize.width - 24, stageSize.height - 24, termSize.width, termSize.height);

  const [playing, setPlaying] = useState(false);
  const [speed, setSpeed] = useState<(typeof speeds)[number]>('1');
  const [skipIdle, setSkipIdle] = useState(true);
  const [virtualTime, setVirtualTime] = useState(0);
  const [finding, setFinding] = useState(false);
  const [findAsked, askFind] = useReducer((count: number) => count + 1, 0);

  const timeline = useMemo(() => buildTimeline(events, total, skipIdle), [events, total, skipIdle]);
  const timelineRef = useRef(timeline);
  timelineRef.current = timeline;

  const commandItemsRef = useRef(commandItems);
  commandItemsRef.current = commandItems;
  const lastActiveCmdRef = useRef<number | null>(null);

  const realTimeRef = useRef(0);
  const cursor = useRef(0);
  const speedRef = useRef(1);
  const generation = useRef(0);
  const chain = useRef<Promise<void>>(Promise.resolve());
  const resume = useRef(false);
  const pending = useRef<number | null>(null);
  const scrubFrame = useRef(0);

  useEffect(() => {
    const stage = stageRef.current;
    const termBox = handle.container.current;
    if (!stage || !termBox) return;
    const measureStage = () => setStageSize({ width: stage.clientWidth, height: stage.clientHeight });
    const measureTerm = () => setTermSize({ width: termBox.offsetWidth, height: termBox.offsetHeight });
    measureStage();
    measureTerm();
    const observer = new ResizeObserver(entries => {
      for (const entry of entries) {
        if (entry.target === stage) measureStage();
        else if (entry.target === termBox) measureTerm();
      }
    });
    observer.observe(stage);
    observer.observe(termBox);
    return () => observer.disconnect();
  }, [handle.container]);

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
          if (mine === generation.current) {
            term.resize(event.cols, event.rows);
            setDims(prev => (prev.cols === event.cols && prev.rows === event.rows ? prev : { cols: event.cols, rows: event.rows }));
          }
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
      setDims(prev => (prev.cols === header.cols && prev.rows === header.rows ? prev : { cols: header.cols, rows: header.rows }));
    });
    cursor.current = 0;
  }

  /** Shows the terminal as it was at real recording timestamp `to`: forward by playing events in between, backward by starting over. */
  function seekReal(to: number) {
    const target = Math.min(total, Math.max(0, to));
    if (target < realTimeRef.current) rewind();
    let next = cursor.current;
    while (next < events.length && events[next].at <= target) next++;
    enqueue(events.slice(cursor.current, next));
    cursor.current = next;
    realTimeRef.current = target;
    setVirtualTime(timelineRef.current.realToVirtual(target));
    const activeCmd = activeCommandIdAt(commandItemsRef.current, target);
    if (activeCmd !== lastActiveCmdRef.current) {
      lastActiveCmdRef.current = activeCmd;
      onActiveCommandChange(activeCmd);
    }
  }

  const seekRealRef = useRef(seekReal);
  seekRealRef.current = seekReal;
  useEffect(() => {
    seekRef.current = ms => seekRealRef.current(ms);
    return () => {
      seekRef.current = null;
    };
  }, [seekRef]);

  // A new recording lands directly on the requested offset or the first visible output frame instead of staying black.
  useEffect(() => {
    const initial =
      initialOffsetMs !== null && initialOffsetMs !== undefined
        ? Math.min(total, Math.max(0, initialOffsetMs))
        : firstOutputAt(recording, total);
    realTimeRef.current = 0;
    lastActiveCmdRef.current = null;
    onActiveCommandChange(null);
    rewind();
    seekReal(initial);
    setPlaying(false);
    // rewind & seekReal read the recording and live terminal handle only.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [recording, initialOffsetMs]);

  // Keep scrubber position aligned when toggling idle compression.
  useEffect(() => {
    setVirtualTime(timeline.realToVirtual(realTimeRef.current));
  }, [timeline]);

  useEffect(() => {
    if (!playing) return;
    let frame = 0;
    let last = performance.now();
    const tick = (now: number) => {
      const tl = timelineRef.current;
      const currentVirtual = tl.realToVirtual(realTimeRef.current);
      // A background tab stops frames; on return, time moves on a little rather than jumping to the end.
      const nextVirtual = Math.min(tl.virtualTotal, currentVirtual + Math.min(now - last, 250) * speedRef.current);
      const nextReal = nextVirtual >= tl.virtualTotal ? total : tl.virtualToReal(nextVirtual);
      last = now;
      seekReal(nextReal);
      if (nextReal >= total) {
        setPlaying(false);
        return;
      }
      frame = requestAnimationFrame(tick);
    };
    frame = requestAnimationFrame(tick);
    return () => cancelAnimationFrame(frame);
    // seekReal works through refs; the loop restarts only when playing starts or stops.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [playing]);

  useEffect(() => () => cancelAnimationFrame(scrubFrame.current), []);

  function toggle() {
    if (playing) {
      setPlaying(false);
      return;
    }
    if (realTimeRef.current >= total) seekReal(0);
    setPlaying(true);
  }

  const toggleRef = useRef(toggle);
  toggleRef.current = toggle;

  useEffect(() => {
    const onKeyDown = (event: globalThis.KeyboardEvent) => {
      const target = event.target as HTMLElement | null;
      if (target?.closest('input, textarea, select, [contenteditable="true"]')) return;
      if ((event.ctrlKey || event.metaKey) && event.key.toLowerCase() === 'f') {
        event.preventDefault();
        setFinding(true);
        askFind();
        return;
      }
      if (!event.ctrlKey && !event.metaKey && !event.altKey && event.key === '/') {
        event.preventDefault();
        setFinding(true);
        askFind();
        return;
      }
      if (!event.ctrlKey && !event.metaKey && !event.altKey && event.code === 'Space' && !target?.closest('button, a')) {
        event.preventDefault();
        toggleRef.current();
      }
    };
    window.addEventListener('keydown', onKeyDown);
    return () => window.removeEventListener('keydown', onKeyDown);
  }, []);

  // Dragging asks for many positions a second; only the latest is shown, once per frame.
  function scrubVirtual(virtualMs: number) {
    pending.current = virtualMs;
    setVirtualTime(virtualMs);
    if (scrubFrame.current) return;
    scrubFrame.current = requestAnimationFrame(() => {
      scrubFrame.current = 0;
      if (pending.current !== null) seekReal(timelineRef.current.virtualToReal(pending.current));
      pending.current = null;
    });
  }

  const idleBands = useMemo<IdleBand[]>(() => {
    if (!skipIdle || timeline.virtualTotal <= 0) return [];
    return timeline.segments
      .filter(seg => seg.compressed)
      .map(seg => ({
        startRatio: seg.virtualStart / timeline.virtualTotal,
        endRatio: seg.virtualEnd / timeline.virtualTotal,
      }));
  }, [skipIdle, timeline]);

  const markers = useMemo<ScrubberMarker[]>(() => {
    if (timeline.virtualTotal <= 0 || commandItems.length === 0) return [];
    return commandItems.map(item => ({
      id: item.id,
      ratio: Math.min(1, Math.max(0, timeline.realToVirtual(item.atMs) / timeline.virtualTotal)),
      failed: item.kind === 'command' && item.exitCode !== null && item.exitCode !== 0,
      gap: item.kind === 'gap',
      label: item.kind === 'command' ? item.command : item.gap,
    }));
  }, [commandItems, timeline]);

  const compressed = skipIdle && timeline.savedMs >= 1000;
  const finished = !playing && realTimeRef.current >= total && total > 0;

  return (
    <div className="flex min-h-0 flex-1 flex-col overflow-hidden rounded-[10px] border border-line bg-panel">
      <div
        ref={stageRef}
        className="relative flex min-h-0 flex-1 items-center justify-center overflow-hidden p-3"
        style={{ background: scheme.theme.background }}
      >
        <div
          style={
            cssScale < 1 && termSize.width > 0 && termSize.height > 0
              ? { width: Math.floor(termSize.width * cssScale), height: Math.floor(termSize.height * cssScale), overflow: 'hidden' }
              : undefined
          }
        >
          <div
            ref={handle.container}
            style={cssScale < 1 ? { transform: `scale(${cssScale})`, transformOrigin: 'top left' } : undefined}
          />
        </div>
        {isBroadcasting(broadcasts, timeline.virtualToReal(virtualTime)) && (
          <Tooltip content={t('broadcastHint')}>
            <span role="status" tabIndex={0} className="ui-reveal absolute left-3 top-3 z-10 flex items-center gap-1 rounded-md border border-warn/50 bg-warn-soft px-2 py-0.5 text-xs font-medium text-warn shadow-float">
              <RadioTower size={12} aria-hidden />{t('broadcast')}
            </span>
          </Tooltip>
        )}
        {finding && (
          <FindBar
            ns="terminal"
            pane={handle.searchTarget}
            focusKey={findAsked}
            className="right-3 top-3"
            onClose={() => setFinding(false)}
          />
        )}
      </div>
      <div className="flex flex-wrap items-center gap-x-2.5 gap-y-1.5 border-t border-panel-2 px-3 py-2">
        <IconButton size="md" label={playing ? t('pause') : finished ? t('again') : t('play')} onClick={toggle} className="text-fg">
          {playing ? <Pause size={16} aria-hidden /> : finished ? <RotateCcw size={16} aria-hidden /> : <Play size={16} aria-hidden />}
        </IconButton>
        <span className="flex shrink-0 items-baseline gap-1.5 text-xs tabular-nums text-muted">
          <span>
            {clockText(virtualTime)} / {clockText(timeline.virtualTotal)}
          </span>
          {compressed && <span className="hidden text-[11px] text-dim sm:inline">({t('realDuration', { time: clockText(total) })})</span>}
        </span>
        <Scrubber
          value={virtualTime}
          max={timeline.virtualTotal}
          label={t('position')}
          idleBands={idleBands}
          markers={markers}
          className="order-first w-full basis-full sm:order-none sm:w-auto sm:min-w-[120px] sm:flex-1 sm:basis-auto"
          onStart={() => {
            resume.current = playing;
            setPlaying(false);
          }}
          onMove={scrubVirtual}
          onEnd={() => {
            if (resume.current && realTimeRef.current < total) setPlaying(true);
            resume.current = false;
          }}
          onStep={v => seekReal(timelineRef.current.virtualToReal(v))}
        />
        <Tooltip content={t('skipIdleHint')}>
          <span className="inline-flex shrink-0">
            <ToggleChips
              aria-label={t('skipIdle')}
              value={skipIdle ? ['skip'] : []}
              options={[{ value: 'skip', label: <span className="inline-flex items-center gap-1"><FastForward size={12} aria-hidden />{t('skipIdle')}</span> }]}
              onChange={next => setSkipIdle(next.includes('skip'))}
            />
          </span>
        </Tooltip>
        <ToggleChips
          single
          aria-label={t('speed')}
          value={[speed]}
          options={speeds.map(value => ({ value, label: `${value}×` }))}
          className="ml-auto sm:ml-0"
          onChange={([next]) => {
            speedRef.current = Number(next);
            setSpeed(next);
          }}
        />
        <IconButton
          size="md"
          label={t('search')}
          onClick={() => {
            if (finding) setFinding(false);
            else {
              setFinding(true);
              askFind();
            }
          }}
          className={finding ? 'bg-accent-soft text-accent-text' : ''}
        >
          <Search size={15} aria-hidden />
        </IconButton>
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
    [
      t('loginUser'),
      <span key="u" className="font-mono text-xs">
        {session.login_user || '—'}
      </span>,
    ],
    [t('startedAt'), formatClock(session.started_at, timezone, true)],
    [t('length'), length || '—'],
    [
      t('endedBy'),
      <span key="e" className="inline-flex items-center gap-1.5">
        <EndReasonBadge reason={session.end_reason} />
        {detail && <span className="text-dim">{detail}</span>}
      </span>,
    ],
  ];
  return (
    <dl className="m-0 flex flex-wrap gap-x-6 gap-y-1.5 text-[13px] leading-5">
      {items.map(([label, value]) => (
        <div key={label} className="flex items-center gap-1.5">
          <dt className="text-dim">{label}</dt>
          <dd className="m-0">{value}</dd>
        </div>
      ))}
    </dl>
  );
}

/** Commands captured in this session for a linked change record; clicking jumps playback to that moment. */
function CommandTimeline({
  items,
  activeId,
  isPending,
  error,
  onRetry,
  onSeek,
}: {
  items: SessionCommandItem[];
  activeId: number | null;
  isPending: boolean;
  error: Error | null;
  onRetry: () => void;
  onSeek: (realMs: number) => void;
}) {
  const { t } = useTranslation('terminal', { keyPrefix: 'replay.timeline' });
  const { t: rootT } = useTranslation('terminal');

  if (isPending) {
    return <SkeletonRows rows={3} label={t('loading')} />;
  }
  if (error) {
    return <BlockError message={error.message || t('failed')} onRetry={onRetry} retryLabel={rootT('retry')} className="px-0 py-2" />;
  }
  if (items.length === 0) {
    return <EmptyState compact title={t('empty')} />;
  }

  return (
    <ol className="m-0 flex list-none flex-col gap-1 p-0">
      {items.map(item => {
        const active = item.id === activeId;
        if (item.kind === 'gap') {
          return (
            <li key={item.id}>
              <button
                type="button"
                onClick={() => onSeek(item.atMs)}
                className={cx(
                  'motion-fast flex w-full items-start gap-2 rounded-md border px-2 py-1.5 text-left text-xs transition-colors',
                  active
                    ? 'border-warn/50 bg-warn-soft/60 text-fg'
                    : 'border-transparent text-warn hover:border-line hover:bg-panel-2/60',
                )}
              >
                <AlertTriangle size={13} aria-hidden className="mt-0.5 shrink-0" />
                <span className="min-w-0 flex-1">
                  <span className="mr-1.5 tabular-nums text-dim">{clockText(item.atMs)}</span>
                  <span>{t(`gap.${item.gap}`, { defaultValue: item.gap })}</span>
                </span>
              </button>
            </li>
          );
        }

        const failed = item.exitCode !== null && item.exitCode !== 0;
        return (
          <li key={item.id}>
            <button
              type="button"
              onClick={() => onSeek(item.atMs)}
              className={cx(
                'motion-fast flex w-full flex-col gap-1 rounded-md border px-2.5 py-2 text-left transition-colors',
                active
                  ? 'border-accent-fg/40 bg-selected'
                  : 'border-transparent hover:border-line hover:bg-panel-2/60',
              )}
            >
              <div className="flex items-center gap-2 text-xs">
                <span className="shrink-0 tabular-nums text-muted">{clockText(item.atMs)}</span>
                {item.exitCode !== null && (
                  <Badge tone={failed ? 'bad' : 'ok'}>{t('exitCode', { code: item.exitCode })}</Badge>
                )}
                {item.durationMs !== null && (
                  <span className="ml-auto shrink-0 tabular-nums text-[11px] text-dim">
                    {formatDuration(item.durationMs)}
                  </span>
                )}
              </div>
              <p className="m-0 break-all font-mono text-xs leading-4 text-fg">
                <span className="mr-1 text-dim">$</span>
                {item.command || '—'}
              </p>
              {item.cwd && <p className="m-0 truncate font-mono text-[11px] text-dim">{item.cwd}</p>}
            </button>
          </li>
        );
      })}
    </ol>
  );
}

/** The window's terminals and file transfers in the order they happened; the terminal being watched is marked. */
function WindowSide({ windowId, current }: { windowId: number; current: number }) {
  const { t } = useTranslation('terminal', { keyPrefix: 'replay.side' });
  const { t: rootT } = useTranslation('terminal');
  const timezone = useTimezone();
  const detail = useWindow(windowId);
  if (detail.isPending) {
    return <SkeletonRows rows={3} label={t('loading')} />;
  }
  if (detail.isError && !detail.data) {
    return <BlockError message={detail.error.message} onRetry={() => void detail.refetch()} retryLabel={rootT('retry')} className="px-0 py-2" />;
  }
  const { sessions, transfers } = detail.data!;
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
                {session.id === current ? (
                  <span className="font-medium">{t('current', { n: index })}</span>
                ) : session.can_replay ? (
                  <Link to={`/terminal/sessions/${session.id}`} className="motion-fast text-accent-fg transition-colors hover:text-accent-text">
                    {t('terminal', { n: index })}
                  </Link>
                ) : (
                  <span className="text-muted">{t('terminal', { n: index })}</span>
                )}
              </span>
              {!session.recorded ? <NotRecorded /> : session.status !== 'ended' && <span className="text-xs text-ok">{t('live')}</span>}
            </div>
          ) : (
            transfer && (
              <div className="flex min-h-8 min-w-0 flex-1 items-center px-2">
                <TransferLine transfer={transfer} time={formatClock(at, timezone)} />
              </div>
            )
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
  const [searchParams] = useSearchParams();
  const explicitChangeId = Number(searchParams.get('change')) || 0;
  const rawOffset = searchParams.get('offset_ms');
  const parsedOffset = rawOffset !== null ? Number(rawOffset) : NaN;
  const initialOffsetMs = rawOffset !== null && Number.isFinite(parsedOffset) && parsedOffset >= 0 ? parsedOffset : null;
  const navigate = useNavigate();
  const session = useSession(id);
  const recording = useRecording(id);
  const [sideChoice, setSideChoice] = useState<boolean | null>(null);
  const [activeCommandId, setActiveCommandId] = useState<number | null>(null);
  const seekRef = useRef<((realMs: number) => void) | null>(null);

  // Answers that stay the same however often it is asked: back to the list; anything else can be tried again.
  const final = recording.error instanceof ApiError && finalCodes.has(recording.error.code ?? '');
  const windowId = session.data?.window_id ?? 0;
  const windowDetail = useWindow(windowId);
  const changeId = useSessionChangeId(windowId, explicitChangeId || session.data?.change_id || 0);
  const changeDetail = useChangeDetail(changeId);

  const totalReal = recording.data
    ? Math.max(
        recording.data.header.duration_ms,
        recording.data.events.length ? recording.data.events[recording.data.events.length - 1].at : 0,
      )
    : 0;
  const originIso = recording.data?.header.started_at || session.data?.started_at || '';
  const commandItems = useMemo(
    () => (changeDetail.data ? buildSessionTimeline(changeDetail.data.events, id, originIso, totalReal) : []),
    [changeDetail.data, id, originIso, totalReal],
  );

  const hasChange = changeId > 0;
  const showAside = windowId > 0 || hasChange;
  const hasExtraWindowActivity = windowDetail.data
    ? windowDetail.data.sessions.length > 1 || windowDetail.data.transfers.length > 0
    : false;
  const defaultSide = (typeof window === 'undefined' || window.innerWidth >= 1024) && (hasChange || hasExtraWindowActivity);
  const side = sideChoice ?? defaultSide;

  return (
    <div className="flex min-h-full flex-col gap-3 px-4 py-4 sm:px-7 sm:py-5 lg:h-full lg:min-h-0">
      <header className="flex flex-col gap-2">
        <div className="flex items-center gap-2">
          <IconButton label={t('replay.back')} onClick={() => navigate('/terminal')} className="-ml-1.5">
            <ArrowLeft size={16} aria-hidden />
          </IconButton>
          <h1 className="min-w-0 flex-1 truncate text-xl font-semibold leading-7">
            {session.data ? <span className="font-mono">{session.data.device_name}</span> : t('replay.title')}
          </h1>
          {showAside && (
            <IconButton label={t(side ? 'replay.side.hide' : 'replay.side.show')} onClick={() => setSideChoice(!side)} className={side ? 'text-fg' : ''}>
              <PanelRight size={16} aria-hidden />
            </IconButton>
          )}
        </div>
        {session.data && (
          <div className="page-enter pl-[26px]">
            <Meta session={session.data} />
          </div>
        )}
      </header>

      <div className="flex min-h-0 flex-1 flex-col gap-3 lg:flex-row">
        <div className="flex min-h-[320px] min-w-0 flex-1 flex-col gap-3 lg:min-h-0">
          {recording.isPending && (
            <div role="status" aria-label={t('replay.loading')} className="flex min-h-[320px] flex-1 flex-col overflow-hidden rounded-[10px] border border-line bg-panel">
              <div className="ui-skeleton min-h-0 flex-1 bg-code-bg" />
              <div className="flex items-center gap-2.5 border-t border-panel-2 px-3 py-2">
                <span aria-hidden className="ui-skeleton size-8 rounded-md" />
                <span aria-hidden className="ui-skeleton h-3 w-20 rounded" />
                <span aria-hidden className="ui-skeleton h-1.5 flex-1 rounded-full" />
                <span aria-hidden className="ui-skeleton h-8 w-24 rounded-md" />
              </div>
            </div>
          )}
          {recording.isError && (
            <div className="rounded-[10px] border border-line bg-panel">
              <EmptyState
                tone={final ? 'neutral' : 'bad'}
                title={recording.error.message}
                action={
                  <Button size="sm" onClick={() => (final ? navigate('/terminal') : void recording.refetch())}>
                    {final ? t('replay.back') : t('retry')}
                  </Button>
                }
              />
            </div>
          )}
          {recording.data && (
            <div className="page-enter flex min-h-0 flex-1 flex-col">
              <Player
                recording={recording.data}
                commandItems={commandItems}
                initialOffsetMs={initialOffsetMs}
                seekRef={seekRef}
                onActiveCommandChange={setActiveCommandId}
              />
            </div>
          )}
        </div>
        {showAside && side && (
          <aside aria-label={t(hasChange ? 'replay.side.commands' : 'replay.side.title')} className="ui-reveal w-full shrink-0 lg:h-full lg:w-[320px]">
            <div className="ui-scroll flex max-h-[320px] flex-col overflow-y-auto rounded-[10px] border border-line bg-panel p-3 lg:h-full lg:max-h-none">
              {hasChange && windowId > 0 ? (
                <Tabs defaultValue="commands" className="flex min-h-0 flex-1 flex-col">
                  <TabsList className="-mx-1 mb-2 px-1 text-xs">
                    <TabsTrigger value="commands">{t('replay.side.commands')}</TabsTrigger>
                    <TabsTrigger value="window">{t('replay.side.window')}</TabsTrigger>
                  </TabsList>
                  <TabsContent value="commands" className="pt-1">
                    <CommandTimeline
                      items={commandItems}
                      activeId={activeCommandId}
                      isPending={changeDetail.isPending}
                      error={changeDetail.isError && !changeDetail.data ? changeDetail.error : null}
                      onRetry={() => void changeDetail.refetch()}
                      onSeek={ms => seekRef.current?.(ms)}
                    />
                  </TabsContent>
                  <TabsContent value="window" className="pt-1">
                    <WindowSide windowId={windowId} current={id} />
                  </TabsContent>
                </Tabs>
              ) : hasChange ? (
                <>
                  <h2 className="m-0 mb-2 text-xs font-medium text-muted">{t('replay.side.commands')}</h2>
                  <CommandTimeline
                    items={commandItems}
                    activeId={activeCommandId}
                    isPending={changeDetail.isPending}
                    error={changeDetail.isError && !changeDetail.data ? changeDetail.error : null}
                    onRetry={() => void changeDetail.refetch()}
                    onSeek={ms => seekRef.current?.(ms)}
                  />
                </>
              ) : (
                <>
                  <h2 className="m-0 mb-2 text-xs font-medium text-muted">{t('replay.side.title')}</h2>
                  <WindowSide windowId={windowId} current={id} />
                </>
              )}
            </div>
          </aside>
        )}
      </div>
    </div>
  );
}
