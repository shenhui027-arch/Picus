import { useQuery } from '@tanstack/react-query';
import { useEffect } from 'react';
import { useTranslation } from 'react-i18next';
import { Button, EmptyState } from '../../../ui';
import { SourceBadge } from '../../../ui/catalog';
import { cx } from '../../../ui/cx';
import { errorMessage, Skeleton } from '../common';
import { coverageQuery } from '../metricsApi';
import { dialectNavigation, useDialects } from './api';
import { DetectionDot, DialectEditor } from './DialectEditor';

/**
 * The metric dialects as a master-detail view: every exporter Picus knows, whether the current source
 * has it, and its form. `selected` is in the URL so a link opens the same dialect.
 */
export function DialectsView({ selected, onSelect, reprobing }: {
  selected: string;
  onSelect: (key: string, mode: 'manual' | 'default') => void;
  reprobing: boolean;
}) {
  const { t } = useTranslation('telemetry');
  const dialects = useDialects();
  const coverage = useQuery(coverageQuery);
  const { groups, current, defaultKey } = dialectNavigation(dialects, coverage, selected);
  const { isStale, fetchStatus, refetch } = coverage;

  // Narrow screens open on the list unless the URL names a dialect.
  useEffect(() => {
    if (selected || reprobing) return;
    const wide = window.matchMedia('(min-width: 900px)');
    const selectWhenWide = (event?: MediaQueryListEvent) => {
      if (!wide.matches) return;
      // A probe may have expired while the user was browsing the narrow list.
      if (event && isStale && fetchStatus === 'idle') void refetch();
      else if (defaultKey) onSelect(defaultKey, 'default');
    };
    selectWhenWide();
    wide.addEventListener('change', selectWhenWide);
    return () => wide.removeEventListener('change', selectWhenWide);
  }, [selected, reprobing, defaultKey, onSelect, isStale, fetchStatus, refetch]);

  if (dialects.error) {
    return <EmptyState tone="bad" title={errorMessage(dialects.error)} action={<Button size="sm" onClick={dialects.refetch}>{t('common.retry')}</Button>} />;
  }
  if (dialects.pending) {
    return (
      <div className="grid gap-3.5 min-[900px]:grid-cols-[280px_minmax(0,1fr)]">
        <Skeleton height={360} />
        <div className="max-[899px]:hidden"><Skeleton height={520} /></div>
      </div>
    );
  }
  if (!groups.length && !current) return <EmptyState title={t('ui:chart.noData')} />;

  return (
    <div className="grid min-h-0 items-start gap-3.5 min-[900px]:grid-cols-[264px_minmax(0,1fr)]">
      <nav aria-label={t('dialects.title')} className={cx('ui-scroll flex flex-col gap-4 rounded-[10px] border border-line bg-panel p-2 min-[900px]:sticky min-[900px]:top-0 min-[900px]:max-h-[calc(100dvh-13rem)] min-[900px]:overflow-y-auto', current && 'max-[899px]:hidden')}>
        {groups.map(({ object, rows }) => (
          <div key={object} className="flex flex-col gap-0.5">
            <span className="px-2 pb-1 pt-1.5 text-[11px] font-medium tracking-wide text-dim">{t(`dialects.objects.${object}`)}</span>
            {rows.map(({ entry, dialect, state }) => {
              const on = entry.key === selected;
              return (
                <button key={entry.key} type="button" aria-current={on || undefined} onClick={() => onSelect(entry.key, 'manual')}
                  className={cx('motion-fast group flex h-9 items-center gap-2.5 rounded-md px-2 text-left text-[13px] transition-colors',
                    on ? 'bg-selected text-fg' : 'text-muted hover:bg-panel-2/60 hover:text-fg')}>
                  <DetectionDot state={state} />
                  <span className={cx('min-w-0 flex-1 truncate', on && 'font-medium')}>{dialect.display}</span>
                  {entry.source !== 'builtin' && <SourceBadge source={entry.source} />}
                  <span className="sr-only">{t(`dialects.detection.${state}`)}</span>
                </button>
              );
            })}
          </div>
        ))}
      </nav>
      {current ? (
        <div key={current.key} className="page-enter min-w-0 overflow-clip rounded-[10px] border border-line bg-panel">
          <DialectEditor entry={current} coverage={coverage.data} onBack={() => onSelect('', 'manual')} />
        </div>
      ) : (
        <div className="max-[899px]:hidden" />
      )}
    </div>
  );
}
