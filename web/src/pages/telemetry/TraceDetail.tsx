import { keepPreviousData, useQuery } from '@tanstack/react-query';
import { ArrowDown, ArrowUp, ChevronDown, ChevronUp, FileText, GitCompareArrows, ListTree, Route, ScrollText, Search, ShieldCheck, Table as TableIcon, BarChart3, X } from 'lucide-react';
import { useMemo, useState } from 'react';
import { useTranslation } from 'react-i18next';
import { ExploreLink } from './exploreNavigation';
import { formatPercent } from '../../lib/format';
import { useTimezone } from '../../lib/session';
import { Badge, BlockError, Button, CopyButton, Drawer, EmptyState, IconButton, Panel, SearchBox, Segmented, StatusPill, Table, TBody, Td, Th, THead, Tooltip, Tr } from '../../ui';
import { hasEbpfInstrumentation } from './apmApi';
import { errorMessage, formatDuration, formatTime, GrafanaLink, logLevelTone, Skeleton, SourceErrorState, type TimeRange } from './common';
import { classifyLogState, LogCoverageBanner } from './LogCoverageBanner';
import { LogRecordDrawer } from './LogRecordDrawer';
import type { LogRecordRef } from './logsApi';
import { fetchTrace, fetchTraceLogs, type Span, type TraceDetail } from './tracesApi';
import { TraceFlameGraph } from './TraceFlameGraph';
import { computeCriticalPath, computeSelfTimes, seriesBackgrounds, TraceWaterfall, waterfallRows } from './TraceWaterfall';

const maxRows = 500;
type DetailTab = 'tree' | 'table' | 'stats' | 'logs';
type SpanSortKey = 'name' | 'service' | 'self' | 'duration';

/** Failing spans with no failing child: where the error originated rather than where it propagated. */
function deepestErrors(spans: Span[]): Span[] {
  const errored = spans.filter(span => span.status === 'error');
  const parentsOfErrors = new Set(
    errored.filter(span => span.parent_id && span.parent_id !== span.span_id).map(span => span.parent_id),
  );
  return errored.filter(span => !parentsOfErrors.has(span.span_id)).slice(0, 3);
}

export function TraceDetailPanel({
  traceId,
  onCompare,
  onClose,
}: {
  traceId: string;
  /** Kept for caller compatibility; short traces hug their content height. */
  fill?: boolean;
  onCompare?: (trace: TraceDetail) => void;
  /** Closes the trace; without it the panel has no close button. */
  onClose?: () => void;
}) {
  const { t } = useTranslation('telemetry');
  const trace = useQuery({
    queryKey: ['telemetry', 'trace', traceId],
    queryFn: () => fetchTrace(traceId),
    enabled: traceId !== '',
    staleTime: 30_000,
    retry: false,
    // Going from one trace to the next keeps the last one on screen, dimmed, until the next arrives.
    placeholderData: keepPreviousData,
  });

  if (trace.isPending) {
    return (
      <Panel className="min-h-[320px]">
        <section aria-label={t('traces.detail.label')}>
          <WaterfallSkeleton />
        </section>
      </Panel>
    );
  }
  if (trace.isError) {
    return (
      <Panel className="min-h-[320px]">
        <section aria-label={t('traces.detail.label')}>
          <SourceErrorState error={trace.error} onRetry={() => void trace.refetch()} />
        </section>
      </Panel>
    );
  }
  return (
    <div className={`motion-base flex flex-col transition-opacity ${trace.isPlaceholderData ? 'opacity-60' : ''}`}>
      <TraceBody key={trace.data.trace_id} trace={trace.data} onCompare={onCompare} onClose={onClose} />
    </div>
  );
}

/** A header line and indented bars, the shape of the waterfall that is loading. */
function WaterfallSkeleton() {
  const { t } = useTranslation();
  return (
    <div role="status" aria-label={t('loading')} className="flex flex-col gap-3 p-4">
      <span className="ui-skeleton h-5 w-72 max-w-full rounded" />
      <span className="ui-skeleton h-3.5 w-96 max-w-full rounded" />
      <div className="mt-2 flex flex-col">
        {Array.from({ length: 9 }, (_, n) => (
          <div key={n} className="flex items-center gap-4 py-1.5">
            <span className="ui-skeleton h-4 rounded" style={{ width: 120 + (n % 4) * 30, marginLeft: (n % 4) * 14 }} />
            <span className="ui-skeleton ml-auto h-3 rounded" style={{ width: `${20 + ((n * 23) % 50)}%` }} />
          </div>
        ))}
      </div>
    </div>
  );
}

