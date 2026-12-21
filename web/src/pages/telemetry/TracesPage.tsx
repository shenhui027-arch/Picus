import { memo, useCallback, useEffect, useMemo, useRef, useState, type MouseEvent } from 'react';
import { keepPreviousData, useQuery } from '@tanstack/react-query';
import { ArrowLeft, ChevronLeft, ChevronRight, GitCompareArrows, SlidersHorizontal, X } from 'lucide-react';
import { useTranslation } from 'react-i18next';
import { useExploreParams } from './exploreNavigation';
import { useTimezone } from '../../lib/session';
import { Badge, Button, FilterBox, FilterSelect, IconButton, Input, Panel, PinnedPage, Popover, PopoverContent, PopoverTrigger, Segmented, Select, SelectContent, SelectItem, SelectTrigger, SelectValue, StaleStrip, Tooltip } from '../../ui';
import { defaultRangeSeconds, fixedRange, formatDuration, formatTime, GrafanaLink, Pager, parseRangeSeconds, SourceErrorState, TimeRangePicker, useCursorPages, useTimeRange, type TimeRange } from './common';
import { ExploreHeader } from './ExploreTabs';
import { traceServiceScope } from './links';
import { TraceComparePanel } from './TraceComparePanel';
import { TraceListEmpty } from './TraceListEmpty';
import { TraceDetailPanel } from './TraceDetail';
import { TraceOverview } from './TraceOverview';
import { tracePoint, useTraceSelection } from './traceSelection';
import { fetchTraceServices, fetchTraceTags, fetchTraceTagValues, searchTraces, traceSearchLimit, traceSearchSizes, type TraceSummary } from './tracesApi';

type TraceSort = 'priority' | 'slowest' | 'newest';
const traceSorts: TraceSort[] = ['priority', 'slowest', 'newest'];

