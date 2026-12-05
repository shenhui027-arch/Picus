import { SearchX, Waypoints } from 'lucide-react';
import { useTranslation } from 'react-i18next';
import { Button, EmptyState } from '../../ui';

/**
 * The trace list with nothing on this page. A page cut short by the query budget (`truncated`, or a cursor
 * to earlier results) is not "no traces": it says how much was checked and offers the rest.
 */
export function TraceListEmpty({ truncated, nextCursor, filtered, noServices, onNext, onClearFilters, onRefresh }: {
  truncated: boolean;
  /** '' when there is nothing earlier to read. */
  nextCursor: string;
  filtered: boolean;
  noServices: boolean;
  onNext: (cursor: string) => void;
  onClearFilters: () => void;
  onRefresh: () => void;
}) {
  const { t } = useTranslation('telemetry');
  if (truncated || nextCursor) {
    return (
      <EmptyState
        icon={<SearchX size={20} strokeWidth={1.8} aria-hidden />}
        title={t('traces.list.partialEmpty')}
        action={nextCursor ? <Button size="sm" onClick={() => onNext(nextCursor)}>{t('traces.list.checkEarlier')}</Button> : undefined}
      >
        {t(nextCursor ? 'traces.list.partialEmptyMore' : 'traces.list.partialEmptyStopped')}
      </EmptyState>
    );
  }
  if (filtered) {
    return (
      <EmptyState
        icon={<SearchX size={20} strokeWidth={1.8} aria-hidden />}
        title={t('traces.list.noMatch')}
        action={<Button size="sm" onClick={onClearFilters}>{t('traces.list.clearFilters')}</Button>}
      />
    );
  }
  return (
    <EmptyState
      icon={<Waypoints size={20} strokeWidth={1.8} aria-hidden />}
      title={t(noServices ? 'traces.list.noServices' : 'traces.list.noData')}
      action={<Button size="sm" onClick={onRefresh}>{t('common.refresh')}</Button>}
    />
  );
}
