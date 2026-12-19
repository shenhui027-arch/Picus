import { useEffect, useLayoutEffect, useRef, useState, type AnimationEvent, type CSSProperties, type RefObject } from 'react';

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

type IndicatorBox = { left: number; top: number; width: number; height: number };

const sameBox = (a: IndicatorBox, b: IndicatorBox) =>
  a.left === b.left && a.top === b.top && a.width === b.width && a.height === b.height;

/** Where each named strip's marker was when it went away, so a strip the page rebuilds picks up from there. */
const lastPlaces = new Map<string, { box: IndicatorBox; at: number }>();
const CARRY_OVER_MS = 1500;

/**
 * Where the selected item of a strip sits (`selector` finds it inside `container`), for a marker that
 * slides from the old choice to the new one. The first placement lands without moving; later ones
 * travel. A strip with a `name` that the page rebuilds on a switch (a tab kept in the address) starts
 * from where its previous copy left the marker. It follows the item as the strip resizes or loads its
 * font. `container` must be the marker's positioned parent.
 */
export function useActiveIndicator(container: RefObject<HTMLElement | null>, selector: string, name?: string) {
  const [box, setBox] = useState<IndicatorBox | null>(null);
  const placed = useRef(false);
  const current = useRef<IndicatorBox | null>(null);

  useLayoutEffect(() => {
    const el = container.current;
    if (!el) return;
    let first = true;
    let carryFrame = 0;
    let measureFrame = 0;
    const measure = () => {
      const active = el.querySelector<HTMLElement>(selector);
      const next = active
        ? { left: active.offsetLeft, top: active.offsetTop, width: active.offsetWidth, height: active.offsetHeight }
        : null;
      if (first) {
        first = false;
        const before = name ? lastPlaces.get(name) : undefined;
        if (before && next && performance.now() - before.at < CARRY_OVER_MS && !sameBox(before.box, next)) {
          current.current = before.box;
          setBox(before.box);
          carryFrame = requestAnimationFrame(() => {
            carryFrame = requestAnimationFrame(() => {
              placed.current = true;
              current.current = next;
              setBox(next);
            });
          });
          return;
        }
      }
      current.current = next;
      setBox(prev => (prev && next && sameBox(prev, next) ? prev : next));
    };
    const scheduleMeasure = () => {
      if (measureFrame) return;
      measureFrame = requestAnimationFrame(() => {
        measureFrame = 0;
        measure();
      });
    };
    measure();
    const mutations = new MutationObserver(scheduleMeasure);
    mutations.observe(el, { subtree: true, childList: true, attributes: true, attributeFilter: ['data-state', 'aria-checked'] });
    const sizes = typeof ResizeObserver === 'undefined' ? null : new ResizeObserver(scheduleMeasure);
    sizes?.observe(el);
    for (const child of Array.from(el.children)) sizes?.observe(child);
    let live = true;
    void document.fonts?.ready.then(() => { if (live) scheduleMeasure(); });
    return () => {
      live = false;
      cancelAnimationFrame(carryFrame);
      cancelAnimationFrame(measureFrame);
      mutations.disconnect();
      sizes?.disconnect();
      if (name && current.current) lastPlaces.set(name, { box: current.current, at: performance.now() });
    };
  }, [container, selector, name]);

  const animate = placed.current;
  useEffect(() => {
    if (box) placed.current = true;
  }, [box]);

  const style: CSSProperties | undefined = box
    ? { transform: `translate(${box.left}px, ${box.top}px)`, width: box.width, height: box.height }
    : undefined;
  return { box, style, animate };
}

/** `relative` unless the caller already positions the strip (a sticky tab bar): the marker needs a positioned parent. */
export function anchorFor(className?: string): string {
  return /(^|\s)(sticky|absolute|fixed|relative)(\s|$)/.test(className ?? '') ? '' : 'relative';
}
