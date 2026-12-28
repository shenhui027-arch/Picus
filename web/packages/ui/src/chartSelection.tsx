import { createContext, useCallback, useContext, useLayoutEffect, useMemo, useState, useSyncExternalStore, type KeyboardEvent, type MouseEvent, type ReactNode } from 'react';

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
export type ChartCapture = {
  captured_ms: number;
  subject?: { kind: string; id: string; name: string; from?: string; to?: string };
};
type Action = { label: string; run: () => void; owner?: symbol };
type Entry = { scope?: string; source: string; item: ChartItem; action?: Action; capture?: ChartCapture };

const empty: ChartItem[] = [];
const noop = () => () => {};
const noItems = () => empty;

function group(scope: string | undefined, source: string, subject?: ChartCapture['subject']) {
  return JSON.stringify([scope, source, subject?.kind, subject?.id]);
}

// Keep snapshots, not live queries. Polling or changing a metric tab must not rewrite a selection.
export function createSelection(limit: number, capture?: () => ChartCapture) {
  const listeners = new Set<() => void>();
  let all: Entry[] = [];
  const groups = new Map<string, ChartItem[]>();
  const history: Entry[][] = [];
  const keyOf = (e: Entry) => group(e.scope, e.source, e.capture?.subject);
  const publish = (next: Entry[], changed?: string, remember = true) => {
    if (remember) {
      history.push(all);
      if (history.length > limit) history.shift();
    }
    all = next;
    if (changed === undefined) groups.clear();
    else groups.delete(changed);
    for (const entry of next) {
      const id = keyOf(entry);
      if (changed === undefined || changed === id) groups.set(id, [...(groups.get(id) ?? []), entry.item]);
    }
    listeners.forEach(fn => fn());
  };
  function clear() {
    if (!all.length && !history.length) return;
    history.length = 0;
    publish([], undefined, false);
  }
  return {
    subscribe(fn: () => void) { listeners.add(fn); return () => { listeners.delete(fn); }; },
    snapshot: () => all,
    items: (source: string, scope?: string, read = capture) => groups.get(group(scope, source, read?.().subject)) ?? empty,
    // Only a completed handoff or a dismissed undo affordance forgets history.
    clear,
    clearAll() {
      if (all.length) publish([]);
      else clear();
    },
    remove(entry: Entry) {
      if (all.includes(entry)) publish(all.filter(e => e !== entry), keyOf(entry));
    },
    accept(batch: readonly Entry[]) {
      // The drawer may load after the user selected more items, even the same key again.
      const same = (a: readonly Entry[] | undefined, b: readonly Entry[]) => a?.length === b.length && b.every((e, i) => a[i] === e);
      if (same(all, batch)) return clear();
      const sent = new Set(batch);
      const pending = (entries: Entry[]) => entries.filter(e => !sent.has(e));
      const start = history.findIndex(entries => same(entries, batch));
      const edits = history.splice(0).slice(Math.max(0, start));
      for (const edit of edits) {
        const remaining = pending(edit);
        if (!same(history.at(-1), remaining)) history.push(remaining);
      }
      const next = pending(all);
      if (same(history.at(-1), next)) history.pop();
      publish(next, undefined, false);
    },
    clearSource(source: string, scope?: string, read = capture) {
      const id = group(scope, source, read?.().subject);
      if (groups.has(id)) publish(all.filter(e => keyOf(e) !== id), id);
    },
    select(source: string, item: ChartItem, append = false, action?: Action, scope?: string, read = capture) {
      const snapshot = read?.();
      const id = group(scope, source, snapshot?.subject);
      const existing = all.find(e => keyOf(e) === id && e.item.key === item.key);
      if (existing) return publish(all.filter(e => e !== existing), id);
      const keep = append ? all : all.filter(e => keyOf(e) !== id);
      if (keep.length < limit) {
        const entry = { scope, source, item: structuredClone(item), action, capture: structuredClone(snapshot) };
        publish([...keep, entry], id);
      }
    },
    releaseActions(owner: symbol) {
      // Snapshots outlive charts, but a zoom callback must not outlive its mounted chart.
      let changed = false;
      for (const entries of [all, ...history]) {
        for (const entry of entries) {
          if (entry.action?.owner !== owner) continue;
          delete entry.action;
          if (entries === all) changed = true;
        }
      }
      if (changed) publish([...all], undefined, false);
    },
    canUndo: () => history.length > 0,
    undo() {
      const previous = history.pop();
      if (previous) publish(previous, undefined, false);
    },
  };
}

