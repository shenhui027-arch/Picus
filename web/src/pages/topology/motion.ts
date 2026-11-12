import { useEffect, useState } from 'react';

/**
 * The page's motion timings live in topology.css (`--topo-motion-*`); the canvas reads the same
 * numbers here for React Flow's viewport transitions, so CSS and JS never drift apart. With the
 * system's "reduce motion" setting on, every duration is 0.
 */
export type MotionSpeed = 'fast' | 'base' | 'slow';

const reduceQuery = typeof window === 'undefined' ? null : window.matchMedia('(prefers-reduced-motion: reduce)');

export function reducedMotion(): boolean {
  return reduceQuery?.matches ?? false;
}

export function motionMs(speed: MotionSpeed): number {
  if (reducedMotion()) return 0;
  const raw = getComputedStyle(document.documentElement).getPropertyValue(speed === 'base' ? '--topo-motion' : `--topo-motion-${speed}`).trim();
  const value = parseFloat(raw);
  return Number.isFinite(value) ? (raw.endsWith('ms') ? value : value * 1000) : 0;
}

/** Decelerating curve matching `--topo-ease`, for React Flow's zoom and pan transitions. */
export const ease = (t: number) => 1 - (1 - t) ** 3;

/** Viewport transition options at a given speed. */
export function viewMotion(speed: MotionSpeed = 'base') {
  return { duration: motionMs(speed), ease };
}

/**
 * Keeps something mounted while it animates out: `mounted` follows `open` at once when opening and
 * after the exit time when closing; `shown` turns on a frame after mounting so the enter transition runs.
 */
export function usePresence(open: boolean) {
  const [mounted, setMounted] = useState(open);
  const [shown, setShown] = useState(open);
  useEffect(() => {
    if (open) {
      setMounted(true);
      const frame = requestAnimationFrame(() => requestAnimationFrame(() => setShown(true)));
      return () => cancelAnimationFrame(frame);
    }
    setShown(false);
    const timer = window.setTimeout(() => setMounted(false), motionMs('fast'));
    return () => window.clearTimeout(timer);
  }, [open]);
  return { mounted: mounted || open, shown };
}
