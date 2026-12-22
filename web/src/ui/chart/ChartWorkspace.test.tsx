import { renderToStaticMarkup } from 'react-dom/server';
import { afterEach, expect, it, vi } from 'vitest';
import { ChartSelectionProvider, createSelection, useChartPick, type ChartControls } from '../../../packages/ui/src/chartSelection';
import { chartAttachment, maxFollowups } from '../../genui/selection';
import { askAboutTrends, assistantDock, useAssistantDock } from '../../lib/assistantDock';
import { tracePoint } from '../../pages/telemetry/traceSelection';
import { selectionShortcut } from './ChartWorkspace';

const mark = (key: string) => ({ key, label: key, detail: 'sample' });

afterEach(() => {
  assistantDock.reset();
  vi.unstubAllGlobals();
});

it('shares a single control bar across nested workspaces and freezes the original scope of each pick', () => {
  function Pick({ id }: { id: string }) {
    useChartPick('metric').select(mark(id));
    return null;
  }
  const render = vi.fn((_state: ChartControls) => null);
  renderToStaticMarkup(
    <ChartSelectionProvider scope="/overview" limit={maxFollowups} renderControls={render}>
      <Pick id="page" />
      <ChartSelectionProvider scope="container:42" limit={maxFollowups} renderControls={render}>
        <Pick id="detail" />
      </ChartSelectionProvider>
    </ChartSelectionProvider>,
  );
  expect(render).toHaveBeenCalledTimes(1);
  expect(render.mock.calls[0][0].entries.map(e => [e.scope, e.source, e.item.key]))
    .toEqual([['/overview', 'metric', 'page'], ['container:42', 'metric', 'detail']]);
});

it('keeps an edge, a service interval and two simultaneous requests until the draft accepts them', () => {
  const store = createSelection(maxFollowups, () => ({ captured_ms: 42 }));
  store.select('topology:call', { ...mark('edge'), pointKeys: ['e17'] }, false, undefined, '/topology');
  const source = 'service-errors:["prod","east","api"]';
  store.select(source, { ...mark('window'), axis: 'time', range: [1000, 2000], filters: { namespace: 'east' } },
    false, undefined, '/services');
  const [firstId, secondId] = ['a'.repeat(32), 'b'.repeat(32)];
  for (const id of [firstId, secondId]) {
    const request = tracePoint({ trace_id: id, root_service: 'api', root_name: 'GET /', start: 1234,
      duration_ms: 525, span_count: 2, error_count: 0, services: ['api'] }, 'Traces', 'UTC');
    store.select('traces:request', request, true, undefined, '/explore');
  }
  const dock = () => {
    let state!: ReturnType<typeof useAssistantDock>;
    function Read() { state = useAssistantDock(); return null; }
    renderToStaticMarkup(<Read />);
    return state;
  };
  expect(dock().open).toBe(false);
  const selected = store.snapshot();
  const ask = () => {
    askAboutTrends(selected.map(e => chartAttachment(e.scope!, e)), () => store.accept(selected));
    const prompt = dock().prompt;
    if (!prompt || !('trends' in prompt)) throw new Error('Missing handoff');
    return prompt;
  };
  const first = ask();
  expect(first.trends[2].label).toContain(firstId);
  expect(first.trends[3].label).toContain(secondId);
  expect(first.trends.map(item => 'page' in item && item.page)).toMatchObject([
    { scope: '/topology', source: 'topology:call', point_keys: ['e17'] },
    { scope: '/services', source, from_ms: 1000, to_ms: 2000, filters: { namespace: 'east' } },
    { scope: '/explore', point_keys: [firstId], filters: { trace_id: firstId } },
    { scope: '/explore', point_keys: [secondId], filters: { trace_id: secondId } },
  ]);
  assistantDock.finishTrends(first, undefined, false);
  expect(store.snapshot()).toBe(selected);
  const cancelled = ask();
  assistantDock.close();
  assistantDock.finishTrends(cancelled, undefined, true);
  expect(store.snapshot()).toBe(selected);
  const retry = ask();
  store.select('traces:request', mark('c'), true, undefined, '/explore');
  assistantDock.finishTrends(retry, undefined, true);
  expect(store.snapshot().map(e => e.item.key)).toEqual(['c']);
  store.undo();
  expect(store.snapshot()).toEqual([]);
  expect(store.canUndo()).toBe(false);
});

