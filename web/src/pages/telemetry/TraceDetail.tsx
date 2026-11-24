import { keepPreviousData, useQuery } from '@tanstack/react-query';
import { ArrowDown, ArrowUp, GitCompareArrows, ListTree, Route, ScrollText, ShieldCheck, Table as TableIcon, BarChart3 } from 'lucide-react';
import { useMemo, useState } from 'react';
import { useTranslation } from 'react-i18next';
import { Link } from 'react-router';
import { Badge, Button, Drawer, EmptyState, Panel, StatusPill, Table, TBody, Td, Th, THead, Tooltip, Tr } from '../../ui';
import { hasEbpfInstrumentation } from './apmApi';
import { errorMessage, formatDuration, formatTime, GrafanaLink, Skeleton, SourceErrorState, useSiteTimezone, type TimeRange } from './common';
import { fetchTrace, fetchTraceLogs, type Span, type TraceDetail } from './tracesApi';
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
}: {
  traceId: string;
  onCompare?: (trace: TraceDetail) => void;
}) {
  const { t } = useTranslation('telemetry');
  const trace = useQuery({
    queryKey: ['telemetry', 'trace', traceId],
    queryFn: () => fetchTrace(traceId),
    enabled: traceId !== '',
    staleTime: 30_000,
    retry: false,
  });

  if (trace.isPending) {
    return (
      <Panel>
        <section aria-label={t('traces.detail.label')}>
          <div className="p-4"><Skeleton height={220} /></div>
        </section>
      </Panel>
    );
  }
  if (trace.isError) {
    return (
      <Panel>
        <section aria-label={t('traces.detail.label')}>
          <SourceErrorState error={trace.error} onRetry={() => void trace.refetch()} />
        </section>
      </Panel>
    );
  }
  return <TraceBody key={trace.data.trace_id} trace={trace.data} onCompare={onCompare} />;
}

