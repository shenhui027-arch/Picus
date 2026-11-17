import { describe, expect, it, vi } from 'vitest';
import { foldState, groupTurns, hasContent, processDuration, readOpenPref, splitReply, summaryLead, timeline, writeOpenPref, type Thought } from './activity';
import { applyEvent, type Live } from './live';
import type { Message, Step } from './types';

// The retry wording pulls in the app's i18n setup, which needs a page; these tests only need the events folded.
vi.mock('./retry', () => ({ retryParams: () => ({}) }));

let next = 1;
const at = (seconds: number) => new Date(Date.UTC(2026, 0, 1, 0, 0, seconds)).toISOString();
function step(kind: string, extra: Partial<Step> = {}): Step {
  const id = next++;
  return { id, run_id: 1, seq: id, parent_step_id: null, kind, name: kind === 'model' ? '' : 'query_metrics', arguments: null, text: '', summary: '', result: '', truncated: false, status: 'ok', error: '', ref: '', started_at: '', duration_ms: 0, ...extra };
}
const call = (name = 'query_metrics', extra: Partial<Step> = {}) => step('tool', { name, ...extra });
const text = (body: string, extra: Partial<Step> = {}) => step('model', { text: body, ...extra });
const message = (steps: Step[], status: Message['status'] = 'complete'): Message => ({
  id: 9, role: 'assistant', content: '', status, error: '', notice: '', model_name: 'm', run_id: 1, created_at: at(0), steps,
});
const thought = (tools: number, body = 'weighing it', ended: number | null = 2): Thought => ({ tools, text: body, started: 1, ended });

describe('splitReply', () => {
  it('folds everything up to the last call and counts calls and failures', () => {
    const steps = [text(''), call(), call('query_logs', { status: 'error', error: 'timeout' }), text('checking more'), call('query_kube', { status: 'denied' }), text('The answer.')];
    const parts = splitReply(steps);
    expect(parts.process.map(s => s.id)).toEqual(steps.slice(0, 5).map(s => s.id));
    expect(parts.answer.map(s => s.text)).toEqual(['The answer.']);
    expect(parts.calls).toBe(3);
    expect(parts.failed).toBe(2);
    expect(parts.running).toBeNull();
  });

  it('keeps calls waiting on a person and what the reader added outside the fold', () => {
    const proposal = call('propose_action');
    const steer = step('steer', { text: 'look at the other host too' });
    const parts = splitReply([call(), steer, proposal, text('Done.')]);
    expect(parts.outside).toEqual([steer, proposal]);
    expect(parts.calls).toBe(1);
    // A proposal that failed was not handed to anyone: it folds with the rest.
    const failed = call('propose_action', { status: 'error' });
    expect(splitReply([failed]).process).toEqual([failed]);
  });

  it('leaves a reply without calls entirely to the answer', () => {
    const parts = splitReply([text('Just an answer.')]);
    expect(parts.process).toEqual([]);
    expect(parts.answer).toHaveLength(1);
  });

  it('names the call that is still running', () => {
    const running = call('query_logs', { status: 'running' });
    expect(splitReply([call(), running]).running).toBe(running);
  });
});

describe('foldState', () => {
  it('is active while nothing of the answer is written or a call runs, then done', () => {
    const working = [call()];
    expect(foldState(message(working, 'streaming'), true, splitReply(working), [])).toBe('active');
    const answering = [call(), text('Partial')];
    expect(foldState(message(answering, 'streaming'), true, splitReply(answering), [])).toBe('done');
    expect(foldState(message(answering, 'streaming'), true, splitReply(answering), [thought(1, 'again', null)])).toBe('active');
  });

  it('says how the reply ended instead of claiming it thought', () => {
    const steps = [call()];
    expect(foldState(message(steps, 'stopped'), false, splitReply(steps), [])).toBe('stopped');
    expect(foldState(message(steps, 'failed'), false, splitReply(steps), [])).toBe('failed');
    expect(foldState(message(steps, 'limit'), false, splitReply(steps), [])).toBe('limit');
    expect(foldState(message(steps, 'streaming'), false, splitReply(steps), [])).toBe('interrupted');
  });

  it('words each ending, with the time only when it is known', () => {
    expect(summaryLead('done', 12_000)).toEqual({ key: 'activity.done', withDuration: true });
    expect(summaryLead('stopped', 3000).key).toBe('activity.stopped');
    expect(summaryLead('failed', 3000).key).toBe('activity.ended');
    expect(summaryLead('failed', null)).toEqual({ key: 'activity.endedPlain', withDuration: false });
  });
});

