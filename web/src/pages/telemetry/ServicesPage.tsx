import { useMemo, useState } from 'react';
import { keepPreviousData, useQuery } from '@tanstack/react-query';
import { RefreshCw, Search } from 'lucide-react';
import { Link } from 'react-router';
import { Button, EmptyState, Page, PageHeader, Panel, StatusPill, type Tone } from '../../ui';
import { formatDuration, formatNumber, formatPercent, GrafanaLink, TimeRangePicker, useAutoRefresh, useTimeRange } from './common';
import { fetchServices, type ServiceDependency, type ServiceStatus, type ServiceSummary } from './servicesApi';

const grafanaQuery = 'sum by (service, service_namespace, deployment_environment) (rate(traces_spanmetrics_calls_total{span_kind=~"SPAN_KIND_SERVER|SPAN_KIND_CONSUMER"}[5m]))';
const refreshIntervalSeconds = 30;

const statusLabels: Record<ServiceStatus, { label: string; tone: Tone }> = {
  ok: { label: '正常', tone: 'ok' },
  degraded: { label: '受影响', tone: 'warn' },
  down: { label: '故障', tone: 'bad' },
  idle: { label: '无流量', tone: 'neutral' },
  unknown: { label: '数据缺失', tone: 'warn' },
  untraced: { label: '未接入调用链', tone: 'neutral' },
};

// Literal class names so Tailwind can see them.
const emphasis: Partial<Record<ServiceStatus, string>> = { down: 'font-semibold text-bad', degraded: 'font-semibold text-warn' };
const trendColors: Partial<Record<ServiceStatus, string>> = { down: 'stroke-bad', degraded: 'stroke-warn', unknown: 'stroke-line-strong' };

function formatRate(rps: number): string {
  return `${rps < 0.1 ? rps.toFixed(2) : formatNumber(rps, 1)} 次/秒`;
}

/** The error-rate line scaled to 0..max(peak, 5%), so a service with no errors does not look like it is spiking. */
function trendPath(trend: [number, number][]): string {
  const width = 120;
  const top = 2;
  const base = 26;
  const peak = Math.max(...trend.map(point => point[1]), 0.05);
  const point = (value: number) => (base - (value / peak) * (base - top)).toFixed(1);
  if (trend.length === 1) return `M0 ${point(trend[0][1])}H${width}`;
  return trend.map(([, value], index) => `${index === 0 ? 'M' : 'L'}${((index / (trend.length - 1)) * width).toFixed(1)} ${point(value)}`).join('');
}

function Sparkline({ service }: { service: ServiceSummary }) {
  const empty = service.trend.length === 0;
  return (
    <svg role="img" aria-label={empty ? '没有趋势数据' : `${service.name} 错误率趋势`} width="120" height="28" viewBox="0 0 120 28" fill="none">
      <path d="M0 26h120" className="stroke-line" />
      <path d={empty ? 'M0 14h120' : trendPath(service.trend)} className={empty ? 'stroke-line-strong' : (trendColors[service.status] ?? 'stroke-ok')} strokeWidth="1.8" strokeLinejoin="round" />
    </svg>
  );
}

// Only the non-ok dependency states are ever listed; literal class names so Tailwind can see them.
const dependencyNotes: Partial<Record<ServiceDependency['status'], { label: string; className: string }>> = {
  down: { label: '故障', className: 'text-bad' },
  degraded: { label: '受影响', className: 'text-warn' },
  unknown: { label: '未知', className: 'text-dim' },
  idle: { label: '无流量', className: 'text-dim' },
};
const maxListedDependencies = 3;

function Dependencies({ service }: { service: ServiceSummary }) {
  if (service.status === 'untraced') return <span className="text-dim">未知</span>;
  const all = service.dependencies;
  if (all.length === 0) return <span className="text-dim">无下游</span>;
  const label = (dependency: ServiceDependency) => [dependency.name, dependency.namespace, dependency.environment].filter(Boolean).join(' · ');
  const title = all.map(label).join('、');
  // Problems first, then the ones we simply know nothing about.
  const rank = (dependency: ServiceDependency) => (dependency.status === 'down' ? 0 : dependency.status === 'degraded' ? 1 : 2);
  const listed = all.filter(dependency => dependency.status !== 'ok').sort((a, b) => rank(a) - rank(b));
  if (listed.length === 0) return <span className="text-muted" title={title}>全部正常（{all.length} 个）</span>;
  return (
    <span className="flex flex-col" title={title}>
      {listed.slice(0, maxListedDependencies).map(dependency => {
        const note = dependencyNotes[dependency.status];
        return (
          <span key={JSON.stringify([dependency.environment, dependency.namespace, dependency.name])} className={note?.className}>
            {label(dependency)} {note?.label}
          </span>
        );
      })}
      {listed.length > maxListedDependencies && <span className="text-dim">等 {listed.length - maxListedDependencies} 个</span>}
    </span>
  );
}