function TraceBody({ trace, onCompare, onClose }: { trace: TraceDetail; onCompare?: (trace: TraceDetail) => void; onClose?: () => void }) {
  const { t } = useTranslation('telemetry');
  const timeZone = useTimezone();
  const [view, setView] = useState<DetailTab>('tree');
  const [selectedSpan, setSelectedSpan] = useState<Span | null>(null);
  const [selectedRecordRef, setSelectedRecordRef] = useState<LogRecordRef | null>(null);
  const [highlightedService, setHighlightedService] = useState<string | null>(null);
  const [showCriticalPath, setShowCriticalPath] = useState(false);
  const [sortKey, setSortKey] = useState<SpanSortKey>('duration');
  const [sortDesc, setSortDesc] = useState(true);
  const [spanQuery, setSpanQuery] = useState('');
  const [matchAt, setMatchAt] = useState(0);
  const [showAllFailures, setShowAllFailures] = useState(false);

  const rows = useMemo(() => waterfallRows(trace.spans), [trace.spans]);
  const failures = useMemo(() => deepestErrors(trace.spans), [trace.spans]);
  const selfTimes = useMemo(() => computeSelfTimes(trace.spans), [trace.spans]);
  const criticalIds = useMemo(() => (showCriticalPath ? computeCriticalPath(trace.spans) : null), [trace.spans, showCriticalPath]);

  // Spans whose name, service, ID or any attribute holds the search, in waterfall order.
  const matches = useMemo(() => {
    const needle = spanQuery.trim().toLowerCase();
    if (!needle) return null;
    return rows
      .filter(({ span }) =>
        [span.name, span.service, span.span_id, ...Object.values(span.attributes ?? {})].some(value => String(value ?? '').toLowerCase().includes(needle)),
      )
      .map(({ span }) => span.span_id);
  }, [rows, spanQuery]);
  const matchIds = useMemo(() => (matches ? new Set(matches) : null), [matches]);
  const activeMatch = matches && matches.length > 0 ? matches[Math.min(matchAt, matches.length - 1)] : null;
  const stepMatch = (by: number) => {
    if (!matches || matches.length === 0) return;
    setMatchAt(at => (Math.min(at, matches.length - 1) + by + matches.length) % matches.length);
  };

  const servicePalette = useMemo(() => {
    const map = new Map<string, string>();
    const counts = new Map<string, number>();
    for (const { span } of rows) {
      const svc = span.service || 'default';
      if (!map.has(svc)) map.set(svc, seriesBackgrounds[map.size % seriesBackgrounds.length]);
      counts.set(svc, (counts.get(svc) ?? 0) + 1);
    }
    return { map, counts };
  }, [rows]);

  const serviceStats = useMemo(() => {
    const agg = new Map<string, { service: string; spans: number; errors: number; selfMs: number; totalMs: number }>();
    for (const span of trace.spans) {
      const svc = span.service || 'default';
      const entry = agg.get(svc) ?? { service: svc, spans: 0, errors: 0, selfMs: 0, totalMs: 0 };
      entry.spans += 1;
      if (span.status === 'error') entry.errors += 1;
      entry.selfMs += selfTimes.get(span.span_id) ?? span.duration_ms;
      entry.totalMs += span.duration_ms;
      agg.set(svc, entry);
    }
    return [...agg.values()].sort((a, b) => b.selfMs - a.selfMs);
  }, [trace.spans, selfTimes]);

  const sortedTableSpans = useMemo(() => {
    const filtered = highlightedService ? trace.spans.filter(s => s.service === highlightedService) : trace.spans;
    return [...filtered].sort((a, b) => {
      let diff = 0;
      if (sortKey === 'name') diff = a.name.localeCompare(b.name);
      else if (sortKey === 'service') diff = a.service.localeCompare(b.service);
      else if (sortKey === 'self') diff = (selfTimes.get(a.span_id) ?? a.duration_ms) - (selfTimes.get(b.span_id) ?? b.duration_ms);
      else diff = a.duration_ms - b.duration_ms;
      return sortDesc ? -diff : diff;
    });
  }, [trace.spans, highlightedService, sortKey, sortDesc, selfTimes]);

  const traceLogsQuery = useQuery({
    queryKey: ['telemetry', 'trace-logs', trace.trace_id, highlightedService ?? ''],
    queryFn: () => fetchTraceLogs(trace.trace_id, { service: highlightedService ?? undefined, limit: 200 }),
    enabled: view === 'logs',
    placeholderData: keepPreviousData,
    retry: false,
  });

  const spanLogsQuery = useQuery({
    queryKey: ['telemetry', 'span-logs', trace.trace_id, selectedSpan?.span_id ?? ''],
    queryFn: () => fetchTraceLogs(trace.trace_id, { spanId: selectedSpan?.span_id, limit: 100 }),
    enabled: selectedSpan !== null,
    retry: false,
  });

  const root = rows[0]?.span;
  const failed = trace.error_count > 0;
  const isEbpf = hasEbpfInstrumentation(trace.instrumentation);
  const traceRange = useMemo<TimeRange>(
    () => ({
      start: Math.floor(trace.start / 1000) - 60,
      end: Math.ceil((trace.start + trace.duration_ms) / 1000) + 60,
    }),
    [trace.start, trace.duration_ms],
  );
  const traceLogsSource =
    traceLogsQuery.data?.source_kind === 'elasticsearch' || traceLogsQuery.data?.source_kind === 'opensearch'
      ? traceLogsQuery.data.source_kind
      : undefined;
  const logsParams = new URLSearchParams({
    trace_id: trace.trace_id,
    ...(traceLogsSource ? { source: traceLogsSource } : {}),
    ...(highlightedService ? { service: highlightedService } : {}),
    ...(traceLogsQuery.data?.environment || trace.environment
      ? { environment: traceLogsQuery.data?.environment || trace.environment! }
      : {}),
    from: String(traceRange.start),
    to: String(traceRange.end),
  });

  const toggleSort = (col: SpanSortKey) => {
    if (sortKey === col) setSortDesc(d => !d);
    else {
      setSortKey(col);
      setSortDesc(col === 'duration' || col === 'self');
    }
  };

  return (
    <Panel>
      <section aria-label={t('traces.detail.label')}>
        <div className="flex flex-wrap items-center gap-x-3 gap-y-1.5 border-b border-panel-2 px-4 py-2.5">
          <Tooltip content={root?.name ?? trace.trace_id}>
            <h2 className="min-w-0 max-w-[40%] truncate font-mono text-sm font-semibold leading-[22px]">{root?.name ?? trace.trace_id}</h2>
          </Tooltip>
          {failed && <Badge tone="bad">{t('traces.list.failures', { count: trace.error_count })}</Badge>}
          {trace.environment === 'demo' && <StatusPill tone="info">{t('common.demo')}</StatusPill>}
          {isEbpf && (
            <Tooltip content={(trace.instrumentation ?? []).join(', ')}>
              <Badge tone="info">
                <span className="inline-flex items-center gap-1"><ShieldCheck size={11} aria-hidden />{t('apm.ebpf')}</span>
              </Badge>
            </Tooltip>
          )}
          {(trace.skewed_spans ?? 0) > 0 && (
            <Badge tone="warn">{t('traces.detail.clockSkew', { count: trace.skewed_spans })}</Badge>
          )}
          <span className="flex min-w-0 flex-1 flex-wrap items-center gap-x-4 gap-y-1 text-xs text-muted">
            <span className="inline-flex min-w-0 items-center gap-0.5 font-mono text-dim">
              <Tooltip content={trace.trace_id}>
                <span className="max-w-[10rem] truncate">{trace.trace_id}</span>
              </Tooltip>
              <CopyButton text={trace.trace_id} label={t('traces.detail.copyId')} showText={false} size="xs" stopPropagation />
            </span>
            <span className="shrink-0 tabular-nums">{formatTime(trace.start, timeZone, 'date')}</span>
            <span className="shrink-0">{t('traces.list.duration')} <b className="font-semibold tabular-nums text-fg">{formatDuration(trace.duration_ms)}</b></span>
            <span className="shrink-0 tabular-nums">{t('traces.detail.spans', { count: trace.span_count })}</span>
            <span className="shrink-0 tabular-nums">{t('traces.detail.services', { count: trace.service_count })}</span>
          </span>
          <span className="flex shrink-0 items-center gap-2">
            {onCompare && (
              <Button size="sm" variant="secondary" onClick={() => onCompare(trace)}>
                <GitCompareArrows size={13} aria-hidden />
                {t('traces.compare.action')}
              </Button>
            )}
            <GrafanaLink source="tempo" query={trace.trace_id} range={traceRange} size="sm" />
            {onClose && (
              <IconButton label={t('traces.detail.close')} onClick={onClose}>
                <X size={15} aria-hidden />
              </IconButton>
            )}
          </span>
        </div>

        {/* One strip: the view switcher, the services as a clickable legend, and the critical path */}
        <div className="sticky top-0 z-10 flex flex-wrap items-center gap-x-3 gap-y-2 border-b border-panel-2 bg-panel px-4 py-2">
          <Segmented<DetailTab>
            label={t('traces.detail.label')}
            value={view}
            onChange={setView}
            className="bg-panel"
            options={[
              { value: 'tree', label: <span className="inline-flex items-center gap-1.5"><ListTree size={13} aria-hidden /><span>{t('traces.views.tree')}</span></span> },
              { value: 'table', label: <span className="inline-flex items-center gap-1.5"><TableIcon size={13} aria-hidden /><span>{t('traces.views.table')}</span></span> },
              { value: 'stats', label: <span className="inline-flex items-center gap-1.5"><BarChart3 size={13} aria-hidden /><span>{t('traces.views.stats')}</span></span> },
              { value: 'logs', label: <span className="inline-flex items-center gap-1.5"><ScrollText size={13} aria-hidden /><span>{t('traces.views.logs')}</span></span> },
            ]}
          />

          <div className="ui-scroll flex min-w-0 flex-1 items-center gap-1.5 overflow-x-auto">
            {[...servicePalette.map.entries()].map(([svc, bgClass]) => {
              const active = highlightedService === svc;
              const dimmed = highlightedService !== null && !active;
              return (
                <button
                  key={svc}
                  type="button"
                  aria-pressed={active}
                  onClick={() => setHighlightedService(prev => (prev === svc ? null : svc))}
                  className={`motion-fast inline-flex shrink-0 items-center gap-1.5 rounded-full border px-2.5 py-0.5 text-[11px] font-medium transition-[opacity,color,background-color,border-color] ${
                    active ? 'border-accent bg-accent-soft text-accent-text' : 'border-line bg-panel text-muted hover:text-fg'
                  } ${dimmed ? 'opacity-45' : ''}`}
                >
                  <span aria-hidden className={`size-2 rounded-full ${bgClass}`} />
                  <span className="font-mono">{svc}</span>
                  <span className="text-dim tabular-nums">{servicePalette.counts.get(svc) ?? 0}</span>
                </button>
              );
            })}
          </div>

          {view === 'tree' && (
            <div className="flex h-8 shrink-0 items-center gap-1 rounded-md border border-line bg-panel pl-2 pr-1 focus-within:border-accent">
              <Search size={13} aria-hidden className="shrink-0 text-dim" />
              <input
                type="search"
                aria-label={t('traces.detail.spanSearch')}
                placeholder={t('traces.detail.spanSearch')}
                value={spanQuery}
                onChange={event => {
                  setSpanQuery(event.target.value);
                  setMatchAt(0);
                }}
                onKeyDown={event => {
                  if (event.key === 'Enter') {
                    event.preventDefault();
                    stepMatch(event.shiftKey ? -1 : 1);
                  } else if (event.key === 'Escape' && spanQuery) {
                    event.stopPropagation();
                    setSpanQuery('');
                  }
                }}
                className="h-full w-36 bg-transparent text-xs text-fg outline-none placeholder:text-dim [&::-webkit-search-cancel-button]:hidden"
              />
              {matches && (
                <span className={`ui-reveal px-1 font-mono text-[11px] tabular-nums ${matches.length === 0 ? 'text-bad-text' : 'text-muted'}`}>
                  {matches.length === 0 ? '0/0' : `${Math.min(matchAt, matches.length - 1) + 1}/${matches.length}`}
                </span>
              )}
              <IconButton label={t('traces.detail.prevMatch')} disabled={!matches?.length} onClick={() => stepMatch(-1)} className="!size-6">
                <ChevronUp size={13} aria-hidden />
              </IconButton>
              <IconButton label={t('traces.detail.nextMatch')} disabled={!matches?.length} onClick={() => stepMatch(1)} className="!size-6">
                <ChevronDown size={13} aria-hidden />
              </IconButton>
            </div>
          )}

          {view === 'tree' && (
            <Button
              variant={showCriticalPath ? 'primary' : 'secondary'}
              onClick={() => setShowCriticalPath(c => !c)}
            >
              <Route size={13} aria-hidden />
              {t('traces.detail.criticalPath')}
            </Button>
          )}
        </div>

        {trace.partial && <p className="px-4 pt-2 text-xs text-warn">{t('traces.detail.partial')}</p>}

        {view === 'tree' && (
          <div className="px-4 pb-3.5 pt-2.5">
            {failures.length > 0 && (
              <div className="mb-3 rounded-lg border border-bad-line bg-bad-soft px-3 py-2 text-[13px] leading-5 text-bad-text" role="note">
                {(showAllFailures || failures.length <= 2 ? failures : failures.slice(0, 2)).map((span, index) => (
                  <p key={`${span.span_id}-${index}`}>
                    {t('traces.detail.failure', {
                      service: span.service,
                      name: span.name,
                      message: span.status_message || t('traces.detail.defaultFailure'),
                      duration: formatDuration(span.duration_ms),
                    })}
                  </p>
                ))}
                {failures.length > 2 && (
                  <button
                    type="button"
                    aria-expanded={showAllFailures}
                    onClick={() => setShowAllFailures(v => !v)}
                    className="mt-1 inline-flex items-center gap-1 text-xs font-medium text-bad-text hover:underline"
                  >
                    {showAllFailures ? <ChevronUp size={13} aria-hidden /> : <ChevronDown size={13} aria-hidden />}
                    <span>{t(showAllFailures ? 'traces.waterfall.collapse' : 'traces.waterfall.expand')}</span>
                    <span className="tabular-nums opacity-80">({failures.length})</span>
                  </button>
                )}
              </div>
            )}
            {/* Where the time went at a glance, over the calls one by one. */}
            <div className="mb-3 overflow-x-auto border-b border-panel-2 pb-3">
              <TraceFlameGraph
                spans={trace.spans}
                startTime={trace.start}
                totalDurationMs={trace.duration_ms}
                serviceColorMap={servicePalette.map}
                highlightedService={highlightedService}
                criticalPathIds={criticalIds}
                selectedSpanId={selectedSpan?.span_id ?? null}
                selfTimes={selfTimes}
                formatSpanDuration={formatDuration}
                onSelectSpan={setSelectedSpan}
              />
            </div>
            <div className="ui-scroll max-h-[68vh] overflow-auto">
              <TraceWaterfall
                spans={trace.spans}
                startTime={trace.start}
                totalDurationMs={trace.duration_ms}
                operationHeader={t('traces.detail.operation')}
                formatSpanDuration={formatDuration}
                truncatedMessage={
                  rows.length > maxRows
                    ? t('traces.detail.truncated', { total: rows.length, shown: maxRows })
                    : undefined
                }
                detailedTicks
                highlightedService={highlightedService}
                criticalPathIds={criticalIds}
                matchIds={matchIds}
                activeMatchId={activeMatch}
                hiddenLabel={count => t('traces.detail.hiddenCalls', { count })}
                selectedSpanId={selectedSpan?.span_id ?? null}
                onSelectSpan={setSelectedSpan}
                serviceColorMap={servicePalette.map}
              />
            </div>
          </div>
        )}

        {view === 'table' && (
          <div className="ui-scroll max-h-[68vh] overflow-auto">
            <Table className="tabular-nums">
              <THead className="sticky top-0 z-10 bg-panel">
                <Tr>
                  <Th>
                    <button type="button" onClick={() => toggleSort('service')} className="inline-flex items-center gap-1 hover:text-fg">
                      {t('traces.filters.service')}
                      {sortKey === 'service' && (sortDesc ? <ArrowDown size={11} /> : <ArrowUp size={11} />)}
                    </button>
                  </Th>
                  <Th>
                    <button type="button" onClick={() => toggleSort('name')} className="inline-flex items-center gap-1 hover:text-fg">
                      {t('traces.detail.operation')}
                      {sortKey === 'name' && (sortDesc ? <ArrowDown size={11} /> : <ArrowUp size={11} />)}
                    </button>
                  </Th>
                  <Th>{t('traces.table.kind')}</Th>
                  <Th className="text-right">
                    <button type="button" onClick={() => toggleSort('self')} className="inline-flex items-center gap-1 hover:text-fg">
                      {t('traces.table.selfTime')}
                      {sortKey === 'self' && (sortDesc ? <ArrowDown size={11} /> : <ArrowUp size={11} />)}
                    </button>
                  </Th>
                  <Th className="text-right">
                    <button type="button" onClick={() => toggleSort('duration')} className="inline-flex items-center gap-1 hover:text-fg">
                      {t('traces.list.duration')}
                      {sortKey === 'duration' && (sortDesc ? <ArrowDown size={11} /> : <ArrowUp size={11} />)}
                    </button>
                  </Th>
                  <Th>{t('traces.list.status')}</Th>
                </Tr>
              </THead>
              <TBody>
                {sortedTableSpans.slice(0, maxRows).map((span, idx) => {
                  const selfMs = selfTimes.get(span.span_id) ?? span.duration_ms;
                  const err = span.status === 'error';
                  return (
                    <Tr
                      key={`${span.span_id}-${idx}`}
                      selected={selectedSpan?.span_id === span.span_id}
                      onClick={() => setSelectedSpan(span)}
                      className="cursor-pointer hover:bg-panel-2/70"
                    >
                      <Td className="font-mono text-xs">{span.service}</Td>
                      <Td className="max-w-[320px] font-mono text-xs">
                        <Tooltip content={span.name}>
                          <span className="block truncate">{span.name}</span>
                        </Tooltip>
                      </Td>
                      <Td className="text-xs text-dim">{span.kind || '—'}</Td>
                      <Td className="text-right font-mono text-xs">{formatDuration(selfMs)}</Td>
                      <Td className="text-right font-mono text-xs font-medium">{formatDuration(span.duration_ms)}</Td>
                      <Td>
                        <StatusPill tone={err ? 'bad' : 'ok'}>
                          {err ? t('traces.filters.error') : t('traces.filters.ok')}
                        </StatusPill>
                      </Td>
                    </Tr>
                  );
                })}
              </TBody>
            </Table>
          </div>
        )}

        {view === 'stats' && (
          <div className="overflow-x-auto p-4">
            <Table className="tabular-nums">
              <THead>
                <Tr>
                  <Th>{t('traces.filters.service')}</Th>
                  <Th className="text-right">{t('traces.list.spans')}</Th>
                  <Th className="text-right">{t('traces.stats.errors')}</Th>
                  <Th className="text-right">{t('traces.table.selfTime')}</Th>
                  <Th className="w-40">{t('traces.stats.share')}</Th>
                </Tr>
              </THead>
              <TBody>
                {serviceStats.map(stat => {
                  const totalSelf = Math.max(1, serviceStats.reduce((s, r) => s + r.selfMs, 0));
                  const pct = Math.min(100, (stat.selfMs / totalSelf) * 100);
                  const bg = servicePalette.map.get(stat.service) ?? seriesBackgrounds[0];
                  return (
                    <Tr key={stat.service}>
                      <Td className="font-mono text-xs font-medium">{stat.service}</Td>
                      <Td className="text-right font-mono text-xs">{stat.spans}</Td>
                      <Td className={`text-right font-mono text-xs ${stat.errors > 0 ? 'font-semibold text-bad' : 'text-dim'}`}>
                        {stat.errors}
                      </Td>
                      <Td className="text-right font-mono text-xs">{formatDuration(stat.selfMs)}</Td>
                      <Td>
                        <div className="flex items-center gap-2">
                          <span className="h-2 flex-1 overflow-hidden rounded-full bg-panel-2">
                            <span className={`block h-full ${bg}`} style={{ width: `${pct}%` }} />
                          </span>
                          <span className="w-14 text-right font-mono text-[11px] text-dim">{formatPercent(pct, 'percent')}</span>
                        </div>
                      </Td>
                    </Tr>
                  );
                })}
              </TBody>
            </Table>
          </div>
        )}

        {view === 'logs' && (
          <div className="flex flex-col gap-2 p-4">
            <ExploreLink
              to={`/explore?tab=logs&${logsParams.toString()}`}
              className="self-end text-xs font-medium text-accent-fg motion-fast transition-colors hover:underline"
            >
              {t('traces.detail.viewLogs')}
            </ExploreLink>
            {traceLogsQuery.data?.coverage && (
              <LogCoverageBanner
                compact
                coverage={traceLogsQuery.data.coverage}
                state={classifyLogState(
                  {
                    items: traceLogsQuery.data.items,
                    total: traceLogsQuery.data.total,
                    limit: 200,
                    status: traceLogsQuery.data.status,
                    coverage: traceLogsQuery.data.coverage,
                  },
                  traceLogsQuery.isError ? traceLogsQuery.error : null,
                )}
                onRetry={() => void traceLogsQuery.refetch()}
              />
            )}
            {traceLogsQuery.isPending ? (
              <Skeleton height={160} />
            ) : traceLogsQuery.isError ? (
              <EmptyState tone="bad" title={errorMessage(traceLogsQuery.error)} action={<Button size="sm" onClick={() => void traceLogsQuery.refetch()}>{t('common.retry')}</Button>} />
            ) : traceLogsQuery.data.items.length === 0 ? (
              <EmptyState title={t('traces.detail.noLogs')} />
            ) : (
              <div className="space-y-2">
                {(traceLogsQuery.data.service_error_log_count ?? 0) > 0 && (
                  <Badge tone="warn">{t('traces.detail.serviceErrorLogs', { count: traceLogsQuery.data.service_error_log_count })}</Badge>
                )}
                <div className="divide-y divide-panel-2 rounded-lg border border-line bg-bg font-mono text-xs">
                  {traceLogsQuery.data.items.map((line, i) => (
                    <div key={`${i}-${line.time}`} className="flex flex-wrap items-baseline gap-2.5 px-3 py-2">
                      <span className="shrink-0 text-dim tabular-nums">{formatTime(line.time, timeZone, 'millis')}</span>
                      {line.level && <StatusPill tone={logLevelTone(line.level)}>{line.level}</StatusPill>}
                      <span className="shrink-0 text-muted">{line.service}</span>
                      <span className="min-w-0 flex-1 break-all text-fg">{line.line}</span>
                      {line.record_ref && (
                        <button
                          type="button"
                          onClick={() => setSelectedRecordRef(line.record_ref!)}
                          className="inline-flex shrink-0 items-center gap-1 rounded border border-line bg-panel px-1.5 py-0.5 font-sans text-[11px] text-muted transition-colors hover:border-accent/50 hover:text-fg"
                        >
                          <FileText size={11} aria-hidden />
                          {t('logs.record.inspect')}
                        </button>
                      )}
                    </div>
                  ))}
                </div>
              </div>
            )}
          </div>
        )}
      </section>

      <LogRecordDrawer
        recordRef={selectedRecordRef}
        onClose={() => setSelectedRecordRef(null)}
        onSelectRecord={setSelectedRecordRef}
      />

      {/* Span inspection Drawer */}
      <Drawer
        open={selectedSpan !== null}
        onClose={() => setSelectedSpan(null)}
        title={<span className="font-mono text-sm">{selectedSpan?.name}</span>}
        meta={
          selectedSpan && (
            <span className="flex flex-wrap items-center gap-2 text-xs text-muted">
              <span className="font-mono text-fg">{selectedSpan.service}</span>
              <span>·</span>
              <span>{selectedSpan.kind || 'SPAN'}</span>
              <span>·</span>
              <span className="font-mono tabular-nums">{formatDuration(selectedSpan.duration_ms)}</span>
              {selectedSpan.clock_skew_ms !== undefined && selectedSpan.clock_skew_ms !== 0 && (
                <Badge tone="warn">{t('traces.detail.clockSkewMs', { ms: Math.round(selectedSpan.clock_skew_ms) })}</Badge>
              )}
            </span>
          )
        }
        width="w-[min(640px,100vw)]"
      >
        {selectedSpan && (
          <div className="space-y-5 p-5">
            {selectedSpan.status_message && (
              <div className="rounded-lg border border-bad-line bg-bad-soft px-3 py-2 text-xs text-bad-text">
                {selectedSpan.status_message}
              </div>
            )}

            <SpanAttributes key={selectedSpan.span_id} span={selectedSpan} />

            <div>
              <h3 className="mb-2 text-xs font-semibold text-dim">{t('traces.detail.spanLogs')}</h3>
              {spanLogsQuery.isPending ? (
                <Skeleton height={80} />
              ) : spanLogsQuery.isError ? (
                <BlockError message={errorMessage(spanLogsQuery.error)} onRetry={() => void spanLogsQuery.refetch()} className="px-0 py-2" />
              ) : !spanLogsQuery.data || spanLogsQuery.data.items.length === 0 ? (
                <EmptyState compact title={t('traces.detail.noLogs')} />
              ) : (
                <div className="ui-scroll max-h-[320px] divide-y divide-line overflow-y-auto rounded-lg border border-line bg-bg font-mono text-xs">
                  {spanLogsQuery.data.items.map((line, i) => (
                    <div key={`${i}-${line.time}`} className="space-y-0.5 px-3 py-2">
                      <div className="flex items-center gap-2 text-[11px] text-dim">
                        <span>{formatTime(line.time, timeZone, 'millis')}</span>
                        {line.level && <span>{line.level}</span>}
                      </div>
                      <p className="break-all text-fg">{line.line}</p>
                    </div>
                  ))}
                </div>
              )}
            </div>
          </div>
        )}
      </Drawer>
    </Panel>
  );
}

