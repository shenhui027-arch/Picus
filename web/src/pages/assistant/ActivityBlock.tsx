import { ChevronRight, LoaderCircle, Pin } from 'lucide-react';
import { memo, useEffect, useId, useRef, useState, useSyncExternalStore, type ReactNode } from 'react';
import { useTranslation } from 'react-i18next';
import { formatNumber } from '../../lib/format';
import { Tooltip } from '../../ui';
import {
  foldChoice, foldState, hasContent, openThought, processDuration, readOpenPref, recall, remember, setFoldChoice, splitReply, timeline,
  summaryLead, writeOpenPref, type Thought,
} from './activity';
import { Steps, type LoadStep } from './StepRow';
import type { Message, Step } from './types';

/** "12s", with a tenth below ten seconds. */
export function seconds(ms: number, tenths = true): string {
  return formatNumber(ms / 1000, { style: 'unit', unit: 'second', unitDisplay: 'narrow', maximumFractionDigits: tenths && ms < 10_000 ? 1 : 0 });
}

// The "open the process by default" choice, shared by every fold on the page.
let prefOpen: boolean | null = null;
const listeners = new Set<() => void>();
const subscribe = (listener: () => void) => {
  listeners.add(listener);
  return () => void listeners.delete(listener);
};
const snapshot = () => (prefOpen ??= readOpenPref());

export function useOpenPref(): [boolean, (open: boolean) => void] {
  const value = useSyncExternalStore(subscribe, snapshot, () => false);
  return [
    value,
    open => {
      prefOpen = open;
      writeOpenPref(open);
      listeners.forEach(listener => listener());
    },
  ];
}

/**
 * Whether a fold is open: the reader's own click on it, kept for the page session under `key`,
 * otherwise `fallback`.
 */
export function useFoldOpen(key: string | null, fallback: boolean): [boolean, () => void] {
  const [own, setOwn] = useState<boolean | undefined>(() => (key ? foldChoice(key) : undefined));
  const open = own ?? fallback;
  return [
    open,
    () => {
      setOwn(!open);
      if (key) setFoldChoice(key, !open);
    },
  ];
}

/** Seconds ticking while `running`, from `start` (client clock); still once it stops. */
function useTicking(running: boolean): number {
  const [, tick] = useState(0);
  useEffect(() => {
    if (!running) return;
    const timer = window.setInterval(() => tick(value => value + 1), 1000);
    return () => window.clearInterval(timer);
  }, [running]);
  return Date.now();
}

/**
 * A line that opens onto the process behind it. The body is built only while open (and while it
 * glides shut), so a long conversation of folded replies stays light.
 */
export function Fold({ open, onToggle, head, side, below, className = '', children }: {
  open: boolean;
  onToggle: () => void;
  /** The line's content, after the chevron or spinner the caller puts in it. */
  head: ReactNode;
  /** Beside the line, outside the button. */
  side?: ReactNode;
  /** Under the line while folded: a glimpse of what is happening. */
  below?: ReactNode;
  className?: string;
  children: () => ReactNode;
}) {
  const body = useId();
  const [mounted, setMounted] = useState(open);
  if (open && !mounted) setMounted(true);
  const gliding = useRef<number>(undefined);
  useEffect(() => {
    if (open || !mounted) return;
    // Gone once the glide ends; the timer is for when no transition runs at all.
    gliding.current = window.setTimeout(() => setMounted(false), 400);
    return () => window.clearTimeout(gliding.current);
  }, [open, mounted]);
  return (
    <div className={`flex flex-col ${className}`}>
      <div className="group/fold flex min-h-7 items-center gap-1">
        <button
          type="button"
          aria-expanded={open}
          aria-controls={body}
          onClick={onToggle}
          className="-ml-1.5 flex min-w-0 items-center gap-2 rounded-md px-1.5 py-1 text-left text-[13px] leading-5 text-dim motion-fast transition-colors hover:bg-panel-2/60 hover:text-muted"
        >
          {head}
        </button>
        {side}
      </div>
      {below && !open && below}
      <div id={body} className="chat-fold" data-open={open} inert={!open} onTransitionEnd={event => event.target === event.currentTarget && !open && setMounted(false)}>
        <div>{mounted && children()}</div>
      </div>
    </div>
  );
}

