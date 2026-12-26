import { useQueryClient } from '@tanstack/react-query';
import { useCallback, useEffect, useRef, useSyncExternalStore } from 'react';
import { isRoutePreloaded, prefetchRouteData, preloadRoute } from './pages';

function motionPreference() {
  return typeof window === 'undefined' ? undefined : window.matchMedia?.('(prefers-reduced-motion: reduce)');
}

function subscribeReducedMotion(onChange: () => void) {
  const media = motionPreference();
  media?.addEventListener('change', onChange);
  return () => media?.removeEventListener('change', onChange);
}

export function useReducedMotion() {
  return useSyncExternalStore(subscribeReducedMotion, () => motionPreference()?.matches ?? false, () => false);
}

/** Avoid snapshotting a loading fallback when the target chunk is still in flight. */
export function canAnimateRouteChange(targetPath: string, currentPathname: string, reducedMotion: boolean): boolean {
  if (reducedMotion || targetPath === currentPathname) return false;
  if (typeof document === 'undefined' || typeof document.startViewTransition !== 'function') return false;
  return isRoutePreloaded(targetPath);
}

/** Start loading the chunk on hover, but wait for intent before fetching data. */
export function usePreloadHandlers(path: string) {
  const queryClient = useQueryClient();
  const hoverTimer = useRef<number | undefined>(undefined);
  const cancelHover = useCallback(() => {
    if (hoverTimer.current === undefined) return;
    window.clearTimeout(hoverTimer.current);
    hoverTimer.current = undefined;
  }, []);
  useEffect(() => cancelHover, [cancelHover, path, queryClient]);

  const onMouseEnter = useCallback(() => {
    cancelHover();
    preloadRoute(path);
    hoverTimer.current = window.setTimeout(() => {
      hoverTimer.current = undefined;
      prefetchRouteData(queryClient, path);
    }, 80);
  }, [cancelHover, path, queryClient]);
  const preloadNow = useCallback(() => {
    cancelHover();
    preloadRoute(path);
    prefetchRouteData(queryClient, path);
  }, [cancelHover, path, queryClient]);
  return { onMouseEnter, onMouseLeave: cancelHover, onFocus: preloadNow, onPointerDown: preloadNow };
}
