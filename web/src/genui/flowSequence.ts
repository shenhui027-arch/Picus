import { createContext, useEffect, useState } from 'react';
import { prefersReducedMotion } from '../ui/chart/theme';

type Reveal = (finished: () => void) => void;
type TimerId = ReturnType<typeof setTimeout>;

const WAVE_CADENCE_MS = 50;
const WAVE_MAX_MS = 380;

/** Releases streamed cards in a brisk parallel staggered micro-wave (~50ms
 * between siblings, bounded under 400ms per group) instead of blocking on each
 * child's full decorative animation. Rows register once and read their latest
 * children in DOM order. */
export class EntranceQueue {
  private waiting = new Map<Reveal, Element>();
  private current?: { row: Reveal; startedAt: number };
  private scheduled = false;
  private waveTimer?: TimerId;
  private waveStart = 0;
  private waveCount = 0;

  constructor(
    private scheduleFrame: (draw: () => void) => void = draw => requestAnimationFrame(draw),
    private cadenceMs: number = WAVE_CADENCE_MS,
    private scheduleDelay: (cb: () => void, ms: number) => TimerId = (cb, ms) => setTimeout(cb, ms),
    private clearDelay: (id: TimerId) => void = id => clearTimeout(id),
    private now: () => number = () => (typeof performance !== 'undefined' ? performance.now() : Date.now()),
  ) {}

  request(row: Reveal, anchor: Element | null) {
    if (anchor) this.waiting.set(row, anchor);
    else this.waiting.delete(row);
    if (!this.waiting.size) {
      this.clearWaveTimer();
      return;
    }
    if (this.current) this.armWaveTimer();
    else this.schedule();
  }

  remove(row: Reveal) {
    this.waiting.delete(row);
    if (this.current?.row === row) {
      this.current = undefined;
      this.clearWaveTimer();
      this.schedule();
    }
    if (!this.waiting.size && !this.current) {
      this.clearWaveTimer();
      this.waveCount = 0;
      this.waveStart = 0;
    }
  }

  dispose() {
    this.clearWaveTimer();
    this.waiting.clear();
    this.current = undefined;
    this.waveCount = 0;
    this.waveStart = 0;
  }

  // Never enter two cells in the same paint, even when a structural
  // container has no animation and a whole subtree arrives in one commit.
  private schedule() {
    if (this.current || this.scheduled || !this.waiting.size) return;
    this.scheduled = true;
    this.scheduleFrame(this.advance);
  }

  private nextCadenceMs(now: number): number {
    if (this.cadenceMs <= 0) return 0;
    if (typeof document !== 'undefined' && document.hidden) return 0;
    const elapsed = now - this.waveStart;
    const remaining = WAVE_MAX_MS - elapsed;
    if (remaining <= 0) return 0;
    const step = Math.round(this.cadenceMs / (1 + Math.max(0, this.waveCount - 3) * 0.35));
    return Math.min(remaining, Math.max(12, step));
  }

  private armWaveTimer() {
    if (!this.current || !this.waiting.size || this.waveTimer !== undefined) return;
    const now = this.now();
    const target = this.nextCadenceMs(now);
    const delay = Math.max(0, target - (now - this.current.startedAt));
    const turn = this.current;
    this.waveTimer = this.scheduleDelay(() => {
      this.waveTimer = undefined;
      if (this.current !== turn) return;
      this.current = undefined;
      this.schedule();
    }, delay);
  }

  private clearWaveTimer() {
    if (this.waveTimer === undefined) return;
    this.clearDelay(this.waveTimer);
    this.waveTimer = undefined;
  }

  private advance = () => {
    this.scheduled = false;
    // Finish a nested row before its parent introduces the next section.
    // An earlier panel may register its children after a later sibling.
    // DOM order works for display:contents without a layout read.
    const first = this.waiting.entries().next().value;
    if (!first) {
      this.waveCount = 0;
      this.waveStart = 0;
      return;
    }
    let [row, anchor] = first;
    for (const [other, child] of this.waiting) {
      if (anchor.contains(child) || (!child.contains(anchor) &&
          (anchor.compareDocumentPosition(child) & Node.DOCUMENT_POSITION_PRECEDING))) {
        [row, anchor] = [other, child];
      }
    }
    this.waiting.delete(row);
    const startedAt = this.now();
    if (this.waveCount === 0) this.waveStart = startedAt;
    this.waveCount += 1;
    const turn = { row, startedAt };
    this.current = turn;
    row(() => {
      if (this.current !== turn) return;
      this.clearWaveTimer();
      this.current = undefined;
      if (!this.waiting.size) {
        this.waveCount = 0;
        this.waveStart = 0;
      }
      this.schedule();
    });
    if (this.current === turn && this.waiting.size) this.armWaveTimer();
  };
}

export const SequenceContext = createContext<EntranceQueue | null>(null);

export function useEntranceQueue(active?: boolean) {
  const [queue, setQueue] = useState(() =>
    active && typeof document !== 'undefined' && !document.hidden && !prefersReducedMotion() &&
    typeof CSSAnimation !== 'undefined' && typeof Element.prototype.getAnimations === 'function'
      ? new EntranceQueue() : null);

  // A background tab may not finish any animations. On return the reader
  // should see the answer, not a backlog of entrances.
  useEffect(() => {
    if (!queue) return;
    const reduce = window.matchMedia('(prefers-reduced-motion: reduce)');
    const skip = () => {
      if (reduce.matches || document.hidden) {
        queue.dispose();
        setQueue(null);
      }
    };
    skip();
    reduce.addEventListener('change', skip);
    document.addEventListener('visibilitychange', skip);
    return () => {
      reduce.removeEventListener('change', skip);
      document.removeEventListener('visibilitychange', skip);
      queue.dispose();
    };
  }, [queue]);
  return active ? queue : null;
}