function Metric({ value, service, children }: { value: number | null; service: ServiceSummary; children: string }) {
  // A traced service can still lack a value (e.g. no latency histogram); only non-traced rows are "not connected".
  if (value === null) return <td className="p-2.5 text-right text-dim">{service.source === 'traces' ? '—' : '未接入'}</td>;
  return <td className={`p-2.5 text-right ${emphasis[service.status] ?? ''}`}>{children}</td>;
}

export function ServicesPage() {
  const { range, seconds, setSeconds, refresh } = useTimeRange();
  const [search, setSearch] = useState('');
  const [namespace, setNamespace] = useState('');

  useAutoRefresh(refresh, refreshIntervalSeconds);

  // Keeping the previous rows while a refresh is in flight stops the table flashing every 30 seconds.
  const services = useQuery({ queryKey: ['telemetry', 'services', range.start, range.end], queryFn: () => fetchServices(range), staleTime: 30_000, retry: false, placeholderData: keepPreviousData });
  const data = services.data;

  const namespaces = useMemo(() => [...new Set((data?.items ?? []).map(item => item.namespace).filter(Boolean))], [data]);
  const visible = useMemo(() => {
    const needle = search.trim().toLowerCase();
    return (data?.items ?? []).filter(item => (!namespace || item.namespace === namespace) && (!needle || item.name.toLowerCase().includes(needle) || item.namespace.toLowerCase().includes(needle) || item.environment.toLowerCase().includes(needle)));
  }, [data, search, namespace]);

  const count = (status: ServiceStatus) => (data?.items ?? []).filter(item => item.status === status).length;
  const untraced = count('untraced');
  const unknown = count('unknown');
  const down = count('down');
  const notes = [untraced > 0 && `${untraced} 个未接入调用链`, unknown > 0 && `${unknown} 个数据缺失`].filter(Boolean);

  return (
    <Page>
      <PageHeader
        title="服务监控"
        description="每个服务的请求量、错误率、延迟，以及它依赖的东西是否正常。"
        actions={
          <>
            <TimeRangePicker seconds={seconds} onChange={setSeconds} />
            <GrafanaLink source="prometheus" query={grafanaQuery} range={range} />
            <Button onClick={refresh}>
              <RefreshCw size={14} aria-hidden className={services.isFetching ? 'animate-spin' : ''} />
              刷新
            </Button>
          </>
        }
      />

      {services.isError ? (
        <Panel>
          <EmptyState tone="bad" title="服务数据读取失败" action={<Button onClick={() => void services.refetch()}>重试</Button>}>{services.error.message}</EmptyState>
        </Panel>
      ) : services.isPending || !data ? (
        <Panel>
          <EmptyState title="正在读取服务数据…" />
        </Panel>
      ) : data.items.length === 0 ? (
        <Panel>
          <EmptyState title="还没有发现任何服务">应用上报调用链，或被 Prometheus 抓取之后，就会出现在这里。</EmptyState>
        </Panel>
      ) : (
        <>
          <div className="grid grid-cols-2 gap-3 lg:grid-cols-4">
            <div className="rounded-[10px] border border-line bg-panel px-3.5 py-3">
              <span className="text-xs text-muted">服务</span>
              <p className="mt-0.5 text-xl font-semibold leading-7 tabular-nums">{data.total}</p>
              {notes.length > 0 && <p className="text-xs text-dim">其中 {notes.join('，')}</p>}
            </div>
            <div className="rounded-[10px] border border-line bg-panel px-3.5 py-3">
              <span className="text-xs text-muted">正常</span>
              <p className="mt-0.5 text-xl font-semibold leading-7 tabular-nums text-ok">{count('ok')}</p>
            </div>
            <div className="rounded-[10px] border border-line bg-panel px-3.5 py-3">
              <span className="text-xs text-muted">受影响</span>
              <p className="mt-0.5 text-xl font-semibold leading-7 tabular-nums text-warn">{count('degraded')}</p>
            </div>
            <div className={down > 0 ? 'rounded-[10px] border border-bad-line bg-bad-soft px-3.5 py-3' : 'rounded-[10px] border border-line bg-panel px-3.5 py-3'}>
              <span className={`text-xs ${down > 0 ? 'text-bad-text' : 'text-muted'}`}>故障</span>
              <p className={`mt-0.5 text-xl font-semibold leading-7 tabular-nums ${down > 0 ? 'text-bad' : ''}`}>{down}</p>
            </div>
          </div>

          <div className="flex flex-wrap items-center gap-2">
            <label className="flex h-9 min-w-0 flex-[0_1_280px] items-center gap-2 rounded-lg border border-line-strong bg-panel px-3">
              <Search size={14} aria-hidden className="shrink-0 text-muted" />
              <input type="text" aria-label="搜索服务" placeholder="搜索服务、业务系统" value={search} onChange={event => setSearch(event.target.value)} className="min-w-0 flex-1 bg-transparent text-[13px] text-fg outline-none placeholder:text-dim" />
            </label>
            {['', ...namespaces].map(name => {
              const active = namespace === name;
              return (
                <button
                  key={name || 'all'}
                  type="button"
                  aria-pressed={active}
                  onClick={() => setNamespace(name)}
                  className={`h-8 rounded-full border px-3 text-[13px] font-medium ${active ? 'border-accent bg-accent-soft text-accent-text' : 'border-line-strong text-muted hover:bg-panel'}`}
                >
                  {name || '全部'}
                </button>
              );
            })}
            <span className="ml-auto text-[13px] text-muted">按异常程度排序</span>
          </div>

          {data.warnings.length > 0 && (
            <div role="status" className="rounded-lg border border-line px-3 py-2 text-xs leading-5 text-warn">
              {data.warnings.map(warning => (
                <p key={warning}>{warning}</p>
              ))}
            </div>
          )}

          <Panel className="overflow-x-auto">
            <table aria-label="服务列表" className="w-full min-w-[860px] border-collapse text-[13px] leading-5 tabular-nums">
              <thead>
                <tr className="text-left text-xs text-muted">
                  <th className="px-4 py-2.5 font-medium">服务</th>
                  <th className="p-2.5 font-medium">状态</th>
                  <th className="p-2.5 text-right font-medium">请求量</th>
                  <th className="p-2.5 text-right font-medium">错误率</th>
                  <th className="p-2.5 text-right font-medium">P99 延迟</th>
                  <th className="p-2.5 font-medium">错误率趋势</th>
                  <th className="p-2.5 font-medium">实例</th>
                  <th className="px-4 py-2.5 font-medium">依赖</th>
                </tr>
              </thead>
              <tbody>
                {visible.length === 0 && (
                  <tr>
                    <td colSpan={8} className="px-4 py-6 text-center text-muted">没有符合条件的服务</td>
                  </tr>
                )}
                {visible.map(service => {
                  const status = statusLabels[service.status];
                  return (
                    <tr key={JSON.stringify([service.environment, service.namespace, service.name, service.source])} className="border-t border-panel-2 align-top">
                      <td className="px-4 py-2.5">
                        <div className="flex items-center gap-1.5">
                          {(service.source === 'traces' || service.source === 'scrape') && service.status !== 'untraced' ? (
                            <Link to={`/traces?service=${encodeURIComponent(service.name)}`} className="font-mono text-[13px] font-medium text-fg hover:text-accent-fg">{service.name}</Link>
                          ) : (
                            <span className="font-mono text-[13px] font-medium">{service.name}</span>
                          )}
                          {service.environment === 'demo' && <StatusPill tone="info">演示</StatusPill>}
                        </div>
                        <span className="text-xs text-muted">
                          {[service.namespace, service.environment].filter(Boolean).join(' · ')}
                          {(service.namespace || service.environment) && service.source !== 'traces' && ' · '}
                          {service.source === 'scrape' && 'Prometheus 抓取'}
                          {service.source === 'logs' && (
                            <Link to={`/logs?q=${encodeURIComponent(`{service_name="${service.name}"}`)}`} className="text-accent-fg hover:underline">只有日志</Link>
                          )}
                        </span>
                      </td>
                      <td className="p-2.5">
                        <StatusPill tone={status.tone}>{status.label}</StatusPill>
                        {service.reason && <p className="mt-0.5 text-xs text-muted">{service.reason}</p>}
                      </td>
                      <Metric value={service.rps} service={service}>{service.rps === null ? '' : formatRate(service.rps)}</Metric>
                      <Metric value={service.error_rate} service={service}>{service.error_rate === null ? '' : formatPercent(service.error_rate)}</Metric>
                      <Metric value={service.p99_seconds} service={service}>{service.p99_seconds === null ? '' : formatDuration(service.p99_seconds * 1000)}</Metric>
                      <td className="p-2.5"><Sparkline service={service} /></td>
                      <td className="p-2.5">
                        {service.source === 'scrape' ? (
                          <span className={service.liveness === 'down' ? 'text-bad' : 'text-muted'}>{service.liveness === 'down' ? '抓取失败' : '抓取正常'}</span>
                        ) : service.instances === null ? (
                          <span className="text-dim" title="实例数来自调用链上报的 service.instance.id">—</span>
                        ) : (
                          service.instances
                        )}
                      </td>
                      <td className="px-4 py-2.5 text-muted"><Dependencies service={service} /></td>
                    </tr>
                  );
                })}
              </tbody>
            </table>
          </Panel>
          <p className="text-xs leading-[18px] text-muted">
            请求量、错误率和延迟来自调用链，按最近 5 分钟计算（{data.window_seconds / 60} 分钟取自响应）；没有接入调用链的服务只显示抓取存活或日志来源。
          </p>
        </>
      )}
    </Page>
  );
}
