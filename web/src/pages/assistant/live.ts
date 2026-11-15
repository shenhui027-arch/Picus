import type { Message, Notice, Step, StreamEvent } from './types';

/** The exchange being streamed right now, built up from events until the server's own copy arrives. */
export interface Live {
  user: Message;
  assistant: Message;
  /** Passing remarks from the server (a limit being close, say), shown quietly. */
  notices: Notice[];
  /** What the model is thinking in its current call, before it writes or calls a tool. */
  thinking: string;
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

/** The retry notice goes once the model is writing or acting again. */
function resumed(notices: Notice[]): Notice[] {
  return notices.some(n => n.code === retryCode) ? notices.filter(n => n.code !== retryCode) : notices;
}

function upsertStep(steps: Step[], next: Step): Step[] {
  return steps.some(step => step.id === next.id) ? steps.map(step => (step.id === next.id ? next : step)) : [...steps, next];
}

/** Folds one stream event into the live exchange. Pure, so the order of events is all that matters. */
export function applyEvent(live: Live | null, event: StreamEvent): Live | null {
  if (event.type === 'start') {
    return { user: event.user_message, assistant: { ...event.assistant_message, status: 'streaming', steps: event.assistant_message.steps ?? [] }, notices: [], thinking: '' };
  }
  if (!live) return live;
  const steps = live.assistant.steps ?? [];
  switch (event.type) {
    case 'text':
      return { ...live, notices: resumed(live.notices), assistant: { ...live.assistant, steps: appendText(steps, event.parent_step_id ?? null, event.delta) } };
    case 'thinking':
      // A specialist's thinking is its own business; the answer's is shown.
      return (event.parent_step_id ?? null) === null ? { ...live, thinking: live.thinking + event.delta } : live;
    case 'step_start':
      // A new step means the next call of the model thinks afresh.
      return { ...live, notices: resumed(live.notices), thinking: (event.step.parent_step_id ?? null) === null ? '' : live.thinking, assistant: { ...live.assistant, steps: upsertStep(steps, event.step) } };
    case 'step_end':
      return { ...live, assistant: { ...live.assistant, steps: upsertStep(steps, event.step) } };
    case 'notice':
      return { ...live, notices: [...live.notices, { message: event.message, code: event.code }] };
    case 'retry': {
      const parent = event.parent_step_id ?? null;
      const { attempt, max, wait_ms: waitMS, discard } = event.retry;
      // One line for the retries of a turn: the latest replaces the one before.
      const notice = { message: event.message, code: retryCode, params: { attempt, max, seconds: Math.max(1, Math.round(waitMS / 1000)) } };
      return {
        ...live,
        thinking: parent === null ? '' : live.thinking,
        notices: [...live.notices.filter(n => n.code !== retryCode), notice],
        assistant: { ...live.assistant, steps: discard ? dropText(steps, parent) : steps },
      };
    }
    case 'done':
      return { ...live, assistant: { ...event.message, steps: event.message.steps ?? [] } };
  }
}

/** Server steps in the order they happened. */
export function sortSteps(steps: Step[] | undefined): Step[] {
  return [...(steps ?? [])].sort((a, b) => a.seq - b.seq);
}
