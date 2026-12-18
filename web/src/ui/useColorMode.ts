import { useSyncExternalStore } from 'react';

// A single subscription for canvas charts and diagram renderers. DOM controls
// already inherit the palette through CSS. Ignore unrelated page style changes.
const listeners = new Set<() => void>();
let observer: MutationObserver | undefined;

function subscribe(notify: () => void) {
  listeners.add(notify);
  if (!observer) {
    observer = new MutationObserver(() => { for (const listener of listeners) listener(); });
    observer.observe(document.documentElement, { attributes: true, attributeFilter: ['data-theme', 'style', 'class'] });
  }
  return () => {
    listeners.delete(notify);
    if (!listeners.size) {
      observer?.disconnect();
      observer = undefined;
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
