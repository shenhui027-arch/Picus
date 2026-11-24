import { useEffect, useRef, useState } from 'react';
import { useQuery } from '@tanstack/react-query';
import { useTranslation } from 'react-i18next';
import { useSearchParams } from 'react-router';
import { Button, EmptyState, InfoTip, PageHeader, Panel, PinnedPage, StatusPill, Table, TBody, Td, Th, THead, Tooltip, Tr } from '../../ui';
import { defaultRangeSeconds, formatDuration, formatTime, FilterSelect, GrafanaLink, parseRangeSeconds, Skeleton, SourceErrorState, TimeRangePicker, useSiteTimezone, useTimeRange, type TimeRange } from './common';
import { ExploreTabs } from './ExploreTabs';
import { TraceDetailPanel } from './TraceDetail';
import { fetchTraceServices, searchTraces, traceSearchLimit } from './tracesApi';

// Milliseconds; the labels are formatted per language, so only the values live here.
const durationThresholds = [100, 500, 1000, 5000];

function fixedRange(from: string | null, to: string | null): TimeRange | undefined {
  if (!from || !to || !/^\d+$/.test(from) || !/^\d+$/.test(to)) return undefined;
  const start = Number(from);
  const end = Number(to);
  return Number.isSafeInteger(start) && Number.isSafeInteger(end) && start < end ? { start, end } : undefined;
}

