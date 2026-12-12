import { useRef } from 'react';

/** A controlled dialog may have several openers and no Radix Trigger. Remember the actual one. */
export function useFocusReturn() {
  const opener = useRef<HTMLElement | null>(null);
  return {
    remember() {
      const active = document.activeElement;
      opener.current = active instanceof HTMLElement && active !== document.body ? active : null;
    },
    restore(event: Event) {
      const target = opener.current;
      opener.current = null;
      if (event.defaultPrevented || !target?.isConnected) return;
      // A second dialog or navigation may already have taken focus during the exit animation.
      const active = document.activeElement;
      if (active && active !== document.body && !(event.currentTarget as HTMLElement).contains(active)) {
        event.preventDefault();
        return;
      }
      target.focus({ preventScroll: true });
      if (document.activeElement === target) event.preventDefault();
    },
  };
}
