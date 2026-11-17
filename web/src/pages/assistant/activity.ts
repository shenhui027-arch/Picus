import type { Message, Step } from './types';

/**
 * One stretch of the model's thinking, kept on the client while the reply streams (the server never
 * sends it back). `tools` is how many top-level calls had started before it: where it sits among them.
 */
export interface Thought {
  tools: number;
  text: string;
  /** Client clock, ms; `ended` is null while the thinking still streams. */
  started: number;
  ended: number | null;
}

const isCall = (step: Step) => step.kind === 'tool' || step.kind === 'delegate';
const top = (steps: Step[]) => steps.filter(step => (step.parent_step_id ?? null) === null);

/** A call that leaves something waiting on a person: it stays in view, never inside the folded process. */
export const needsAttention = (step: Step) => step.kind === 'tool' && step.name === 'propose_action' && step.status === 'ok';

export const failedStep = (step: Step) => step.status === 'error' || step.status === 'denied';

export interface ReplyParts {
  /** Top-level steps inside the fold, in order: the calls and the text written between them. */
  process: Step[];
  /** Top-level steps shown after the fold: what the reader added meanwhile, and calls waiting on a person. */
  outside: Step[];
  /** Top-level steps after the last call: the answer. */
  answer: Step[];
  /** Calls inside the fold, and how many of them failed. */
  calls: number;
  failed: number;
  /** A call inside the fold is still running; the name of the latest such call. */
  running: Step | null;
}

/**
 * Splits a reply's steps into the process (everything up to the last call), what must stay visible
 * outside it, and the answer that follows. Children of a delegation are not split: they go with it.
 */
export function splitReply(steps: Step[]): ReplyParts {
  const level = top(steps);
  let last = -1;
  level.forEach((step, index) => {
    if (isCall(step)) last = index;
  });
  const parts: ReplyParts = { process: [], outside: [], answer: [], calls: 0, failed: 0, running: null };
  level.forEach((step, index) => {
    if (index > last) parts.answer.push(step);
    else if (step.kind === 'steer' || needsAttention(step)) parts.outside.push(step);
    else {
      parts.process.push(step);
      if (isCall(step)) {
        parts.calls++;
        if (failedStep(step)) parts.failed++;
        if (step.status === 'running') parts.running = step;
      }
    }
  });
  return parts;
}

export type TimelineItem = { kind: 'steps'; steps: Step[] } | { kind: 'thought'; thought: Thought; index: number };

/**
 * The fold's content in the order it happened: runs of steps, with each thought placed before the
 * step that followed it. `level` is every top-level step (the calls kept outside included, for counting
 * where a thought sits); only those in `shown` are listed.
 */
export function timeline(level: Step[], shown: Set<number>, thoughts: Thought[]): TimelineItem[] {
  const items: TimelineItem[] = [];
  const ordered = thoughts.map((thought, index) => ({ thought, index })).sort((a, b) => a.thought.tools - b.thought.tools || a.index - b.index);
  let next = 0;
  let calls = 0;
  const flush = (upto: number) => {
    while (next < ordered.length && ordered[next].thought.tools <= upto) {
      if (ordered[next].thought.text.trim() !== '') items.push({ kind: 'thought', ...ordered[next] });
      next++;
    }
  };
  for (const step of level) {
    if (shown.has(step.id)) {
      flush(calls);
      const tail = items[items.length - 1];
      if (tail?.kind === 'steps') tail.steps.push(step);
      else items.push({ kind: 'steps', steps: [step] });
    }
    if (isCall(step)) calls++;
  }
  flush(Number.POSITIVE_INFINITY);
  return items;
}

/** Whether a fold has anything to open onto. */
export function hasContent(items: TimelineItem[]): boolean {
  return items.some(item => item.kind === 'thought' || item.steps.some(step => isCall(step) || step.text.trim() !== ''));
}

export type FoldState = 'active' | 'done' | 'stopped' | 'failed' | 'limit' | 'interrupted';

/** What the fold's line says about the reply: still working, or how it ended. */
export function foldState(message: Message, live: boolean, parts: ReplyParts, thoughts: Thought[]): FoldState {
  if (message.status === 'streaming') {
    if (!live) return 'interrupted';
    const answering = parts.answer.some(step => step.kind === 'model' && step.text.trim() !== '');
    const thinking = thoughts.some(thought => thought.ended === null);
    return !answering || parts.running !== null || thinking ? 'active' : 'done';
  }
  if (message.status === 'stopped' || message.status === 'failed' || message.status === 'limit') return message.status;
  return 'done';
}