/** Everything a span carried, narrowed by typing; each value copies with one click. */
function SpanAttributes({ span }: { span: Span }) {
  const { t } = useTranslation('telemetry');
  const [filter, setFilter] = useState('');
  const all = useMemo(() => {
    const rows: [string, string][] = [['span_id', span.span_id]];
    if (span.parent_id) rows.push(['parent_id', span.parent_id]);
    if (span.instrumentation) rows.push(['instrumentation', span.instrumentation]);
    for (const [key, value] of Object.entries(span.attributes ?? {})) {
      const text = typeof value === 'string' ? value : JSON.stringify(value);
      // Empty lists and objects say nothing.
      if (text !== '[]' && text !== '{}') rows.push([key, text]);
    }
    return rows;
  }, [span]);
  const needle = filter.trim().toLowerCase();
  const shown = needle ? all.filter(([key, value]) => `${key} ${value}`.toLowerCase().includes(needle)) : all;

  return (
    <div>
      <h3 className="mb-2 text-xs font-semibold text-dim">{t('traces.detail.attributes')}</h3>
      <SearchBox
        value={filter}
        onChange={setFilter}
        label={t('traces.detail.filterAttributes')}
        placeholder={t('traces.detail.filterAttributes')}
        className="mb-2"
      />
      <div className="ui-scroll flex max-h-[340px] flex-col overflow-y-auto rounded-lg border border-line">
        <dl className="bg-panel-2/40 font-mono text-xs leading-5">
          {shown.map(([key, value]) => (
            <div key={key} className="group/attr grid grid-cols-[minmax(120px,34%)_minmax(0,1fr)_auto] items-center gap-3 border-t border-panel-2 px-3 py-1 first:border-t-0 hover:bg-panel-2/60">
              <dt className="break-all text-dim">{key}</dt>
              <dd className="break-all text-fg">{value}</dd>
              <span className="-my-1 opacity-0 transition-opacity focus-within:opacity-100 group-hover/attr:opacity-100">
                <CopyButton text={value} label={t('traces.detail.copyValue')} showText={false} size="xs" stopPropagation />
              </span>
            </div>
          ))}
          {shown.length === 0 && <p className="px-3 py-3 font-sans text-dim">{t('traces.detail.noAttributeMatch')}</p>}
        </dl>
      </div>
    </div>
  );
}
