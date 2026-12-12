import { useEffect, useRef, type RefObject } from 'react';
import { useLocation } from 'react-router';

export type AssetOrigin = RefObject<{ from: string; rowId: number } | null>;

/** Keep the last detail's origin across route changes, including browser Back. */
export function useAssetOrigin(): AssetOrigin {
  const { state } = useLocation();
  const origin = useRef<AssetOrigin['current']>(null);
  useEffect(() => {
    if (typeof state?.from === 'string' && Number.isSafeInteger(state.rowId)) {
      origin.current = { from: state.from, rowId: state.rowId };
    }
  }, [state]);
  return origin;
}

/** Consume once, after the list and its primary links have loaded. */
export function useAssetFocus(origin: AssetOrigin | undefined, ready: boolean) {
  const { pathname, search } = useLocation();
  useEffect(() => {
    if (!origin?.current || !ready) return;
    const { from, rowId } = origin.current;
    origin.current = null;
    if (from !== pathname + search || document.activeElement !== document.body) return;
    const link = document.querySelector<HTMLElement>(`[data-asset-row="${rowId}"] :is(a[href],button:enabled)`);
    link?.focus({ preventScroll: true });
    link?.scrollIntoView?.({ block: 'nearest' });
  }, [origin, pathname, search, ready]);
}
