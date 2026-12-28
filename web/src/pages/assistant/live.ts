import { readPreview } from '../../genui/format';
import { endThoughts, thoughtPosition, type Thought } from './activity';
import { retryParams } from './retry';
import type { Message, Notice, PageReceipt, Step, StreamEvent } from './types';

export type PagePublishState = 'publishing' | 'retrying' | 'published' | 'fallback';

export type UiDraftPhase = 'idle' | 'streaming' | 'revising';

/** The exchange being streamed right now, built up from events until the server's own copy arrives. */
export interface Live {
  user: Message;
  assistant: Message;
  /** Passing remarks from the server (a limit being close, say), shown quietly. */
  notices: Notice[];
  /** Live publish_page pipeline progress during streaming. */
  pageState?: PagePublishState;
  pageAttempts?: number;
  /** Lifecycle of the in-flight show_ui preview surface across validation retries. */
  uiDraftPhase?: UiDraftPhase;
}

/** True when `incoming` is strictly re-streaming a proper subset of already-painted component IDs. */
function isStrictRenderedSubset(incoming: { components?: Record<string, unknown>[] }, held: { components?: Record<string, unknown>[] } | undefined): boolean {
  if (!incoming.components?.length || !held?.components?.length) return false;
  if (incoming.components.length >= held.components.length) return false;
  const heldIds = new Set(held.components.map(c => c.id));
  return incoming.components.every(c => heldIds.has(c.id));
}

function localModelStep(steps: Step[], parent: number | null, text: string): Step {
  // Local text segments get negative ids so they never collide with the server's step ids.
  const id = Math.min(-1, ...steps.map(step => step.id)) - 1;
  return { id, run_id: 0, seq: 0, parent_step_id: parent, kind: 'model', name: '', arguments: null, text, summary: '', result: '', truncated: false, status: 'running', error: '', ref: '', started_at: '', duration_ms: 0 };
}

function appendText(steps: Step[], parent: number | null, delta: string): Step[] {
  // Text continues the last step of the same level only if that step is itself a local text
  // segment; after a tool row the next text opens a new segment.
  let last = -1;
  steps.forEach((step, index) => {
    if ((step.parent_step_id ?? null) === parent) last = index;
  });
  if (last !== -1 && steps[last].kind === 'model' && steps[last].id < 0) {
    return steps.map((step, index) => (index === last ? { ...step, text: step.text + delta } : step));
  }
  return [...steps, localModelStep(steps, parent, delta)];
}

/** Takes back the text a failed model call had streamed: the last segment of its level, if local. */
function dropText(steps: Step[], parent: number | null): Step[] {
  let last = -1;
  steps.forEach((step, index) => {
    if ((step.parent_step_id ?? null) === parent) last = index;
  });
  return last !== -1 && steps[last].kind === 'model' && steps[last].id < 0 ? steps.filter((_, index) => index !== last) : steps;
}

const retryCode = 'assistant.model_retry';

/** Ends the thinking that is streaming, if any: the model has moved on to writing or acting. */
function closeThought(thoughts: Thought[] | undefined, now = Date.now()): Thought[] | undefined {
  const last = thoughts?.[thoughts.length - 1];
  return thoughts && last && last.ended === null ? [...thoughts.slice(0, -1), { ...last, ended: now }] : thoughts;
}

/** Adds a piece of the coordinator's thinking: to the stretch that is streaming, or as a new one. */
function addThought(thoughts: Thought[] | undefined, steps: Step[], delta: string): Thought[] {
  const list = thoughts ?? [];
  const last = list[list.length - 1];
  if (last && last.ended === null) return [...list.slice(0, -1), { ...last, text: last.text + delta }];
  return [...list, { ...thoughtPosition(steps), text: delta, started: Date.now(), ended: null }];
}

/** The retry notice goes once the model is writing or acting again. */
function resumed(notices: Notice[]): Notice[] {
  return notices.some(n => n.code === retryCode) ? notices.filter(n => n.code !== retryCode) : notices;
}