export function TracesPage() {
  const { t } = useTranslation('telemetry');
  const [params, setParams] = useExploreParams();
  const fixed = fixedRange(params.get('from'), params.get('to'));
  const { range, seconds, setSeconds, refresh } = useTimeRange(parseRangeSeconds(params.get('range')), fixed);
  const timeZone = useTimezone();
  const [searchCount, setSearchCount] = useState(0);
  // The trace last opened stays marked in the list after going back to it.
  const [lastOpened, setLastOpened] = useState('');
  const [sortBy, setSortBy] = useState<TraceSort>('priority');

  const service = params.get('service') ?? '';
  const host = params.get('host');
  const requestedNamespace = params.get('namespace') ?? '';
  const requestedEnvironment = params.get('environment') ?? '';
  const inspectScope = params.get('service_scope') === '1' && !!service && !!(requestedNamespace || requestedEnvironment);
  const instance = params.get('instance') ?? '';
  const endpoint = params.get('endpoint') ?? '';
  const status = params.get('status') ?? '';
  const minDuration = params.get('min') ?? '';
  const maxDuration = params.get('max') ?? '';
  const durationScope = params.get('scope') === 'span' ? 'span' : 'trace';
  const tags = params.getAll('tag');
  const traceParam = params.get('trace') ?? '';

  const [endpointDraft, setEndpointDraft] = useState(endpoint);
  const [jumpOpen, setJumpOpen] = useState(false);
  const [tagKey, setTagKey] = useState('');
  const [tagVal, setTagVal] = useState('');
  const [tagPopoverOpen, setTagPopoverOpen] = useState(false);

  // Slow vs normal trace comparison pair.
  const [compareBaseline, setCompareBaseline] = useState<TraceSummary | null>(null);
  const [compareTarget, setCompareTarget] = useState<{ slow: string; normal: string; service: string; endpoint: string } | null>(null);

  useEffect(() => setEndpointDraft(endpoint), [endpoint]);

  function runSearch() {
    refresh();
    setSearchCount(count => count + 1);
  }

  function updateFilter(key: string, value: string) {
    setParams(prev => {
      const next = new URLSearchParams(prev);
      if (value) next.set(key, value);
      else next.delete(key);
      if (key === 'service' && value !== service) {
        next.delete('namespace');
        next.delete('environment');
        next.delete('service_scope');
        next.delete('instance');
      }
      next.delete('trace');
      return next;
    }, { replace: true });
    refresh();
  }

  function addTag(expr: string) {
    const clean = expr.trim();
    if (!clean || !clean.includes('=')) return;
    setParams(prev => {
      const next = new URLSearchParams(prev);
      const existing = next.getAll('tag');
      if (!existing.includes(clean)) next.append('tag', clean);
      next.delete('trace');
      return next;
    }, { replace: true });
    setTagKey('');
    setTagVal('');
    setTagPopoverOpen(false);
    refresh();
  }

  function clearDuration() {
    setParams(prev => {
      const next = new URLSearchParams(prev);
      for (const key of ['min', 'max', 'scope']) next.delete(key);
      next.delete('trace');
      return next;
    }, { replace: true });
    refresh();
  }

  function removeTag(expr: string) {
    setParams(prev => {
      const next = new URLSearchParams(prev);
      const kept = next.getAll('tag').filter(item => item !== expr);
      next.delete('tag');
      for (const item of kept) next.append('tag', item);
      next.delete('trace');
      return next;
    }, { replace: true });
    refresh();
  }

  function changeFixed(window: TimeRange) {
    setParams(prev => {
      const next = new URLSearchParams(prev);
      next.set('from', String(window.start));
      next.set('to', String(window.end));
      next.delete('range');
      next.delete('trace');
      return next;
    }, { replace: true });
  }

  function changeRange(value: number) {
    setSeconds(value);
    setParams(prev => {
      const next = new URLSearchParams(prev);
      next.delete('from');
      next.delete('to');
      if (value === defaultRangeSeconds) next.delete('range');
      else next.set('range', String(value));
      next.delete('trace');
      return next;
    }, { replace: true });
  }

  const select = useCallback((id: string) => {
    setCompareTarget(null);
    if (id) setLastOpened(id);
    setParams(prev => {
      const next = new URLSearchParams(prev);
      if (id) next.set('trace', id);
      else next.delete('trace');
      return next;
    }, { replace: true });
  }, [setParams]);

  const filtered = !!(service || requestedNamespace || requestedEnvironment || instance || endpoint || status || minDuration || maxDuration || tags.length);

  function clearFilters() {
    setEndpointDraft('');
    setParams(prev => {
      const next = new URLSearchParams(prev);
      for (const key of ['service', 'namespace', 'environment', 'service_scope', 'host', 'instance', 'endpoint', 'status', 'min', 'max', 'scope', 'tag', 'trace']) next.delete(key);
      return next;
    }, { replace: true });
    refresh();
  }

  const services = useQuery({
    queryKey: ['telemetry', 'trace-services', range.start, range.end, searchCount],
    queryFn: () => fetchTraceServices(range),
    staleTime: 30_000,
    retry: false,
  });

  const tagsQuery = useQuery({
    queryKey: ['telemetry', 'trace-tags', service, range.start, range.end],
    queryFn: () => fetchTraceTags(range, service || undefined),
    enabled: tagPopoverOpen || inspectScope,
    staleTime: 60_000,
    retry: false,
  });

  const tagValuesQuery = useQuery({
    queryKey: ['telemetry', 'trace-tag-values', tagKey, service, range.start, range.end],
    queryFn: () => fetchTraceTagValues(range, tagKey, service || undefined),
    enabled: tagPopoverOpen && /^(?:resource|span)\.[A-Za-z0-9_][A-Za-z0-9_.-]*$/.test(tagKey),
    staleTime: 60_000,
    retry: false,
  });

  const { namespace, environment } = traceServiceScope(requestedNamespace, requestedEnvironment, inspectScope ? tagsQuery.data : undefined);
  const partialScope = namespace !== requestedNamespace || environment !== requestedEnvironment;
  const [pageSize, setPageSize] = useState(traceSearchLimit);
  // A new search, window or page size starts from the newest page again.
  const pages = useCursorPages(
    JSON.stringify([range.start, range.end, service, namespace, environment, instance, endpoint, status, minDuration, maxDuration, durationScope, tags, searchCount, pageSize]),
  );
  const search = useQuery({
    queryKey: [
      'telemetry',
      'trace-search',
      range.start,
      range.end,
      service,
      namespace,
      environment,
      instance,
      endpoint,
      status,
      minDuration,
      maxDuration,
      durationScope,
      tags.join('\0'),
      searchCount,
      pageSize,
      pages.cursor,
    ],
    queryFn: () =>
      searchTraces(range, {
        service,
        namespace: namespace || undefined,
        environment: environment || undefined,
        instance: instance || undefined,
        endpoint: endpoint || undefined,
        status,
        minDurationMs: minDuration || undefined,
        maxDurationMs: maxDuration || undefined,
        durationScope,
        tags,
      }, { cursor: pages.cursor, limit: pageSize }),
    enabled: !inspectScope || !tagsQuery.isLoading,
    staleTime: 30_000,
    retry: false,
    // A refresh or a changed filter keeps the last result on screen, dimmed, until the new one arrives.
    placeholderData: keepPreviousData,
  });
  const refreshing = search.isPlaceholderData;
  const items = search.data?.items ?? [];
  // Read off the same result as the items: a result kept on screen while the next loads keeps its own.
  const truncated = search.data?.truncated ?? false;
  const sortedItems = useMemo(() => {
    const copy = [...items];
    copy.sort((a, b) => {
      if (sortBy === 'priority') {
        const errDiff = (b.error_count > 0 ? 1 : 0) - (a.error_count > 0 ? 1 : 0);
        if (errDiff !== 0) return errDiff;
        const spanDiff = (b.span_count > 1 ? 1 : 0) - (a.span_count > 1 ? 1 : 0);
        if (spanDiff !== 0) return spanDiff;
        const durDiff = b.duration_ms - a.duration_ms;
        if (durDiff !== 0) return durDiff;
        return b.start - a.start;
      }
      if (sortBy === 'slowest') {
        const durDiff = b.duration_ms - a.duration_ms;
        if (durDiff !== 0) return durDiff;
        return b.start - a.start;
      }
      return b.start - a.start;
    });
    return copy;
  }, [items, sortBy]);
  const selectedId = traceParam;
  const selectedSummary = useMemo(() => sortedItems.find(i => i.trace_id === selectedId) ?? null, [sortedItems, selectedId]);
  const maxItemDuration = useMemo(() => Math.max(1, ...sortedItems.map(tItem => tItem.duration_ms)), [sortedItems]);

  const serviceNames = [...(services.data?.items ?? [])];
  if (service && !serviceNames.includes(service)) serviceNames.push(service);
  const noServices = services.isSuccess && services.data.items.length === 0;
  const nothingOpen = !selectedId && !compareTarget;
  // With no trace open and none to list, the list's message takes the whole width.
  const listAlone = nothingOpen && !search.isPending && sortedItems.length === 0;
  // An open trace or comparison covers the whole page; the list stays laid out beneath it, so going
  // back finds it where it was, without drawing it again.
  const open = !nothingOpen;
  const openIndex = selectedId && !compareTarget ? sortedItems.findIndex(item => item.trace_id === selectedId) : -1;

  const startCompareWith = (other: TraceSummary) => {
    if (!compareBaseline) {
      setCompareBaseline(other);
      return;
    }
    if (compareBaseline.trace_id === other.trace_id) {
      setCompareBaseline(null);
      return;
    }
    const slow = compareBaseline.duration_ms >= other.duration_ms ? compareBaseline : other;
    const normal = compareBaseline.duration_ms >= other.duration_ms ? other : compareBaseline;
    setCompareTarget({
      slow: slow.trace_id,
      normal: normal.trace_id,
      service: slow.root_service || service || 'unknown',
      endpoint: slow.root_name || endpoint || 'unknown',
    });
    setCompareBaseline(null);
  };

  return (
    <PinnedPage
      flush
      scroll="none"
      header={open ? (
        <div className="flex items-center gap-3 border-b border-panel-2 px-4 py-2.5 md:px-7">
          <Button size="sm" variant="ghost" onClick={() => (compareTarget ? setCompareTarget(null) : select(''))}>
            <ArrowLeft size={14} aria-hidden />
            {t('traces.detail.backToList')}
          </Button>
          {openIndex >= 0 && (
            <span className="ui-reveal flex items-center gap-1 text-xs text-muted">
              <IconButton label={t('traces.detail.prevTrace')} disabled={openIndex === 0} onClick={() => select(sortedItems[openIndex - 1].trace_id)}>
                <ChevronLeft size={15} aria-hidden />
              </IconButton>
              <span className="min-w-12 text-center tabular-nums">{openIndex + 1} / {sortedItems.length}</span>
              <IconButton label={t('traces.detail.nextTrace')} disabled={openIndex === sortedItems.length - 1} onClick={() => select(sortedItems[openIndex + 1].trace_id)}>
                <ChevronRight size={15} aria-hidden />
              </IconButton>
            </span>
          )}
        </div>
      ) : (
        <ExploreHeader
          tab="traces"
          links={
            <div className="flex items-center gap-2">
              <Popover open={jumpOpen} onOpenChange={setJumpOpen}>
                <PopoverTrigger asChild>
                  <Button variant="secondary" size="sm">{t('traces.filters.traceIdPlaceholder')}</Button>
                </PopoverTrigger>
                <PopoverContent align="end" className="w-96 p-3">
                  <form className="flex items-center gap-2" onSubmit={event => {
                    event.preventDefault();
                    const id = String(new FormData(event.currentTarget).get('trace') ?? '').trim();
                    if (!id) return;
                    setJumpOpen(false);
                    select(id);
                  }}>
                    <Input name="trace" aria-label="Trace ID" placeholder="Trace ID" required className="min-w-0 flex-1 font-mono" />
                    <Button type="submit" variant="primary">{t('traces.filters.openTrace')}</Button>
                  </form>
                </PopoverContent>
              </Popover>
              {search.data?.query && !search.isPlaceholderData && <GrafanaLink compact source="tempo" query={search.data.query} range={range} />}
            </div>
          }
          query={
            <>
              <FilterSelect
                className="min-w-0 @[34rem]:max-w-60"
                label={t('traces.filters.service')}
                value={service}
                onChange={value => updateFilter('service', value)}
                options={[{ value: '', label: t('common.all') }, ...serviceNames.map(name => ({ value: name, label: name }))]}
              />
              <FilterBox label={t('traces.filters.endpoint')}>
                <input
                  type="text"
                  aria-label={t('traces.filters.endpoint')}
                  value={endpointDraft}
                  onChange={e => setEndpointDraft(e.target.value)}
                  onBlur={() => {
                    if (endpointDraft.trim() !== endpoint) updateFilter('endpoint', endpointDraft.trim());
                  }}
                  onKeyDown={e => {
                    if (e.key === 'Enter') updateFilter('endpoint', endpointDraft.trim());
                  }}
                  placeholder={t('traces.filters.endpointPlaceholder')}
                  className="w-32 min-w-0 flex-1 bg-transparent text-[13px] text-fg outline-none placeholder:text-dim"
                />
              </FilterBox>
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
              <Popover open={tagPopoverOpen} onOpenChange={setTagPopoverOpen}>
                <PopoverTrigger asChild>
                  <Button variant="secondary">
                    <SlidersHorizontal size={13} aria-hidden />
                    {t('traces.filters.more')}
                  </Button>
                </PopoverTrigger>
                <PopoverContent align="start" className="w-80 space-y-3 p-3">
                  <div className="space-y-1">
                    <span className="text-[11px] font-medium text-dim">{t('traces.filters.durationRange')}</span>
                    <div className="flex items-center gap-1.5 text-xs">
                      <Select
                        value={durationScope}
                        onValueChange={value => updateFilter('scope', value === 'span' ? 'span' : '')}
                      >
                        <SelectTrigger aria-label={t('traces.filters.durationScope')} className="h-8 w-auto bg-bg px-2 text-xs text-muted">
                          <SelectValue />
                        </SelectTrigger>
                        <SelectContent>
                          <SelectItem value="trace">{t('traces.filters.scopeTrace')}</SelectItem>
                          <SelectItem value="span">{t('traces.filters.scopeSpan')}</SelectItem>
                        </SelectContent>
                      </Select>
                      <Input type="number" min={0} value={minDuration} onChange={e => updateFilter('min', e.target.value)} placeholder={t('traces.filters.minMs')} className="h-8 min-w-0 flex-1 font-mono text-xs" />
                      <span className="text-dim">–</span>
                      <Input type="number" min={0} value={maxDuration} onChange={e => updateFilter('max', e.target.value)} placeholder={t('traces.filters.maxMs')} className="h-8 min-w-0 flex-1 font-mono text-xs" />
                    </div>
                  </div>
                  <div className="space-y-1">
                    <label className="text-[11px] font-medium text-dim">{t('traces.filters.tagKey')}</label>
                    <Input
                      value={tagKey}
                      onChange={e => setTagKey(e.target.value)}
                      placeholder="span.http.method"
                      list="trace-tag-keys"
                      className="h-8 font-mono text-xs"
                    />
                    <datalist id="trace-tag-keys">
                      {(tagsQuery.data?.items ?? []).map(k => (
                        <option key={k} value={k} />
                      ))}
                    </datalist>
                  </div>
                  <div className="space-y-1">
                    <label className="text-[11px] font-medium text-dim">{t('traces.filters.tagValue')}</label>
                    <Input
                      value={tagVal}
                      onChange={e => setTagVal(e.target.value)}
                      placeholder="GET"
                      list="trace-tag-vals"
                      onKeyDown={e => {
                        if (e.key === 'Enter' && tagKey && tagVal) addTag(`${tagKey}=${tagVal}`);
                      }}
                      className="h-8 font-mono text-xs"
                    />
                    <datalist id="trace-tag-vals">
                      {(tagValuesQuery.data?.items ?? []).map(v => (
                        <option key={v.value} value={v.value} />
                      ))}
                    </datalist>
                  </div>
                  <Button size="sm" variant="primary" disabled={!tagKey.trim() || !tagVal.trim()} onClick={() => addTag(`${tagKey.trim()}=${tagVal.trim()}`)}>
                    {t('traces.filters.applyTag')}
                  </Button>
                </PopoverContent>
              </Popover>
            </>
          }
          range={<TimeRangePicker seconds={seconds} onChange={changeRange} fixed={fixed} onFixed={changeFixed} />}
          run={
            <Button variant="primary" onClick={runSearch}>
              {t('explore.run')}
            </Button>
          }
        >
          {services.isError && (
            <StaleStrip message={t('common.traceServicesFailed')} onRetry={() => void services.refetch()} />
          )}
          {partialScope && <p role="status" className="ui-reveal m-0 text-xs text-warn [overflow-wrap:anywhere]">
            {t('scope.partial', { scope: [service, namespace, environment].filter(Boolean).join(' / ') })}
          </p>}
          {(host || namespace || environment || instance || tags.length > 0 || minDuration || maxDuration) && (
            <div className="flex min-w-0 flex-wrap items-center gap-1.5">
              {!(inspectScope && tagsQuery.isLoading) && (['namespace', 'environment'] as const).map(key => {
                const value = key === 'namespace' ? namespace : environment;
                if (!value) return null;
                const label = `${t(`scope.dimensions.${key}`)} · ${value}`;
                return <FilterChip key={key} label={label} removeLabel={t('scope.remove', { name: label })} onRemove={() => updateFilter(key, '')} />;
              })}
              {instance && <FilterChip
                label={`${t('traces.filters.instance')} · ${instance}`}
                removeLabel={t('scope.remove', { name: instance })}
                onRemove={() => updateFilter('instance', '')}
              />}
              {(minDuration || maxDuration) && (
                <FilterChip
                  label={`${t(durationScope === 'span' ? 'traces.filters.scopeSpan' : 'traces.filters.scopeTrace')} ${minDuration || 0}–${maxDuration || '∞'} ms`}
                  removeLabel={t('traces.filters.removeTag', { tag: t('traces.filters.durationRange') })}
                  onRemove={clearDuration}
                />
              )}
              {tags.map(tag => (
                <FilterChip key={tag} label={tag} removeLabel={t('traces.filters.removeTag', { tag })} onRemove={() => removeTag(tag)} />
              ))}
              {host && <span className="min-w-0 text-xs text-muted [overflow-wrap:anywhere]">{t('explore.hostNotApplied', { host })}</span>}
            </div>
          )}
          {compareBaseline && (
            <div className="flex items-center justify-between gap-2 rounded-lg border border-accent/40 bg-accent-soft px-3 py-1.5 text-xs text-accent-text">
              <span>{t('traces.compare.pickSecond', { id: compareBaseline.trace_id.slice(0, 12) })}</span>
              <button type="button" onClick={() => setCompareBaseline(null)} className="hover:underline">{t('traces.compare.cancel')}</button>
            </div>
          )}
        </ExploreHeader>
      )}
    >
      {open && (
        <div className="ui-scroll ui-reveal absolute inset-0 z-10 overflow-y-auto bg-bg px-4 pb-5 pt-4 md:px-7">
          {compareTarget ? (
            <TraceComparePanel
              service={compareTarget.service}
              endpoint={compareTarget.endpoint}
              slowTraceId={compareTarget.slow}
              normalTraceId={compareTarget.normal}
              onClose={() => setCompareTarget(null)}
            />
          ) : (
            <TraceDetailPanel
              fill
              traceId={selectedId}
              onCompare={selectedSummary ? () => startCompareWith(selectedSummary) : undefined}
            />
          )}
        </div>
      )}
      <TraceBrowseBody
        open={open}
        listAlone={listAlone}
        sortedItems={sortedItems}
        truncated={truncated}
        refreshing={refreshing}
        isPending={search.isPending}
        isError={search.isError}
        error={search.error}
        hasData={!!search.data}
        nextCursor={search.data?.next_cursor ?? ''}
        filtered={filtered}
        noServices={noServices}
        selectedId={selectedId}
        lastOpened={lastOpened}
        hasCompareTarget={!!compareTarget}
        compareBaseline={compareBaseline}
        maxItemDuration={maxItemDuration}
        sortBy={sortBy}
        onSortBy={setSortBy}
        page={pages.page}
        pageSize={pageSize}
        cursor={pages.cursor}
        onPrev={pages.prev}
        onNext={pages.next}
        onFirst={pages.first}
        onSize={setPageSize}
        onSelect={select}
        onStartCompare={startCompareWith}
        onBrush={(start, end) => changeFixed({ start: Math.floor(start / 1000), end: Math.ceil(end / 1000) })}
        onClearFilters={clearFilters}
        onRefresh={runSearch}
        onRetry={() => void search.refetch()}
        timeZone={timeZone}
      />
    </PinnedPage>
  );
}