/** The chevron of a fold line, turning as it opens. */
export function Chevron({ open }: { open: boolean }) {
  return (
    <span className="grid size-4 shrink-0 place-items-center">
      <ChevronRight size={14} aria-hidden className={`motion-base transition-transform ${open ? 'rotate-90' : ''}`} />
    </span>
  );
}

export function Spin() {
  return (
    <span className="grid size-4 shrink-0 place-items-center">
      <LoaderCircle size={14} aria-hidden className="animate-spin text-accent-fg" />
    </span>
  );
}

/** "· 2 failed", with a quiet red mark: shown whenever something failed, open or not. */
export function FailedCount({ count }: { count: number }) {
  const { t } = useTranslation('assistant');
  if (count === 0) return null;
  return (
    <>
      <span aria-hidden>·</span>
      <span className="inline-flex shrink-0 items-center gap-1.5 text-bad-text">
        <span aria-hidden className="size-1.5 rounded-full bg-bad" />
        {t('activity.failed', { count })}
      </span>
    </>
  );
}

/** The tail of a long text, from a line or sentence start where one is near. */
function tailOf(text: string, size = 160): string {
  const flat = text.trim();
  if (flat.length <= size) return flat;
  const tail = flat.slice(-size);
  const start = tail.search(/[\n。！？.!?]\s*\S/);
  return '…' + (start >= 0 && start < size / 2 ? tail.slice(start + 1).trimStart() : tail);
}

/** One stretch of thinking, as a quiet quote that folds on its own. */
function ThoughtBlock({ thought }: { thought: Thought }) {
  const { t } = useTranslation('assistant');
  const [open, setOpen] = useState(true);
  const boxRef = useRef<HTMLDivElement>(null);
  const streaming = thought.ended === null;
  // While it streams, the box follows its end.
  useEffect(() => {
    if (open && streaming && boxRef.current) boxRef.current.scrollTop = boxRef.current.scrollHeight;
  }, [open, streaming, thought.text]);
  return (
    <div className="flex flex-col gap-1">
      <button
        type="button"
        aria-expanded={open}
        onClick={() => setOpen(!open)}
        className="-ml-1 flex w-fit items-center gap-1.5 rounded px-1 text-xs leading-5 text-dim motion-fast transition-colors hover:text-muted"
      >
        <ChevronRight size={12} aria-hidden className={`motion-base transition-transform ${open ? 'rotate-90' : ''}`} />
        {streaming ? t('activity.thinkingNow') : t('activity.thought', { duration: seconds(thought.ended! - thought.started) })}
      </button>
      <div className="chat-fold" data-open={open} inert={!open}>
        <div>
          <div ref={boxRef} className="max-h-72 overflow-y-auto whitespace-pre-wrap break-words border-l-2 border-line pl-3 text-xs leading-5 text-dim [scrollbar-width:thin]">
            {thought.text.trim()}
          </div>
        </div>
      </div>
    </div>
  );
}

const noThoughts: Thought[] = [];

/**
 * A reply as the reader sees it: the process (thinking and calls) folded into one line above the
 * answer, and what needs the reader (calls waiting on a person, what they added meanwhile) kept in view.
 */