export function TracesPage() {
  const { t } = useTranslation('telemetry');
  const [params, setParams] = useSearchParams();
  const fixed = fixedRange(params.get('from'), params.get('to'));
  const { range, seconds, setSeconds, refresh } = useTimeRange(parseRangeSeconds(params.get('range')), fixed);
  const timeZone = useSiteTimezone();
  // Bumped by the search button so that searching again with unchanged filters still re-queries.
  const [searchCount, setSearchCount] = useState(0);

  const service = params.get('service') ?? '';
  const status = params.get('status') ?? '';
  const minDuration = params.get('min') ?? '';
  const traceParam = params.get('trace') ?? '';

  function runSearch() {
    refresh();
    setSearchCount(count => count + 1);
  }

  /** Writes a filter into the URL, drops the explicit selection (the first result becomes the default) and re-searches over a fresh window. */
  function updateFilter(key: string, value: string) {
    const next = new URLSearchParams(params);
    if (value) next.set(key, value);
    else next.delete(key);
    next.delete('trace');
    setParams(next, { replace: true });
    refresh();
  }

  function changeRange(value: number) {
    setSeconds(value);
    const next = new URLSearchParams(params);
    next.delete('from');
    next.delete('to');
    if (value === defaultRangeSeconds) next.delete('range');
    else next.set('range', String(value));
    next.delete('trace');
    setParams(next, { replace: true });
  }

  function select(id: string) {
    const next = new URLSearchParams(params);
    next.set('trace', id);
    setParams(next, { replace: true });
  }

  const services = useQuery({ queryKey: ['telemetry', 'trace-services', range.start, range.end, searchCount], queryFn: () => fetchTraceServices(range), staleTime: 30_000, retry: false });
  const search = useQuery({
    queryKey: ['telemetry', 'trace-search', range.start, range.end, service, status, minDuration, searchCount],
    queryFn: () => searchTraces(range, { service, status, minDurationMs: minDuration }),
    staleTime: 30_000,
    retry: false,
  });

  const items = search.data?.items ?? [];
  const selectedId = traceParam || items[0]?.trace_id || '';
  // A service linked in from another page may not have reported in this window; keep it selectable.
  const serviceNames = [...(services.data?.items ?? [])];
  if (service && !serviceNames.includes(service)) serviceNames.push(service);
  const bodyRef = useRef<HTMLTableSectionElement>(null);
  // The list scrolls inside a capped box, so a selection arriving from the URL or the default
  // first row must be brought into view; 'nearest' leaves rows that are already visible alone.
  useEffect(() => {
    bodyRef.current?.querySelector('[aria-selected="true"]')?.scrollIntoView({ block: 'nearest' });
  }, [selectedId, items]);
  const noServices = services.isSuccess && services.data.items.length === 0;

  return (
    <PinnedPage
      header={
        <>
          <PageHeader
            title={t('explore.title')}
            actions={
              <>
                <GrafanaLink source="tempo" query={search.data?.query ?? '{}'} range={range} />
                <Button variant="primary" onClick={runSearch}>
                  {t('traces.search')}
                </Button>
              </>
            }
          />
          <ExploreTabs activeTab="traces" />
          <div className="flex flex-wrap items-center gap-x-3 gap-y-2">
            <FilterSelect label={t('traces.filters.service')} value={service} onChange={value => updateFilter('service', value)} options={[{ value: '', label: t('common.all') }, ...serviceNames.map(name => ({ value: name, label: name }))]} />
            <FilterSelect
              label={t('traces.filters.status')}
              value={status}
              onChange={value => updateFilter('status', value)}
              options={[
                { value: '', label: t('common.all') },
                { value: 'error', label: t('traces.filters.error') },
                { value: 'ok', label: t('traces.filters.ok') },
              ]}
            />
            <FilterSelect
              label={t('traces.filters.minDuration')}
              value={minDuration}
              onChange={value => updateFilter('min', value)}
              options={[{ value: '', label: t('common.all') }, ...durationThresholds.map(ms => ({ value: String(ms), label: formatDuration(ms) }))]}
            />
            <TimeRangePicker seconds={seconds} onChange={changeRange} fixed={fixed} />
            <InfoTip>{t('traces.limitHint', { count: traceSearchLimit })}</InfoTip>
          </div>
        </>
      }
    >
      <Panel className="overflow-x-auto">
        {/* Capped at about the sticky header plus nine 37px rows so the detail below stays on the same screen. */}
        <div aria-label={t('traces.list.label')} role="region" className="max-h-[370px] overflow-y-auto">
          {search.isPending ? (
            <div className="p-4"><Skeleton height={160} /></div>
          ) : search.isError ? (
            <SourceErrorState error={search.error} onRetry={runSearch} />
          ) : items.length === 0 ? (
            noServices ? (
              <EmptyState
                title={t('traces.list.noServices')}
                action={
                  <span className="flex items-center gap-1">
                    <Button size="sm" onClick={runSearch}>{t('common.refresh')}</Button>
                    <InfoTip>{t('traces.list.noServicesHint')}</InfoTip>
                  </span>
                }
              />
            ) : (
              <EmptyState title={t('traces.list.noMatch')} action={<Button size="sm" onClick={runSearch}>{t('common.refresh')}</Button>} />
            )
          ) : (
            <Table aria-label={t('traces.list.table')} className="min-w-[760px] tabular-nums">
              <THead>
                <Tr>
                  <Th className="sticky top-0 bg-panel text-left text-dim">{t('traces.list.startTime')}</Th>
                  <Th className="sticky top-0 bg-panel text-left text-dim">{t('traces.list.entry')}</Th>
                  <Th className="sticky top-0 bg-panel text-left text-dim">{t('traces.list.status')}</Th>
                  <Th className="sticky top-0 bg-panel text-right text-dim">{t('traces.list.duration')}</Th>
                  <Th className="sticky top-0 bg-panel text-right text-dim">{t('traces.list.spans')}</Th>
                  <Th className="sticky top-0 bg-panel text-left text-dim">{t('traces.list.traceId')}</Th>
                </Tr>
              </THead>
              <TBody ref={bodyRef}>
                {items.map(trace => {
                  const selected = trace.trace_id === selectedId;
                  return (
                    <Tr
                      key={trace.trace_id}
                      selected={selected}
                      tabIndex={0}
                      data-quiet-focus
                      aria-selected={selected}
                      onClick={() => select(trace.trace_id)}
                      onKeyDown={event => {
                        if (event.target === event.currentTarget && (event.key === 'Enter' || event.key === ' ')) {
                          event.preventDefault();
                          select(trace.trace_id);
                        }
                      }}
                      className="scroll-mt-9 motion-fast transition-colors focus-visible:bg-panel-2 focus-visible:shadow-[inset_0_0_0_1.5px_var(--color-accent-fg)]"
                    >
                      <Td className="py-2 text-muted">
                        <Tooltip content={formatTime(trace.start, timeZone, 'date')}><span>{formatTime(trace.start, timeZone, 'time')}</span></Tooltip>
                      </Td>
                      <Td className="py-2 font-mono text-xs font-medium">
                        {trace.root_service || trace.root_name ? `${trace.root_service} · ${trace.root_name}` : <span className="font-sans font-normal text-dim">{t('traces.list.rootPending')}</span>}
                      </Td>
                      <Td className="py-2">{trace.error_count > 0 ? <StatusPill tone="bad">{t('traces.filters.error')}</StatusPill> : <StatusPill tone="ok">{t('traces.filters.ok')}</StatusPill>}</Td>
                      <Td className="py-2 text-right">{formatDuration(trace.duration_ms)}</Td>
                      <Td className="py-2 text-right text-muted">{trace.span_count}</Td>
                      <Td className="py-2 font-mono text-xs text-muted">
                        <Tooltip content={trace.trace_id}><span>{trace.trace_id.slice(0, 16)}</span></Tooltip>
                      </Td>
                    </Tr>
                  );
                })}
              </TBody>
            </Table>
          )}
        </div>
      </Panel>

      {selectedId && <TraceDetailPanel traceId={selectedId} />}
    </PinnedPage>
  );
}
