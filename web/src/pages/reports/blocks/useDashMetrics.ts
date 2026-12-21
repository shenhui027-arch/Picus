import { useCallback, useEffect, useLayoutEffect, useMemo, useRef, useState, type RefObject } from 'react';
import { flushSync } from 'react-dom';
import { dashTier, type DashMetrics } from './dashLayout';
import type { ResolvedBlock } from '../types';

/** Height a card needs for its own content, with whatever its row stretched it by taken back out. */
function naturalCardHeight(card: HTMLElement): number {
  const natural = card.querySelector<HTMLElement>(':scope > [data-dash-body] > [data-dash-natural]');
  const body = natural?.parentElement;
  if (!natural || !body) return card.offsetHeight;
  const style = getComputedStyle(body);
  const inner = body.clientHeight - parseFloat(style.paddingTop) - parseFloat(style.paddingBottom);
  return card.offsetHeight - Math.max(0, inner - natural.offsetHeight);
}

// Sub-pixel rounding and font swaps move a card by a few px; that must not shuffle rows.
const MEASURE_NOISE_PX = 6;
// Estimates for cards not drawn yet follow the container width in steps, not on every pixel of a drag.
const WIDTH_STEP_PX = 24;
// Height-driven re-layouts allowed per width step. A re-layout can change the page height, a scrollbar
// can come or go with it and move every height again; the budget ends such a loop on a stable layout.
const RELAYOUT_BUDGET = 6;
const RELAYOUT_QUIET_MS = 400;

/**
 * Measures the dashboard: its container width, and the natural height of every card at the span
 * it is drawn at. The packer works from these, so rows follow what is on screen rather than a
 * guess, and re-pack when the container is resized or a card grows (a chart loads, a row opens).
 */
export function useDashMetrics(
  rootRef: RefObject<HTMLElement | null>,
  enabled: boolean,
  blocks: readonly ResolvedBlock[],
): { metrics: DashMetrics | undefined; explicit: boolean; observe: () => (() => void) | undefined } {
  const heights = useRef(new Map<string, number>());
  const budget = useRef(RELAYOUT_BUDGET);
  const widthRef = useRef<number | null>(null);
  const lastRelayout = useRef(0);
  const touched = useRef(false);
  const [state, setState] = useState<{ width: number; version: number } | null>(null);

  // Heights belong to the content they were measured on.
  useLayoutEffect(() => {
    heights.current = new Map();
    budget.current = RELAYOUT_BUDGET;
    touched.current = false;
  }, [blocks]);

  const measure = useCallback((beforePaint = false) => {
    const root = rootRef.current;
    if (!root) return;
    const width = root.clientWidth;
    if (width === 0) return;
    // An observer reports between layout and paint: committing there keeps a half-arranged frame off screen.
    const commit = (update: () => void) => (beforePaint ? flushSync(update) : update());
    const tier = dashTier(width);
    let changed = false;
    if (tier !== 'narrow') {
      root.querySelectorAll<HTMLElement>('[data-dash-span]').forEach(card => {
        const id = `${tier}:${card.dataset.blockKey}:${card.dataset.dashSpan}`;
        const height = naturalCardHeight(card);
        const known = heights.current.get(id);
        if (known === undefined || Math.abs(known - height) > MEASURE_NOISE_PX) {
          heights.current.set(id, height);
          changed = true;
        }
      });
    }
    const last = widthRef.current;
    const moved = last === null || dashTier(last) !== tier || Math.abs(last - width) >= WIDTH_STEP_PX;
    if (moved) {
      widthRef.current = width;
      budget.current = RELAYOUT_BUDGET;
      touched.current = false;
      commit(() => setState(prev => ({ width, version: (prev?.version ?? 0) + 1 })));
    } else if (changed && !touched.current) {
      // Cards that settle after load (a chart arriving) re-pack the rows; a loop would spend the
      // budget within a few frames and stop.
      const now = performance.now();
      if (now - lastRelayout.current > RELAYOUT_QUIET_MS) budget.current = RELAYOUT_BUDGET;
      if (budget.current <= 0) return;
      lastRelayout.current = now;
      budget.current -= 1;
      commit(() => setState(prev => (prev ? { width: prev.width, version: prev.version + 1 } : prev)));
    }
  }, [rootRef]);

  // Before paint, after every commit: the first layout a reader sees is already the measured one.
  useLayoutEffect(() => {
    if (enabled) measure();
  }, [enabled, measure, blocks]);

  const observe = useCallback(() => {
    const root = rootRef.current;
    if (!enabled || !root || typeof ResizeObserver === 'undefined') return undefined;
    const observer = new ResizeObserver(() => measure(true));
    observer.observe(root);
    root.querySelectorAll('[data-dash-natural]').forEach(el => observer.observe(el));
    // Once the reader works inside a card (opens a row, switches a chart to its table) the rows stay
    // where they are: the card grows in place and its neighbours stretch, nothing moves from under the
    // pointer. The next resize packs again from the heights as they then are.
    const grid = root.querySelector('.report-dash-grid');
    const touch = () => {
      touched.current = true;
    };
    grid?.addEventListener('pointerdown', touch, true);
    grid?.addEventListener('keydown', touch, true);
    return () => {
      observer.disconnect();
      grid?.removeEventListener('pointerdown', touch, true);
      grid?.removeEventListener('keydown', touch, true);
    };
  }, [enabled, measure, rootRef]);

  const metrics = useMemo<DashMetrics | undefined>(() => {
    if (!enabled || !state) return undefined;
    const tier = dashTier(state.width);
    if (tier === 'narrow') return undefined;
    return {
      width: state.width,
      measured: (key, span) => heights.current.get(`${tier}:${key}:${span}`),
    };
    // `version` stands for the contents of the height cache.
  }, [enabled, state]);

  return { metrics, explicit: metrics !== undefined, observe };
}

/**
 * Glides cards to their new cells when the rows are re-packed, so a resize across a breakpoint or a
 * card that grew reads as one movement instead of a jump. Only the position is animated; widths
 * follow the grid as usual.
 */
export function useDashGlide(rootRef: RefObject<HTMLElement | null>, enabled: boolean, signature: string) {
  const cells = useRef(new Map<string, { left: number; top: number }>());
  const lastSignature = useRef(signature);
  const settled = useRef(false);

  // The first measured layout replaces the estimated one before anything is painted; nothing to glide from.
  useEffect(() => {
    const frame = requestAnimationFrame(() => {
      settled.current = true;
    });
    return () => cancelAnimationFrame(frame);
  }, []);

  useLayoutEffect(() => {
    const root = rootRef.current;
    if (!enabled || !root) return;
    const repacked = lastSignature.current !== signature;
    lastSignature.current = signature;
    const reduced = window.matchMedia?.('(prefers-reduced-motion: reduce)').matches;
    const next = new Map<string, { left: number; top: number }>();
    root.querySelectorAll<HTMLElement>('.report-dash-grid > [data-block-key]').forEach(card => {
      const key = card.dataset.blockKey ?? '';
      const cell = { left: card.offsetLeft, top: card.offsetTop };
      next.set(key, cell);
      const from = cells.current.get(key);
      if (!repacked || !settled.current || reduced || !from || typeof card.animate !== 'function') return;
      const dx = from.left - cell.left;
      const dy = from.top - cell.top;
      if (Math.abs(dx) + Math.abs(dy) < 2) return;
      card.animate([{ transform: `translate(${dx}px, ${dy}px)` }, { transform: 'none' }], {
        duration: 200,
        easing: 'cubic-bezier(0.2, 0, 0, 1)',
      });
    });
    cells.current = next;
  });
}
