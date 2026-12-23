import type { CSSProperties } from 'react';

// Use the display position, never a sample's value. Keep the first records
// legible, then compress the stagger so even a long log finishes promptly.
// A growing prefix never changes the delay of a row already on screen.
export function drawRecord(position: number) {
  return {
    'data-draw-record': '',
    style: { '--record-delay': 2.8 * position / (position + 5) } as CSSProperties,
  };
}

const loading = '[aria-busy="true"], .picus-a2ui-graph[data-drawing="ready"]';

/** A turn ends with the ink, including a chart or diagram that was loaded
 * lazily. Never wait indefinitely for an API, hidden tab or an offscreen
 * adapter. Ignore perpetual activity indicators and hover transitions. */
export function settleDrawing(cell: Element, motion: Set<Animation>, finish: () => void) {
  const deadline = performance.now() + 2000;
  let frame = 0;
  let stopped = false;
  const sample = () => {
    if (stopped) return;
    if (!cell.isConnected || document.hidden) return finish();
    const pending = cell.querySelector(loading);
    if (pending && performance.now() < deadline) {
      const bounds = pending.getBoundingClientRect();
      if (bounds.height && bounds.bottom > 0 && bounds.top < window.innerHeight) {
        frame = requestAnimationFrame(sample);
        return;
      }
    }
    const entry = cell.getAnimations({ subtree: true }).filter(animation =>
      animation instanceof CSSAnimation && animation.playState === 'running' &&
      Number.isFinite(animation.effect?.getComputedTiming().endTime));
    if (!entry.length && !motion.size) return finish();
    // Another complete record can arrive while the preceding one draws.
    // Recheck for its animation instead of replaying the entire group.
    void Promise.allSettled([...motion, ...entry].map(a => a.finished)).then(() => {
      if (!stopped) frame = requestAnimationFrame(sample);
    });
  };
  frame = requestAnimationFrame(sample);
  return () => { stopped = true; cancelAnimationFrame(frame); };
}
