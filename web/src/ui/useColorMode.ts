import { useSyncExternalStore } from 'react';

// Separate subscriptions so theme-mode controls ignore style mutations and
// charts ignore unrelated class toggles (e.g. `theme-switching`).
const modeListeners = new Set<() => void>();
const paletteListeners = new Set<() => void>();
let modeObserver: MutationObserver | undefined;
let paletteObserver: MutationObserver | undefined;
let lastPalette = '';

function notifyMode() {
  for (const listener of modeListeners) listener();
}

function notifyPalette() {
  const next = palette();
  if (next === lastPalette) return;
  lastPalette = next;
  for (const listener of paletteListeners) listener();
}

function onStorage(event: StorageEvent) {
  if (event.key !== 'picus.theme' && event.key !== null) return;
  const next = event.newValue === 'light' || event.newValue === 'dark'
    ? event.newValue
    : window.matchMedia?.('(prefers-color-scheme: light)').matches ? 'light' : 'dark';
  if (document.documentElement.dataset.theme !== next) {
    document.documentElement.dataset.theme = next;
    return;
  }
  notifyMode();
  notifyPalette();
}

function ensureStorage() {
  if (typeof window !== 'undefined' && modeListeners.size + paletteListeners.size === 1) {
    window.addEventListener('storage', onStorage);
  }
}

function releaseStorage() {
  if (typeof window !== 'undefined' && modeListeners.size + paletteListeners.size === 0) {
    window.removeEventListener('storage', onStorage);
  }
}

function subscribeMode(notify: () => void) {
  modeListeners.add(notify);
  if (!modeObserver) {
    modeObserver = new MutationObserver(notifyMode);
    modeObserver.observe(document.documentElement, { attributes: true, attributeFilter: ['data-theme'] });
  }
  ensureStorage();
  return () => {
    modeListeners.delete(notify);
    if (!modeListeners.size) {
      modeObserver?.disconnect();
      modeObserver = undefined;
    }
    releaseStorage();
  };
}

function subscribePalette(notify: () => void) {
  paletteListeners.add(notify);
  if (!paletteObserver) {
    lastPalette = palette();
    paletteObserver = new MutationObserver(notifyPalette);
    paletteObserver.observe(document.documentElement, { attributes: true, attributeFilter: ['data-theme', 'style'] });
  }
  ensureStorage();
  return () => {
    paletteListeners.delete(notify);
    if (!paletteListeners.size) {
      paletteObserver?.disconnect();
      paletteObserver = undefined;
      lastPalette = '';
    }
    releaseStorage();
  };
}

const dark = () => 'dark' as const;
function mode() {
  return document.documentElement.dataset.theme === 'light' ? 'light' : 'dark';
}

function palette() {
  const root = document.documentElement;
  const overrides = root.style.cssText.split(';').filter(rule => rule.trimStart().startsWith('--picus-'));
  return [mode(), ...overrides].join(';');
}

export function useColorMode() {
  return useSyncExternalStore(subscribeMode, mode, dark);
}

/** Recompute JS colors on both theme changes and runtime token overrides. */
export function usePaletteKey() {
  return useSyncExternalStore(subscribePalette, palette, dark);
}