it('separates identical labels by object and route and undoes toggle, source clear and clear all', () => {
  const subject = { kind: 'device', id: 'east/api', name: 'api' };
  const store = createSelection(4, () => ({ captured_ms: 11, subject }));
  const select = (scope: string, key = 'a', shift = false) => store.select('metric', mark(key), shift, undefined, scope);
  select('/devices');
  subject.id = 'west/api';
  expect(store.items('metric', '/devices')).toHaveLength(0);
  select('/devices');
  select('/overview');
  select('/overview', 'b', true);
  select('/overview', 'a', true);
  expect(store.items('metric', '/overview').map(item => item.key)).toEqual(['b']);
  store.undo();
  expect(store.items('metric', '/overview')).toHaveLength(2);
  store.clearSource('metric', '/devices');
  expect(store.snapshot().map(e => e.capture?.subject?.id)).toEqual(['east/api', 'west/api', 'west/api']);
  store.clearAll();
  expect(store.snapshot()).toEqual([]);
  store.undo();
  store.undo();
  expect(store.snapshot()).toHaveLength(4);
  store.remove(store.snapshot()[0]);
  expect(store.snapshot().every(e => e.capture?.subject?.id === 'west/api')).toBe(true);
  store.undo();
  expect(store.snapshot()[0].capture?.subject?.id).toBe('east/api');
});

it('does not restore stale zoom callbacks or lose a new pick of the same key during handoff', () => {
  const store = createSelection(4);
  const owner = Symbol();
  store.select('plot', mark('a'), false, { owner, label: 'zoom', run: vi.fn() }, '/one');
  const batch = store.snapshot();
  store.select('plot', mark('b'), false, undefined, '/two');
  store.releaseActions(owner);
  store.undo();
  expect(store.snapshot()[0].action).toBeUndefined();
  store.clearAll();
  store.select('plot', { ...mark('a'), detail: 'new' }, false, undefined, '/one');
  store.accept(batch);
  expect(store.snapshot().map(e => e.item.detail)).toEqual(['new']);
  store.undo();
  expect(store.snapshot()).toEqual([]);
  expect(store.canUndo()).toBe(false);
});

it('respects editors, assistant drafts, composition, dialogs and native undo outside page controls', () => {
  const querySelector = vi.fn<() => object | null>(() => null);
  vi.stubGlobal('document', { body: { style: {} }, querySelector });
  const controls = { clear: vi.fn(), undo: vi.fn(), canUndo: true };
  const key = (props: Partial<KeyboardEvent>) => {
    const event = { key: 'Escape', ctrlKey: false, metaKey: false, preventDefault: vi.fn(), ...props };
    selectionShortcut(event as KeyboardEvent, controls);
    return event.preventDefault;
  };
  for (const selector of ['input', 'textarea', 'select', '[contenteditable]', '.xterm', '.assistant-chat', '.assistant-dock']) {
    const target = { closest: (s: string) => s.includes(selector) } as unknown as HTMLElement;
    expect(key({ target })).not.toHaveBeenCalled();
    expect(key({ target, key: 'z', ctrlKey: true })).not.toHaveBeenCalled();
  }
  for (const props of [{ isComposing: true }, { defaultPrevented: true }, { repeat: true }, { key: 'Z', ctrlKey: true, shiftKey: true }]) {
    expect(key(props)).not.toHaveBeenCalled();
  }
  querySelector.mockReturnValueOnce({});
  expect(key({})).not.toHaveBeenCalled();
  expect(key({})).toHaveBeenCalledOnce();
  expect(key({ key: 'z', metaKey: true })).toHaveBeenCalledOnce();
  expect(key({ key: 'z', ctrlKey: true })).toHaveBeenCalledOnce();
  expect(controls.clear).toHaveBeenCalledOnce();
  expect(controls.undo).toHaveBeenCalledTimes(2);
});
