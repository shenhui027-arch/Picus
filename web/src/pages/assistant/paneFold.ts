import { useSyncExternalStore } from 'react';

/**
 * Whether the conversation pane is folded away. Kept per browser; storage that is blocked or
 * cleared simply starts it open.
 */
const storageKey = 'picus.assistant.paneOpen';

function stored() {
  try {
    return localStorage.getItem(storageKey) !== '1';
  } catch {
    return true;
  }
}

let folded = stored();
const listeners = new Set<() => void>();

export const paneFold = {
  open() {
    if (!folded) return;
    folded = false;
    try {
      localStorage.setItem(storageKey, '1');
    } catch {
      // Not remembered past this page; it still opens.
    }
    for (const listener of listeners) listener();
  },
  toggle() {
    folded = !folded;
    try {
      localStorage.setItem(storageKey, folded ? '0' : '1');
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

export const usePaneFolded = () => useSyncExternalStore(subscribe, () => folded);

// Below this the conversation gets too little room beside the pane: the pane becomes a drawer.
const narrowQuery = '(width < 64rem)';
function subscribeNarrow(onChange: () => void) {
  const media = window.matchMedia(narrowQuery);
  media.addEventListener('change', onChange);
  return () => media.removeEventListener('change', onChange);
}
export const usePaneNarrow = () => useSyncExternalStore(subscribeNarrow, () => window.matchMedia(narrowQuery).matches);

/** The pane's width; its content keeps it while the pane folds, so nothing reflows on the way. */
export const paneWidth = 'w-[264px]';
