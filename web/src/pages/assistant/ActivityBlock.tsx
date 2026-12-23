import { useQuery } from '@tanstack/react-query';
import { ChevronRight, CircleCheck, CircleX, LoaderCircle, Pin } from 'lucide-react';
import { memo, useEffect, useId, useMemo, useRef, useState, useSyncExternalStore, type ReactNode } from 'react';
import { useTranslation } from 'react-i18next';
import { formatNumber } from '../../lib/format';
import { Tooltip } from '../../ui';
import {
  endThoughts, foldChoice, foldState, hasContent, openThought, processDuration, readOpenPref, recall, remember, setFoldChoice, splitReply,
  storedThoughts, summaryLead, timeline, writeOpenPref, type ReplyParts, type Thought,
} from './activity';
import { fetchThinking, type StepThinking } from './api';
import { AssistantStepsContext, buildStepsLookup } from './MarkdownBlocks';
import { ReplyContent } from './ReplyContent';
import { Retried, Steps, type LoadStep } from './StepRow';
import { isShowUi } from '../../genui/ShownUi';
import { useToolDisplayName } from './toolDisplay';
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

/** Re-renders every second while `running`; returns the time of this render. */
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
 * glides shut), so a long conversation of folded replies stays light. `announce` is what a screen
 * reader hears, apart from the button: give it only for the moments worth hearing.
 */
export function Fold({ open, onToggle, head, side, below, announce, className = '', children }: {
  open: boolean;
  onToggle: () => void;
  /** The line's content, after the chevron the fold puts first. */
  head: ReactNode;
  /** Beside the line, outside the button. */
  side?: ReactNode;
  /** Under the line while folded: a glimpse of what is happening. */
  below?: ReactNode;
  announce?: string;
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
          className="-ml-1.5 flex min-w-0 flex-wrap items-center gap-x-2 rounded-md px-1.5 py-1 text-left text-[13px] leading-5 text-dim motion-fast transition-colors hover:bg-panel-2/60 hover:text-muted"
        >
          <Chevron open={open} />
          {head}
        </button>
        {side}
      </div>
      {announce !== undefined && (
        <span role="status" className="sr-only">
          {announce}
        </span>
      )}
      {below && !open && below}
      <div id={body} className="chat-fold" data-open={open} inert={!open} onTransitionEnd={event => event.target === event.currentTarget && !open && setMounted(false)}>
        <div>{mounted && children()}</div>
      </div>
    </div>
  );
}

/** The chevron of a fold line, turning as it opens. */
function Chevron({ open }: { open: boolean }) {
  return (
    <span className="grid size-4 shrink-0 place-items-center">
      <ChevronRight size={14} aria-hidden className={`motion-base transition-transform ${open ? 'rotate-90' : ''}`} />
    </span>
  );
}

