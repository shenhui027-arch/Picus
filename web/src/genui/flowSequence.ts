import { createContext, useEffect, useState } from 'react';
import { prefersReducedMotion } from '../ui/chart/theme';

type Reveal = (finished: () => void) => void;

/** A streamed reply has one drawing turn at a time. Rows register once,
 * not once per packet. The row always reads its latest children. */
export class EntranceQueue {
  private waiting = new Map<Reveal, Element>();
  private current?: { row: Reveal };
  private scheduled = false;

  constructor(private scheduleFrame: (draw: () => void) => void = draw => requestAnimationFrame(draw)) {}

  request(row: Reveal, anchor: Element | null) {
    if (anchor) this.waiting.set(row, anchor);
    else this.waiting.delete(row);
    this.schedule();
  }

  remove(row: Reveal) {
    this.waiting.delete(row);
    if (this.current?.row === row) {
      this.current = undefined;
      this.schedule();
    }
  }

  // Never enter two cells in the same paint, even when a structural
  // container has no animation and a whole subtree arrives in one commit.
  private schedule() {
    if (this.current || this.scheduled || !this.waiting.size) return;
    this.scheduled = true;
    this.scheduleFrame(this.advance);
  }

  private advance = () => {
    this.scheduled = false;
    // Finish a nested row before its parent introduces the next section.
    // An earlier panel may register its children after a later sibling.
    // DOM order works for display:contents without a layout read.
    const first = this.waiting.entries().next().value;
    if (!first) return;
    let [row, anchor] = first;
    for (const [other, child] of this.waiting) {
      if (anchor.contains(child) || (!child.contains(anchor) &&
          (anchor.compareDocumentPosition(child) & Node.DOCUMENT_POSITION_PRECEDING))) {
        [row, anchor] = [other, child];
      }
    }
    const turn = { row };
    this.current = turn;
    row(() => {
      if (this.current !== turn) return;
      this.current = undefined;
      this.schedule();
    });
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
    const skip = () => { if (reduce.matches || document.hidden) setQueue(null); };
    skip();
    reduce.addEventListener('change', skip);
    document.addEventListener('visibilitychange', skip);
    return () => {
      reduce.removeEventListener('change', skip);
      document.removeEventListener('visibilitychange', skip);
    };
  }, [queue]);
  return active ? queue : null;
}
