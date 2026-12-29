import { createElement } from 'react';
import { renderToStaticMarkup } from 'react-dom/server';
import { afterEach, expect, it, vi } from 'vitest';
import { maxFollowups } from '../../genui/selection';
import { askAboutTrends, assistantDock, useAssistantDock, type TrendAttachment } from '../../lib/assistantDock';
import { changeSources, mergeTrends, restoreDraft, sourceShortcut, trendRefs, type ComposerDraft } from './draft';

const item = (key: string, detail = '42 ms'): TrendAttachment => ({
  key, label: 'Latency', detail, page: { scope: '/services', source: key, captured_ms: 1000, label: 'Latency', detail },
});
function snapshot() {
  let result!: ReturnType<typeof useAssistantDock>;
  function Reader() {
    result = useAssistantDock();
    return null;
  }
  renderToStaticMarkup(createElement(Reader));
  return result;
}
function pending() {
  const { prompt } = snapshot();
  if (!prompt || !('trends' in prompt)) throw new Error('No pending selection');
  return prompt;
}
afterEach(() => {
  assistantDock.reset();
  vi.unstubAllGlobals();
});

it('handles source shortcuts inside a covering drawer while yielding to child controls and portals', () => {
  class Control {
    constructor(readonly owner: object | null) {}
    closest() { return this.owner; }
  }
  vi.stubGlobal('Element', Control);
  const drawer = {}, nested = {};
  const button = new Control(drawer), child = new Control(nested), portal = new Control(null);
  const chat = { contains: (node: object) => node === button || node === child || node === nested };
  const clear = vi.fn(), undo = vi.fn();
  const press = (target: Control, key: string, options: Record<string, unknown> = {}, hasSources = true) => {
    const event = { currentTarget: chat, target, key, nativeEvent: {}, preventDefault: vi.fn(), ...options };
    sourceShortcut(event as unknown as Parameters<typeof sourceShortcut>[0], hasSources ? clear : undefined, undo);
    return event.preventDefault;
  };
  expect(press(button, 'Escape')).toHaveBeenCalledOnce();
  expect(press(button, 'Escape', {}, false)).not.toHaveBeenCalled();
  expect(press(button, 'z', { ctrlKey: true }, false)).toHaveBeenCalledOnce();
  expect(press(button, 'z', { metaKey: true })).toHaveBeenCalledOnce();
  for (const target of [child, portal]) {
    expect(press(target, 'Escape')).not.toHaveBeenCalled();
    expect(press(target, 'z', { ctrlKey: true })).not.toHaveBeenCalled();
  }
  for (const options of [{ defaultPrevented: true }, { nativeEvent: { isComposing: true } }, { keyCode: 229 }]) {
    expect(press(button, 'Escape', options)).not.toHaveBeenCalled();
  }
  expect(clear).toHaveBeenCalledOnce();
  expect(undo).toHaveBeenCalledTimes(2);
});

it('acknowledges each committed transfer once and retains the page batch when a transfer fails or is abandoned', () => {
  const first = vi.fn(), second = vi.fn();
  askAboutTrends([item('one')], first);
  askAboutTrends([item('two')], second);
  const batch = pending();
  expect(first).not.toHaveBeenCalled();
  assistantDock.finishTrends(batch, 'wrong', true);
  expect(first).not.toHaveBeenCalled();
  assistantDock.finishTrends(batch, undefined, true);
  assistantDock.finishTrends(batch, undefined, true);
  expect(first).toHaveBeenCalledTimes(1);
  expect(pending().trends[0].key).toBe('two');
  assistantDock.finishTrends(pending(), undefined, false);
  expect(snapshot().prompt).toBeNull();
  for (const cancel of [assistantDock.close, assistantDock.toggle, () => assistantDock.setConversation('33'), assistantDock.reset]) {
    askAboutTrends([item('three')], second);
    const request = pending();
    const id = snapshot().conversation;
    cancel();
    assistantDock.finishTrends(request, id, true);
    expect(snapshot().prompt).toBeNull();
  }
  expect(second).not.toHaveBeenCalled();
  expect(snapshot()).toMatchObject({ open: false, subject: null, conversation: undefined });
});

it('merges by source key, checks both size limits atomically and restores the complete canceled draft', () => {
  const selections = [{ ref: { kind: 'message' as const, message_id: 7 }, label: 'Reply' }];
  const draft: ComposerDraft = { text: 'Compare', selections, trends: [item('one')] };
  expect(mergeTrends(draft, Array.from({ length: maxFollowups - 1 }, (_, i) => item('new' + i)))).toBe('full');
  expect(mergeTrends(draft, [item('oversize', 'x'.repeat(17_000))])).toBe('large');
  expect(draft.trends).toHaveLength(1);
  const added = mergeTrends(draft, [item('one', '25 ms'), item('two')]);
  if (typeof added === 'string') throw new Error(added);
  const changed = changeSources(draft, selections, added);
  expect(added.map(entry => entry.detail)).toEqual(['25 ms', '42 ms']);
  expect(changed.undo).toMatchObject({ selections, trends: draft.trends });
  expect(trendRefs(added)[0]).not.toHaveProperty('key');
  expect(restoreDraft({ text: 'Also compare yesterday' }, changed)).toEqual({ ...changed, text: 'Compare\nAlso compare yesterday' });
});