const TraceBrowseBody = memo(function TraceBrowseBody({
  open,
  listAlone,
  sortedItems,
  truncated,
  refreshing,
  isPending,
  isError,
  error,
  hasData,
  nextCursor,
  filtered,
  noServices,
  selectedId,
  lastOpened,
  hasCompareTarget,
  compareBaseline,
  maxItemDuration,
  sortBy,
  onSortBy,
  page,
  pageSize,
  cursor,
  onPrev,
  onNext,
  onFirst,
  onSize,
  onSelect,
  onStartCompare,
  onBrush,
  onClearFilters,
  onRefresh,
  onRetry,
  timeZone,
}: {
  open: boolean;
  listAlone: boolean;
  sortedItems: TraceSummary[];
  truncated: boolean;
  refreshing: boolean;
  isPending: boolean;
  isError: boolean;
  error: unknown;
  hasData: boolean;
  nextCursor: string;
  filtered: boolean;
  noServices: boolean;
  selectedId: string;
  lastOpened: string;
  hasCompareTarget: boolean;
  compareBaseline: TraceSummary | null;
  maxItemDuration: number;
  sortBy: TraceSort;
  onSortBy: (value: TraceSort) => void;
  page: number;
  pageSize: number;
  cursor: string;
  onPrev: () => void;
  onNext: (cursor: string) => void;
  onFirst: () => void;
  onSize: (size: number) => void;
  onSelect: (id: string) => void;
  onStartCompare: (trace: TraceSummary) => void;
  onBrush: (start: number, end: number) => void;
  onClearFilters: () => void;
  onRefresh: () => void;
  onRetry: () => void;
  timeZone: string | undefined;
}) {
  const { t } = useTranslation('telemetry');
  const pick = useTraceSelection();
  const picked = useMemo(() => new Set(pick.items.map(item => item.key)), [pick.items]);
  // The trace under the pointer, in the list or in the overview: each lights the other's mark.
  const [hoveredId, setHoveredId] = useState<string | null>(null);
  const listRef = useRef<HTMLUListElement>(null);

  // Another page starts at the top of the list.
  useEffect(() => {
    listRef.current?.parentElement?.scrollTo({ top: 0 });
  }, [cursor]);

  useEffect(() => {
    listRef.current?.querySelector('[aria-selected="true"]')?.scrollIntoView({ block: 'nearest' });
  }, [selectedId, sortedItems]);

  const handleSelect = useCallback((id: string) => {
    setHoveredId(null);
    onSelect(id);
  }, [onSelect]);

  return (
      <div inert={open} className="flex min-h-0 flex-1 flex-col gap-4 overflow-y-auto px-4 pb-5 pt-4 md:px-7 [body:has([data-chart-actions])_&]:pb-20">
        {!listAlone && (
          <div className="min-w-0 shrink-0">
            {isPending ? (
              <Panel>
                <div role="status" aria-label={t('traces.overview.chart')} className="flex flex-col gap-3 p-4">
                  <span className="ui-skeleton h-4 w-48 rounded" />
                  <span className="ui-skeleton rounded-lg" style={{ height: 150 }} />
                </div>
              </Panel>
            ) : isError && !hasData ? null : (
              <Panel>
                <TraceOverview traces={sortedItems} truncated={truncated} dimmed={refreshing} activeId={hoveredId} onActive={setHoveredId} onSelect={handleSelect} onBrush={onBrush} chartHeight={150}
                  first={hasData && (page > 0 || !!nextCursor) ? page * pageSize + 1 : undefined}
                />
              </Panel>
            )}
          </div>
        )}
        <aside className={`flex shrink-0 flex-col overflow-hidden rounded-[10px] border border-line bg-panel ${listAlone ? 'md:h-full md:flex-1' : 'md:min-h-[180px] md:max-h-full md:shrink'}`}>
          {!listAlone && (
            <div className="flex items-center justify-between gap-2 border-b border-panel-2 px-3 py-2 text-xs text-dim">
              <span className="inline-flex items-center gap-1.5">
                <span>{t('traces.list.label')}</span>
                {hasData && <span className="tabular-nums text-muted">{sortedItems.length}</span>}
              </span>
              <Segmented
                value={sortBy}
                onChange={onSortBy}
                label={t('traces.sort.label')}
                className="h-7 bg-bg/60"
                options={traceSorts.map(mode => ({ value: mode, label: t(`traces.sort.${mode}`) }))}
              />
            </div>
          )}
          {sortedItems.length > 0 && (
            <div aria-hidden className={`hidden gap-x-4 border-b border-panel-2 px-4 py-1.5 text-[11px] font-medium text-dim md:grid ${wideCols}`}>
              <span>{t('traces.list.startTime')}</span>
              <span>{t('traces.list.entry')}</span>
              <span>{t('traces.list.calls')}</span>
              <span className="text-right">{t('traces.list.spans')}</span>
              <span />
              <span className="text-right">{t('traces.list.duration')}</span>
              <span />
            </div>
          )}
          <div className={`ui-scroll min-h-0 flex-1 overflow-y-auto ${listAlone ? 'flex items-center justify-center' : ''}`}>
            {isError && hasData && <StaleStrip onRetry={onRetry} />}
            {isPending ? (
              <TraceListSkeleton />
            ) : isError && !hasData ? (
              <SourceErrorState error={error} onRetry={onRetry} />
            ) : sortedItems.length === 0 ? (
              <TraceListEmpty
                truncated={truncated}
                nextCursor={nextCursor}
                filtered={filtered}
                noServices={noServices}
                onNext={onNext}
                onClearFilters={onClearFilters}
                onRefresh={onRefresh}
              />
            ) : (
              <>
              <ul ref={listRef} className={`motion-base divide-y divide-panel-2 transition-opacity ${refreshing ? 'opacity-60' : ''}`}>
                {sortedItems.map(trace => {
                  const selected = trace.trace_id === (selectedId || lastOpened) && !hasCompareTarget;
                  const err = trace.error_count > 0;
                  const pct = Math.min(100, Math.max(4, (trace.duration_ms / maxItemDuration) * 100));
                  const isBase = compareBaseline?.trace_id === trace.trace_id;
                  const called = (trace.services ?? []).filter(name => name !== trace.root_service);
                  const root = trace.root_service || trace.root_name ? `${trace.root_service} · ${trace.root_name}` : t('traces.list.rootPending');
                  const canPick = pick.enabled && !!trace.trace_id;
                  const checked = picked.has(trace.trace_id);
                  const toggle = () => {
                    if (!refreshing) pick.select(tracePoint(trace, t('traces.title'), timeZone), true);
                  };
                  const rowHandlers = {
                    onClick: (event: MouseEvent) => {
                      if (event.shiftKey && canPick) toggle();
                      else handleSelect(trace.trace_id);
                    },
                    onContextMenu: (event: MouseEvent) => {
                      if (!event.altKey || !checked) return;
                      event.preventDefault();
                      toggle();
                    },
                    onMouseEnter: () => setHoveredId(trace.trace_id),
                    onMouseLeave: () => setHoveredId(null),
                  };
                  const state = `${checked ? 'bg-accent-soft' : selected ? 'bg-selected' : hoveredId === trace.trace_id ? 'bg-panel-2/70' : ''} ${isBase ? 'ring-1 ring-inset ring-accent-fg' : ''}`;
                  const compare = (
                    <Tooltip content={compareBaseline ? t('traces.compare.withThis') : t('traces.compare.pickFirst')}>
                      <button
                        type="button"
                        onClick={e => {
                          e.stopPropagation();
                          onStartCompare(trace);
                        }}
                        aria-label={t('traces.compare.action')}
                        className={`-my-1 rounded p-1 transition-opacity hover:bg-panel-2 hover:text-fg ${
                          isBase ? 'opacity-100 text-accent-fg' : 'opacity-0 group-hover:opacity-100 focus-visible:opacity-100'
                        }`}
                      >
                        <GitCompareArrows size={12} aria-hidden />
                      </button>
                    </Tooltip>
                  );
                  const bar = <div className={`h-full rounded-full ${err ? 'bg-bad' : 'bg-accent-fg/70'}`} style={{ width: `${pct}%` }} />;
                  const calledCell = called.length > 0 ? (
                    <Tooltip content={called.join(', ')}>
                      <span className="hidden min-w-0 truncate font-mono text-[11px] text-dim md:block">
                        {called.join(', ')}
                      </span>
                    </Tooltip>
                  ) : (
                    <span className="hidden min-w-0 truncate font-mono text-[11px] text-dim md:block">—</span>
                  );
                  return (
                    <li key={trace.trace_id} aria-selected={selected}>
                      <div {...rowHandlers} className={`motion-fast group relative grid min-h-9 cursor-pointer items-center gap-x-4 px-4 py-1.5 transition-colors hover:bg-panel-2/70 ${wideCols} ${state}`}>
                        <span className="hidden text-[11px] tabular-nums text-dim md:block">{formatTime(trace.start, timeZone, 'time')}</span>
                        <span className="flex min-w-0 items-center gap-2">
                          {canPick && <label className="-m-1 flex size-6 shrink-0 cursor-pointer items-center justify-center" onClick={event => event.stopPropagation()}>
                            <input type="checkbox" checked={checked} disabled={refreshing} onChange={toggle}
                              aria-label={`${t('traces.title')} · ${trace.trace_id}`}
                              className="size-4 cursor-pointer accent-accent-fg disabled:cursor-default" />
                          </label>}
                          <Tooltip content={canPick ? <>{root}<br />{t('traces.overview.pickPoint')}</> : root}>
                            <button
                              type="button"
                              aria-keyshortcuts={canPick ? 'Shift+Enter Shift+Space' : undefined}
                              onKeyDown={event => {
                                if (!canPick || !event.shiftKey || (event.key !== 'Enter' && event.key !== ' ')) return;
                                event.preventDefault();
                                if (!event.repeat) toggle();
                              }}
                              className="min-w-0 truncate text-left font-mono text-xs font-semibold text-fg transition-colors hover:text-accent-fg"
                            >
                              {root}
                            </button>
                          </Tooltip>
                          {err && <Badge tone="bad">{t('traces.list.failures', { count: trace.error_count })}</Badge>}
                        </span>
                        {calledCell}
                        <span className="hidden text-right text-[11px] tabular-nums text-dim md:block">{trace.span_count}</span>
                        <div aria-hidden className="hidden h-1.5 overflow-hidden rounded-full bg-panel-2 md:block">{bar}</div>
                        <span className={`text-right font-mono text-xs font-semibold tabular-nums ${err ? 'text-bad' : 'text-fg'}`}>{formatDuration(trace.duration_ms)}</span>
                        <span className="hidden justify-end md:flex">{compare}</span>
                      </div>
                    </li>
                  );
                })}
              </ul>
              {truncated && (
                <p role="note" className={`motion-base m-0 border-t border-panel-2 px-3 py-2 text-xs text-warn transition-opacity ${refreshing ? 'opacity-60' : ''}`}>
                  {t('traces.overview.sampleOnly', { count: sortedItems.length })}
                </p>
              )}
              </>
            )}
          </div>
          {hasData && (page > 0 || !!nextCursor) && (
            <Pager
              page={page}
              nextCursor={nextCursor}
              onPrev={onPrev}
              onNext={onNext}
              onFirst={onFirst}
              size={pageSize}
              sizes={traceSearchSizes}
              onSize={onSize}
              busy={refreshing}
            />
          )}
        </aside>
      </div>
  );
});

