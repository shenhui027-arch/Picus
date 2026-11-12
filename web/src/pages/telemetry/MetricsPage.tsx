import { useEffect, useMemo, useState } from 'react';
import { keepPreviousData, useQuery } from '@tanstack/react-query';
import { ApiError } from '../../lib/api';
import { Button, EmptyState, FilterBox, PageHeader } from '../../ui';
import { GrafanaLink, TimeRangePicker, useTimeRange, type TimeRange } from './common';
import { fetchHosts, fetchPanels, fetchRange, type MetricPanel, type RangeSeries } from './metricsApi';
import { TimeSeriesChart } from './TimeSeriesChart';

const refreshOptions = [
  { seconds: 0, label: '关闭' },
  { seconds: 30, label: '每 30 秒' },
  { seconds: 60, label: '每 1 分钟' },
  { seconds: 300, label: '每 5 分钟' },
];

const chartHeight = 150;

const errorMessage = (error: unknown) => (error instanceof ApiError ? error.message : '请求失败，请稍后重试');

/**
 * The panel query with `$host` filled in. The result lands inside a PromQL double-quoted string, so
 * regex metacharacters are escaped first and then the string-literal escapes (backslash, quote) on top.
 */
function withHost(query: string, host: string): string {
  const pattern = host ? host.replace(/[.*+?^${}()|[\]\\]/g, '\\$&').replace(/\\/g, '\\\\').replace(/"/g, '\\"') : '.*';
  return query.split('$host').join(pattern);
}

/** Series name from the panel's `{{label}}` template; falls back to the label set when that renders empty. */
function seriesName(legend: string, labels: Record<string, string>): string {
  const rendered = legend.replace(/\{\{\s*([\w.]+)\s*\}\}/g, (_, key: string) => labels[key] ?? '').trim();
  if (rendered) return rendered;
  const pairs = Object.entries(labels).map(([key, value]) => `${key}="${value}"`);
  return `{${pairs.join(', ')}}`;
}

function MetricPanelCard({ panel, host, range }: { panel: MetricPanel; host: string; range: TimeRange }) {
  const query = useMemo(() => withHost(panel.query, host), [panel.query, host]);
  const result = useQuery({
    queryKey: ['telemetry', 'metrics', 'range', query, range.start, range.end],
    queryFn: () => fetchRange(query, range),
    staleTime: 30_000,
    retry: false,
    // Keep the old curves while a refresh is in flight so the grid does not flash.
    placeholderData: keepPreviousData,
  });
  const series = useMemo(
    () => (result.data?.items ?? []).map((item: RangeSeries) => ({ name: seriesName(panel.legend, item.labels), points: item.points })),
    [result.data, panel.legend],
  );
  const hasPoints = series.some(s => s.points.some(([, value]) => value !== null));

  let body;
  if (result.isError) {
    body = <EmptyState tone="bad" title="查询失败">{errorMessage(result.error)}</EmptyState>;
  } else if (!result.data) {
    body = <p role="status" className="flex items-center px-4 text-[13px] text-dim" style={{ height: chartHeight + 52 }}>正在加载</p>;
  } else if (!hasPoints) {
    body = (
      <EmptyState title="这段时间没有数据">对应的采集可能还没有上报，请确认采集已经配置，或者放宽时间范围。</EmptyState>
    );
  } else {
    body = <TimeSeriesChart title={panel.title} series={series} unit={panel.unit} range={range} height={chartHeight} />;
  }

  return (
    <section className="min-w-0 rounded-[10px] border border-line bg-panel">
      <div className="flex items-start gap-2 border-b border-panel-2 pb-1.5 pl-3.5 pr-2 pt-2.5">
        <div className="min-w-0 flex-1">
          <h2 className="text-sm font-semibold leading-5">{panel.title}</h2>
          <p className="truncate font-mono text-[11px] leading-4 text-dim" title={query}>{query}</p>
        </div>
        <GrafanaLink compact source="prometheus" query={query} range={range} label="在 Grafana 打开这个面板" />
      </div>
      {body}
    </section>
  );
}

export function MetricsPage() {
  const { range, seconds, setSeconds, refresh } = useTimeRange();
  const [refreshSeconds, setRefreshSeconds] = useState(60);
  const [host, setHost] = useState('');

  useEffect(() => {
    if (refreshSeconds === 0) return;
    const timer = window.setInterval(refresh, refreshSeconds * 1000);
    return () => window.clearInterval(timer);
  }, [refreshSeconds, refresh]);

  const panels = useQuery({ queryKey: ['telemetry', 'metrics', 'panels'], queryFn: fetchPanels, staleTime: 30_000, retry: false });
  const hosts = useQuery({
    queryKey: ['telemetry', 'metrics', 'hosts', range.start, range.end],
    queryFn: () => fetchHosts(range),
    staleTime: 30_000,
    retry: false,
    placeholderData: keepPreviousData,
  });
  const hostNames = hosts.data?.items ?? [];

  return (
    <div className="flex min-w-0 flex-1 flex-col">
      <div className="flex flex-col gap-2.5 border-b border-panel-2 px-7 pb-3 pt-4">
        <PageHeader
          title="指标"
          description="全部设备的 CPU、内存、磁盘和网络。要更深入的分析或自定义面板，可以到 Grafana。"
          actions={<Button onClick={refresh}>刷新</Button>}
        />
        <div className="flex flex-wrap gap-2">
          <TimeRangePicker seconds={seconds} onChange={setSeconds} />
          <FilterBox label="刷新">
            <select aria-label="自动刷新" value={refreshSeconds} onChange={event => setRefreshSeconds(Number(event.target.value))} className="cursor-pointer bg-transparent text-fg outline-none">
              {refreshOptions.map(option => (
                <option key={option.seconds} value={option.seconds} className="bg-panel">{option.label}</option>
              ))}
            </select>
          </FilterBox>
          <FilterBox label="设备">
            <select aria-label="设备" value={host} onChange={event => setHost(event.target.value)} className="cursor-pointer bg-transparent text-fg outline-none">
              <option value="" className="bg-panel">全部设备</option>
              {/* A selected host that dropped out of the latest list stays selectable instead of silently switching. */}
              {host && !hostNames.includes(host) && <option value={host} className="bg-panel">{host}</option>}
              {hostNames.map(name => (
                <option key={name} value={name} className="bg-panel">{name}</option>
              ))}
            </select>
          </FilterBox>
        </div>
      </div>

      <div className="px-7 pb-7 pt-5">
        {panels.isError ? (
          <EmptyState
            tone="bad"
            title="指标面板加载失败"
            action={<Button onClick={() => void panels.refetch()}>重试</Button>}
          >
            {errorMessage(panels.error)}
          </EmptyState>
        ) : panels.isPending ? (
          <p role="status" className="text-[13px] text-dim">正在加载面板</p>
        ) : panels.data.items.length === 0 ? (
          <EmptyState title="还没有指标面板">服务端没有给出面板定义。</EmptyState>
        ) : (
          <div className="grid grid-cols-1 content-start gap-3.5 min-[900px]:grid-cols-2">
            {panels.data.items.map(panel => (
              <MetricPanelCard key={panel.id} panel={panel} host={host} range={range} />
            ))}
          </div>
        )}
      </div>
    </div>
  );
}
