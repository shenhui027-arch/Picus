import type { Message, Step, StreamEvent } from './types';

/** The exchange being streamed right now, built up from events until the server's own copy arrives. */
export interface Live {
  user: Message;
  assistant: Message;
  /** Passing remarks from the server (a limit being close, say), shown quietly. */
  notices: Array<{ message: string; code?: string }>;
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

function upsertStep(steps: Step[], next: Step): Step[] {
  return steps.some(step => step.id === next.id) ? steps.map(step => (step.id === next.id ? next : step)) : [...steps, next];
}

/** Folds one stream event into the live exchange. Pure, so the order of events is all that matters. */
export function applyEvent(live: Live | null, event: StreamEvent): Live | null {
  if (event.type === 'start') {
    return { user: event.user_message, assistant: { ...event.assistant_message, status: 'streaming', steps: event.assistant_message.steps ?? [] }, notices: [] };
  }
  if (!live) return live;
  const steps = live.assistant.steps ?? [];
  switch (event.type) {
    case 'text':
      return { ...live, assistant: { ...live.assistant, steps: appendText(steps, event.parent_step_id ?? null, event.delta) } };
    case 'step_start':
    case 'step_end':
      return { ...live, assistant: { ...live.assistant, steps: upsertStep(steps, event.step) } };
    case 'notice':
      return { ...live, notices: [...live.notices, { message: event.message, code: event.code }] };
    case 'done':
      return { ...live, assistant: { ...event.message, steps: event.message.steps ?? [] } };
  }
}

/** Server steps in the order they happened. */
export function sortSteps(steps: Step[] | undefined): Step[] {
  return [...(steps ?? [])].sort((a, b) => a.seq - b.seq);
}
