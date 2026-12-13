import { useEffect, useRef } from 'react';
import { useBlocker } from 'react-router';

/**
 * While `active` (there are unsaved edits), leaving asks first: the browser does it for a reload or
 * a closed tab; a move to another page inside the app (a link, navigate(), back and forward) is held
 * until the page answers with `stay` or `leave`. A query change goes through unless it changes the edited record.
 */
export function useLeaveGuard(active: boolean, selection?: (query: URLSearchParams) => string) {
  const pass = useRef(false);
  const blocker = useBlocker(({ currentLocation, nextLocation }) => {
    if (pass.current) { pass.current = false; return false; }
    return active && (currentLocation.pathname !== nextLocation.pathname ||
      (!!selection && selection(new URLSearchParams(currentLocation.search)) !== selection(new URLSearchParams(nextLocation.search))));
  });
  useEffect(() => {
    if (!active) return;
    const warn = (event: BeforeUnloadEvent) => { event.preventDefault(); };
    window.addEventListener('beforeunload', warn);
    return () => window.removeEventListener('beforeunload', warn);
  }, [active]);
  return {
    /** A move away is waiting for the answer. */
    held: blocker.state === 'blocked',
    stay: () => blocker.reset?.(),
    leave: () => blocker.proceed?.(),
    /** Lets the next move through without asking: one the person already agreed to, or one that keeps the edits (a first save). */
    pass: () => { pass.current = true; },
  };
}