function upsertStep(steps: Step[], next: Step): Step[] {
  return steps.some(step => step.id === next.id) ? steps.map(step => (step.id === next.id ? next : step)) : [...steps, next];
}

function mergePageReceipt(existing: PageReceipt[] | undefined, next: PageReceipt): PageReceipt[] {
  const list = existing ?? [];
  const filtered = list.filter(p => !(p.page_id === next.page_id && p.version === next.version));
  return [...filtered, next];
}

/** Folds one stream event into the live exchange. Pure, so the order of events is all that matters. */
export function applyEvent(live: Live | null, event: StreamEvent): Live | null {
  if (event.type === 'start') {
    return {
      user: event.user_message,
      assistant: {
        ...event.assistant_message,
        status: 'streaming',
        steps: event.assistant_message.steps ?? [],
        pages: event.assistant_message.pages ?? [],
      },
      notices: [],
      pageAttempts: 0,
      uiDraftPhase: 'idle',
    };
  }
  if (!live) return live;
  if ((event.type === 'step_start' || event.type === 'step_end') && event.step.parent_step_id == null && event.step.run_id > 0 && live.assistant.run_id === null) {
    live = { ...live, assistant: { ...live.assistant, run_id: event.step.run_id } };
  }
  const steps = live.assistant.steps ?? [];
  switch (event.type) {
    case 'ui_preview': {
      if (live.assistant.status !== 'streaming') return live;
      const uiPreview = readPreview(event.preview);
      if (!uiPreview) return live;
      const held = live.assistant.uiPreview;
      // Never downgrade already-rendered components back to a skeleton-only frame.
      if (!uiPreview.components && held?.components) return live;
      // While revising after a validation error, keep already-painted cards steady while
      // the retry re-streams a strict subset of the same component IDs; promote immediately
      // once it covers the frontier or introduces revised component IDs.
      if (live.uiDraftPhase === 'revising' && isStrictRenderedSubset(uiPreview, held)) {
        if (uiPreview.pending && uiPreview.pending !== held?.pending && held?.components) {
          return { ...live, assistant: { ...live.assistant, uiPreview: { ...held, pending: uiPreview.pending } } };
        }
        return live;
      }
      return {
        ...live, notices: resumed(live.notices), uiDraftPhase: 'streaming',
        assistant: { ...live.assistant, thoughts: closeThought(live.assistant.thoughts), uiPreview },
      };
    }
    case 'text': {
      const topLevel = (event.parent_step_id ?? null) === null;
      const thoughts = topLevel ? closeThought(live.assistant.thoughts) : live.assistant.thoughts;
      // If the model moves on to plain text after a failed show_ui without retrying, clear the unvalidated draft.
      const dropRevising = topLevel && live.uiDraftPhase === 'revising';
      return {
        ...live,
        notices: resumed(live.notices),
        uiDraftPhase: dropRevising ? 'idle' : live.uiDraftPhase,
        assistant: {
          ...live.assistant,
          thoughts,
          uiPreview: dropRevising ? undefined : live.assistant.uiPreview,
          steps: appendText(steps, event.parent_step_id ?? null, event.delta),
        },
      };
    }
    case 'thinking':
      // A specialist's thinking is its own business; the answer's is shown.
      return (event.parent_step_id ?? null) === null
        ? { ...live, assistant: { ...live.assistant, thoughts: addThought(live.assistant.thoughts, steps, event.delta) } }
        : live;
    case 'step_start': {
      // A new step means the next call of the model thinks afresh.
      const own = (event.step.parent_step_id ?? null) === null;
      const isPublish = event.step.kind === 'tool' && event.step.name === 'publish_page';
      const attempts = isPublish ? (live.pageAttempts ?? 0) + 1 : live.pageAttempts;
      const pageState: PagePublishState | undefined = isPublish
        ? attempts && attempts > 1 ? 'retrying' : 'publishing'
        : live.pageState;
      return {
        ...live,
        notices: resumed(live.notices),
        pageAttempts: attempts,
        pageState,
        assistant: { ...live.assistant, thoughts: own ? closeThought(live.assistant.thoughts) : live.assistant.thoughts, steps: upsertStep(steps, event.step) },
      };
    }
    case 'step_end': {
      const isPublishFail = event.step.kind === 'tool' && event.step.name === 'publish_page' && event.step.status !== 'ok';
      const isOwnShowUi = event.step.name === 'show_ui' && event.step.parent_step_id == null;
      const holdDraft = isOwnShowUi && event.step.status !== 'ok' && Boolean(live.assistant.uiPreview?.components?.length);
      return {
        ...live,
        pageState: isPublishFail ? 'retrying' : live.pageState,
        uiDraftPhase: isOwnShowUi ? (holdDraft ? 'revising' : 'idle') : live.uiDraftPhase,
        assistant: {
          ...live.assistant, steps: upsertStep(steps, event.step),
          uiPreview: isOwnShowUi && !holdDraft ? undefined : live.assistant.uiPreview,
        },
      };
    }
    case 'page': {
      const { type: _eventType, ...receipt } = event;
      return {
        ...live,
        pageState: 'published',
        assistant: {
          ...live.assistant,
          pages: mergePageReceipt(live.assistant.pages, receipt),
        },
      };
    }
    case 'notice':
      return { ...live, notices: [...live.notices, { message: event.message, code: event.code, params: event.params }] };
    case 'retry': {
      const parent = event.parent_step_id ?? null;
      // One line for the retries of a turn: the latest replaces the one before.
      const notice = { message: event.message, code: retryCode, params: retryParams(event.retry) };
      // The failed call's thinking is void with it, all of it: what it thought before writing too.
      const thoughts = live.assistant.thoughts;
      const turn = thoughtPosition(steps).tools;
      const kept = parent === null && thoughts ? thoughts.filter(thought => thought.tools !== turn) : thoughts;
      return {
        ...live,
        notices: [...live.notices.filter(n => n.code !== retryCode), notice],
        uiDraftPhase: parent === null ? 'idle' : live.uiDraftPhase,
        assistant: { ...live.assistant, thoughts: kept, uiPreview: parent === null ? undefined : live.assistant.uiPreview, steps: event.retry.discard ? dropText(steps, parent) : steps },
      };
    }
    case 'done': {
      const pages = (event.message.pages && event.message.pages.length > 0) ? event.message.pages : live.assistant.pages;
      const publishFailed = event.message.error_code === 'assistant.publish_failed';
      const pageFallback = !publishFailed && (pages?.length ?? 0) === 0 && (live.pageAttempts ?? 0) > 0;
      return {
        ...live,
        pageState: publishFailed ? undefined : pageFallback ? 'fallback' : pages?.length ? 'published' : live.pageState,
        uiDraftPhase: 'idle',
        assistant: {
          ...event.message,
          run_id: event.message.run_id ?? live.assistant.run_id,
          pages,
          page_fallback: pageFallback,
          thoughts: closeThought(live.assistant.thoughts),
          steps: event.message.steps ?? [],
        },
      };
    }
  }
}

/**
 * The reply as it stands the moment the reader stops it: stopped, its thinking ended, until the server's
 * copy arrives. The spinner and the clock stop at once.
 */
export function stopLocally(live: Live): Live {
  const thoughts = live.assistant.thoughts && endThoughts(live.assistant.thoughts, Date.now());
  return live.assistant.status === 'streaming'
    ? { ...live, uiDraftPhase: 'idle', assistant: { ...live.assistant, status: 'stopped', thoughts, uiPreview: undefined } }
    : live;
}

/** Server steps in the order they happened. */
export function sortSteps(steps: Step[] | undefined): Step[] {
  return [...(steps ?? [])].sort((a, b) => a.seq - b.seq);
}
