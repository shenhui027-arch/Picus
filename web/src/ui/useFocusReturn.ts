import { useRef } from 'react';

/** A controlled dialog may have several openers and no Radix Trigger. Remember the actual one. */
export function useFocusReturn() {
  const opener = useRef<HTMLElement | null>(null);
  function restoreTo(container: HTMLElement, fallback?: HTMLElement | null) {
    const target = opener.current;
    opener.current = null;
    if (!target?.isConnected && !fallback) return false;
    // A second dialog or navigation may already have taken focus during the exit animation.
    const active = document.activeElement;
    if (active && active !== document.body && !container.contains(active)) return true;
    if (target?.isConnected) {
      target.focus({ preventScroll: true });
      if (document.activeElement === target) return true;
    }
    fallback?.focus({ preventScroll: true });
    return !!fallback && document.activeElement === fallback;
  }
  return {
    restoreTo,
    remember() {
      const active = document.activeElement;
      opener.current = active instanceof HTMLElement && active !== document.body ? active : null;
    },
    restore(event: Event) {
      if (event.defaultPrevented) opener.current = null;
      else if (restoreTo(event.currentTarget as HTMLElement)) event.preventDefault();
    },
  };
}