type Selection = ReturnType<typeof createSelection>;
type Workspace = { store: Selection; scope: string; disabled: boolean; delegate: () => () => void };
const Context = createContext<Workspace | null>(null);

/** A chart with its own result can bind gestures and highlights independently of the page subject. */
export function useChartPick(source: string, capture?: () => ChartCapture) {
  const context = useContext(Context);
  const store = context?.disabled ? undefined : context?.store;
  const scope = context?.scope;
  const read = useCallback(() => store?.items(source, scope, capture) ?? empty, [store, scope, source, capture]);
  const items = useSyncExternalStore(store?.subscribe ?? noop, read, noItems);
  const owner = useMemo(() => ({ token: Symbol(), hasAction: false }), [store, scope, source]);
  useLayoutEffect(() => () => {
    if (owner.hasAction) store?.releaseActions(owner.token);
  }, [store, owner]);
  const select = useCallback((item: ChartItem, append?: boolean, action?: Action) => {
    if (action) owner.hasAction = true;
    store?.select(source, item, append, action && { ...action, owner: owner.token }, scope, capture);
  }, [store, scope, source, owner, capture]);
  const clear = useCallback(() => store?.clearSource(source, scope, capture), [store, scope, source, capture]);
  return useMemo(() => ({ select, clear, items, enabled: !!store }), [select, clear, items, store]);
}

export type ChartControls = {
  canUndo: boolean; entries: readonly Entry[]; clear: () => void; undo: () => void;
  remove: (entry: Entry) => void; accept: (entries: readonly Entry[]) => void;
};
function Controls({ store, render }: { store: Selection; render: (state: ChartControls) => ReactNode }) {
  const entries = useSyncExternalStore(store.subscribe, store.snapshot, store.snapshot);
  const canUndo = store.canUndo();
  return entries.length || canUndo ? render({
    entries, canUndo, clear: store.clearAll, undo: store.undo, remove: store.remove, accept: store.accept,
  }) : null;
}

/** The outer workspace owns the selection. Nested scopes only change the source of new picks. */
export function ChartSelectionProvider({ scope, limit, children, renderControls, capture, localControls, disabled = false }: {
  capture?: () => ChartCapture;
  scope: string; limit: number; children: ReactNode; renderControls: (state: ChartControls) => ReactNode;
  localControls?: boolean; disabled?: boolean;
}) {
  const parent = useContext(Context);
  const inherited = parent?.store;
  const store = useMemo(() => inherited ?? createSelection(limit, capture), [inherited, limit, capture]);
  // A modal needs the same controls inside its focus boundary, only while mounted.
  const [delegates, setDelegates] = useState(0);
  const delegate = useCallback(() => {
    setDelegates(n => n + 1);
    return () => setDelegates(n => n - 1);
  }, []);
  const host = parent?.delegate;
  useLayoutEffect(() => localControls && host ? host() : undefined, [host, localControls]);
  const ownsControls = !parent || localControls;
  const inactive = disabled || !!parent?.disabled;
  const context = useMemo(() => ({ store, scope, disabled: inactive, delegate: ownsControls ? delegate : parent.delegate }),
    [store, scope, inactive, ownsControls, delegate, parent]);
  return <Context.Provider value={context}>
    {children}
    {ownsControls && !delegates && !inactive && <Controls store={store} render={renderControls} />}
  </Context.Provider>;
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
