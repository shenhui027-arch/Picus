import { createContext, useCallback, useContext, useMemo, useSyncExternalStore, type KeyboardEvent, type MouseEvent, type ReactNode } from 'react';

export type ChartItem = {
  /** A pinned document can resolve selections from coordinates instead of browser samples. */
  origin?: { id: number; version: number; key: string };
  slice?: { field: 'rows' | 'marks' | 'series'; rows: number[] };
  key: string;
  label: string;
  detail: string;
  range?: readonly [number, number];
  pointKeys?: readonly string[];
  /** Axis values only count as timestamps when explicitly declared. */
  axis?: 'time' | 'category';
  unit?: string;
  timezone?: string;
  filters?: Readonly<Record<string, string>>;
  samples?: readonly { series: string; key?: string; at?: number; value: number | null; unit?: string }[];
};
type ChartCapture = {
  captured_ms: number;
  subject?: { kind: string; id: string; name: string; from?: string; to?: string };
};
type Action = { label: string; run: () => void };
type Entry = { source: string; item: ChartItem; action?: Action; capture?: ChartCapture };

const empty: ChartItem[] = [];
const noop = () => () => {};
const noItems = () => empty;

// Keep snapshots, not live queries. Polling or changing a metric tab must not rewrite a selection.
export function createSelection(limit: number, capture?: () => ChartCapture) {
  const listeners = new Set<() => void>();
  let all: Entry[] = [];
  const groups = new Map<string, ChartItem[]>();
  const history: Entry[][] = [];
  const publish = (next: Entry[], source?: string, remember = true) => {
    if (remember) {
      history.push(all);
      if (history.length > limit) history.shift();
    }
    all = next;
    if (source === undefined) {
      groups.clear();
      for (const { source: id, item } of next) groups.set(id, [...(groups.get(id) ?? []), item]);
    }
    else groups.set(source, next.filter(e => e.source === source).map(e => e.item));
    listeners.forEach(fn => fn());
  };
  return {
    subscribe(fn: () => void) { listeners.add(fn); return () => { listeners.delete(fn); }; },
    snapshot: () => all,
    items: (source: string) => groups.get(source) ?? empty,
    // A button passes its click event as the first argument. Never overload clear-all with a source.
    clear() {
      history.length = 0;
      if (all.length) publish([], undefined, false);
    },
    clearSource(source: string) {
      if (groups.has(source)) publish(all.filter(e => e.source !== source), source);
    },
    select(source: string, item: ChartItem, append = false, action?: Action) {
      const keep = all.filter(e => e.source !== source || (append && e.item.key !== item.key));
      if (append && keep.length !== all.length) publish(keep, source);
      else if (keep.length < limit) {
        // Copy chart values, never retain mutable series objects owned by a polling view.
        publish([...keep, { source, item: structuredClone(item), action, capture: capture?.() }], source);
      }
    },
    canUndo: () => history.length > 0,
    undo() {
      const previous = history.pop();
      if (previous) publish(previous, undefined, false);
    },
  };
}

type Selection = ReturnType<typeof createSelection>;
const Context = createContext<Selection | null>(null);

export function useChartPick(source: string) {
  const store = useContext(Context);
  const read = useCallback(() => store?.items(source) ?? empty, [store, source]);
  const items = useSyncExternalStore(store?.subscribe ?? noop, read, noItems);
  const select = useCallback((item: ChartItem, append?: boolean, action?: Action) =>
    store?.select(source, item, append, action), [store, source]);
  const clear = useCallback(() => store?.clearSource(source), [store, source]);
  return useMemo(() => ({ select, clear, items, enabled: !!store }), [select, clear, items, store]);
}

export type ChartControls = { canUndo: boolean; entries: readonly Entry[]; clear: () => void; undo: () => void };
function Controls({ store, render }: { store: Selection; render: (state: ChartControls) => ReactNode }) {
  const entries = useSyncExternalStore(store.subscribe, store.snapshot, store.snapshot);
  return entries.length ? render({ entries, canUndo: store.canUndo(), clear: store.clear, undo: store.undo }) : null;
}

/** Scope changes drop transient selections without remounting the host route. */
export function ChartSelectionProvider({ scope, limit, children, renderControls, capture }: {
  capture?: () => ChartCapture;
  scope: string; limit: number; children: ReactNode; renderControls: (state: ChartControls) => ReactNode;
}) {
  const store = useMemo(() => createSelection(limit, capture), [scope, limit, capture]);
  return <Context.Provider value={store}>{children}<Controls store={store} render={renderControls} /></Context.Provider>;
}

export function useChartMark(subject?: string, source = subject) {
  const pick = useChartPick('mark:' + source);
  return (key: string, detail: string) => {
    if (!subject || !pick.enabled) return {};
    function activate(e: MouseEvent | KeyboardEvent) {
      e.preventDefault();
      e.stopPropagation();
      pick.select({ key, label: subject + (key === subject ? '' : ' · ' + key), detail }, e.shiftKey);
    }
    const selected = pick.items.some(item => item.key === key);
    return {
      role: 'button', tabIndex: 0, 'aria-label': subject + ' · ' + detail, 'aria-pressed': selected,
      onClick: activate,
      onKeyDown(e: KeyboardEvent) { if (e.key === 'Enter' || e.key === ' ') activate(e); },
      onContextMenu(e: MouseEvent) {
        if (!e.altKey) return;
        e.preventDefault(); e.stopPropagation(); pick.clear();
      },
    };
  };
}