describe('timeline', () => {
  it('places each thought before the step that followed it', () => {
    const first = call();
    const between = text('narration');
    const second = call();
    const level = [first, between, second];
    const items = timeline(level, new Set(level.map(s => s.id)), [thought(0, 'a'), thought(1, 'b'), thought(2, 'c')]);
    expect(items.map(item => (item.kind === 'thought' ? item.thought.text : item.steps.map(s => s.id).join(',')))).toEqual(['a', String(first.id), 'b', `${between.id},${second.id}`, 'c']);
  });

  it('counts calls kept outside when placing thoughts, without listing them', () => {
    const proposal = call('propose_action');
    const after = call();
    const items = timeline([proposal, after], new Set([after.id]), [thought(1, 'after the proposal')]);
    expect(items.map(item => item.kind)).toEqual(['thought', 'steps']);
    expect(hasContent(items)).toBe(true);
    expect(hasContent(timeline([text('')], new Set(), []))).toBe(false);
  });
});

describe('processDuration', () => {
  it('runs from the first step to the end of the last call', () => {
    const steps = [text('', { started_at: at(10), duration_ms: 2000 }), call('a', { started_at: at(12), duration_ms: 1000 }), call('b', { started_at: at(13), duration_ms: 4000 }), text('answer', { started_at: at(17), duration_ms: 9000 })];
    expect(processDuration(message(steps), splitReply(steps))).toBe(7000);
  });

  it('is unknown without times', () => {
    const steps = [call()];
    expect(processDuration(message(steps), splitReply(steps))).toBeNull();
  });
});

describe('open-by-default preference', () => {
  it('reads and writes the choice', () => {
    const store = new Map<string, string>();
    const storage = { getItem: (key: string) => store.get(key) ?? null, setItem: (key: string, value: string) => void store.set(key, value) };
    expect(readOpenPref(storage)).toBe(false);
    writeOpenPref(true, storage);
    expect(readOpenPref(storage)).toBe(true);
  });

  it('falls back to folded when storage is missing or throws', () => {
    const broken = { getItem: () => { throw new Error('denied'); }, setItem: () => { throw new Error('denied'); } };
    expect(readOpenPref(broken)).toBe(false);
    expect(readOpenPref(null)).toBe(false);
    expect(() => writeOpenPref(true, broken)).not.toThrow();
  });
});

describe('groupTurns', () => {
  it('groups a run by model turn, a page that starts mid-turn included', () => {
    const orphan = call();
    const turn = text('looking at metrics');
    const calls = [call(), call()];
    const steer = step('steer');
    const next = text('conclusion');
    const turns = groupTurns([orphan, turn, ...calls, steer, next]);
    expect(turns.map(t => [t.model?.id ?? null, t.calls.length, t.after.length])).toEqual([[null, 1, 0], [turn.id, 2, 1], [next.id, 0, 0]]);
  });
});

describe('thinking kept while streaming', () => {
  const start: Live = applyEvent(null, {
    type: 'start',
    conversation: { id: 1, title: '', model_id: null, role_cap: '', updated_at: '', created_at: '' },
    user_message: { ...message([]), id: 8, role: 'user' },
    assistant_message: message([], 'streaming'),
  })!;

  it('records each stretch of thinking with where it sits among the calls', () => {
    let live = applyEvent(start, { type: 'thinking', delta: 'first ', parent_step_id: null })!;
    live = applyEvent(live, { type: 'thinking', delta: 'idea', parent_step_id: null })!;
    live = applyEvent(live, { type: 'step_start', step: call('a', { status: 'running' }) })!;
    live = applyEvent(live, { type: 'thinking', delta: 'second', parent_step_id: null })!;
    live = applyEvent(live, { type: 'thinking', delta: 'a specialist', parent_step_id: 5 })!;
    const thoughts = live.assistant.thoughts!;
    expect(thoughts.map(t => [t.tools, t.text, t.ended === null])).toEqual([[0, 'first idea', false], [1, 'second', true]]);
  });

  it('drops the thinking of a call that is sent again, and keeps the rest through done', () => {
    let live = applyEvent(start, { type: 'thinking', delta: 'kept', parent_step_id: null })!;
    live = applyEvent(live, { type: 'text', delta: 'Hi', parent_step_id: null })!;
    live = applyEvent(live, { type: 'thinking', delta: 'void', parent_step_id: null })!;
    live = applyEvent(live, { type: 'retry', message: '', retry: { attempt: 1, max: 3, wait_ms: 0 }, parent_step_id: null })!;
    live = applyEvent(live, { type: 'done', message: message([text('Hi')]) })!;
    expect(live.assistant.thoughts?.map(t => t.text)).toEqual(['kept']);
    expect(live.assistant.thoughts?.every(t => t.ended !== null)).toBe(true);
  });
});
