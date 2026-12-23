import { useCallback, useEffect, useLayoutEffect, useRef, useState, type RefObject } from 'react';
import type { StreamEvent } from './types';

/** How close to the end still counts as "at the bottom", in pixels. */
const nearBottom = 48;

/**
 * Keeps a scroll box pinned to its end while a reply is being written (`active`), until the reader
 * scrolls up; scrolling back down (or `toBottom`) pins it again. Growth is watched with a
 * ResizeObserver, so anything that changes the height mid-reply (a word, a tool row, a table) is
 * followed the same way. Outside a reply the view stays put: opening a row grows the page downward
 * instead of pushing the row out of sight. `unread` says the reply went on below while the reader was away.
 */
export function useFollow(scrollRef: RefObject<HTMLDivElement | null>, contentRef: RefObject<HTMLDivElement | null>, active: boolean, hasMessages: boolean) {
  const stick = useRef(true);
  const activeRef = useRef(active);
  activeRef.current = active;
  // Lazy charts can settle across several renders. Follow them until the reader interacts with the content.
  const followLayout = useRef(true);
  const lastTop = useRef(0);
  const lastHeight = useRef(0);
  const [atBottom, setAtBottom] = useState(true);
  const [unread, setUnread] = useState(false);

  useLayoutEffect(() => {
    const box = scrollRef.current;
    const content = contentRef.current;
    if (!box || !content) return;
    // A short window can scroll the welcome screen too. It starts at the heading, never the last example.
    if (!hasMessages) {
      box.scrollTop = 0;
      stick.current = true;
      setAtBottom(true);
      setUnread(false);
      return;
    }
    const observer = new ResizeObserver(entries => {
      // A resized pane or a growing composer moves the bottom even when no reply is streaming.
      // Follow the resulting chart reflow, but leave readers of earlier messages where they are.
      if (stick.current && entries.some(entry => entry.target === box)) followLayout.current = true;
      const growth = box.scrollHeight - lastHeight.current;
      lastHeight.current = box.scrollHeight;
      const following = activeRef.current || followLayout.current;
      if (stick.current && following) {
        // Let the viewport catch up to a large new figure. Normal lines of
        // text and history loads still pin immediately, without scroll lag.
        const reveal = activeRef.current && growth > nearBottom &&
          content.querySelector('[data-message-id]:last-child [data-ui-stream]') &&
          !window.matchMedia('(prefers-reduced-motion: reduce)').matches;
        box.scrollTo({ top: box.scrollHeight, behavior: reveal ? 'smooth' : 'auto' });
        lastTop.current = box.scrollTop;
      } else if (growth > 0 && !stick.current && activeRef.current) setUnread(true);
      setAtBottom((stick.current && following) || box.scrollHeight - box.scrollTop - box.clientHeight < nearBottom);
    });
    observer.observe(content);
    observer.observe(box);
    return () => observer.disconnect();
  }, [scrollRef, contentRef, hasMessages]);

  const onScroll = useCallback(() => {
    const box = scrollRef.current;
    if (!box || !hasMessages) return;
    const bottom = box.scrollHeight - box.scrollTop - box.clientHeight < nearBottom;
    // Only the reader moves the view up: following and the smooth return both move it down.
    if (bottom) stick.current = true;
    else if (box.scrollTop < lastTop.current - 2) stick.current = false;
    lastTop.current = box.scrollTop;
    setAtBottom(bottom || (stick.current && activeRef.current));
    if (bottom) setUnread(false);
  }, [scrollRef, hasMessages]);

  const toBottom = useCallback(
    (smooth = true) => {
      const box = scrollRef.current;
      stick.current = true;
      if (!box || !hasMessages) return;
      followLayout.current = true;
      const reduce = window.matchMedia('(prefers-reduced-motion: reduce)').matches;
      box.scrollTo({ top: box.scrollHeight, behavior: smooth && !reduce ? 'smooth' : 'auto' });
    },
    [scrollRef, hasMessages],
  );

  /** Keep the end in view as a page loads or the server's copy replaces a streamed reply. */
  const settle = useCallback(() => {
    followLayout.current = true;
    const box = scrollRef.current;
    if (box && hasMessages && stick.current) box.scrollTop = box.scrollHeight;
  }, [scrollRef, hasMessages]);

  // Expanding a row should leave the row in view, even while a chart is still loading.
  const interact = useCallback(() => { followLayout.current = false; }, []);

  /** Stop following (older messages were put on top, keep the reader where they were). */
  const release = useCallback(() => {
    stick.current = false;
  }, []);

  return { atBottom, unread, onScroll, toBottom, settle, release, interact };
}

