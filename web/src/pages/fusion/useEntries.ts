import { useQueries } from '@tanstack/react-query';
import { useEffect, useRef } from 'react';
import { api } from '../../lib/api';
import { catalogKeys, useCatalogEntries, type CatalogEntry } from '../../lib/catalog';

/**
 * Every entry of a small category, with its layers, sharing the cache of `useCatalogEntry`. For
 * pages that edit a whole category at once (fusion's three lists, the redaction rules).
 */
export function useAllEntries<T>(dir: string) {
  const list = useCatalogEntries(dir);
  const keys = list.data?.map(item => item.key) ?? [];
  const entries = useQueries({
    queries: keys.map(key => ({
      queryKey: catalogKeys.entry(dir, key),
      queryFn: () => api<CatalogEntry<T>>(`/catalog/${encodeURIComponent(dir)}/entries/${encodeURIComponent(key)}`),
    })),
  });
  const error = list.error ?? entries.find(e => e.error)?.error ?? null;
  const ready = list.isSuccess && entries.every(e => e.isSuccess);
  const data = ready ? entries.map(e => e.data!) : undefined;
  return {
    data,
    error,
    isPending: !ready && !error,
    refetch: () => {
      void list.refetch();
      for (const entry of entries) {
        if (entry.error) void entry.refetch();
      }
    },
  };
}

/**
 * Runs `fn` when `key` changes (and once at first): for resetting a form when what is saved changes.
 * Unlike an effect on `key`, it does not run again when a suspended tree shows again.
 */
export function useOnChange(key: string, fn: () => void) {
  const last = useRef<string | null>(null);
  useEffect(() => {
    if (last.current === key) return;
    last.current = key;
    fn();
  });
}
