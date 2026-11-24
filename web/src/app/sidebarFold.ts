import { useEffect, useSyncExternalStore } from 'react';
import type { NavGroupKey } from './nav';

/**
 * Whether the sidebar is folded to its rail of icons. Kept per browser; storage that is blocked or
 * cleared simply starts it open.
 */
const storageKey = 'picus.sidebar.folded';

function stored() {
  try {
    return localStorage.getItem(storageKey) === '1';
  } catch {
    return false;
  }
}

let folded = stored();
const listeners = new Set<() => void>();

export const sidebarFold = {
  toggle() {
    folded = !folded;
    try {
      localStorage.setItem(storageKey, folded ? '1' : '0');
    } catch {
      // Not remembered past this page; it still folds.
    }
    for (const listener of listeners) listener();
  },
};

function subscribe(onChange: () => void) {
  listeners.add(onChange);
  return () => listeners.delete(onChange);
}

export const useSidebarFolded = () => useSyncExternalStore(subscribe, () => folded);

export const isMac = typeof navigator !== 'undefined' && /Mac|iPhone|iPad/.test(navigator.userAgent);
export const foldShortcut = isMac ? 'Meta+B' : 'Control+B';
export const searchShortcut = isMac ? '⌘K' : 'Ctrl+K';

const groupsStorageKey = 'picus.sidebar.groups';
const defaultGroups: Record<NavGroupKey, boolean> = {
  assistant: false,
  observe: false,
  assets: false,
  automation: false,
};

function loadGroups(): Record<NavGroupKey, boolean> {
  try {
    const raw = localStorage.getItem(groupsStorageKey);
    if (!raw) return { ...defaultGroups };
    const parsed = JSON.parse(raw) as Record<string, unknown>;
    return {
      assistant: typeof parsed.assistant === 'boolean' ? parsed.assistant : defaultGroups.assistant,
      observe: typeof parsed.observe === 'boolean' ? parsed.observe : defaultGroups.observe,
      assets: typeof parsed.assets === 'boolean' ? parsed.assets : defaultGroups.assets,
      automation: typeof parsed.automation === 'boolean' ? parsed.automation : defaultGroups.automation,
    };
  } catch {
    return { ...defaultGroups };
  }
}

let expandedGroups = loadGroups();
const groupListeners = new Set<() => void>();

function saveGroups() {
  try {
    localStorage.setItem(groupsStorageKey, JSON.stringify(expandedGroups));
  } catch {
    // Storage unavailable; expansion stays in memory for this session.
  }
  for (const listener of groupListeners) listener();
}

export const navGroups = {
  toggle(key: NavGroupKey) {
    expandedGroups = { ...expandedGroups, [key]: !expandedGroups[key] };
    saveGroups();
  },
  ensureExpanded(key: NavGroupKey) {
    if (expandedGroups[key]) return;
    expandedGroups = { ...expandedGroups, [key]: true };
    saveGroups();
  },
};

function subscribeGroups(onChange: () => void) {
  groupListeners.add(onChange);
  return () => groupListeners.delete(onChange);
}

export const useExpandedGroups = () => useSyncExternalStore(subscribeGroups, () => expandedGroups);

/** Ctrl+B (⌘B) folds and unfolds the sidebar, except where the keys mean something else: text being edited, the terminal, a dialog. */
export function useFoldShortcut(enabled: boolean) {
  useEffect(() => {
    if (!enabled) return;
    function onKey(event: KeyboardEvent) {
      if (event.defaultPrevented || event.isComposing || event.shiftKey || event.altKey || event.repeat) return;
      if (event.key.toLowerCase() !== 'b' && event.code !== 'KeyB') return;
      if (!(isMac ? event.metaKey && !event.ctrlKey : event.ctrlKey && !event.metaKey)) return;
      const target = event.target as HTMLElement | null;
      if (target?.closest?.('input, textarea, select, [contenteditable=""], [contenteditable="true"], .xterm, .cm-editor, .monaco-editor')) return;
      if (document.body.style.pointerEvents === 'none') return;
      event.preventDefault();
      sidebarFold.toggle();
    }
    window.addEventListener('keydown', onKey);
    return () => window.removeEventListener('keydown', onKey);
  }, [enabled]);
}