function TraceBody({ trace, onCompare }: { trace: TraceDetail; onCompare?: (trace: TraceDetail) => void }) {
  const { t } = useTranslation('telemetry');
  const timeZone = useSiteTimezone();
  const [view, setView] = useState<DetailTab>('tree');
  const [selectedSpan, setSelectedSpan] = useState<Span | null>(null);
  const [highlightedService, setHighlightedService] = useState<string | null>(null);
  const [showCriticalPath, setShowCriticalPath] = useState(false);
  const [sortKey, setSortKey] = useState<SpanSortKey>('duration');
  const [sortDesc, setSortDesc] = useState(true);

  const rows = useMemo(() => waterfallRows(trace.spans), [trace.spans]);
  const failures = useMemo(() => deepestErrors(trace.spans), [trace.spans]);
  const selfTimes = useMemo(() => computeSelfTimes(trace.spans), [trace.spans]);
  const criticalIds = useMemo(() => (showCriticalPath ? computeCriticalPath(trace.spans) : null), [trace.spans, showCriticalPath]);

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
  const logsParams = new URLSearchParams({
    q: `{service_name=~".+"} | trace_id="${trace.trace_id}"`,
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
        <div className="flex flex-wrap items-center gap-x-3 gap-y-2 border-b border-panel-2 px-4 py-3">
          <h2 className="font-mono text-sm font-semibold leading-[22px]">{root?.name ?? trace.trace_id}</h2>
          <StatusPill tone={failed ? 'bad' : 'ok'}>
            {failed ? t('traces.filters.error') : t('traces.filters.ok')}
          </StatusPill>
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
          <span className="text-[13px] text-muted">
            {t('traces.detail.summary', {
              duration: formatDuration(trace.duration_ms),
              spans: t('traces.detail.spans', { count: trace.span_count }),
              services: t('traces.detail.services', { count: trace.service_count }),
            })}
          </span>
          <span className="ml-auto flex flex-wrap items-center gap-2">
            {onCompare && (
              <Button size="sm" variant="secondary" onClick={() => onCompare(trace)}>
                <GitCompareArrows size={13} aria-hidden />
                {t('traces.compare.action')}
              </Button>
            )}
            <Link
              to={`/explore?tab=logs&${logsParams.toString()}`}
              className="inline-flex h-7 items-center rounded-md border border-line-strong px-2.5 text-[13px] font-medium motion-fast transition-colors hover:bg-panel-2"
            >
              {t('traces.detail.viewLogs')}
            </Link>
            <GrafanaLink source="tempo" query={trace.trace_id} range={traceRange} size="sm" />
          </span>
        </div>

        {/* View switcher + critical path + service legend strip */}
        <div className="flex flex-wrap items-center justify-between gap-2 border-b border-panel-2 bg-panel-2/30 px-4 py-2">
          <div className="inline-flex rounded-lg border border-line bg-panel p-0.5 text-xs">
            {(
              [
                { id: 'tree', icon: ListTree, label: t('traces.views.tree') },
                { id: 'table', icon: TableIcon, label: t('traces.views.table') },
                { id: 'stats', icon: BarChart3, label: t('traces.views.stats') },
                { id: 'logs', icon: ScrollText, label: t('traces.views.logs') },
              ] as const
            ).map(tab => {
              const Icon = tab.icon;
              return (
                <button
                  key={tab.id}
                  type="button"
                  onClick={() => setView(tab.id)}
                  className={`inline-flex items-center gap-1.5 rounded-md px-2.5 py-1 font-medium transition-colors ${
                    view === tab.id ? 'bg-panel-2 text-fg shadow-xs' : 'text-muted hover:text-fg'
                  }`}
                >
                  <Icon size={13} aria-hidden />
                  <span>{tab.label}</span>
                </button>
              );
            })}
          </div>

          {view === 'tree' && (
            <Button
              size="sm"
              variant={showCriticalPath ? 'primary' : 'secondary'}
              onClick={() => setShowCriticalPath(c => !c)}
            >
              <Route size={13} aria-hidden />
              {t('traces.detail.criticalPath')}
            </Button>
          )}
        </div>

        {/* Interactive service color legend */}
        {servicePalette.map.size > 0 && (
          <div className="flex flex-wrap items-center gap-1.5 border-b border-panel-2 px-4 py-2">
            {[...servicePalette.map.entries()].map(([svc, bgClass]) => {
              const active = highlightedService === svc;
              const dimmed = highlightedService !== null && !active;
              return (
                <button
                  key={svc}
                  type="button"
                  onClick={() => setHighlightedService(prev => (prev === svc ? null : svc))}
                  className={`inline-flex items-center gap-1.5 rounded-full border px-2.5 py-0.5 text-[11px] font-medium transition-opacity ${
                    active ? 'border-accent bg-accent-soft text-accent-text' : 'border-line bg-panel-2/60 text-muted hover:text-fg'
                  } ${dimmed ? 'opacity-45' : ''}`}
                >
                  <span aria-hidden className={`size-2 rounded-full ${bgClass}`} />
                  <span className="font-mono">{svc}</span>
                  <span className="text-dim tabular-nums">{servicePalette.counts.get(svc) ?? 0}</span>
                </button>
              );
            })}
          </div>
        )}

        {trace.partial && <p className="px-4 pt-2 text-xs text-warn">{t('traces.detail.partial')}</p>}

        {view === 'tree' && (
          <div className="overflow-x-auto px-4 pb-3.5 pt-2.5">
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
              selectedSpanId={selectedSpan?.span_id ?? null}
              onSelectSpan={setSelectedSpan}
              serviceColorMap={servicePalette.map}
            />
            {failures.length > 0 && (
              <div className="mt-2.5 rounded-lg border border-bad-line bg-bad-soft px-3 py-2.5 text-[13px] leading-5 text-bad-text" role="note">
                {failures.map((span, index) => (
                  <p key={`${span.span_id}-${index}`}>
                    {t('traces.detail.failure', {
                      service: span.service,
                      name: span.name,
                      message: span.status_message || t('traces.detail.defaultFailure'),
                      duration: formatDuration(span.duration_ms),
                    })}
                  </p>
                ))}
              </div>
            )}
          </div>
        )}

        {view === 'table' && (
          <div className="overflow-x-auto">
            <Table className="tabular-nums">
              <THead>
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
                  <Th>kind</Th>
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
                      <Td className="max-w-[320px] truncate font-mono text-xs" title={span.name}>{span.name}</Td>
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
          <div className="p-4">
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
                          <span className="w-10 text-right font-mono text-[11px] text-dim">{pct.toFixed(0)}%</span>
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
          <div className="p-4">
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
                      {line.level && <StatusPill tone={line.level.toLowerCase().includes('err') ? 'bad' : line.level.toLowerCase().includes('warn') ? 'warn' : 'neutral'}>{line.level}</StatusPill>}
                      <span className="shrink-0 text-muted">{line.service}</span>
                      <span className="min-w-0 flex-1 break-all text-fg">{line.line}</span>
                    </div>
                  ))}
                </div>
              </div>
            )}
          </div>
        )}
      </section>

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

            <div>
              <h3 className="mb-2 text-xs font-semibold uppercase tracking-wide text-dim">{t('traces.detail.attributes')}</h3>
              <dl className="grid grid-cols-[max-content_minmax(0,1fr)] gap-x-4 gap-y-1 rounded-lg border border-line bg-panel-2/40 p-3 font-mono text-xs leading-5">
                <dt className="text-dim">span_id</dt>
                <dd className="break-all text-fg">{selectedSpan.span_id}</dd>
                {selectedSpan.parent_id && (
                  <>
                    <dt className="text-dim">parent_id</dt>
                    <dd className="break-all text-fg">{selectedSpan.parent_id}</dd>
                  </>
                )}
                {selectedSpan.instrumentation && (
                  <>
                    <dt className="text-dim">instrumentation</dt>
                    <dd className="break-all text-fg">{selectedSpan.instrumentation}</dd>
                  </>
                )}
                {Object.entries(selectedSpan.attributes ?? {}).map(([k, v]) => (
                  <div key={k} className="contents">
                    <dt className="text-dim">{k}</dt>
                    <dd className="break-all text-fg">{typeof v === 'string' ? v : JSON.stringify(v)}</dd>
                  </div>
                ))}
              </dl>
            </div>

            <div>
              <h3 className="mb-2 text-xs font-semibold uppercase tracking-wide text-dim">{t('traces.detail.spanLogs')}</h3>
              {spanLogsQuery.isPending ? (
                <Skeleton height={80} />
              ) : spanLogsQuery.isError ? (
                <p className="text-xs text-muted">{errorMessage(spanLogsQuery.error)}</p>
              ) : !spanLogsQuery.data || spanLogsQuery.data.items.length === 0 ? (
                <p className="text-xs text-dim">{t('traces.detail.noLogs')}</p>
              ) : (
                <div className="divide-y divide-line rounded-lg border border-line bg-bg font-mono text-xs">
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
