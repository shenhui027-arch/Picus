import { describe, expect, it, vi } from 'vitest';
import {
  endThoughts, foldState, groupTurns, hasContent, pageFailureReason, processDuration, readOpenPref, recall, remember, splitReply, stepFailureReason, storedThoughts, summaryLead, thoughtPosition, timeline,
  unusedSteers, writeOpenPref, type Thought,
} from './activity';
import { applyEvent, stopLocally, type Live } from './live';
import { takePreview } from './follow';
import type { Message, Step, StreamEvent } from './types';

// The retry wording pulls in the app's i18n setup, which needs a page; these tests only need the events folded.
vi.mock('./retry', () => ({ retryParams: () => ({}) }));

let next = 1;
const at = (seconds: number) => new Date(Date.UTC(2026, 0, 1, 0, 0, seconds)).toISOString();
function step(kind: string, extra: Partial<Step> = {}): Step {
  const id = next++;
  return { id, run_id: 1, seq: id, parent_step_id: null, kind, name: kind === 'model' ? '' : 'query_metrics', arguments: null, text: '', summary: '', result: '', truncated: false, status: 'ok', error: '', ref: '', started_at: '', duration_ms: 0, ...extra };
}
const call = (name = 'query_metrics', extra: Partial<Step> = {}) => step('tool', { name, ...extra });
const proposal = (extra: Partial<Step> = {}) => call('propose_action', { approval: 'awaiting', ...extra });
const text = (body: string, extra: Partial<Step> = {}) => step('model', { text: body, ...extra });
const thinkingTokens = (count: number) => ({ thinking_tokens: count }) as Step['usage'];
const message = (steps: Step[], status: Message['status'] = 'complete', created = at(0)): Message => ({
  id: 9, role: 'assistant', content: '', status, error: '', notice: '', model_name: 'm', run_id: 1, created_at: created, steps,
});
const thought = (tools: number, body = 'weighing it', texts = 0, ended: number | null = 2): Thought => ({ tools, texts, text: body, started: 1, ended });
const ids = (steps: Step[]) => steps.map(s => s.id);

it('shows the first publish error as one line after loading the detail', () => {
  const rejected = call('publish_page', { status: 'error', error: '工具提交未通过校验' });
  const result = JSON.stringify({ errors: [{ at: 'header.title', hint: 'Use a\n short title' }, { at: 'refs', hint: 'Choose an existing reference' }] });
  expect(stepFailureReason(rejected, result)).toBe('header.title · Use a short title');
  expect(stepFailureReason(rejected, 'unstructured result')).toBe(rejected.error);
  expect(stepFailureReason(call('publish_page'), result)).toBe('');
});

it('keeps the final publication reason after reopening a reply', () => {
  const old = call('publish_page', { status: 'error', error: 'first attempt' });
  const rejected = call('publish_page', { status: 'error', summary: 'header.points[0] · 使用实际序列标签' });
  const stored = message([old, rejected, text('已有观测结果')]);
  expect(pageFailureReason(stored)).toBe(rejected.summary);
  expect(pageFailureReason({ ...stored, status: 'streaming' })).toBeUndefined();
  expect(pageFailureReason({ ...stored, pages: [{ page_id: 42, version: 1, path: '/reports/42' }] })).toBeUndefined();
});

it('leaves a failed publication to the reply error without a fallback banner', () => {
  const rejection = call('publish_page', { status: 'error', summary: 'ref · choose a valid source' });
  const failed = { ...message([rejection], 'failed'), error_code: 'assistant.publish_failed' };
  const live: Live = { user: message([]), assistant: message([rejection], 'streaming'), notices: [], pageAttempts: 2, pageState: 'retrying' };
  const done = applyEvent(live, { type: 'done', message: failed });
  expect(done?.assistant.status).toBe('failed');
  expect(done?.assistant.page_fallback).toBe(false);
  expect(done?.pageState).toBeUndefined();
  expect(pageFailureReason(failed)).toBeUndefined();
});

