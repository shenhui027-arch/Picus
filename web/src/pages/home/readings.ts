import type { UseQueryResult } from '@tanstack/react-query';
import type { TFunction } from 'i18next';
import { ApiError } from '../../lib/api';
import { formatClock } from '../../lib/format';

type Query = Pick<UseQueryResult, 'dataUpdatedAt' | 'isFetching' | 'isPlaceholderData' | 'isError' | 'error'> & { refetch: () => void };

/** HTTP success can still mean that just one source failed. A placeholder belongs to another window. */
export function reading(query: Query, {
  enabled = true, missing = false, partial = false, stale = false, lastSuccessAt = query.dataUpdatedAt,
} = {}) {
  const denied = query.error instanceof ApiError && (query.error.status === 401 || query.error.status === 403);
  const updatedAt = !enabled || denied || missing || query.isPlaceholderData ? 0 : lastSuccessAt;
  const state = !enabled ? 'disabled' : denied ? 'denied'
    : query.isError || missing || stale ? updatedAt ? 'stale' : 'missing'
    : partial ? 'partial' : query.isPlaceholderData ? 'refreshing'
    : !updatedAt ? 'loading' : query.isFetching ? 'refreshing' : 'ready';
  return {
    state, updatedAt,
    failed: state === 'missing' || state === 'stale' || state === 'partial' || state === 'denied',
    busy: enabled && query.isFetching,
    refresh: () => { if (enabled && !query.isFetching) void query.refetch(); },
  } as const;
}

export type Reading = ReturnType<typeof reading>;

export function readingDetail(source: Reading, t: TFunction<'home'>, timezone?: string) {
  const time = source.updatedAt ? formatClock(source.updatedAt, timezone, true) : '';
  switch (source.state) {
    case 'disabled': return '';
    case 'denied': return t('refresh.denied');
    case 'missing': return t('loadFailed');
    case 'stale': return t('coverage.staleSource', { time });
    case 'partial': return t('notes.partial');
    case 'loading': return t('refresh.loading');
    case 'refreshing': return time ? t('refresh.refreshingAt', { time }) : t('refresh.loading');
    case 'ready': return t('dashboard.updated', { time });
  }
}

export function overviewRefresh(fixed: Reading[], rolling: Reading[], rangeEnd: number, advanceRange: () => void) {
  const active = [...fixed, ...rolling].filter(source => source.state !== 'disabled');
  return {
    failed: active.some(source => source.failed),
    busy: active.some(source => source.busy),
    loading: active.some(source => source.state === 'loading' || (source.state === 'refreshing' && !source.updatedAt)),
    updatedAt: Math.max(0, ...active.map(source => source.updatedAt)),
    refresh: () => {
      for (const source of fixed) source.refresh();
      // A new time range triggers its own requests. A second click in the same second still needs a read.
      if (Math.floor(Date.now() / 1000) !== rangeEnd) advanceRange();
      else for (const source of rolling) source.refresh();
    },
  };
}
