import type { Message, Step } from './types';

/**
 * One stretch of the model's thinking. While a reply streams it is kept on the client as it arrives;
 * for a stored reply it stands for a turn whose thinking can be fetched (`stepId`, text empty until then).
 * `tools` is how many top-level calls had started before it and `texts` how many pieces of text came
 * after the last of them: where it sits.
 */
export interface Thought {
  tools: number;
  texts: number;
  text: string;
  /** Client clock, ms; `ended` is null while the thinking still streams. Both 0 for a stored one. */
  started: number;
  ended: number | null;
  /** The model step whose stored thinking this is, fetched when opened. */
  stepId?: number;
}

const isCall = (step: Step) => step.kind === 'tool' || step.kind === 'delegate';
const hasText = (step: Step) => step.kind === 'model' && step.text.trim() !== '';
const top = (steps: Step[]) => steps.filter(step => (step.parent_step_id ?? null) === null);

/** A call that filed, or failed to file, a request waiting on a person: it stays in view, never folded away. */
const needsAttention = (step: Step) => step.approval === 'awaiting' || step.approval === 'not_filed';

export const failedStep = (step: Step) => step.status === 'error' || step.status === 'denied';

export function stepFailureReason(step: Step, result: string): string {
  if (!failedStep(step)) return '';
  if (step.name === 'publish_page' && result) {
    try {
      const feedback = JSON.parse(result) as { errors?: unknown[] } | null;
      const first = Array.isArray(feedback?.errors) ? feedback.errors[0] : undefined;
      if (first && typeof first === 'object' && 'at' in first && typeof first.at === 'string') {
        const reason = 'hint' in first && typeof first.hint === 'string' && first.hint.trim()
          ? first.hint
          : 'code' in first && typeof first.code === 'string' ? first.code : '';
        if (reason) return `${first.at} · ${reason}`.replace(/\s+/g, ' ').trim();
      }
    } catch {
      // A general runtime failure may have a plain-text result.
    }
  }
  if (step.name === 'publish_page' && step.summary.trim()) return step.summary;
  return (step.error || step.summary).replace(/\s+/g, ' ').trim();
}

export function pageFailureReason(message: Message): string | undefined {
  if (message.status === 'streaming' || message.pages?.length || message.error_code === 'assistant.publish_failed') return undefined;
  const step = [...(message.steps ?? [])].reverse().find(step => step.kind === 'tool' && step.name === 'publish_page' && failedStep(step));
  return step ? stepFailureReason(step, step.result) : undefined;
}

/** Where a thought starting now sits: calls so far (ask_user leaves the list, so it is not counted) and text since the last. */
export function thoughtPosition(steps: Step[]): { tools: number; texts: number } {
  let tools = 0;
  let texts = 0;
  for (const step of top(steps)) {
    if (isCall(step) && step.name !== 'ask_user') {
      tools++;
      texts = 0;
    } else if (hasText(step)) texts++;
  }
  return { tools, texts };
}

export interface ReplyParts {
  /** Top-level steps inside the fold, in order. */
  process: Step[];
  /** Top-level steps after the fold, in order: the answer, calls waiting on a person, what the reader added, and while streaming the text written so far. */
  rest: Step[];
  /** Every call of the reply, how many filed a request now waiting, and how many failed. */
  calls: number;
  approvals: number;
  failed: number;
  /** The latest call still running. */
  running: Step | null;
  /** Text has been written after the last folded call: the answer is coming. */
  answering: boolean;
}

/**
 * Splits a reply's top-level steps at its last folded call (one that needs nobody): the calls before it
 * and the text between them fold; calls waiting on a person, what the reader added, and everything after
 * stay in view, in order. While `streaming`, text written between calls stays in view too, and folds once
 * the reply has ended, so it does not jump in and out with every call.
 */
export function splitReply(steps: Step[], streaming = false): ReplyParts {
  const level = top(steps);
  let last = -1;
  level.forEach((step, index) => {
    if (isCall(step) && !needsAttention(step)) last = index;
  });
  const parts: ReplyParts = { process: [], rest: [], calls: 0, approvals: 0, failed: 0, running: null, answering: false };
  level.forEach((step, index) => {
    if (isCall(step)) {
      parts.calls++;
      if (step.approval === 'awaiting') parts.approvals++;
      if (failedStep(step)) parts.failed++;
      if (step.status === 'running') parts.running = step;
    }
    const folds = index <= last && step.kind !== 'steer' && !needsAttention(step) && !(streaming && step.kind === 'model');
    (folds ? parts.process : parts.rest).push(step);
    if (index > last && hasText(step)) parts.answering = true;
  });
  return parts;
}

/** Stands for the stored thinking of each turn that had some, where the client kept none of its own. */
export function storedThoughts(steps: Step[]): Thought[] {
  const thoughts: Thought[] = [];
  let tools = 0;
  for (const step of top(steps)) {
    if (isCall(step) && step.name !== 'ask_user') tools++;
    else if (step.kind === 'model' && (step.thought || (step.usage?.thinking_tokens ?? 0) > 0)) thoughts.push({ tools, texts: 0, text: '', started: 0, ended: 0, stepId: step.id });
  }
  return thoughts;
}

type TimelineItem = { kind: 'steps'; steps: Step[] } | { kind: 'thought'; thought: Thought; index: number };

/**
 * The fold's content in the order it happened: runs of steps, each thought placed where it came. `level`
 * is every top-level step (those kept in view included, for counting where a thought sits); only those
 * in `shown` are listed.
 */