describe('splitReply', () => {
  it('folds everything up to the last call and counts every call and failure', () => {
    const steps = [text(''), call(), call('query_logs', { status: 'error', error: 'timeout' }), text('checking more'), call('query_kube', { status: 'denied' }), text('The answer.')];
    const parts = splitReply(steps);
    expect(ids(parts.process)).toEqual(ids(steps.slice(0, 5)));
    expect(parts.rest.map(s => s.text)).toEqual(['The answer.']);
    expect([parts.calls, parts.failed, parts.approvals]).toEqual([3, 2, 0]);
    expect(parts.running).toBeNull();
    expect(parts.answering).toBe(true);
  });

  it('keeps calls waiting on approval, failed proposals and what the reader added in view, by the mark not the name', () => {
    const steer = step('steer', { text: 'look at the other host too' });
    const external = call('mcp_tickets__create', { approval: 'awaiting' });
    const notFiled = call('mcp_tickets__update', { approval: 'not_filed', status: 'error' });
    const parts = splitReply([call(), steer, external, notFiled, text('Done.')]);
    expect(parts.rest.map(s => (s.kind === 'tool' ? s.name : s.kind))).toEqual(['steer', 'mcp_tickets__create', 'mcp_tickets__update', 'model']);
    expect([parts.calls, parts.approvals, parts.failed]).toEqual([3, 1, 1]);
    // A step named propose_action without the mark is an ordinary call.
    expect(splitReply([call('propose_action')]).process).toHaveLength(1);
  });

  it('keeps the reason for a proposal in view with it', () => {
    const query = call();
    const reason = text('Because the pool is full, a restart is proposed.');
    const asked = proposal();
    const after = text('Please approve it.');
    const parts = splitReply([query, reason, asked, after]);
    expect(ids(parts.process)).toEqual([query.id]);
    expect(ids(parts.rest)).toEqual([reason.id, asked.id, after.id]);
    // Nothing folds when only a proposal was made.
    expect(splitReply([text('Proposing a restart.'), proposal()]).process).toEqual([]);
  });

  it('keeps the count steady while a proposal is filed', () => {
    const running = splitReply([call(), call('propose_action', { status: 'running' })]);
    const filed = splitReply([call(), proposal()]);
    expect([running.calls, filed.calls, filed.approvals]).toEqual([2, 2, 1]);
  });

  it('holds text written between calls in view while streaming, and folds it once done', () => {
    const steps = [text('Looking at metrics.'), call(), text('Now the logs.'), call('query_logs', { status: 'running' })];
    const streaming = splitReply(steps, true);
    expect(streaming.process.every(s => s.kind === 'tool')).toBe(true);
    expect(streaming.rest.map(s => s.text)).toEqual(['Looking at metrics.', 'Now the logs.']);
    expect(streaming.running?.name).toBe('query_logs');
    expect(streaming.answering).toBe(false);
    expect(splitReply(steps).rest).toEqual([]);
  });

  it('leaves a reply without calls entirely in view', () => {
    const parts = splitReply([text('Just an answer.')]);
    expect(parts.process).toEqual([]);
    expect(parts.rest).toHaveLength(1);
  });
});

describe('foldState', () => {
  it('is active while nothing of the answer is written or a call runs, then done', () => {
    const working = [call()];
    expect(foldState(message(working, 'streaming'), splitReply(working, true), [])).toBe('active');
    const answering = [call(), text('Partial')];
    expect(foldState(message(answering, 'streaming'), splitReply(answering, true), [])).toBe('done');
    expect(foldState(message(answering, 'streaming'), splitReply(answering, true), [thought(1, 'again', 1, null)])).toBe('active');
  });

  it('says how the reply ended instead of claiming it thought', () => {
    const steps = [call()];
    expect(foldState(message(steps, 'stopped'), splitReply(steps), [])).toBe('stopped');
    expect(foldState(message(steps, 'failed'), splitReply(steps), [])).toBe('failed');
    expect(foldState(message(steps, 'limit'), splitReply(steps), [])).toBe('limit');
  });

  it('words each ending, with the time only when it is known', () => {
    expect(summaryLead('done', 12_000)).toEqual({ key: 'activity.done', withDuration: true });
    expect(summaryLead('stopped', 3000).key).toBe('activity.stopped');
    expect(summaryLead('failed', 3000).key).toBe('activity.ended');
    expect(summaryLead('failed', null)).toEqual({ key: 'activity.endedPlain', withDuration: false });
  });
});

