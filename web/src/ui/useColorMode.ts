import { useSyncExternalStore } from 'react';

// A single subscription for canvas charts and diagram renderers. DOM controls
// already inherit the palette through CSS. Ignore unrelated page style changes.
const listeners = new Set<() => void>();
let observer: MutationObserver | undefined;

function onStorage(event: StorageEvent) {
  if (event.key !== 'picus.theme' && event.key !== null) return;
  const next = event.newValue === 'light' || event.newValue === 'dark'
    ? event.newValue
    : window.matchMedia?.('(prefers-color-scheme: light)').matches ? 'light' : 'dark';
  if (document.documentElement.dataset.theme !== next) {
    document.documentElement.dataset.theme = next;
    return;
  }
  for (const listener of listeners) listener();
}

function subscribe(notify: () => void) {
  listeners.add(notify);
  if (!observer) {
    observer = new MutationObserver(() => { for (const listener of listeners) listener(); });
    observer.observe(document.documentElement, { attributes: true, attributeFilter: ['data-theme', 'style', 'class'] });
    if (typeof window !== 'undefined') window.addEventListener('storage', onStorage);
  }
  return () => {
    listeners.delete(notify);
    if (!listeners.size) {
      observer?.disconnect();
      observer = undefined;
      if (typeof window !== 'undefined') window.removeEventListener('storage', onStorage);
    }
  };
}

const dark = () => 'dark' as const;
function mode() {
  return document.documentElement.dataset.theme === 'light' ? 'light' : 'dark';
}

function palette() {
  const root = document.documentElement;
  const classes = [...root.classList].filter(name => name !== 'theme-switching').sort().join(' ');
  const overrides = root.style.cssText.split(';').filter(rule => rule.trimStart().startsWith('--picus-'));
  return [mode(), classes, ...overrides].join(';');
}

export function useColorMode() {
  return useSyncExternalStore(subscribe, mode, dark);
}

/** Recompute JS colors on both theme changes and runtime token overrides. */
export function usePaletteKey() {
  return useSyncExternalStore(subscribe, palette, dark);
}
