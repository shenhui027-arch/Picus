import { useMemo, type ReactNode } from 'react';
import { useTranslation } from 'react-i18next';
import { formatNumber } from '../../lib/format';
import { useTimezone } from '../../lib/session';
import { HorizontalBarChart, Segmented, StatusDot, Table, TBody, Td, Th, THead, Tr, TrendComboChart, type TrendSeries } from '../../ui';
import { formatTime } from '../telemetry/common';
import { useEvents } from './api';
import { summarizeClientEvents } from './eventSummary';
import { Age, DebouncedSearch, ListFrame } from './parts';
import { subjectOf, useDrawer, useFilters } from './url';

const types = ['', 'Warning', 'Normal'] as const;
type TypeFilter = (typeof types)[number];

export function EventsTab({ cluster, head }: { cluster: number; head: ReactNode }) {
  const { t } = useTranslation('kube');
  const timeZone = useTimezone();
  const filters = useFilters();
  const drawer = useDrawer();
  const type = types.find(value => value === filters.get('type')) ?? '';
  const q = filters.get('q');
  const events = useEvents(cluster, { namespace: filters.namespace, type, q, page: filters.page });

  const summary = useMemo(() => {
    const data = events.data;
    if (!data) return undefined;
    if (data.summary) return data.summary;
    const all = data.items ?? [];
    // Client-side fallback only when the entire result set is present.
    if (data.total <= all.length && all.length > 0) return summarizeClientEvents(all);
    return undefined;
  }, [events.data]);

  const trendData = useMemo(() => {
    if (!summary || !summary.buckets.length) return null;
    const dates = summary.buckets.map(b => formatTime(Date.parse(b.time), timeZone, 'minute'));
    const series: TrendSeries[] = [
      { name: t('eventType.Normal'), type: 'bar', stack: 'events', tone: 'info', data: summary.buckets.map(b => b.normal) },
      { name: t('eventType.Warning'), type: 'bar', stack: 'events', tone: 'warn', data: summary.buckets.map(b => b.warning) },
    ];
    return { dates, series };
  }, [summary, timeZone, t]);

  const reasonItems = useMemo(
    () => (summary?.reasons ?? []).map(item => ({
      key: item.reason,
      label: item.reason,
      value: item.count,
      tone: (q && q.toLowerCase() === item.reason.toLowerCase() ? 'accent' : 'warn') as 'accent' | 'warn',
    })),
    [summary, q],
  );

  return (
    <ListFrame
      pinned={{
        tab: 'events',
        header: (
          <>
            {head}
            <div className="flex flex-wrap items-center gap-x-3 gap-y-2">
              <Segmented<TypeFilter>
                label={t('filters.eventType')}
                value={type}
                onChange={value => filters.set({ type: value })}
                options={types.map(value => ({ value, label: value ? t(`eventType.${value}`, { defaultValue: value }) : t('filters.all') }))}
              />
              <div className="w-full sm:ml-auto sm:w-auto">
                <DebouncedSearch value={q} onChange={value => filters.set({ q: value })} label={t('search.label')} placeholder={t('search.events')} />
              </div>
            </div>
          </>
        ),
      }}
      query={events} page={filters.page} onPage={page => filters.set({ page: String(page) })}
      label={t('tabs.events')} empty={type || q ? t('list.noMatch') : t('events.none')}
      onClearFilters={type || q ? () => filters.set({ type: '', q: '' }) : undefined}
    >
      {items => (
        <>
          {(trendData || reasonItems.length > 0) && (
            <div className="grid gap-4 border-b border-line bg-bg/40 px-4 py-3 lg:grid-cols-2">
              {trendData && (
                <TrendComboChart
                  sourceKey={`kube-events:${cluster}`}
                  title={t('events.trendTitle')}
                  ariaLabel={t('events.trendTitle')}
                  dates={trendData.dates}
                  series={trendData.series}
                  height={170}
                />
              )}
              {reasonItems.length > 0 && (
                <HorizontalBarChart
                  sourceKey={`kube-event-reasons:${cluster}`}
                  title={t('events.reasonsTitle')}
                  hint={t('events.reasonsHint')}
                  ariaLabel={t('events.reasonsTitle')}
                  items={reasonItems}
                  height={170}
                  onItemClick={reason => filters.set({ q: q.toLowerCase() === reason.toLowerCase() ? '' : reason })}
                />
              )}
            </div>
          )}
          <Table className="min-w-[980px] table-fixed">
          <THead>
            <Tr>
              <Th className="w-[104px]">{t('columns.type')}</Th>
              <Th className="w-[160px]">{t('columns.reason')}</Th>
              <Th className="w-[260px]">{t('columns.object')}</Th>
              <Th>{t('columns.message')}</Th>
              <Th className="w-[64px] text-right">{t('columns.count')}</Th>
              <Th className="w-[112px]">{t('columns.lastSeen')}</Th>
            </Tr>
          </THead>
          <TBody>
            {items.map((event, index) => {
              const subject = subjectOf(event.object.kind, event.namespace, event.object.name);
              const open = subject ? () => drawer.open(subject) : undefined;
              return (
                <Tr key={`${event.namespace}/${event.object.kind}/${event.object.name}/${event.reason}/${event.last_seen ?? ''}/${index}`} onClick={open} className="motion-fast align-top transition-colors">
                  <Td>
                    <span className={`inline-flex items-center gap-1.5 whitespace-nowrap ${event.type === 'Warning' ? 'text-warn' : 'text-muted'}`}>
                      <StatusDot tone={event.type === 'Warning' ? 'warn' : 'neutral'} />
                      {t(`eventType.${event.type}`, { defaultValue: event.type })}
                    </span>
                  </Td>
                  <Td className="truncate font-medium">{event.reason}</Td>
                  <Td className="truncate font-mono text-xs">
                    {open
                      ? <button type="button" onClick={click => { click.stopPropagation(); open(); }} className="motion-fast max-w-full truncate text-left transition-colors hover:text-accent-fg"><span className="text-dim">{event.object.kind}/</span>{event.object.name}</button>
                      : <span><span className="text-dim">{event.object.kind}/</span>{event.object.name}</span>}
                    {event.namespace && <span className="block truncate font-sans text-xs text-dim">{event.namespace}</span>}
                  </Td>
                  <Td className="break-words text-muted">{event.message}</Td>
                  <Td className="text-right tabular-nums">{formatNumber(event.count)}</Td>
                  <Td><Age at={event.last_seen ?? event.first_seen} /></Td>
                </Tr>
              );
            })}
          </TBody>
        </Table>
        </>
      )}
    </ListFrame>
  );
}
