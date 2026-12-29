import { afterEach, expect, it, vi } from 'vitest';
import { assistantKey, keepAssistantFocus } from './assistantFocus';

afterEach(() => vi.unstubAllGlobals());

it('recovers a removed composer without taking focus back from a portal or a newer dialog', () => {
  let notify!: () => void;
  const watched = new Set<object>();
  vi.stubGlobal('MutationObserver', class {
    constructor(callback: () => void) { notify = callback; }
    observe(parent: object) { watched.add(parent); }
    disconnect() { watched.clear(); }
  });
  let attached = true, hidden = false;
  const panel = {
    contains: (target: object): boolean => attached && target === input,
    closest: () => hidden ? {} : null,
    focus: vi.fn(),
  };
  const chat = { parentElement: panel };
  const input = { parentElement: { parentElement: chat } };
  const page = Object.assign(new EventTarget(), { body: {}, activeElement: input as object });
  vi.stubGlobal('document', page);
  const stop = keepAssistantFocus(panel as unknown as HTMLElement);
  const focus = (target: object) => {
    page.activeElement = target;
    page.dispatchEvent(new Event('focusin'));
  };
  const removeComposer = () => {
    attached = false;
    page.activeElement = page.body;
    if (watched.has(chat)) notify();
  };
  removeComposer();
  expect(panel.focus).toHaveBeenCalledOnce();
  attached = true;
  focus(input);
  focus({}); // A portal takes focus before the old composer goes away.
  removeComposer();
  attached = true;
  focus(input);
  hidden = true;
  removeComposer();
  expect(panel.focus).toHaveBeenCalledOnce();
  stop();
});

it('wraps only a covering drawer, yielding to child layers and ordinary page navigation', () => {
  const body = {};
  vi.stubGlobal('document', { body });
  const control = (visible = true, disabled = false) => ({
    tabIndex: 0, matches: () => disabled, closest: () => null, checkVisibility: () => visible, focus: vi.fn(),
  });
  const first = control(), input = control(), last = control();
  const controls = [control(false), first, input, last, control(true, true)];
  const panel = {
    contains: (target: unknown) => target === panel || controls.some(item => item === target),
    querySelectorAll: () => controls,
    focus: vi.fn(),
  };
  const close = vi.fn();
  const press = (target: object, key: string, modal = true, options: Partial<KeyboardEvent> = {}) => {
    const event = { target, key, preventDefault: vi.fn(), ...options };
    assistantKey(event as KeyboardEvent, panel as unknown as HTMLElement, modal, close);
    return event.preventDefault;
  };
  expect(press(last, 'Tab')).toHaveBeenCalledOnce();
  expect(first.focus).toHaveBeenCalledOnce();
  expect(press(first, 'Tab', true, { shiftKey: true })).toHaveBeenCalledOnce();
  expect(last.focus).toHaveBeenCalledOnce();
  expect(press(input, 'Tab')).not.toHaveBeenCalled();
  expect(press(last, 'Tab', false)).not.toHaveBeenCalled();
  expect(press(panel, 'Tab', true, { shiftKey: true })).toHaveBeenCalledOnce();
  expect(last.focus).toHaveBeenCalledTimes(2);

  const portal = control();
  for (const key of ['Tab', 'Escape']) {
    expect(press(portal, key)).not.toHaveBeenCalled();
    expect(press(input, key, true, { defaultPrevented: true })).not.toHaveBeenCalled();
    expect(press(input, key, true, { isComposing: true })).not.toHaveBeenCalled();
    expect(press(body, key, false)).not.toHaveBeenCalled();
  }
  expect(close).not.toHaveBeenCalled();
  controls.length = 0;
  expect(press(body, 'Tab')).toHaveBeenCalledOnce();
  expect(panel.focus).toHaveBeenCalledOnce();
  expect(press(body, 'Escape')).toHaveBeenCalledOnce();
  expect(press(panel, 'Escape', false)).toHaveBeenCalledOnce();
  expect(close).toHaveBeenCalledTimes(2);
});
