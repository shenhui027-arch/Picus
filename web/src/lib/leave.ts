import { useEffect, useRef } from 'react';

/**
 * While there are unsaved edits, leaving asks first: the browser does it for a reload or a closed
 * tab, and a click on any link inside the app (the sidebar included) is held and handed to `onHold`.
 * The router here has no blocker (BrowserRouter), so the click is caught on the way down, before the
 * link's own handler.
 */
export function useHoldLinks(active: boolean, onHold: (to: string) => void) {
  const hold = useRef(onHold);
  hold.current = onHold;
  useEffect(() => {
    if (!active) return;
    const warn = (event: BeforeUnloadEvent) => { event.preventDefault(); };
    const onClick = (event: MouseEvent) => {
      if (event.defaultPrevented || event.button !== 0 || event.metaKey || event.ctrlKey || event.shiftKey || event.altKey) return;
      const link = (event.target as Element | null)?.closest?.('a[href]') as HTMLAnchorElement | null;
      if (!link || (link.target && link.target !== '_self') || link.origin !== window.location.origin || link.hasAttribute('download')) return;
      const to = link.pathname + link.search + link.hash;
      if (to === window.location.pathname + window.location.search + window.location.hash) return;
      event.preventDefault();
      event.stopPropagation();
      hold.current(to);
    };
    window.addEventListener('beforeunload', warn);
    document.addEventListener('click', onClick, true);
    return () => {
      window.removeEventListener('beforeunload', warn);
      document.removeEventListener('click', onClick, true);
    };
  }, [active]);
}
