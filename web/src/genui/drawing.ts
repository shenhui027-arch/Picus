import type { CSSProperties } from 'react';
import { prefersReducedMotion } from '../ui/chart/theme';

// Stagger rows at ~45ms intervals up front, compressing smoothly so long tables
// or logs never drag past 380ms (including the 20ms base CSS offset).
// A growing prefix never changes the delay of a row already on screen.
export function drawRecord(position: number) {
  const index = Math.max(0, position);
  const delayMs = Math.round((360 * index) / (index + 7));
  return {
    'data-draw-record': '',
    style: { '--record-delay': `${delayMs}ms` } as CSSProperties,
  };
}

const WAVE_BEAT_MS = 50;

/** Releases a sibling's entrance turn on a brisk micro-wave beat (~50ms)
 * rather than blocking on long decorative stroke or lazy-chart animations.
 * Structural wrappers with no active animation finish on the next frame, and
 * hidden tabs or reduced-motion skip immediately. */
export function settleDrawing(cell: Element, motion: Set<Animation>, finish: () => void) {
  let frame = 0;
  let timer: ReturnType<typeof setTimeout> | undefined;
  let stopped = false;

  const done = () => {
    if (stopped) return;
    stopped = true;
    cancelAnimationFrame(frame);
    if (timer !== undefined) clearTimeout(timer);
    finish();
  };

  const sample = () => {
    if (stopped) return;
    if (!cell.isConnected || document.hidden || prefersReducedMotion()) return done();
    const entry = typeof cell.getAnimations === 'function'
      ? cell.getAnimations({ subtree: true }).filter(animation =>
        animation instanceof CSSAnimation && animation.playState === 'running' &&
        Number.isFinite(animation.effect?.getComputedTiming().endTime))
      : [];
    if (!entry.length && !motion.size) return done();
    timer = setTimeout(done, WAVE_BEAT_MS);
    void Promise.allSettled([...motion, ...entry].map(a => a.finished)).then(done);
  };

  frame = requestAnimationFrame(sample);
  return () => {
    stopped = true;
    cancelAnimationFrame(frame);
    if (timer !== undefined) clearTimeout(timer);
  };
}
