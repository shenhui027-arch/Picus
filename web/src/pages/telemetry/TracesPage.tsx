import { useEffect, useMemo, useRef, useState } from 'react';
import { useQuery } from '@tanstack/react-query';
import { GitCompareArrows, PanelLeftClose, PanelLeftOpen, Plus, X } from 'lucide-react';
import { useTranslation } from 'react-i18next';
import { useSearchParams } from 'react-router';
import { Button, EmptyState, FilterBox, IconButton, InfoTip, Input, PageHeader, Panel, PinnedPage, Popover, PopoverContent, PopoverTrigger, StatusPill, Tooltip } from '../../ui';
import { defaultRangeSeconds, formatDuration, formatTime, FilterSelect, GrafanaLink, parseRangeSeconds, Skeleton, SourceErrorState, TimeRangePicker, useSiteTimezone, useTimeRange, type TimeRange } from './common';
import { ExploreTabs } from './ExploreTabs';
import { traceServiceScope } from './links';
import { TraceComparePanel } from './TraceComparePanel';
import { TraceDetailPanel } from './TraceDetail';
import { fetchTraceServices, fetchTraceTags, fetchTraceTagValues, searchTraces, traceSearchLimit, type TraceSummary } from './tracesApi';

type TraceSort = 'priority' | 'slowest' | 'newest';
const traceSorts: TraceSort[] = ['priority', 'slowest', 'newest'];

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
  const [searchCount, setSearchCount] = useState(0);
  const [listCollapsed, setListCollapsed] = useState(false);
  const [sortBy, setSortBy] = useState<TraceSort>('priority');

  const service = params.get('service') ?? '';
  const requestedNamespace = params.get('namespace') ?? '';
  const requestedEnvironment = params.get('environment') ?? '';
  const inspectScope = params.get('service_scope') === '1' && !!service && !!(requestedNamespace || requestedEnvironment);
  const endpoint = params.get('endpoint') ?? '';
  const status = params.get('status') ?? '';
  const minDuration = params.get('min') ?? '';
  const maxDuration = params.get('max') ?? '';
  const durationScope = params.get('scope') === 'span' ? 'span' : 'trace';
  const tags = params.getAll('tag');
  const traceParam = params.get('trace') ?? '';

  const [endpointDraft, setEndpointDraft] = useState(endpoint);
  const [traceIdDraft, setTraceIdDraft] = useState(traceParam);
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

  function select(id: string) {
    setCompareTarget(null);
    setParams(prev => {
      const next = new URLSearchParams(prev);
      next.set('trace', id);
      return next;
    }, { replace: true });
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
  const search = useQuery({
    queryKey: [
      'telemetry',
      'trace-search',
      range.start,
      range.end,
      service,
      namespace,
      environment,
      endpoint,
      status,
      minDuration,
      maxDuration,
      durationScope,
      tags.join('\0'),
      searchCount,
    ],
    queryFn: () =>
      searchTraces(range, {
        service,
        namespace: namespace || undefined,
        environment: environment || undefined,
        endpoint: endpoint || undefined,
        status,
        minDurationMs: minDuration || undefined,
        maxDurationMs: maxDuration || undefined,
        durationScope,
        tags,
      }),
    enabled: !inspectScope || !tagsQuery.isLoading,
    staleTime: 30_000,
    retry: false,
  });

  const items = search.data?.items ?? [];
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
  const selectedId = traceParam || sortedItems[0]?.trace_id || '';
  const selectedSummary = useMemo(() => sortedItems.find(i => i.trace_id === selectedId) ?? null, [sortedItems, selectedId]);
  const maxItemDuration = useMemo(() => Math.max(1, ...sortedItems.map(tItem => tItem.duration_ms)), [sortedItems]);

  const serviceNames = [...(services.data?.items ?? [])];
  if (service && !serviceNames.includes(service)) serviceNames.push(service);
  const listRef = useRef<HTMLUListElement>(null);
  useEffect(() => {
    listRef.current?.querySelector('[aria-selected="true"]')?.scrollIntoView({ block: 'nearest' });
  }, [selectedId, sortedItems]);
  const noServices = services.isSuccess && services.data.items.length === 0;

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
      scroll="none"
      header={
        <>
          <PageHeader
            title={t('explore.title')}
            actions={
              <>
                <Button size="sm" variant="secondary" onClick={() => setListCollapsed(c => !c)}>
                  {listCollapsed ? <PanelLeftOpen size={14} aria-hidden /> : <PanelLeftClose size={14} aria-hidden />}
                  {t(listCollapsed ? 'traces.list.show' : 'traces.list.hide')}
                </Button>
                <GrafanaLink source="tempo" query={search.data?.query ?? '{}'} range={range} />
                <Button variant="primary" onClick={runSearch}>
                  {t('traces.search')}
                </Button>
              </>
            }
          />
          <ExploreTabs activeTab="traces" />
          <div className="flex flex-wrap items-center gap-2">
            <FilterSelect
              label={t('traces.filters.service')}
              value={service}
              onChange={value => updateFilter('service', value)}
              options={[{ value: '', label: t('common.all') }, ...serviceNames.map(name => ({ value: name, label: name }))]}
            />
            <FilterBox label={t('traces.filters.endpoint')}>
              <input
                type="text"
                value={endpointDraft}
                onChange={e => setEndpointDraft(e.target.value)}
                onBlur={() => {
                  if (endpointDraft.trim() !== endpoint) updateFilter('endpoint', endpointDraft.trim());
                }}
                onKeyDown={e => {
                  if (e.key === 'Enter') updateFilter('endpoint', endpointDraft.trim());
                }}
                placeholder={t('traces.filters.endpointPlaceholder')}
                className="w-32 bg-transparent text-xs text-fg outline-none placeholder:text-dim"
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
            <FilterBox label={t('traces.filters.durationRange')}>
              <div className="flex items-center gap-1 text-xs">
                <select
                  aria-label={t('traces.filters.durationScope')}
                  value={durationScope}
                  onChange={e => updateFilter('scope', e.target.value === 'span' ? 'span' : '')}
                  className="bg-transparent text-muted outline-none"
                >
                  <option value="trace">{t('traces.filters.scopeTrace')}</option>
                  <option value="span">{t('traces.filters.scopeSpan')}</option>
                </select>
                <input
                  type="number"
                  min={0}
                  value={minDuration}
                  onChange={e => updateFilter('min', e.target.value)}
                  placeholder="min ms"
                  className="w-16 bg-transparent text-right font-mono text-xs text-fg outline-none placeholder:text-dim"
                />
                <span className="text-dim">–</span>
                <input
                  type="number"
                  min={0}
                  value={maxDuration}
                  onChange={e => updateFilter('max', e.target.value)}
                  placeholder="max ms"
                  className="w-16 bg-transparent text-right font-mono text-xs text-fg outline-none placeholder:text-dim"
                />
              </div>
            </FilterBox>
            <FilterBox label="Trace ID">
              <input
                type="text"
                value={traceIdDraft}
                onChange={e => setTraceIdDraft(e.target.value)}
                onKeyDown={e => {
                  if (e.key === 'Enter' && traceIdDraft.trim()) select(traceIdDraft.trim());
                }}
                placeholder={t('traces.filters.traceIdPlaceholder')}
                className="w-28 bg-transparent font-mono text-xs text-fg outline-none placeholder:text-dim"
              />
            </FilterBox>
            <Popover open={tagPopoverOpen} onOpenChange={setTagPopoverOpen}>
              <PopoverTrigger asChild>
                <Button size="sm" variant="secondary">
                  <Plus size={13} aria-hidden />
                  {t('traces.filters.addTag')}
                </Button>
              </PopoverTrigger>
              <PopoverContent align="start" className="w-72 space-y-2.5 p-3">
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
            <TimeRangePicker seconds={seconds} onChange={changeRange} fixed={fixed} />
            <InfoTip>{t('traces.limitHint', { count: traceSearchLimit })}</InfoTip>
          </div>
          {partialScope && <p role="status" className="ui-reveal m-0 text-xs text-warn">
            {t('scope.partial', { scope: [service, namespace, environment].filter(Boolean).join(' / ') })}
          </p>}
          {tags.length > 0 && (
            <div className="flex flex-wrap items-center gap-1.5">
              {tags.map(tag => (
                <span key={tag} className="inline-flex items-center gap-1 rounded-full border border-accent/50 bg-accent-soft px-2.5 py-0.5 font-mono text-xs text-accent-text">
                  <span>{tag}</span>
                  <IconButton label={t('traces.filters.removeTag', { tag })} onClick={() => removeTag(tag)} className="!size-4 !rounded-full !text-accent-text hover:bg-transparent">
                    <X size={11} aria-hidden />
                  </IconButton>
                </span>
              ))}
            </div>
          )}
          {compareBaseline && (
            <div className="flex items-center justify-between gap-2 rounded-lg border border-accent/40 bg-accent-soft px-3 py-1.5 text-xs text-accent-text">
              <span>{t('traces.compare.pickSecond', { id: compareBaseline.trace_id.slice(0, 12) })}</span>
              <button type="button" onClick={() => setCompareBaseline(null)} className="hover:underline">{t('traces.compare.cancel')}</button>
            </div>
          )}
        </>
      }
    >
      <div className="flex min-h-0 flex-1 flex-col gap-4 overflow-y-auto md:flex-row md:overflow-hidden">
        {/* Left trace list */}
        {!listCollapsed && (
          <aside className="flex shrink-0 flex-col overflow-hidden rounded-[10px] border border-line bg-panel md:h-full md:w-[340px]">
            <div className="flex items-center justify-between gap-2 border-b border-panel-2 px-3 py-2 text-xs text-dim">
              <span className="inline-flex items-center gap-1.5">
                <span>{t('traces.list.label')}</span>
                {search.data && <span className="tabular-nums text-muted">{sortedItems.length}</span>}
              </span>
              <div role="group" aria-label={t('traces.sort.label')} className="inline-flex items-center rounded-md border border-line bg-bg/60 p-0.5 text-[11px]">
                {traceSorts.map(mode => (
                  <button
                    key={mode}
                    type="button"
                    aria-pressed={sortBy === mode}
                    onClick={() => setSortBy(mode)}
                    className={`motion-fast rounded px-1.5 py-0.5 transition-colors ${
                      sortBy === mode ? 'bg-panel-2 font-medium text-fg' : 'text-dim hover:text-fg'
                    }`}
                  >
                    {t(`traces.sort.${mode}`)}
                  </button>
                ))}
              </div>
            </div>
            <div className="ui-scroll min-h-0 flex-1 overflow-y-auto">
              {search.isPending ? (
                <div className="p-3"><Skeleton height={220} /></div>
              ) : search.isError ? (
                <SourceErrorState error={search.error} onRetry={runSearch} />
              ) : sortedItems.length === 0 ? (
                noServices ? (
                  <EmptyState
                    title={t('traces.list.noServices')}
                    action={<Button size="sm" onClick={runSearch}>{t('common.refresh')}</Button>}
                  />
                ) : (
                  <EmptyState title={t('traces.list.noMatch')} action={<Button size="sm" onClick={runSearch}>{t('common.refresh')}</Button>} />
                )
              ) : (
                <ul ref={listRef} className="divide-y divide-panel-2">
                  {sortedItems.map(trace => {
                    const selected = trace.trace_id === selectedId && !compareTarget;
                    const err = trace.error_count > 0;
                    const pct = Math.min(100, Math.max(4, (trace.duration_ms / maxItemDuration) * 100));
                    const isBase = compareBaseline?.trace_id === trace.trace_id;
                    return (
                      <li key={trace.trace_id} aria-selected={selected}>
                        <div
                          role="button"
                          tabIndex={0}
                          onClick={() => select(trace.trace_id)}
                          onKeyDown={e => {
                            if (e.key === 'Enter' || e.key === ' ') {
                              e.preventDefault();
                              select(trace.trace_id);
                            }
                          }}
                          className={`group relative cursor-pointer px-3 py-2.5 transition-colors hover:bg-panel-2/70 ${
                            selected ? 'bg-selected' : ''
                          } ${isBase ? 'ring-1 ring-inset ring-accent-fg' : ''}`}
                        >
                          <div className="flex items-baseline justify-between gap-2">
                            <span className="min-w-0 truncate font-mono text-xs font-semibold text-fg" title={`${trace.root_service} · ${trace.root_name}`}>
                              {trace.root_service || trace.root_name ? `${trace.root_service} · ${trace.root_name}` : t('traces.list.rootPending')}
                            </span>
                            <span className={`shrink-0 font-mono text-xs font-semibold tabular-nums ${err ? 'text-bad' : 'text-fg'}`}>
                              {formatDuration(trace.duration_ms)}
                            </span>
                          </div>
                          <div className="mt-1 flex items-center justify-between gap-2 text-[11px] text-dim tabular-nums">
                            <span className="flex items-center gap-1.5">
                              <StatusPill tone={err ? 'bad' : 'ok'}>{trace.span_count}</StatusPill>
                              <span>{formatTime(trace.start, timeZone, 'time')}</span>
                              <span className="font-mono">{trace.trace_id.slice(0, 8)}</span>
                            </span>
                            <Tooltip content={compareBaseline ? t('traces.compare.withThis') : t('traces.compare.pickFirst')}>
                              <button
                                type="button"
                                onClick={e => {
                                  e.stopPropagation();
                                  startCompareWith(trace);
                                }}
                                aria-label={t('traces.compare.action')}
                                className={`rounded p-1 transition-opacity hover:bg-panel-2 hover:text-fg ${
                                  isBase ? 'opacity-100 text-accent-fg' : 'opacity-0 group-hover:opacity-100 focus-visible:opacity-100'
                                }`}
                              >
                                <GitCompareArrows size={12} aria-hidden />
                              </button>
                            </Tooltip>
                          </div>
                          <div aria-hidden className="mt-1.5 h-1 w-full overflow-hidden rounded-full bg-panel-2">
                            <div className={`h-full rounded-full ${err ? 'bg-bad' : 'bg-accent-fg/70'}`} style={{ width: `${pct}%` }} />
                          </div>
                        </div>
                      </li>
                    );
                  })}
                </ul>
              )}
            </div>
          </aside>
        )}

        {/* Right full-height trace waterfall / compare */}
        <div className="min-h-0 min-w-0 flex-1 overflow-y-auto">
          {compareTarget ? (
            <TraceComparePanel
              service={compareTarget.service}
              endpoint={compareTarget.endpoint}
              slowTraceId={compareTarget.slow}
              normalTraceId={compareTarget.normal}
              onClose={() => setCompareTarget(null)}
            />
          ) : selectedId ? (
            <TraceDetailPanel
              traceId={selectedId}
              onCompare={() => {
                if (selectedSummary) startCompareWith(selectedSummary);
              }}
            />
          ) : (
            <Panel>
              <EmptyState title={t('traces.list.selectHint')} />
            </Panel>
          )}
        </div>
      </div>
    </PinnedPage>
  );
}
