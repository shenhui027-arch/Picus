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
  const lastCoalesceKey = useRef<string | null>(null);

  const record = useCallback((next: T, coalesceKey?: string) => {
    setState(current => {
      const shouldCoalesce = Boolean(coalesceKey && lastCoalesceKey.current === coalesceKey);
      lastCoalesceKey.current = coalesceKey ?? null;
      return pushHistory(current, next, { limit, coalesce: shouldCoalesce });
    });
  }, [limit]);

  const breakCoalesce = useCallback(() => {
    lastCoalesceKey.current = null;
  }, []);

  const undo = useCallback((): T | null => {
    lastCoalesceKey.current = null;
    let restored: T | null = null;
    setState(current => {
      if (current.past.length === 0) return current;
      const next = undoHistory(current);
      restored = next.present;
      return next;
    });
    return restored;
  }, []);

  const redo = useCallback((): T | null => {
    lastCoalesceKey.current = null;
    let restored: T | null = null;
    setState(current => {
      if (current.future.length === 0) return current;
      const next = redoHistory(current);
      restored = next.present;
      return next;
    });
    return restored;
  }, []);

  const reset = useCallback((next: T) => {
    lastCoalesceKey.current = null;
    setState(createHistory(next));
  }, []);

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
