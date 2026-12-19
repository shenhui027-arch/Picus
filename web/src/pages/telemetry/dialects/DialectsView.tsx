import { useQuery } from '@tanstack/react-query';
import { useEffect } from 'react';
import { useTranslation } from 'react-i18next';
import { Button, EmptyState } from '../../../ui';
import { SourceBadge } from '../../../ui/catalog';
import { cx } from '../../../ui/cx';
import { errorMessage, Skeleton } from '../common';
import { coverageQuery } from '../metricsApi';
import { detection, objectOrder, useDialects } from './api';
import { DetectionDot, DialectEditor } from './DialectEditor';

/**
 * The metric dialects as a master-detail view: every exporter Picus knows, whether the current source
 * has it, and its form. `selected` is in the URL so a link opens the same dialect.
 */
export function DialectsView({ selected, onSelect }: { selected: string; onSelect: (key: string) => void }) {
  const { t } = useTranslation('telemetry');
  const dialects = useDialects();
  const coverage = useQuery(coverageQuery);
  const items = dialects.items;
  const current = items.find(e => e.key === selected);

  // Wide screens always show a dialect: the first one the source has, else the first.
  useEffect(() => {
    if (selected || items.length === 0 || window.matchMedia('(max-width: 899px)').matches) return;
    const first = objectOrder.flatMap(o => items.filter(e => e.effective!.object === o));
    const found = first.find(e => detection(coverage.data, e.effective!).state === 'detected') ?? first[0];
    onSelect(found.key);
  }, [selected, items, coverage.data, onSelect]);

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

  return (
    <div className="grid min-h-0 items-start gap-3.5 min-[900px]:grid-cols-[264px_minmax(0,1fr)]">
      <nav aria-label={t('dialects.title')} className={cx('ui-scroll flex flex-col gap-4 rounded-[10px] border border-line bg-panel p-2 min-[900px]:sticky min-[900px]:top-0 min-[900px]:max-h-[calc(100dvh-13rem)] min-[900px]:overflow-y-auto', current && 'max-[899px]:hidden')}>
        {objectOrder.map(object => {
          const group = items.filter(e => e.effective!.object === object).sort((a, b) => (a.effective!.priority ?? 0) - (b.effective!.priority ?? 0));
          if (group.length === 0) return null;
          return (
            <div key={object} className="flex flex-col gap-0.5">
              <span className="px-2 pb-1 pt-1.5 text-[11px] font-medium tracking-wide text-dim">{t(`dialects.objects.${object}`)}</span>
              {group.map(entry => {
                const d = entry.effective!;
                const state = detection(coverage.data, d).state;
                const on = entry.key === selected;
                return (
                  <button key={entry.key} type="button" aria-current={on || undefined} onClick={() => onSelect(entry.key)}
                    className={cx('motion-fast group flex h-9 items-center gap-2.5 rounded-md px-2 text-left text-[13px] transition-colors',
                      on ? 'bg-selected text-fg' : 'text-muted hover:bg-panel-2/60 hover:text-fg')}>
                    <DetectionDot state={state} />
                    <span className={cx('min-w-0 flex-1 truncate', on && 'font-medium')}>{d.display}</span>
                    {entry.source !== 'builtin' && <SourceBadge source={entry.source} />}
                    <span className="sr-only">{t(`dialects.detection.${state}`)}</span>
                  </button>
                );
              })}
            </div>
          );
        })}
      </nav>
      {current ? (
        <div key={current.key} className="page-enter min-w-0 overflow-clip rounded-[10px] border border-line bg-panel">
          <DialectEditor entry={current} coverage={coverage.data} onBack={() => onSelect('')} />
        </div>
      ) : (
        <div className="max-[899px]:hidden" />
      )}
    </div>
  );
}