export function Spin() {
  return <LoaderCircle size={13} aria-hidden className="shrink-0 animate-spin text-accent-fg" />;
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

/** The counts of a fold line: calls, those waiting on approval, failures. */
function Counts({ parts }: { parts: ReplyParts }) {
  const { t } = useTranslation('assistant');
  return (
    <>
      {parts.calls > 0 && <span className="shrink-0 tabular-nums">· {t('activity.calls', { count: parts.calls })}</span>}
      {parts.approvals > 0 && <span className="shrink-0 tabular-nums">· {t('activity.approvals', { count: parts.approvals })}</span>}
      <FailedCount count={parts.failed} />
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

/** Reads the stored thinking of one model step: each page that lists stored turns has its own route. */
export type LoadThinking = (stepId: number) => Promise<StepThinking>;

/** The thinking of a stored turn, fetched when it is opened. */
function StoredThought({ stepId, load }: { stepId: number; load: LoadThinking }) {
  const { t } = useTranslation('assistant');
  const thinking = useQuery({ queryKey: ['thinking', stepId], queryFn: () => load(stepId), staleTime: Infinity, retry: false });
  if (thinking.isPending) return <p role="status" className="m-0 text-xs leading-5 text-dim">{t('activity.thoughtLoading')}</p>;
  if (thinking.isError) {
    return (
      <p role="alert" className="m-0 flex flex-wrap items-center gap-2 text-xs leading-5 text-bad-text">
        {t('activity.thoughtFailed', { error: thinking.error.message })}
        <button type="button" onClick={() => void thinking.refetch()} className="rounded border border-line-strong px-1.5 text-fg motion-fast transition-colors hover:bg-panel-2">
          {t('steps.retry')}
        </button>
      </p>
    );
  }
  if (thinking.data.state !== 'saved') return <p className="m-0 text-xs leading-5 text-dim">{t(thinking.data.state === 'hidden' ? 'activity.thoughtHidden' : 'activity.thoughtNotSaved')}</p>;
  return <>{thinking.data.text.trim()}</>;
}

/** One stretch of thinking, as a quiet quote that folds on its own; a stored one starts folded and loads when opened. */
export function ThoughtBlock({ thought, load = fetchThinking }: { thought: Thought; load?: LoadThinking }) {
  const { t } = useTranslation('assistant');
  const stored = thought.stepId !== undefined;
  const [open, setOpen] = useState(!stored);
  const [opened, setOpened] = useState(open);
  if (open && !opened) setOpened(true);
  const boxRef = useRef<HTMLDivElement>(null);
  const streaming = thought.ended === null;
  // While it streams, the box follows its end.
  useEffect(() => {
    if (open && streaming && boxRef.current) boxRef.current.scrollTop = boxRef.current.scrollHeight;
  }, [open, streaming, thought.text]);
  const label = streaming ? t('activity.thinkingNow') : stored ? t('activity.thoughtStored') : t('activity.thought', { duration: seconds(thought.ended! - thought.started) });
  return (
    <div className="flex flex-col gap-1">
      <button
        type="button"
        aria-expanded={open}
        onClick={() => setOpen(!open)}
        className="-ml-1 flex w-fit items-center gap-1.5 rounded px-1 text-xs leading-5 text-dim motion-fast transition-colors hover:text-muted"
      >
        <ChevronRight size={12} aria-hidden className={`motion-base transition-transform ${open ? 'rotate-90' : ''}`} />
        {label}
      </button>
      <div className="chat-fold" data-open={open} inert={!open}>
        <div>
          <div ref={boxRef} className="max-h-72 overflow-y-auto whitespace-pre-wrap break-words border-l-2 border-line pl-3 text-xs leading-5 text-dim [scrollbar-width:thin]">
            {stored ? opened && <StoredThought stepId={thought.stepId!} load={load} /> : thought.text.trim()}
          </div>
        </div>
      </div>
    </div>
  );
}

const noThoughts: Thought[] = [];

/** The calls ask_user, successful publish_page and show_ui made leave the list: their cards stand for them. */
const isAsk = (step: Step) => step.kind === 'tool' && step.name === 'ask_user' && step.status === 'ok';
const isPublishPage = (step: Step) => step.kind === 'tool' && step.name === 'publish_page' && step.status === 'ok';

/**
 * A reply as the reader sees it: the process (thinking and calls) folded into one line above the
 * answer, and what needs the reader (calls waiting on approval, what they added meanwhile) kept in view.
 */
export const ReplyBody = memo(function ReplyBody({ message, live, loadStep }: { message: Message; live: boolean; loadStep: LoadStep }) {
  const { t } = useTranslation('assistant');
  const toolDisplay = useToolDisplayName();
  const steps = useMemo(() => (message.steps ?? []).filter(step => !isAsk(step) && !isPublishPage(step) && !isShowUi(step)), [message.steps]);
  const stepsLookup = useMemo(() => buildStepsLookup(message.steps), [message.steps]);
  const streaming = live && message.status === 'streaming';

  // The thinking this session streamed: kept once the reply ends however it ends (done, stopped, a lost
  // stream), with any stretch still open ended there. A reply without it shows its stored turns instead.
  const lastThoughts = useRef<Thought[] | null>(null);
  // A call sent again voids what it thought: an emptied list empties the kept one; the server's copy (no list) keeps it.
  if (message.thoughts !== undefined) lastThoughts.current = message.thoughts.length > 0 ? message.thoughts : null;
  const endedAt = useRef<number | null>(null);
  if (!streaming && lastThoughts.current && endedAt.current === null) endedAt.current = Date.now();
  useEffect(() => {
    if (!streaming && message.id > 0 && lastThoughts.current) remember(message.id, endThoughts(lastThoughts.current, endedAt.current ?? Date.now()));
  }, [streaming, message.id]);
  const own = lastThoughts.current ?? (message.id > 0 ? recall(message.id) : undefined);
  const thoughts = own ? (streaming ? own : endThoughts(own, endedAt.current ?? Date.now())) : streaming ? noThoughts : storedThoughts(steps);

  const parts = splitReply(steps, streaming);
  const state = foldState(message, parts, thoughts);
  const active = state === 'active';

  // While working the clock is this page's; once the process is over, it is the server's times, the
  // same before and after a reload.
  const startRef = useRef<number | null>(null);
  if (active && startRef.current === null) startRef.current = Date.now();
  const now = useTicking(active);
  const elapsed = active && startRef.current !== null ? now - startRef.current : processDuration(message, parts);

  const level = steps.filter(step => (step.parent_step_id ?? null) === null);
  const children = steps.filter(step => (step.parent_step_id ?? null) !== null);
  const items = timeline(level, new Set(parts.process.map(step => step.id)), thoughts);
  const showFold = active || hasContent(items);

  const [pref, setPref] = useOpenPref();
  const [open, toggle] = useFoldOpen(message.id > 0 ? `reply:${message.id}` : null, pref);

  // A reply streamed here is heard when it starts working and when it has finished; stored ones are silent.
  const heardRef = useRef(false);
  if (active) heardRef.current = true;

  const thinking = openThought(thoughts);
  const running = parts.running;
  const hasPanel = message.steps?.some(isShowUi);
  // Once a surface is on screen keep the collapsed activity in one line.
  // The full calls still live in the expanded timeline.
  const surfaceVisible = hasPanel || !!message.uiPreview;
  const tail = active && thinking ? tailOf(thinking.text) : '';
  const progress = t(message.uiPreview ? 'a2ui.building' : hasPanel ? 'activity.continuing' : 'activity.thinking');
  const recentCalls = active && !surfaceVisible
    ? parts.process.filter(step => step.kind === 'tool' || step.kind === 'delegate').slice(-2)
    : [];
  let head: ReactNode;
  let summary: string;
  if (active) {
    summary = running
      ? t(running.kind === 'delegate' ? 'activity.delegating' : 'activity.calling', {
          name: toolDisplay(running.name, running.kind === 'delegate'),
        })
      : progress;
    head = (
      <>
        <Spin />
        <span className="min-w-0 truncate text-muted">{summary}</span>
        <Counts parts={parts} />
        {elapsed !== null && <span className="shrink-0 tabular-nums">· {seconds(elapsed, false)}</span>}
      </>
    );
  } else {
    const { key, withDuration } = summaryLead(state, elapsed);
    summary = withDuration ? t(key, { duration: seconds(elapsed!) }) : t(key);
    head = (
      <>
        <Tooltip content={t('activity.durationHint')} disabled={!withDuration}>
          <span className={`shrink-0 ${state === 'failed' ? 'text-bad-text' : ''}`}>
            {summary}
          </span>
        </Tooltip>
        <Counts parts={parts} />
      </>
    );
  }

  const withChildren = (top: Step[]) => (children.length > 0 ? [...top, ...children] : top);
  const last = parts.rest.at(-1);
  const writing = streaming && last?.kind === 'model';
  // Keep a streaming paragraph and non-final turns in the activity timeline. Interleave
  // only the completed final answer, never a retry, approval, or intermediate thought.
  const final = message.status === 'complete' && last?.kind === 'model' && last.status === 'ok' &&
    last.text.trim() && hasPanel ? last : undefined;
  const rest = final ? parts.rest.slice(0, -1) : parts.rest;
  const body = final?.text ?? (message.status !== 'streaming' && !parts.answering ? message.content : '');
  return (
    <AssistantStepsContext.Provider value={stepsLookup}>
      {showFold && (
        <Fold
          open={open}
          onToggle={toggle}
          head={head}
          announce={heardRef.current ? (active ? progress : summary) : undefined}
          side={<>
            <Tooltip content={t('activity.openByDefault')}>
              <button
                type="button"
                aria-label={t('activity.openByDefault')}
                aria-pressed={pref}
                onClick={() => setPref(!pref)}
                className={`pointer-events-none grid size-6 shrink-0 place-items-center rounded-md opacity-0 motion-fast transition-[opacity,color] hover:bg-panel-2 focus-visible:pointer-events-auto focus-visible:opacity-100 group-hover/fold:pointer-events-auto group-hover/fold:opacity-100 [@media(hover:none)]:pointer-events-auto [@media(hover:none)]:opacity-100 ${pref ? 'text-accent-fg' : 'text-dim hover:text-muted'}`}
              >
                <Pin size={12} aria-hidden className={pref ? 'fill-current' : ''} />
              </button>
            </Tooltip>
            {!open && surfaceVisible && tail && <span className="ui-reveal min-w-0 flex-1 truncate text-xs text-dim">{tail}</span>}
          </>}
          below={
            tail ? (
              !surfaceVisible && <p key={thinking?.started} className="ui-reveal m-0 truncate pl-[22px] text-xs leading-5 text-dim">{tail}</p>
            ) : recentCalls.length > 0 ? (
              <div className="ui-reveal flex flex-col gap-0.5 pl-[22px] text-xs leading-5 text-dim">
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
                      <span className="shrink-0 font-medium text-muted">
                        {toolDisplay(call.name, call.kind === 'delegate')}
                      </span>
                      {callSummary && <span className="min-w-0 truncate">{callSummary}</span>}
                    </div>
                  );
                })}
              </div>
            ) : undefined
          }
        >
          {() => (
            <div className="ml-[7px] mt-1 flex flex-col gap-2.5 border-l border-line pb-1 pl-3 @min-[560px]:pl-4 text-muted">
              {items.map(item =>
                item.kind === 'thought' ? (
                  <ThoughtBlock key={`t${item.thought.stepId ?? item.index}`} thought={item.thought} />
                ) : (
                  <Steps key={item.steps[0].id} steps={withChildren(item.steps)} parent={null} loadStep={loadStep} />
                ),
              )}
              {items.length === 0 && <p className="m-0 text-xs leading-5 text-dim">{t('activity.nothingYet')}</p>}
            </div>
          )}
        </Fold>
      )}
      {rest.length > 0 && (
        <div className="contents" data-answer-steps>
          <Steps steps={withChildren(rest)} parent={null} loadStep={loadStep} writing={writing} />
        </div>
      )}
      {!!final?.retries && <Retried count={final.retries} />}
      <ReplyContent body={body} steps={message.steps} live={streaming} preview={streaming ? message.uiPreview : undefined} />
    </AssistantStepsContext.Provider>
  );
});