/** How long the process of a stored reply took: from its first step to the end of its last call. Null when not known. */
export function processDuration(message: Message, parts: ReplyParts): number | null {
  const level = top(message.steps ?? []);
  const lastCall = [...parts.process, ...parts.outside].filter(isCall).reduce<Step | null>((latest, step) => (!latest || step.seq > latest.seq ? step : latest), null);
  if (!lastCall?.started_at) return null;
  const starts = level.map(step => Date.parse(step.started_at)).filter(Number.isFinite);
  const created = Date.parse(message.created_at);
  // The first step starts the run; the message time is the fallback for a record without step times.
  const start = starts.length > 0 ? Math.min(...starts) : created;
  const end = Math.max(...level.filter(step => step.seq <= lastCall.seq && step.status !== 'running').map(step => Date.parse(step.started_at) + step.duration_ms).filter(Number.isFinite));
  return Number.isFinite(start) && Number.isFinite(end) && end >= start ? end - start : null;
}

/** The thinking text currently streaming, if any. */
export function openThought(thoughts: Thought[]): Thought | null {
  for (let index = thoughts.length - 1; index >= 0; index--) if (thoughts[index].ended === null) return thoughts[index];
  return null;
}

// What this page session learned about a reply that the server does not keep: its thinking and how long
// the process took as measured here. Kept until the page reloads, a bounded number of replies.
const remembered = new Map<number, { thoughts: Thought[]; ms: number | null }>();
const rememberLimit = 200;

export function remember(messageId: number, thoughts: Thought[], ms: number | null) {
  if (messageId <= 0) return;
  remembered.delete(messageId);
  remembered.set(messageId, { thoughts, ms });
  if (remembered.size > rememberLimit) remembered.delete(remembered.keys().next().value!);
}

export function recall(messageId: number) {
  return remembered.get(messageId);
}

// A fold the reader opened or closed by hand stays that way for this page session.
const toggled = new Map<string, boolean>();
export const foldChoice = (key: string) => toggled.get(key);
export const setFoldChoice = (key: string, open: boolean) => void toggled.set(key, open);

const prefKey = 'picus.assistant.processOpen';

/** The reader's choice to see the process opened by default; closed when it cannot be read. */
export function readOpenPref(storage: Pick<Storage, 'getItem'> | null = safeStorage()): boolean {
  try {
    return storage?.getItem(prefKey) === '1';
  } catch {
    return false;
  }
}

export function writeOpenPref(open: boolean, storage: Pick<Storage, 'setItem'> | null = safeStorage()): void {
  try {
    storage?.setItem(prefKey, open ? '1' : '0');
  } catch {
    // Not stored: the choice lasts for this page only.
  }
}

function safeStorage(): Storage | null {
  try {
    return typeof window === 'undefined' ? null : window.localStorage;
  } catch {
    return null;
  }
}

/** One model turn of a run: what the model wrote, the calls it made, and what came in after them. */
export interface Turn {
  key: number;
  model: Step | null;
  calls: Step[];
  after: Step[];
}

/** A run's top-level steps by model turn; a page that starts mid-turn opens with a turn without its model step. */
export function groupTurns(steps: Step[]): Turn[] {
  const turns: Turn[] = [];
  for (const step of top(steps)) {
    let turn = turns[turns.length - 1];
    if (step.kind === 'model' || !turn) {
      turn = { key: step.id, model: null, calls: [], after: [] };
      turns.push(turn);
    }
    if (step.kind === 'model') turn.model = step;
    else if (isCall(step) && turn.after.length === 0) turn.calls.push(step);
    else turn.after.push(step);
  }
  return turns;
}

/** From the first call's start to the last one's end; null while one runs or a time is missing. */
export function callsDuration(calls: Step[]): number | null {
  if (calls.length === 0 || calls.some(step => step.status === 'running' || !step.started_at)) return null;
  const start = Math.min(...calls.map(step => Date.parse(step.started_at)));
  const end = Math.max(...calls.map(step => Date.parse(step.started_at) + step.duration_ms));
  return Number.isFinite(start) && Number.isFinite(end) && end >= start ? end - start : null;
}

const leads: Record<Exclude<FoldState, 'active'>, string> = {
  done: 'activity.done',
  stopped: 'activity.stopped',
  failed: 'activity.ended',
  limit: 'activity.limit',
  interrupted: 'activity.interrupted',
};

/** The words a finished fold's line opens with: how it ended, with the time when it is known. */
export function summaryLead(state: Exclude<FoldState, 'active'>, elapsed: number | null): { key: string; withDuration: boolean } {
  return elapsed === null ? { key: `${leads[state]}Plain`, withDuration: false } : { key: leads[state], withDuration: true };
}
