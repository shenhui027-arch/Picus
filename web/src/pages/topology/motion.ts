/**
 * The site's motion tokens (`--motion-fast / base / slow` in styles.css), read for React Flow's
 * viewport transitions so CSS and JS use the same timings. With the system's "reduce motion"
 * setting on, every duration is 0 and the canvas skips its relayout animation.
 */
type MotionSpeed = 'fast' | 'base' | 'slow';

const reduceQuery = typeof window === 'undefined' ? null : window.matchMedia('(prefers-reduced-motion: reduce)');

export function motionMs(speed: MotionSpeed): number {
  if (reduceQuery?.matches) return 0;
  const raw = getComputedStyle(document.documentElement).getPropertyValue(`--motion-${speed}`).trim();
  const value = parseFloat(raw);
  return Number.isFinite(value) ? (raw.endsWith('ms') ? value : value * 1000) : 0;
}

/** Decelerating curve close to `--ease-smooth`, for React Flow's zoom and pan transitions. */
const ease = (t: number) => 1 - (1 - t) ** 3;

/** Viewport transition options at a given speed. */
export function viewMotion(speed: MotionSpeed = 'base') {
  return { duration: motionMs(speed), ease };
}
