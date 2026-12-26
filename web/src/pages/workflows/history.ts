import { useCallback, useRef, useState } from 'react';

export interface HistoryState<T> {
  past: T[];
  present: T;
  future: T[];
}

const DEFAULT_LIMIT = 60;

/** Pure immutable history operations so undo/redo behavior is deterministic and easy to test. */
export function createHistory<T>(initial: T): HistoryState<T> {
  return { past: [], present: initial, future: [] };
}

export function pushHistory<T>(
  state: HistoryState<T>,
  next: T,
  options?: { limit?: number; coalesce?: boolean; equal?: (a: T, b: T) => boolean },
): HistoryState<T> {
  const limit = options?.limit ?? DEFAULT_LIMIT;
  if (options?.equal?.(state.present, next)) return state;
  if (options?.coalesce && state.past.length > 0) {
    // Replace present without adding another past entry (e.g., continuous drag moves).
    return { past: state.past, present: next, future: [] };
  }
  const past = state.past.length >= limit ? [...state.past.slice(state.past.length - limit + 1), state.present] : [...state.past, state.present];
  return { past, present: next, future: [] };
}

export function undoHistory<T>(state: HistoryState<T>): HistoryState<T> {
  if (state.past.length === 0) return state;
  const previous = state.past[state.past.length - 1];
  return {
    past: state.past.slice(0, -1),
    present: previous,
    future: [state.present, ...state.future],
  };
}

export function redoHistory<T>(state: HistoryState<T>): HistoryState<T> {
  if (state.future.length === 0) return state;
  const [next, ...rest] = state.future;
  return {
    past: [...state.past, state.present],
    present: next,
    future: rest,
  };
}

/**
 * React hook managing an undo/redo stack with optional coalescing key (for dragging cards or notes
 * so a continuous drag gesture becomes a single undo step).
 */
export function useHistoryStack<T>(initial: T, limit = DEFAULT_LIMIT) {
  const [state, setState] = useState<HistoryState<T>>(() => createHistory(initial));
  // Canvas callbacks can arrive in one React batch. Move the cursor immediately so
  // callers can restore the returned snapshot without waiting for a render.
  const cursor = useRef(state);
  const lastCoalesceKey = useRef<string | null>(null);
  const commit = useCallback((next: HistoryState<T>) => {
    cursor.current = next;
    setState(next);
  }, []);

  const record = useCallback((next: T, coalesceKey?: string) => {
    const coalesce = Boolean(coalesceKey && lastCoalesceKey.current === coalesceKey);
    lastCoalesceKey.current = coalesceKey ?? null;
    commit(pushHistory(cursor.current, next, { limit, coalesce }));
  }, [commit, limit]);

  const breakCoalesce = useCallback(() => {
    lastCoalesceKey.current = null;
  }, []);

  const undo = useCallback((): T | null => {
    lastCoalesceKey.current = null;
    const next = undoHistory(cursor.current);
    if (next === cursor.current) return null;
    commit(next);
    return next.present;
  }, [commit]);

  const redo = useCallback((): T | null => {
    lastCoalesceKey.current = null;
    const next = redoHistory(cursor.current);
    if (next === cursor.current) return null;
    commit(next);
    return next.present;
  }, [commit]);

  const reset = useCallback((next: T) => {
    lastCoalesceKey.current = null;
    commit(createHistory(next));
  }, [commit]);

  return {
    present: state.present,
    canUndo: state.past.length > 0,
    canRedo: state.future.length > 0,
    pastCount: state.past.length,
    futureCount: state.future.length,
    record,
    breakCoalesce,
    undo,
    redo,
    reset,
  };
}
