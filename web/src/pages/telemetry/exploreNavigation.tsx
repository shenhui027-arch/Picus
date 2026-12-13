import { useCallback, useMemo, type ComponentProps } from 'react';
import { Link, useLocation, useSearchParams } from 'react-router';

/** Copy only the return address across tabs. Log history depth belongs to its own tab. */
export function useExploreOrigin() {
  const { state } = useLocation();
  const from = state?.assetFrom;
  const row = state?.assetRowId;
  return useMemo(() => typeof from === 'string' ? { assetFrom: from, assetRowId: row } : undefined, [from, row]);
}

export function useExploreParams() {
  const [params, setParams] = useSearchParams();
  const origin = useExploreOrigin();
  const update = useCallback<typeof setParams>((next, options) => {
    setParams(next, origin ? { ...options, state: { ...options?.state, ...origin } } : options);
  }, [setParams, origin]);
  return [params, update] as const;
}

export function ExploreLink(props: ComponentProps<typeof Link>) {
  const origin = useExploreOrigin();
  return <Link {...props} state={origin} />;
}