describe('timeline', () => {
  const render = (items: ReturnType<typeof timeline>) => items.map(item => (item.kind === 'thought' ? item.thought.text : item.steps.map(s => s.id).join(',')));

  it('places each thought before the step that followed it', () => {
    const first = call();
    const between = text('narration');
    const second = call();
    const level = [first, between, second];
    const items = timeline(level, new Set(ids(level)), [thought(0, 'a'), thought(1, 'b'), thought(2, 'c')]);
    expect(render(items)).toEqual(['a', String(first.id), 'b', `${between.id},${second.id}`, 'c']);
  });

  it('keeps thinking that came between text and a call after the text', () => {
    const before = text('First a look.');
    const then = call();
    const level = [before, then];
    const items = timeline(level, new Set(ids(level)), [thought(0, 'A', 0), thought(0, 'B', 1)]);
    expect(render(items)).toEqual(['A', String(before.id), 'B', String(then.id)]);
  });

  it('counts calls kept in view when placing thoughts, without listing them', () => {
    const filed = proposal();
    const after = call();
    const items = timeline([filed, after], new Set([after.id]), [thought(1, 'after the proposal')]);
    expect(items.map(item => item.kind)).toEqual(['thought', 'steps']);
    expect(hasContent(items)).toBe(true);
    expect(hasContent(timeline([text('')], new Set(), []))).toBe(false);
  });

  it('places stored thinking before the turn it belongs to', () => {
    const turn1 = text('', { usage: thinkingTokens(40) });
    const c = call();
    const turn2 = text('Answer', { usage: thinkingTokens(12) });
    const plain = text('', { usage: thinkingTokens(0) });
    const stored = storedThoughts([turn1, c, turn2, plain]);
    expect(stored.map(s => [s.stepId, s.tools])).toEqual([[turn1.id, 0], [turn2.id, 1]]);
    const items = timeline([turn1, c, turn2], new Set([turn1.id, c.id]), stored);
    expect(items.map(item => (item.kind === 'thought' ? `t${item.thought.stepId}` : 'steps'))).toEqual([`t${turn1.id}`, 'steps', `t${turn2.id}`]);
  });
});

describe('thought position', () => {
  it('does not count ask_user, which leaves the list', () => {
    expect(thoughtPosition([call(), call('ask_user'), text('so')])).toEqual({ tools: 1, texts: 1 });
  });
});

