import { useCallback, useSyncExternalStore } from 'react';
import { useMe } from '../../../lib/session';
import { sanitizeNoExecute } from './paste';

/**
 * A command the person keeps at hand. Choosing one types it at the prompt and stops there: it never
 * carries a line break, so nothing runs until the person presses Enter themselves.
 * Kept per signed-in user in this browser, like the terminal's appearance.
 */
export interface Snippet {
  id: string;
  name: string;
  command: string;
}

export const snippetLimits = { count: 200, name: 60, command: 2000 };

const version = 1;
const storageKey = (user: string) => `picus.terminal.snippets.v${version}.${user}`;

/** What a command field may hold: one line, since a snippet is typed and not run. */
export function oneLine(text: string): string {
  return sanitizeNoExecute(text).replace(/\t/g, ' ');
}

/** The snippet as it is stored, or null when it has nothing to type. */
export function cleanSnippet(raw: { id?: unknown; name?: unknown; command?: unknown }): Snippet | null {
  if (typeof raw.command !== 'string') return null;
  const command = oneLine(raw.command).trim().slice(0, snippetLimits.command);
  if (!command) return null;
  const name = (typeof raw.name === 'string' ? oneLine(raw.name).trim() : '').slice(0, snippetLimits.name);
  const id = typeof raw.id === 'string' && raw.id ? raw.id : newSnippetId();
  return { id, name, command };
}

let counter = 0;
export function newSnippetId(): string {
  return `s${Date.now().toString(36)}${(++counter).toString(36)}`;
}

/** Keeps only valid entries, so an old or edited value cannot break the palette. */
export function sanitizeSnippets(raw: unknown): Snippet[] {
  if (!Array.isArray(raw)) return [];
  const seen = new Set<string>();
  const out: Snippet[] = [];
  for (const item of raw) {
    if (!item || typeof item !== 'object') continue;
    const snippet = cleanSnippet(item as Record<string, unknown>);
    if (!snippet) continue;
    if (seen.has(snippet.id)) snippet.id = newSnippetId();
    seen.add(snippet.id);
    out.push(snippet);
    if (out.length >= snippetLimits.count) break;
  }
  return out;
}

/** What the lists show for a snippet: its name, or the command when it has none. */
export const snippetTitle = (snippet: Snippet) => snippet.name || snippet.command;

// One cached value per key, so useSyncExternalStore sees a stable snapshot.
const cache = new Map<string, Snippet[]>();
const listeners = new Set<() => void>();

function read(key: string): Snippet[] {
  let value = cache.get(key);
  if (!value) {
    let stored: unknown = null;
    try { stored = JSON.parse(localStorage.getItem(key) ?? 'null'); } catch { /* storage blocked or damaged */ }
    value = sanitizeSnippets(stored);
    cache.set(key, value);
  }
  return value;
}

function write(key: string, value: Snippet[]) {
  cache.set(key, value);
  try { localStorage.setItem(key, JSON.stringify(value)); } catch { /* storage blocked: the change still applies for this page */ }
  listeners.forEach(listener => listener());
}

function subscribe(listener: () => void) {
  // Another tab of this browser changed the list.
  const onStorage = (event: StorageEvent) => {
    if (!event.key || !cache.has(event.key)) return;
    cache.delete(event.key);
    listener();
  };
  listeners.add(listener);
  window.addEventListener('storage', onStorage);
  return () => {
    listeners.delete(listener);
    window.removeEventListener('storage', onStorage);
  };
}

/** The signed-in user's snippets, in their own order, and the ways to change them. */
export function useSnippets() {
  const me = useMe().data;
  const key = storageKey(me ? String(me.id) : 'anonymous');
  const snippets = useSyncExternalStore(subscribe, () => read(key));
  /** Adds the snippet, or replaces the one with its id. False when it is empty or the list is full. */
  const save = useCallback((draft: { id?: string; name: string; command: string }): boolean => {
    const snippet = cleanSnippet(draft);
    if (!snippet) return false;
    const current = read(key);
    if (current.some(item => item.id === snippet.id)) write(key, current.map(item => (item.id === snippet.id ? snippet : item)));
    else if (current.length >= snippetLimits.count) return false;
    else write(key, [...current, snippet]);
    return true;
  }, [key]);
  const remove = useCallback((id: string) => write(key, read(key).filter(item => item.id !== id)), [key]);
  /** Puts back a removed snippet where it was. */
  const restore = useCallback((snippet: Snippet, index: number) => {
    const current = read(key).filter(item => item.id !== snippet.id);
    if (current.length >= snippetLimits.count) return;
    current.splice(Math.min(index, current.length), 0, snippet);
    write(key, current);
  }, [key]);
  return { snippets, save, remove, restore };
}
