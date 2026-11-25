import { useCallback, useSyncExternalStore } from 'react';
import { useMe } from '../../../lib/session';
import { defaultScheme, fontStacks, schemes, type FontId } from './themes';

/** How the terminal looks and behaves; remembered per signed-in user in this browser. */
export interface TerminalSettings {
  fontSize: number;
  font: FontId;
  scheme: string;
  cursorStyle: 'block' | 'bar' | 'underline';
  cursorBlink: boolean;
  copyOnSelect: boolean;
  rightClickDirect: boolean;
  confirmMultiline: boolean;
  scrollback: number;
  /** Width of the files panel in pixels. */
  filesWidth: number;
}

export const defaults: TerminalSettings = {
  fontSize: 13,
  font: 'system',
  scheme: defaultScheme,
  cursorStyle: 'block',
  cursorBlink: true,
  copyOnSelect: true,
  rightClickDirect: false,
  confirmMultiline: true,
  scrollback: 10_000,
  filesWidth: 340,
};

export const fontSizes = { min: 9, max: 28 };
export const scrollbackOptions = [1_000, 5_000, 10_000, 20_000, 50_000];

const version = 1;
const storageKey = (user: string) => `picus.terminal.workspace.v${version}.${user}`;

/** Keeps only values that are still valid, so an old or edited entry cannot break the terminal. */
function sanitize(raw: unknown): TerminalSettings {
  const value = (raw && typeof raw === 'object' ? raw : {}) as Partial<Record<keyof TerminalSettings, unknown>>;
  const pick = <K extends keyof TerminalSettings>(key: K, ok: (v: unknown) => boolean): TerminalSettings[K] =>
    (ok(value[key]) ? value[key] : defaults[key]) as TerminalSettings[K];
  const bool = (v: unknown) => typeof v === 'boolean';
  return {
    fontSize: pick('fontSize', v => typeof v === 'number' && v >= fontSizes.min && v <= fontSizes.max),
    font: pick('font', v => fontStacks.some(font => font.id === v)),
    scheme: pick('scheme', v => schemes.some(item => item.id === v)),
    cursorStyle: pick('cursorStyle', v => v === 'block' || v === 'bar' || v === 'underline'),
    cursorBlink: pick('cursorBlink', bool),
    copyOnSelect: pick('copyOnSelect', bool),
    rightClickDirect: pick('rightClickDirect', bool),
    confirmMultiline: pick('confirmMultiline', bool),
    scrollback: pick('scrollback', v => scrollbackOptions.includes(v as number)),
    filesWidth: pick('filesWidth', v => typeof v === 'number' && v >= 240 && v <= 900),
  };
}

// One cached value per key, so useSyncExternalStore sees a stable snapshot.
const cache = new Map<string, TerminalSettings>();
const listeners = new Set<() => void>();

function read(key: string): TerminalSettings {
  let value = cache.get(key);
  if (!value) {
    let stored: unknown = null;
    try { stored = JSON.parse(localStorage.getItem(key) ?? 'null'); } catch { /* storage blocked or damaged */ }
    value = sanitize(stored);
    cache.set(key, value);
  }
  return value;
}

function write(key: string, value: TerminalSettings) {
  cache.set(key, value);
  try { localStorage.setItem(key, JSON.stringify(value)); } catch { /* storage blocked: the change still applies for this page */ }
  listeners.forEach(listener => listener());
}

const subscribe = (listener: () => void) => {
  listeners.add(listener);
  return () => { listeners.delete(listener); };
};

/** The settings of the signed-in user and a function that changes some of them. */
export function useTerminalSettings() {
  const me = useMe().data;
  const key = storageKey(me ? String(me.id) : 'anonymous');
  const settings = useSyncExternalStore(subscribe, () => read(key));
  const update = useCallback((change: Partial<TerminalSettings> | ((current: TerminalSettings) => Partial<TerminalSettings>)) => {
    const current = read(key);
    write(key, sanitize({ ...current, ...(typeof change === 'function' ? change(current) : change) }));
  }, [key]);
  const reset = useCallback(() => write(key, { ...defaults, filesWidth: read(key).filesWidth }), [key]);
  return { settings, update, reset };
}
