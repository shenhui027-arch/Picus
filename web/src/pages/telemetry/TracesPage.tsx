import { useEffect, useRef, useState } from 'react';
import { useQuery } from '@tanstack/react-query';
import { useSearchParams } from 'react-router';
import { Button, EmptyState, FilterBox, Page, PageHeader, Panel, StatusPill } from '../../ui';
import { formatDuration, formatTime, GrafanaLink, TimeRangePicker, useSiteTimezone, useTimeRange } from './common';
import { TraceDetailPanel } from './TraceDetail';
import { fetchTraceServices, searchTraces, traceSearchLimit } from './tracesApi';

const durationOptions = [
  { value: '', label: '全部' },
  { value: '100', label: '100 毫秒' },
  { value: '500', label: '500 毫秒' },
  { value: '1000', label: '1 秒' },
  { value: '5000', label: '5 秒' },
];

const selectClass = 'cursor-pointer bg-transparent text-fg outline-none';

export function TracesPage() {
  const [params, setParams] = useSearchParams();
  const { range, seconds, setSeconds, refresh } = useTimeRange(Number(params.get('range')) || undefined);
  const timeZone = useSiteTimezone();
  // Bumped by the 搜索 button so that searching again with unchanged filters still re-queries.
  const [searchCount, setSearchCount] = useState(0);

  const service = params.get('service') ?? '';
  const status = params.get('status') ?? '';
  const minDuration = params.get('min') ?? '';
  const traceParam = params.get('trace') ?? '';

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
    next.set('range', String(value));
    next.delete('trace');
    setParams(next, { replace: true });
  }

  function select(id: string) {
    const next = new URLSearchParams(params);
    next.set('trace', id);
    setParams(next, { replace: true });
  }

  const services = useQuery({ queryKey: ['telemetry', 'trace-services', range.start, range.end], queryFn: () => fetchTraceServices(range), staleTime: 30_000, retry: false });
  const search = useQuery({
    queryKey: ['telemetry', 'trace-search', range.start, range.end, service, status, minDuration, searchCount],
    queryFn: () => searchTraces(range, { service, status, minDurationMs: minDuration }),
    staleTime: 30_000,
    retry: false,
  });

  const items = search.data?.items ?? [];
  const selectedId = traceParam || items[0]?.trace_id || '';
  // A service linked in from another page may not have reported in this window; keep it selectable.
  const serviceOptions = [...(services.data?.items ?? [])];
  if (service && !serviceOptions.includes(service)) serviceOptions.push(service);
  const bodyRef = useRef<HTMLTableSectionElement>(null);
  // The list scrolls inside a capped box, so a selection arriving from the URL or the default
  // first row must be brought into view; 'nearest' leaves rows that are already visible alone.
  useEffect(() => {
    bodyRef.current?.querySelector('[aria-selected="true"]')?.scrollIntoView({ block: 'nearest' });
  }, [selectedId, items]);
  const noServices = services.isSuccess && services.data.items.length === 0;

  return (
    <Page>
      <PageHeader
        title="调用链"
        description="一次请求经过了哪些服务，时间花在哪一段。"
        actions={
          <>
            <GrafanaLink source="tempo" query={search.data?.query ?? '{}'} range={range} />
            <Button
              variant="primary"
              onClick={() => {
                refresh();
                setSearchCount(count => count + 1);
              }}
            >
              搜索
            </Button>
          </>
        }
      />
      <div className="flex flex-wrap items-center gap-2">
        <FilterBox label="服务">
          <select aria-label="服务" value={service} onChange={event => updateFilter('service', event.target.value)} className={selectClass}>
            <option value="" className="bg-panel">全部</option>
            {serviceOptions.map(name => (
              <option key={name} value={name} className="bg-panel">{name}</option>
            ))}
          </select>
        </FilterBox>
        <FilterBox label="状态">
          <select aria-label="状态" value={status} onChange={event => updateFilter('status', event.target.value)} className={selectClass}>
            <option value="" className="bg-panel">全部</option>
            <option value="error" className="bg-panel">出错</option>
            <option value="ok" className="bg-panel">正常</option>
          </select>
        </FilterBox>
        <FilterBox label="耗时大于">
          <select aria-label="耗时大于" value={minDuration} onChange={event => updateFilter('min', event.target.value)} className={selectClass}>
            {durationOptions.map(option => (
              <option key={option.value} value={option.value} className="bg-panel">{option.label}</option>
            ))}
          </select>
        </FilterBox>
        <TimeRangePicker seconds={seconds} onChange={changeRange} />
        <span className="text-xs text-dim">显示最近 {traceSearchLimit} 条</span>
      </div>

      <Panel className="overflow-x-auto">
        {/* Capped at about the sticky header plus nine 37px rows so the detail below stays on the same screen. */}
        <div aria-label="调用链列表" role="region" className="max-h-[370px] overflow-y-auto">
          {search.isPending ? (
            <EmptyState title="正在搜索调用链…" />
          ) : search.isError ? (
            <EmptyState tone="bad" title="搜索失败" action={<Button onClick={() => void search.refetch()}>重试</Button>}>{search.error.message}</EmptyState>
          ) : items.length === 0 ? (
            noServices ? (
              <EmptyState title="还没有服务上报调用链">把应用的 OTLP 导出地址指向本平台的 OTel Collector 后，调用链会出现在这里。</EmptyState>
            ) : (
              <EmptyState title="这段时间没有符合条件的调用链">试试放宽筛选条件，或把时间范围拉长。</EmptyState>
            )
          ) : (
            <table aria-label="调用链" className="w-full min-w-[760px] border-collapse text-[13px] leading-5 tabular-nums">
              <thead>
                <tr className="text-left text-xs text-dim">
                  <th className="sticky top-0 bg-panel px-4 py-2 font-medium">开始时间</th>
                  <th className="sticky top-0 bg-panel p-2 font-medium">入口</th>
                  <th className="sticky top-0 bg-panel p-2 font-medium">状态</th>
                  <th className="sticky top-0 bg-panel p-2 text-right font-medium">耗时</th>
                  <th className="sticky top-0 bg-panel p-2 text-right font-medium">跨度数</th>
                  <th className="sticky top-0 bg-panel px-4 py-2 font-medium">Trace ID</th>
                </tr>
              </thead>
              <tbody ref={bodyRef}>
                {items.map(trace => {
                  const selected = trace.trace_id === selectedId;
                  return (
                    <tr
                      key={trace.trace_id}
                      tabIndex={0}
                      aria-selected={selected}
                      onClick={() => select(trace.trace_id)}
                      onKeyDown={event => {
                        if (event.key === 'Enter' || event.key === ' ') {
                          event.preventDefault();
                          select(trace.trace_id);
                        }
                      }}
                      className={`scroll-mt-9 cursor-pointer border-t border-panel-2 hover:bg-panel-2 ${selected ? 'bg-selected shadow-[inset_3px_0_0_var(--color-accent-fg)]' : ''}`}
                    >
                      <td className="px-4 py-2 text-muted" title={formatTime(trace.start, timeZone, 'date')}>{formatTime(trace.start, timeZone, 'time')}</td>
                      <td className="p-2 font-mono text-xs font-medium">{trace.root_service || trace.root_name ? `${trace.root_service} · ${trace.root_name}` : <span className="font-sans font-normal text-dim">根跨度尚未上报</span>}</td>
                      <td className="p-2">{trace.error_count > 0 ? <StatusPill tone="bad">出错</StatusPill> : <StatusPill tone="ok">正常</StatusPill>}</td>
                      <td className="p-2 text-right">{formatDuration(trace.duration_ms)}</td>
                      <td className="p-2 text-right text-muted">{trace.span_count}</td>
                      <td className="px-4 py-2 font-mono text-xs text-muted" title={trace.trace_id}>{trace.trace_id.slice(0, 16)}</td>
                    </tr>
                  );
                })}
              </tbody>
            </table>
          )}
        </div>
      </Panel>

      <TraceDetailPanel traceId={selectedId} range={range} />
    </Page>
  );
}