/** Rows shaped like the list's own, standing in for it on first load. */
/** The list's columns, one row a trace: start, entry with its failures, the services it called, spans, the duration bar, the duration, the compare button. */
const wideCols = 'grid-cols-[minmax(0,1fr)_auto] md:grid-cols-[64px_minmax(0,1.3fr)_minmax(0,1fr)_48px_minmax(100px,200px)_76px_24px]';

function TraceListSkeleton() {
  const { t } = useTranslation();
  return (
    <div role="status" aria-label={t('loading')} className="divide-y divide-panel-2">
      {Array.from({ length: 12 }, (_, n) => (
        <div key={n} className={`grid min-h-9 items-center gap-x-4 px-4 py-1.5 ${wideCols}`}>
          <span className="ui-skeleton hidden h-3 w-12 rounded md:block" />
          <span className="ui-skeleton h-3.5 rounded" style={{ width: `${42 + ((n * 19) % 40)}%` }} />
          <span className="ui-skeleton hidden h-3 rounded md:block" style={{ width: `${30 + ((n * 23) % 50)}%` }} />
          <span className="ui-skeleton hidden h-3 w-6 justify-self-end rounded md:block" />
          <span className="ui-skeleton hidden h-1.5 rounded-full md:block" style={{ width: `${24 + ((n * 37) % 60)}%` }} />
          <span className="ui-skeleton h-3.5 w-12 justify-self-end rounded" />
          <span className="hidden md:block" />
        </div>
      ))}
    </div>
  );
}

/** An active filter shown under the query bar, removable in place. */
function FilterChip({ label, removeLabel, onRemove }: { label: string; removeLabel: string; onRemove: () => void }) {
  return (
    <span className="ui-reveal inline-flex max-w-full items-center gap-1 rounded-md bg-accent-soft pl-2 text-xs text-accent-text">
      <span className="truncate" title={label}>{label}</span>
      <IconButton label={removeLabel} onClick={onRemove} className="!size-6 !text-accent-text">
        <X size={11} aria-hidden />
      </IconButton>
    </span>
  );
}