describe('processDuration', () => {
  it('runs from the start of the reply to the end of the last folded call, before and after a reload alike', () => {
    const steps = [text('', { started_at: at(1), duration_ms: 2000 }), call('a', { started_at: at(3), duration_ms: 1000 }), call('b', { started_at: at(4), duration_ms: 4000 }), proposal({ started_at: at(9), duration_ms: 500 }), text('answer', { started_at: at(10), duration_ms: 9000 })];
    expect(processDuration(message(steps), splitReply(steps))).toBe(8000);
    expect(processDuration(message(steps, 'streaming'), splitReply(steps, true))).toBe(8000);
  });

  it('is unknown without a finished call', () => {
    expect(processDuration(message([call()]), splitReply([call()]))).toBeNull();
    const running = [call('a', { started_at: at(1), status: 'running' })];
    expect(processDuration(message(running), splitReply(running))).toBeNull();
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
  it('groups a run by model turn; calls after something the reader added still fold with their turn', () => {
    const orphan = call();
    const turn = text('looking at metrics');
    const first = call();
    const steer = step('steer');
    const second = call();
    const next = text('conclusion');
    const turns = groupTurns([orphan, turn, first, steer, second, next]);
    expect(turns.map(t => [t.model?.id ?? null, ids(t.calls), ids(t.steers)])).toEqual([[null, [orphan.id], []], [turn.id, [first.id, second.id], [steer.id]], [next.id, [], []]]);
  });
});

describe('unusedSteers', () => {
  it('gives back the notes after those the run took, a repeat or a part of a taken one included', () => {
    const steps = [step('steer', { name: 'system', text: 'payment' }), call(), step('steer', { name: '补充', text: 'look at payment\n\npayment' })];
    expect(unusedSteers(['look at payment', 'payment', 'payment', 'pay'], steps)).toEqual(['payment', 'pay']);
    expect(unusedSteers(['look at payment', 'payment'], steps)).toEqual([]);
  });
});

describe('thinking kept while streaming', () => {
  const start: Live = applyEvent(null, {
    type: 'start',
    conversation: { id: 1, title: '', model_id: null, role_cap: '', updated_at: '', created_at: '' },
    user_message: { ...message([]), id: 8, role: 'user' },
    assistant_message: message([], 'streaming'),
  })!;

  it('keeps the assigned run, painted text and follow-up selections across a local stop', () => {
    const selections = [{ kind: 'message' as const, message_id: 6, quote: 'CPU' }];
    const started = { ...start, user: { ...start.user, selections }, assistant: { ...start.assistant, run_id: null } };
    const pending = applyEvent(started, { type: 'step_start', step: call('query_metrics', { run_id: 27 }) })!;
    const painted = applyEvent(pending, { type: 'text', delta: 'Partial result', parent_step_id: null })!;
    const stopped = stopLocally(painted);
    expect(stopped.user.selections).toBe(selections);
    expect(stopped.assistant).toMatchObject({ status: 'stopped', run_id: 27 });
    expect(stopped.assistant.steps?.at(-1)?.text).toBe('Partial result');
    const done = applyEvent(painted, { type: 'done', message: { ...message([]), run_id: null } })!;
    expect(done.assistant.run_id).toBe(27);
  });

  it('spreads buffered snapshots across frames without crossing a checked step or the next panel', () => {
    const burst = Array.from({ length: 32 }, (_, i) => ({ type: 'ui_preview' as const, preview: i }));
    const checked = { type: 'step_end' as const, step: call('show_ui') };
    const pending: StreamEvent[] = [...burst, checked, ...burst];
    const frames: StreamEvent[] = [];
    while (pending[0]?.type === 'ui_preview') frames.push(takePreview(pending));
    expect(frames[0]).toBe(burst[0]);
    expect(frames.at(-1)).toBe(burst.at(-1));
    expect(frames.length).toBeGreaterThan(2);
    expect(frames.length).toBeLessThanOrEqual(6);
    expect(frames).toEqual(burst.filter(snapshot => frames.includes(snapshot)));
    expect(pending).toEqual([checked, ...burst]);
  });

  it('keeps streamed UI separate from evidence until the checked step takes its place', () => {
    const first = { components: [{ component: 'Summary', id: 'root', title: 'CPU' }] };
    const next = { components: [{ ...first.components[0], children: ['cpu'] }, { component: 'Stat', id: 'cpu', label: 'CPU', value: '42%' }] };
    const shape = applyEvent(start, { type: 'ui_preview', preview: { pending: 'Chart', query: 'private' } })!;
    expect(shape.assistant.uiPreview).toEqual({ pending: 'Chart' });
    expect(applyEvent(start, { type: 'ui_preview', preview: { pending: 'Unknown' } })).toBe(start);
    const preview = applyEvent(shape, { type: 'ui_preview', preview: first })!;
    expect(applyEvent(preview, { type: 'ui_preview', preview: { pending: 'Column' } })).toBe(preview);
    const drawn = applyEvent(preview, { type: 'ui_preview', preview: next })!;
    expect(preview.assistant.uiPreview?.components).toEqual(first.components);
    expect(drawn.assistant.uiPreview?.components).toEqual(next.components);
    expect(drawn.assistant.steps).toEqual(start.assistant.steps);
    expect(applyEvent(drawn, { type: 'ui_preview', preview: null })).toBe(drawn);
    const running = call('show_ui', { status: 'running' });
    const checking = applyEvent(drawn, { type: 'step_start', step: running })!;
    expect(checking.assistant.uiPreview).toBe(drawn.assistant.uiPreview);
    const committed = applyEvent(checking, { type: 'step_end', step: { ...running, status: 'ok', arguments: next } })!;
    expect(committed.assistant.uiPreview).toBeUndefined();
    expect(committed.assistant.steps).toHaveLength(1);
    // A failed show_ui transitions the draft into revising so rendered cards stay steady while
    // a strict subset of the same IDs re-streams, updates pending shape, promotes immediately when
    // revised IDs arrive or catch up, and clears on plain text / done / stop.
    const failed = applyEvent(checking, { type: 'step_end', step: { ...running, status: 'error', arguments: next } })!;
    expect(failed.assistant.uiPreview).toBe(drawn.assistant.uiPreview);
    expect(failed.uiDraftPhase).toBe('revising');
    expect(applyEvent(failed, { type: 'ui_preview', preview: first })).toBe(failed);
    const pendingCarry = applyEvent(failed, { type: 'ui_preview', preview: { ...first, pending: 'VisualCanvas' } })!;
    expect(pendingCarry.assistant.uiPreview?.components).toEqual(next.components);
    expect(pendingCarry.assistant.uiPreview?.pending).toBe('VisualCanvas');
    // A redesigned component ID promotes immediately without waiting on length heuristics.
    const redesigned = { components: [{ component: 'Summary', id: 'root', title: 'New' }, { component: 'Text', id: 'alt', text: 'v2' }] };
    const promoted = applyEvent(failed, { type: 'ui_preview', preview: redesigned })!;
    expect(promoted.uiDraftPhase).toBe('streaming');
    expect(promoted.assistant.uiPreview?.components).toEqual(redesigned.components);
    const caughtUp = applyEvent(failed, { type: 'ui_preview', preview: { ...next, pending: 'Chart' } })!;
    expect(caughtUp.uiDraftPhase).toBe('streaming');
    expect(caughtUp.assistant.uiPreview?.components).toEqual(next.components);
    expect(caughtUp.assistant.uiPreview?.pending).toBe('Chart');
    const fellBackToText = applyEvent(failed, { type: 'text', delta: 'summary', parent_step_id: null })!;
    expect(fellBackToText.assistant.uiPreview).toBeUndefined();
    expect(fellBackToText.uiDraftPhase).toBe('idle');
    // Skeleton-only previews still clear on show_ui error.
    const shapeFailed = applyEvent(shape, { type: 'step_end', step: { ...running, status: 'error' } })!;
    expect(shapeFailed.assistant.uiPreview).toBeUndefined();
    expect(stopLocally(drawn).assistant.uiPreview).toBeUndefined();
    expect(applyEvent(drawn, { type: 'retry', message: '', retry: { attempt: 1, max: 3, wait_ms: 0, discard: false }, parent_step_id: null })!.assistant.uiPreview).toBeUndefined();
    expect(applyEvent(drawn, { type: 'done', message: message([]) })!.assistant.uiPreview).toBeUndefined();
  });

  it('records each stretch of thinking with where it sits among the calls', () => {
    let live = applyEvent(start, { type: 'thinking', delta: 'first ', parent_step_id: null })!;
    live = applyEvent(live, { type: 'thinking', delta: 'idea', parent_step_id: null })!;
    live = applyEvent(live, { type: 'step_start', step: call('a', { status: 'running' }) })!;
    live = applyEvent(live, { type: 'thinking', delta: 'second', parent_step_id: null })!;
    live = applyEvent(live, { type: 'thinking', delta: 'a specialist', parent_step_id: 5 })!;
    const thoughts = live.assistant.thoughts!;
    expect(thoughts.map(t => [t.tools, t.text, t.ended === null])).toEqual([[0, 'first idea', false], [1, 'second', true]]);
  });

  it('keeps the values of a notice for its wording', () => {
    const live = applyEvent(start, { type: 'notice', message: '', code: 'assistant.steer_unused', params: { notes: 'look again' } })!;
    expect(live.notices).toEqual([{ message: '', code: 'assistant.steer_unused', params: { notes: 'look again' } }]);
  });

  it('voids all the thinking of a call sent again, that before its text too', () => {
    let live = applyEvent(start, { type: 'thinking', delta: 'kept', parent_step_id: null })!;
    live = applyEvent(live, { type: 'step_start', step: call('a', { status: 'running' }) })!;
    live = applyEvent(live, { type: 'thinking', delta: 'A', parent_step_id: null })!;
    live = applyEvent(live, { type: 'text', delta: 'Hi', parent_step_id: null })!;
    live = applyEvent(live, { type: 'retry', message: '', retry: { attempt: 1, max: 3, wait_ms: 0, discard: true }, parent_step_id: null })!;
    live = applyEvent(live, { type: 'thinking', delta: 'B', parent_step_id: null })!;
    live = applyEvent(live, { type: 'done', message: message([text('Hi')]) })!;
    expect(live.assistant.thoughts?.map(t => t.text)).toEqual(['kept', 'B']);
    expect(live.assistant.thoughts?.every(t => t.ended !== null)).toBe(true);
  });

  it('keeps the thinking of a stopped reply, ended, and stops its clock', () => {
    let live = applyEvent(start, { type: 'thinking', delta: 'half a thought', parent_step_id: null })!;
    live = stopLocally(live);
    expect(live.assistant.status).toBe('stopped');
    expect(live.assistant.thoughts?.[0].ended).not.toBeNull();
    expect(stopLocally(live)).toBe(live);
    // What the page keeps for the reply once the server's copy, without thinking, replaces it.
    remember(31, endThoughts([thought(0, 'open', 0, null)], 50));
    expect(recall(31)?.map(t => [t.text, t.ended])).toEqual([['open', 50]]);
  });
});
