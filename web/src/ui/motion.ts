import { useEffect, useRef, useState, type AnimationEvent } from 'react';

/**
 * Ids that showed up after the list first rendered: those rows animate in, the ones that were
 * there from the start do not (no entrance animation on a whole list). Pass `undefined` while the
 * list is still loading, so the rows it loads with count as there from the start.
 */
export function useArrivals<K extends number | string>(ids: K[] | undefined) {
  const seen = useRef<Set<K> | null>(null);
  if (seen.current === null && ids) seen.current = new Set(ids);
  useEffect(() => {
    if (!ids || !seen.current) return;
    for (const id of ids) seen.current.add(id);
  }, [ids]);
  return (id: K) => !!seen.current && !seen.current.has(id);
}

/**
 * Rows that are leaving: `leave(id, then)` plays `ui-leave` on the row, and once it ends the row is
 * hidden and `then` runs (the request that removes it). `restore` shows it again if that failed.
 */
export function useLeaving() {
  const callbacks = useRef(new Map<number, () => void>());
  const [leaving, setLeaving] = useState<Set<number>>(new Set());
  const [hidden, setHidden] = useState<Set<number>>(new Set());
  return {
    leave: (id: number, then: () => void) => {
      callbacks.current.set(id, then);
      setLeaving(current => new Set(current).add(id));
    },
    restore: (id: number) => setHidden(current => { const next = new Set(current); next.delete(id); return next; }),
    isHidden: (id: number) => hidden.has(id),
    rowProps: (id: number) =>
      leaving.has(id)
        ? {
            className: 'ui-leave',
            onAnimationEnd: (event?: AnimationEvent<HTMLElement>) => {
              if (event && (event.target !== event.currentTarget || event.animationName !== 'ui-leave')) return;
              const then = callbacks.current.get(id);
              if (!then) return;
              callbacks.current.delete(id);
              setLeaving(current => { const next = new Set(current); next.delete(id); return next; });
              setHidden(current => new Set(current).add(id));
              then();
            },
          }
        : {},
  };
}
