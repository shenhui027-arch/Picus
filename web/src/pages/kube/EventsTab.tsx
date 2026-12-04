import type { ReactNode } from 'react';
import { useTranslation } from 'react-i18next';
import { formatNumber } from '../../lib/format';
import { Segmented, StatusDot, Table, TBody, Td, Th, THead, Tr } from '../../ui';
import { useEvents } from './api';
import { Age, DebouncedSearch, ListFrame } from './parts';
import { subjectOf, useDrawer, useFilters } from './url';

const types = ['', 'Warning', 'Normal'] as const;
type TypeFilter = (typeof types)[number];

export function EventsTab({ cluster, head }: { cluster: number; head: ReactNode }) {
  const { t } = useTranslation('kube');
  const filters = useFilters();
  const drawer = useDrawer();
  const type = types.find(value => value === filters.get('type')) ?? '';
  const q = filters.get('q');
  const events = useEvents(cluster, { namespace: filters.namespace, type, q, page: filters.page });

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
      )}
    </ListFrame>
  );
}