// Previews are cumulative. If a network buffer delivered a whole burst at
// once, keep its first and last frames and sample the middle. Never sample
// across a tool, retry, text or terminal event.
export function takePreview(queue: StreamEvent[]) {
  let count = 1;
  while (queue[count]?.type === 'ui_preview') count++;
  const limit = 6;
  if (count > limit) {
    const burst = queue.splice(0, count);
    queue.unshift(...Array.from({ length: limit }, (_, i) => burst[Math.round(i * (count - 1) / (limit - 1))]));
  }
  return queue.shift()!;
}

/**
 * Plays stream events into state once per animation frame instead of once per event, and lets the
 * text out at an even pace: each frame releases a share of what is waiting (so a backlog drains
 * within about ten frames and a burst from the model reads as a steady flow). Events that are not
 * text wait until the text before them is out, so the order stays the one the server sent.
 */
export function useFramePacer(apply: (events: StreamEvent[]) => void) {
  const queue = useRef<StreamEvent[]>([]);
  const frame = useRef(0);
  const nextPreview = useRef(0);
  const applyRef = useRef(apply);
  applyRef.current = apply;
  const drained = useRef<(() => void) | null>(null);

  const tick = useCallback((now: number) => {
    frame.current = 0;
    const waiting = queue.current;
    const backlog = waiting.reduce((sum, event) => sum + (event.type === 'text' ? event.delta.length : 0), 0);
    let budget = Math.max(1, Math.ceil(backlog / 8));
    const out: StreamEvent[] = [];
    while (waiting.length > 0) {
      const event = waiting[0];
      if (event.type === 'ui_preview' && !window.matchMedia('(prefers-reduced-motion: reduce)').matches) {
        if (now < nextPreview.current) break;
        out.push(takePreview(waiting));
        // Only spread consecutive snapshots. Don't hold up the checked step.
        nextPreview.current = now + 160;
        break;
      }
      nextPreview.current = 0;
      if (event.type !== 'text') {
        out.push(waiting.shift()!);
        continue;
      }
      if (budget <= 0) break;
      // Never split a surrogate pair.
      let take = Math.min(budget, event.delta.length);
      if (take < event.delta.length && /[\uD800-\uDBFF]/.test(event.delta[take - 1])) take += 1;
      budget -= take;
      if (take >= event.delta.length) out.push(waiting.shift()!);
      else {
        out.push({ ...event, delta: event.delta.slice(0, take) });
        waiting[0] = { ...event, delta: event.delta.slice(take) };
      }
    }
    if (out.length > 0) applyRef.current(out);
    if (waiting.length > 0) frame.current = requestAnimationFrame(tick);
    else if (drained.current) {
      const done = drained.current;
      drained.current = null;
      done();
    }
  }, []);

  const push = useCallback(
    (event: StreamEvent) => {
      queue.current.push(event);
      if (frame.current === 0) frame.current = requestAnimationFrame(tick);
    },
    [tick],
  );

  // A tab can lose its next frame after flush starts. Only drain on hide while
  // finishing a reply; a conversation change must discard the old queue.
  const finish = useCallback((discard: boolean) => {
    cancelAnimationFrame(frame.current);
    frame.current = 0;
    nextPreview.current = 0;
    const rest = queue.current;
    queue.current = [];
    if (!discard && rest.length > 0) applyRef.current(rest);
    drained.current?.();
    drained.current = null;
  }, []);

  const flush = useCallback(() => new Promise<void>(resolve => {
    if (queue.current.length === 0 || document.hidden) {
      finish(false);
      resolve();
      return;
    }
    const onVisibility = () => { if (document.hidden) finish(false); };
    document.addEventListener('visibilitychange', onVisibility);
    const previous = drained.current;
    drained.current = () => {
      document.removeEventListener('visibilitychange', onVisibility);
      previous?.();
      resolve();
    };
  }), [finish]);

  const reset = useCallback(() => finish(true), [finish]);
  useEffect(() => reset, [reset]);
  return { push, flush, reset };
}