export const ReplyBody = memo(function ReplyBody({ message, steps, live, loadStep }: { message: Message; steps: Step[]; live: boolean; loadStep: LoadStep }) {
  const { t } = useTranslation('assistant');
  const kept = message.id > 0 && !message.thoughts?.length ? recall(message.id) : undefined;
  const thoughts = message.thoughts?.length ? message.thoughts : (kept?.thoughts ?? noThoughts);
  const parts = splitReply(steps);
  const state = foldState(message, live, parts, thoughts);
  const active = state === 'active';
  const streaming = live && message.status === 'streaming';

  // Measured here while this reply streams: from the first moment to when the answer began.
  const startRef = useRef<number | null>(live ? Date.now() : null);
  if (live && startRef.current === null) startRef.current = Date.now();
  const endRef = useRef<number | null>(null);
  const now = useTicking(active);
  if (active) endRef.current = null;
  else if (startRef.current !== null && endRef.current === null) endRef.current = now;
  const measured = startRef.current !== null ? (endRef.current ?? now) - startRef.current : null;
  const elapsed = measured ?? kept?.ms ?? processDuration(message, parts);

  // The first finished copy (the stream's own, which still has the thinking) is what is kept.
  useEffect(() => {
    if (message.id > 0 && message.status !== 'streaming' && startRef.current !== null && !recall(message.id)) remember(message.id, message.thoughts ?? [], measured);
  }, [message.id, message.status, message.thoughts, measured]);

  const level = steps.filter(step => (step.parent_step_id ?? null) === null);
  const children = steps.filter(step => (step.parent_step_id ?? null) !== null);
  const shown = new Set(parts.process.map(step => step.id));
  const items = timeline(level, shown, thoughts);
  const showFold = active || hasContent(items);

  const [pref, setPref] = useOpenPref();
  const [open, toggle] = useFoldOpen(message.id > 0 ? `reply:${message.id}` : null, pref);

  const thinking = openThought(thoughts);
  const running = parts.running;
  let head: ReactNode;
  if (active) {
    const label = running
      ? t(running.kind === 'delegate' ? 'activity.delegating' : 'activity.calling', { name: running.name })
      : t('activity.thinking');
    head = (
      <>
        <Spin />
        <span role="status" className="min-w-0 truncate text-muted">{label}</span>
        {parts.calls > 0 && <span className="shrink-0 tabular-nums">· {t('activity.calls', { count: parts.calls })}</span>}
        <FailedCount count={parts.failed} />
        {elapsed !== null && <span className="shrink-0 tabular-nums">· {seconds(elapsed, false)}</span>}
      </>
    );
  } else {
    const { key, withDuration } = summaryLead(state, elapsed);
    const lead = withDuration ? t(key, { duration: seconds(elapsed!) }) : t(key);
    head = (
      <>
        <Chevron open={open} />
        <span className={`shrink-0 ${state === 'failed' ? 'text-bad-text' : ''}`}>{lead}</span>
        {parts.calls > 0 && <span className="shrink-0 tabular-nums">· {t('activity.calls', { count: parts.calls })}</span>}
        <FailedCount count={parts.failed} />
      </>
    );
  }

  const withChildren = (top: Step[]) => (children.length > 0 ? [...top, ...children] : top);
  const answerWriting = streaming && parts.answer[parts.answer.length - 1]?.kind === 'model';
  return (
    <>
      {showFold && (
        <Fold
          open={open}
          onToggle={toggle}
          head={head}
          side={
            <Tooltip content={t('activity.openByDefault')}>
              <button
                type="button"
                aria-label={t('activity.openByDefault')}
                aria-pressed={pref}
                onClick={() => setPref(!pref)}
                className={`grid size-6 shrink-0 place-items-center rounded-md opacity-0 motion-fast transition-[opacity,color] hover:bg-panel-2 focus-visible:opacity-100 group-hover/fold:opacity-100 ${pref ? 'text-accent-fg' : 'text-dim hover:text-muted'}`}
              >
                <Pin size={12} aria-hidden className={pref ? 'fill-current' : ''} />
              </button>
            </Tooltip>
          }
          below={
            active && thinking && thinking.text.trim() !== '' ? (
              <p key={thinking.started} className="ui-reveal m-0 truncate pl-[22px] text-xs leading-5 text-dim">{tailOf(thinking.text)}</p>
            ) : undefined
          }
        >
          {() => (
            <div className="ml-[7px] mt-1 flex flex-col gap-2.5 border-l border-line pb-1 pl-3 @min-[560px]:pl-4 text-muted">
              {items.map(item =>
                item.kind === 'thought' ? (
                  <ThoughtBlock key={`t${item.index}`} thought={item.thought} />
                ) : (
                  <Steps key={item.steps[0].id} steps={withChildren(item.steps)} parent={null} loadStep={loadStep} />
                ),
              )}
              {items.length === 0 && <p className="m-0 text-xs leading-5 text-dim">{t('activity.nothingYet')}</p>}
            </div>
          )}
        </Fold>
      )}
      {parts.outside.length > 0 && <Steps steps={withChildren(parts.outside)} parent={null} loadStep={loadStep} />}
      {parts.answer.length > 0 && <Steps steps={withChildren(parts.answer)} parent={null} loadStep={loadStep} writing={answerWriting} />}
    </>
  );
});