export function timeline(level: Step[], shown: Set<number>, thoughts: Thought[]): TimelineItem[] {
  const items: TimelineItem[] = [];
  const ordered = thoughts
    .map((thought, index) => ({ thought, index }))
    .filter(({ thought }) => thought.stepId !== undefined || thought.text.trim() !== '')
    .sort((a, b) => a.thought.tools - b.thought.tools || a.thought.texts - b.thought.texts || a.index - b.index);
  let next = 0;
  let calls = 0;
  let texts = 0;
  // Every thought that came before a step at (calls, texts).
  const flush = (beforeText: boolean) => {
    while (next < ordered.length) {
      const { tools, texts: at } = ordered[next].thought;
      if (!(tools < calls || (tools === calls && (!beforeText || at <= texts)))) break;
      items.push({ kind: 'thought', ...ordered[next] });
      next++;
    }
  };
  for (const step of level) {
    const call = isCall(step) && step.name !== 'ask_user';
    if (call) flush(false);
    else if (step.kind === 'model') flush(true);
    if (shown.has(step.id)) {
      const tail = items[items.length - 1];
      if (tail?.kind === 'steps') tail.steps.push(step);
      else items.push({ kind: 'steps', steps: [step] });
    }
    if (call) {
      calls++;
      texts = 0;
    } else if (hasText(step)) texts++;
  }
  calls = Number.POSITIVE_INFINITY;
  flush(false);
  return items;
}

/** Whether a fold has anything to open onto. */
export function hasContent(items: TimelineItem[]): boolean {
  return items.some(item => item.kind === 'thought' || item.steps.some(step => isCall(step) || step.text.trim() !== ''));
}

type FoldState = 'active' | 'done' | 'stopped' | 'failed' | 'limit';

/** What the fold's line says about the reply: still working, or how it ended. */
export function foldState(message: Message, parts: ReplyParts, thoughts: Thought[]): FoldState {
  if (message.status === 'streaming') {
    const thinking = thoughts.some(thought => thought.ended === null);
    return !parts.answering || parts.running !== null || thinking ? 'active' : 'done';
  }
  if (message.status === 'stopped' || message.status === 'failed' || message.status === 'limit') return message.status;
  return 'done';
}

/**
 * How long the process took, the same way streaming and stored: from when the reply began (the server's
 * time of the message) to the end of its last finished folded call. Null without such a call.
 */
export function processDuration(message: Message, parts: ReplyParts): number | null {
  const ends = parts.process.filter(step => isCall(step) && step.status !== 'running' && step.started_at).map(step => Date.parse(step.started_at) + step.duration_ms);
  const start = Date.parse(message.created_at);
  if (ends.length === 0 || !Number.isFinite(start)) return null;
  const end = Math.max(...ends);
  return Number.isFinite(end) && end >= start ? end - start : null;
}

/** The thinking text currently streaming, if any. */
export function openThought(thoughts: Thought[]): Thought | null {
  for (let index = thoughts.length - 1; index >= 0; index--) if (thoughts[index].ended === null) return thoughts[index];
  return null;
}

/** The thoughts with any still open ended at `at`: the reply stopped or lost its stream. */
export function endThoughts(thoughts: Thought[], at: number): Thought[] {
  return thoughts.some(thought => thought.ended === null) ? thoughts.map(thought => (thought.ended === null ? { ...thought, ended: Math.max(at, thought.started) } : thought)) : thoughts;
}

// The thinking this page session streamed, which the server sends back only on request: kept until the
// page reloads, for a bounded number of replies.
const remembered = new Map<number, Thought[]>();
const rememberLimit = 200;

export function remember(messageId: number, thoughts: Thought[]) {
  if (messageId <= 0 || thoughts.length === 0) return;
  remembered.delete(messageId);
  remembered.set(messageId, thoughts);
  if (remembered.size > rememberLimit) remembered.delete(remembered.keys().next().value!);
}

export function recall(messageId: number): Thought[] | undefined {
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

/** One model turn of a run: what the model wrote, the calls it made, and what the reader added meanwhile. */
export interface Turn {
  key: number;
  model: Step | null;
  calls: Step[];
  steers: Step[];
}

/** A run's top-level steps by model turn; a page that starts mid-turn opens with a turn without its model step. */
export function groupTurns(steps: Step[]): Turn[] {
  const turns: Turn[] = [];
  for (const step of top(steps)) {
    let turn = turns[turns.length - 1];
    if (step.kind === 'model' || !turn) {
      turn = { key: step.id, model: null, calls: [], steers: [] };
      turns.push(turn);
    }
    if (step.kind === 'model') turn.model = step;
    else if (isCall(step)) turn.calls.push(step);
    else turn.steers.push(step);
  }
  return turns;
}

/**
 * What the reader added during a reply (`notes`, in the order sent) that its run never took. The run takes
 * a person's notes in that order, each batch as one steer step of them joined by a blank line, so the
 * ones not taken are the ones after those its steps hold.
 */
export function unusedSteers(notes: string[], steps: Step[]): string[] {
  const taken = steps.filter(step => step.kind === 'steer' && step.name !== 'system').map(step => step.text).join('\n\n');
  let at = 0;
  for (let index = 0; index < notes.length; index++) {
    if (!taken.startsWith(notes[index], at)) return notes.slice(index);
    at += notes[index].length + 2;
  }
  return [];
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
};

/** The words a finished fold's line opens with: how it ended, with the time when it is known. */
export function summaryLead(state: Exclude<FoldState, 'active'>, elapsed: number | null): { key: string; withDuration: boolean } {
  return elapsed === null ? { key: `${leads[state]}Plain`, withDuration: false } : { key: leads[state], withDuration: true };
}
