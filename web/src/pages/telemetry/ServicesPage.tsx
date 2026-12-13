import { createContext, memo, Suspense, useContext, useEffect, useMemo, useState, type ReactNode } from 'react';
import { keepPreviousData, useQuery, useQueryClient } from '@tanstack/react-query';
import { ArrowDown, ArrowUp, ArrowUpDown, ChevronDown, Layers, Pause, Play, Plug, RefreshCw, ShieldCheck } from 'lucide-react';
import { useTranslation } from 'react-i18next';
import i18n from '../../i18n';
import { ApiError, errorText } from '../../lib/api';
import { Link, Navigate, Route, Routes, useLocation, useSearchParams } from 'react-router';
import { formatNumber } from '../../lib/format';
import { useTimezone } from '../../lib/session';
import { AskAssistant, Badge, Button, Drawer, EmptyState, FilterSelect, InfoTip, PageHeader, Pagination, Panel, PinnedPage, Popover, PopoverContent, PopoverTrigger, SearchBox, Spinner, StaleStrip, StatusPill, Table, TBody, Td, Th, THead, ToggleChips, Tooltip, Tr, useKept, type Tone } from '../../ui';
import { fetchApmCoverage, hasEbpfInstrumentation } from './apmApi';
import { defaultRangeSeconds, formatDuration, formatPercent, formatTime, GrafanaExploreLink, parseRangeSeconds, rangeToIso, Skeleton, SourceErrorState, TimeRangePicker, useAutoRefresh, useTelemetryConfig, useTimeRange, type TelemetryConfig, type TimeRange, type TraceMetricNames } from './common';
import { metricsHref, scopedLogsHref, serviceCallsQuery, serviceSamplesQuery, tracesHref } from './links';
import { identityKey, servicePageQuery, ServiceRangeEnd, serviceFilters, serviceStatusKey, serviceStatusKeys, type ServiceDependency, type ServicePage, type ServiceSortKey, type ServiceStatus, type ServiceStatusKey, type ServiceSummary } from './servicesApi';
import { ServiceComponents } from './ServiceComponents';
import { serviceEntriesQuery } from '../devices/api';
import { lazyRetry } from '../../app/ErrorBoundary';
import { useAssetFocus, useAssetOrigin, type AssetOrigin } from '../devices/assetOrigin';

const ServiceDetail = lazyRetry(async () => ({ default: (await import('../devices/ServiceDetail')).ServiceDetail }));
const ServiceScopeDrawer = lazyRetry(async () => ({ default: (await import('./scope/ScopeDrawer')).ServiceScopeDrawer }));
const InstrumentationDrawer = lazyRetry(async () => ({ default: (await import('./InstrumentationDrawer')).InstrumentationDrawer }));

/** Keep an opened drawer mounted for its exit animation and focus return. */
function ServiceDrawerButton(props: { range: TimeRange; rows: ServiceSummary[] } | { instrumentation: true }) {
  const { t } = useTranslation('telemetry');
  const [open, setOpen] = useState(false);
  const mounted = useKept(open || null);
  const close = () => setOpen(false);
  return (
    <>
      {'instrumentation' in props ? (
        <Button variant="ghost" size="sm" onClick={() => setOpen(true)}>
          <Plug size={13} aria-hidden />{t('instrumentation.action')}
        </Button>
      ) : (
        <Button onClick={() => setOpen(true)}><Layers size={14} aria-hidden />{t('scope.button')}</Button>
      )}
      {mounted && (
        <Suspense fallback={open ? <Spinner size={14} /> : null}>
          {'instrumentation' in props
            ? <InstrumentationDrawer open={open} onClose={close} />
            : <ServiceScopeDrawer open={open} onClose={close} range={props.range} services={props.rows.map(item => item.name)} />}
        </Suspense>
      )}
    </>
  );
}

/** /services (the overview) and /services/:id (one service, by its topology node). */
export function ServicesRoutes() {
  const origin = useAssetOrigin();
  return (
    <Routes>
      <Route index element={<ServicesPage origin={origin} />} />
      <Route path=":id" element={<ServiceDetail />} />
      <Route path="*" element={<Navigate to="/services" replace />} />
    </Routes>
  );
}

const refreshIntervalSeconds = 30;

const statusTones: Record<ServiceStatus, Tone> = {
  ok: 'ok',
  degraded: 'warn',
  down: 'bad',
  idle: 'neutral',
  unknown: 'neutral',
};

// Literal class names so Tailwind can see them.
const emphasis: Partial<Record<ServiceStatus, string>> = { down: 'font-semibold text-bad-text', degraded: 'font-semibold text-warn' };
const trendColors: Partial<Record<ServiceStatus, string>> = { down: 'stroke-bad', degraded: 'stroke-warn', unknown: 'stroke-line-strong', idle: 'stroke-line-strong' };

/** The error-rate line scaled to 0..max(peak, 5%), so a service with no errors does not look like it is spiking. */
function trendPath(trend: [number, number][], peak: number): string {
  const width = 120;
  const top = 2;
  const base = 26;
  const point = (value: number) => (base - (value / peak) * (base - top)).toFixed(1);
  if (trend.length === 1) return `M0 ${point(trend[0][1])}H${width}`;
  return trend.map(([, value], index) => `${index === 0 ? 'M' : 'L'}${((index / (trend.length - 1)) * width).toFixed(1)} ${point(value)}`).join('');
}

function Sparkline({ service, timeZone }: { service: ServiceSummary; timeZone?: string }) {
  const { t } = useTranslation('telemetry');
  const [hoverIdx, setHoverIdx] = useState<number | null>(null);
  const pts = service.trend;
  const { peak, scalePeak, path } = useMemo(() => {
    const peak = pts.reduce((max, point) => Math.max(max, point[1]), 0);
    const scalePeak = Math.max(peak, 0.05);
    return { peak, scalePeak, path: trendPath(pts, scalePeak) };
  }, [pts]);
  if (pts.length === 0) return <span aria-label={t('services.sparkline.empty')} className="text-dim">—</span>;
  const safeIdx = hoverIdx !== null && hoverIdx < pts.length ? hoverIdx : null;
  const hx = safeIdx === null ? 0 : pts.length === 1 ? 60 : (safeIdx / (pts.length - 1)) * 120;
  const hy = safeIdx === null ? 14 : 26 - (pts[safeIdx][1] / scalePeak) * 24;

  return (
    <div className="relative flex w-fit">
      <svg
        role="img"
        aria-label={t('services.sparkline.label', { name: service.name })}
        width="120"
        height="28"
        viewBox="0 0 120 28"
        fill="none"
        onMouseMove={e => {
          const rect = e.currentTarget.getBoundingClientRect();
          const x = Math.max(0, Math.min(120, ((e.clientX - rect.left) / Math.max(1, rect.width)) * 120));
          const idx = pts.length === 1 ? 0 : Math.round((x / 120) * (pts.length - 1));
          setHoverIdx(Math.min(pts.length - 1, Math.max(0, idx)));
        }}
        onMouseLeave={() => setHoverIdx(null)}
        className="cursor-crosshair"
      >
        <path d="M0 26h120" className="stroke-line" />
        <path d={path} className={trendColors[service.status] ?? 'stroke-ok'} strokeWidth="1.8" strokeLinejoin="round" />
        {safeIdx !== null && (
          <>
            <line x1={hx} x2={hx} y1={2} y2={26} className="stroke-line-strong" strokeWidth="1" strokeDasharray="2 2" />
            <circle cx={hx} cy={hy} r={2.8} className="fill-fg" />
          </>
        )}
      </svg>
      {safeIdx !== null && (
        <div
          role="tooltip"
          className="pointer-events-none absolute bottom-full left-1/2 z-20 mb-1 -translate-x-1/2 whitespace-nowrap rounded-md border border-line-strong bg-panel px-2 py-1 font-mono text-[10px] leading-tight text-fg shadow-lg tabular-nums"
        >
          <span>{formatTime(pts[safeIdx][0], timeZone, 'time')}</span>
          {' · '}
          <span className="font-semibold">{formatPercent(pts[safeIdx][1])}</span>
          <span className="ml-1.5 text-dim">({t('services.sparkline.peak', { val: formatPercent(peak) })})</span>
        </div>
      )}
    </div>
  );
}

/** Query Tempo only when a row is opened. Search coverage is independent of the Prometheus verdict. */
function ServiceEvidence({ service, range, metrics, timeZone }: Pick<ServiceCellProps, 'service' | 'range' | 'metrics' | 'timeZone'>) {
  const { t } = useTranslation('telemetry');
  const { name, namespace, environment } = service;
  const scope = { service: name, namespace, environment, from: range.start, to: range.end };
  const coverage = useQuery({
    queryKey: ['telemetry', 'apm', 'coverage', name, namespace, environment, range.start, range.end],
    queryFn: () => fetchApmCoverage({ service: name, namespace: namespace || undefined, environment: environment || undefined }, range),
    staleTime: 60_000,
    retry: false,
  });
  const result = coverage.data;
  const status = serviceStatusKey(service);
  const historyDays = service.reason_params?.history_days;
  const historical = typeof historyDays === 'number';
  const trafficUnknown = status === 'trafficUnknown';
  const check = historical ? 'history' : service.reason_code === 'no_inbound_requests' ? 'outbound'
    : status === 'idle' ? 'idle' : trafficUnknown || service.reason_code === 'metrics_stale' ? 'samples'
    : status === 'unknown' ? 'query' : status === 'down' || status === 'degraded' ? 'failure' : undefined;
  return (
    <div className={`flex flex-col leading-5 [overflow-wrap:anywhere] ${trafficUnknown ? 'gap-3 p-4 text-sm sm:p-5' : 'gap-2 text-xs'}`}>
      <strong className="font-medium text-fg">{[name, namespace, environment].filter(Boolean).join(' · ')}</strong>
      {trafficUnknown && (
        <span className="text-xs text-muted tabular-nums">
          {formatTime(range.start * 1000, timeZone, 'date')} – {formatTime(range.end * 1000, timeZone, 'date')}
        </span>
      )}
      {check && <span>{t(`services.check.${check}`, { days: historyDays })}</span>}
      {(trafficUnknown || service.last_inbound_sample) && (
        <div className="flex flex-wrap justify-between gap-x-3 text-xs tabular-nums text-muted">
          <span>{t('services.check.lastSample')}</span>
          {service.last_inbound_sample
            ? <time dateTime={service.last_inbound_sample}>{formatTime(Date.parse(service.last_inbound_sample), timeZone, 'date')}</time>
            : <span>{t('services.check.notFound')}</span>}
        </div>
      )}
      <div className="flex flex-wrap gap-x-4 gap-y-1 font-medium text-accent-fg [&_a]:inline-flex [&_a]:items-center pointer-coarse:[&_a]:min-h-11">
        {metrics && <Link to={metricsHref(serviceCallsQuery(metrics, name, namespace, environment), undefined, scope)}>{t('services.check.inbound')}</Link>}
        {trafficUnknown && metrics && <Link to={metricsHref(serviceSamplesQuery(metrics, name, namespace, environment), undefined, scope)}>{t('services.check.byKind')}</Link>}
        {historical && <Link to={tracesHref(name, undefined, { ...scope, from: range.end - historyDays * 86400, serviceScope: true })}>{t('services.check.historyTraces', { days: historyDays })}</Link>}
        <Link to={tracesHref(name, undefined, { ...scope, serviceScope: true })}>{t('services.check.traces')}</Link>
        <Link to={scopedLogsHref(scope)}>{t('services.check.logs')}</Link>
      </div>
      {trafficUnknown && <div><ServiceDrawerButton instrumentation /></div>}
      {result ? (
        <>
          <span>{t(result.search_limit_reached ? 'apm.traceMatchesLimited' : 'apm.traceMatches', { traces: result.traces_found })} · {t('apm.samplingUnknown')}</span>
          {hasEbpfInstrumentation(result.instrumentation) && (
            <span><Badge tone="info"><ShieldCheck size={12} aria-hidden />{t('apm.ebpf')}</Badge></span>
          )}
          <span className="text-muted">{t('apm.redObserved')}</span>
        </>
      ) : coverage.isError ? (
        <span role="status" className="text-warn">{t('services.check.unavailable')}</span>
      ) : <Skeleton height={36} />}
    </div>
  );
}

// Only the non-ok dependency states are ever listed; literal class names so Tailwind can see them.
const dependencyClasses: Partial<Record<ServiceDependency['status'], string>> = {
  down: 'text-bad',
  degraded: 'text-warn',
  unknown: 'text-dim',
  idle: 'text-dim',
};
const maxListedDependencies = 3;

function Dependencies({ service }: { service: ServiceSummary }) {
  const { t } = useTranslation('telemetry');
  const all = service.dependencies;
  const label = (dependency: ServiceDependency) => [dependency.name, dependency.namespace, dependency.environment].filter(Boolean).join(' · ');
  const full = all.map(label).join(', ');
  // Problems first, then the ones we simply know nothing about.
  const rank = (dependency: ServiceDependency) => (dependency.status === 'down' ? 0 : dependency.status === 'degraded' ? 1 : 2);
  const listed = all.filter(dependency => dependency.status !== 'ok').sort((a, b) => rank(a) - rank(b));
  if (listed.length === 0) {
    return (
      <Tooltip content={full}>
        <span className="text-muted">{t('services.dependencies.allOk', { count: all.length })}</span>
      </Tooltip>
    );
  }
  return (
    <Tooltip content={full}>
      <span className="flex flex-col">
        {listed.slice(0, maxListedDependencies).map(dependency => (
          <span key={JSON.stringify([dependency.environment, dependency.namespace, dependency.name])} className={dependencyClasses[dependency.status]}>
            {label(dependency)} {t(`services.dependencies.status.${dependency.status as 'down' | 'degraded' | 'unknown' | 'idle'}`)}
          </span>
        ))}
        {listed.length > maxListedDependencies && <span className="text-dim">{t('services.dependencies.more', { count: listed.length - maxListedDependencies })}</span>}
      </span>
    </Tooltip>
  );
}

function Metric({ value, highlight, children }: { value: number | null; highlight?: ServiceStatus; children: string }) {
  // A traced service can still lack a value (e.g. no latency histogram).
  if (value === null) return <Td className="hidden text-right text-dim @[640px]:table-cell">—</Td>;
  return <Td className={`hidden text-right @[640px]:table-cell ${highlight ? emphasis[highlight] ?? '' : ''}`}>{children}</Td>;
}

const statusDot: Record<ServiceStatusKey, string> = { down: 'bg-bad', degraded: 'bg-warn', ok: 'bg-ok', idle: 'bg-dim', trafficUnknown: 'bg-dim', unknown: 'bg-dim' };

function ChipCount({ label, count, dot }: { label: string; count: number; dot?: string }) {
  return (
    <>
      {dot && <span aria-hidden className={`size-1.5 rounded-full ${dot}`} />}
      {label}
      <span className="tabular-nums opacity-70">{formatNumber(count)}</span>
    </>
  );
}

function serviceReasonKey(code: string, params: Record<string, unknown> | undefined) {
  if (code === 'no_recent_samples' && typeof params?.history_days === 'number') return 'historical';
  if ((code === 'no_recent_samples' || code === 'metrics_stale') && typeof params?.minutes === 'number') return 'no_recent_samples_ago';
  return code === 'service_offline' && typeof params?.since === 'string' ? 'service_offline_since' : code;
}

/** The values of a status reason, ready for the sentence: a list of services becomes one phrase in the user's language. */
function reasonValues(params: Record<string, unknown> | undefined, timeZone: string | undefined) {
  const names = Array.isArray(params?.names) ? new Intl.ListFormat(i18n.language, { type: 'conjunction' }).format(params.names.map(String)) : undefined;
  const since = typeof params?.since === 'string' ? formatTime(Date.parse(params.since), timeZone, 'date') : undefined;
  return { ...params, names, since };
}

/** The values of a page warning; a data source's failure inside one is worded like any other error. */
function warningValues(params: Record<string, unknown> | null | undefined) {
  // trace_metrics_stale says "over N minutes" when the series were never seen in the window.
  const context = params?.over === true ? 'over' : undefined;
  if (typeof params?.error_code !== 'string') return { ...params, context };
  return { ...params, context, error: errorText(params.error_code, params.error_params as Record<string, unknown> | null, String(params.error ?? '')) };
}

function rateNumber(rps: number) {
  return formatNumber(rps, rps < 0.1 ? { minimumFractionDigits: 2, maximumFractionDigits: 2 } : { maximumFractionDigits: 1 });
}

function StatCell({ label, value, sub, tone }: { label: string; value: ReactNode; sub?: string; tone?: 'bad' | 'warn' }) {
  return (
    <div className="flex min-w-0 flex-col gap-1 px-3 py-2.5">
      <span className="truncate text-xs text-muted">{label}</span>
      <span className={`text-base font-semibold leading-6 tabular-nums [overflow-wrap:anywhere] sm:text-xl sm:leading-7 ${tone === 'bad' ? 'text-bad-text' : tone === 'warn' ? 'text-warn' : 'text-fg'}`}>{value}</span>
      <span title={sub} className="hidden truncate text-xs leading-4 text-muted sm:block">{sub ?? ' '}</span>
    </div>
  );
}

/** The traced services at a glance: how many and how they are, total traffic, overall error rate, the slowest. */
function ServiceStats({ data }: { data: ServicePage }) {
  const { t } = useTranslation('telemetry');
  const { count, rps, error_rate: errorRate, busiest, worst, worst_error_rate: worstRate, slowest, p99_seconds: p99 } = data.stats;
  const { down = 0, degraded = 0 } = data.status_counts;
  return (
    <section aria-label={t('services.stats.label')} className="grid grid-cols-2 divide-line overflow-hidden rounded-[10px] border border-line bg-panel sm:grid-cols-4 sm:divide-x">
      <StatCell
        label={t('services.stats.services')}
        value={formatNumber(count)}
        tone={down > 0 ? 'bad' : degraded > 0 ? 'warn' : undefined}
        sub={down + degraded > 0 ? `${t('services.status.down')} ${down} · ${t('services.status.degraded')} ${degraded}` : undefined}
      />
      <StatCell
        label={t('services.stats.requests')}
        value={rps === null ? '—' : <>{rateNumber(rps)}<span className="ml-1 inline-block whitespace-nowrap text-xs font-medium text-muted">{t('services.rateUnit')}</span></>}
        sub={busiest ? t('services.stats.most', { name: busiest }) : undefined}
      />
      <StatCell
        label={t('services.stats.errorRate')}
        value={errorRate === null ? '—' : formatPercent(errorRate)}
        tone={errorRate !== null && errorRate >= 0.05 ? 'bad' : errorRate !== null && errorRate >= 0.01 ? 'warn' : undefined}
        sub={worst && worstRate !== null ? t('services.stats.highest', { name: worst, value: formatPercent(worstRate) }) : undefined}
      />
      <StatCell label={t('services.stats.p99')} value={p99 === null ? '—' : formatDuration(p99 * 1000)} sub={slowest || undefined} />
    </section>
  );
}

// The asset lookup finishes after the metrics. Only links need to re-render when it resolves.
const ServicePages = createContext<ReadonlyMap<string, number>>(new Map());

function ServiceLink({ service, seconds }: { service: ServiceSummary; seconds: number }) {
  const { pathname, search } = useLocation();
  const { name, namespace, environment } = service;
  const id = useContext(ServicePages).get(identityKey(service));
  return (
    <Link
      to={id ? `/services/${id}?range=${seconds}` : tracesHref(name, seconds, { namespace, environment, serviceScope: true })}
      state={id ? { from: pathname + search, rowId: id } : undefined}
      className="min-w-0 font-mono text-[13px] font-medium text-fg motion-fast transition-colors hover:text-accent-fg"
    >{name}</Link>
  );
}

interface ServiceCellProps {
  service: ServiceSummary;
  range: TimeRange;
  metrics?: TraceMetricNames;
  timeZone?: string;
  config?: TelemetryConfig;
  assistantRange: ReturnType<typeof rangeToIso>;
  labels: Record<'requests' | 'errorRate' | 'p99' | 'instances' | 'dependencies' | 'noDependencies', string>;
}

/** Keep a native keyboard trigger until the first activation, then let Radix own focus and dismissal. */
function ServiceStatusButton({ service, range, metrics, timeZone }: Pick<ServiceCellProps, 'service' | 'range' | 'metrics' | 'timeZone'>) {
  const { t } = useTranslation('telemetry');
  const [activated, setActivated] = useState(false);
  const trafficUnknown = serviceStatusKey(service) === 'trafficUnknown';
  const mounted = useKept(activated || null);
  const { reason_code: code, reason_params: params } = service;
  const reason = code && t(`services.reasons.${serviceReasonKey(code, params)}`, { ...reasonValues(params, timeZone), defaultValue: code });
  // On wide screens the same value is already shown in the highlighted metric column.
  const repeated = (code === 'error_rate' && service.error_rate !== null) || (code === 'slow_p99' && service.p99_seconds !== null);
  const button = (
    <button
      type="button"
      {...((trafficUnknown || !activated) && { 'aria-haspopup': 'dialog' as const, 'aria-expanded': activated, onClick: () => setActivated(true) })}
      className="group/status inline-flex min-h-8 max-w-full flex-col items-center justify-center gap-0.5 rounded motion-fast transition-colors hover:text-accent-fg pointer-coarse:min-h-11"
    >
      <span className="sr-only">{t('services.check.label', { name: service.name })}</span>
      <Badge tone={statusTones[service.status]} className="min-w-[min(5rem,100%)] max-w-full whitespace-normal text-balance">
        {t(`services.status.${serviceStatusKey(service)}`)}
        <ChevronDown size={12} aria-hidden className="shrink-0 motion-fast transition-transform group-data-[state=open]/status:rotate-180" />
      </Badge>
      {reason && <span className={`text-balance text-xs text-muted [overflow-wrap:anywhere] ${repeated ? '@[640px]:sr-only' : ''}`}>{reason}</span>}
    </button>
  );
  if (trafficUnknown) {
    return (
      <>
        {button}
        {mounted && (
          <Drawer open={activated} onClose={() => setActivated(false)} width="w-[min(28rem,100vw)]"
            title={t('services.status.trafficUnknown')} meta={<span className="text-sm text-muted">{reason}</span>}>
            <ServiceEvidence service={service} range={range} metrics={metrics} timeZone={timeZone} />
          </Drawer>
        )}
      </>
    );
  }
  if (!activated) return button;
  return (
    <Popover defaultOpen>
      <PopoverTrigger asChild>{button}</PopoverTrigger>
      <PopoverContent align="center" className="w-[min(20rem,calc(100vw-2rem))]">
        {reason && <p className="mb-1 text-xs font-medium [overflow-wrap:anywhere]">{reason}</p>}
        <ServiceEvidence service={service} range={range} metrics={metrics} timeZone={timeZone} />
      </PopoverContent>
    </Popover>
  );
}

const ServiceCells = memo(function ServiceCells({ service, range, metrics, timeZone, config, assistantRange, labels }: ServiceCellProps) {
  const { t } = useTranslation('telemetry');
  const rps = service.rps === null ? '—' : t('services.rate', { value: rateNumber(service.rps) });
  const errors = service.error_rate === null ? '—' : formatPercent(service.error_rate);
  const p99 = service.p99_seconds === null ? '—' : formatDuration(service.p99_seconds * 1000);
  const instances = service.instances === null ? '—' : formatNumber(service.instances);
  const scope = [service.namespace, service.environment].filter(Boolean).join(' · ');
  return (
    <>
      <Td>
        <div className="flex flex-wrap items-center gap-x-1.5 gap-y-1">
          <ServiceLink service={service} seconds={range.end - range.start} />
          {service.environment === 'demo' && <StatusPill tone="info">{t('common.demo')}</StatusPill>}
          {metrics && config && (
            <GrafanaExploreLink compact config={config} source="prometheus" range={range}
              query={serviceCallsQuery(metrics, service.name, service.namespace, service.environment, false)} />
          )}
          <span className="-my-1 shrink-0 [@media(hover:hover)]:opacity-0 motion-fast transition-opacity [@media(hover:hover)]:focus-within:opacity-100 [@media(hover:hover)]:group-hover:opacity-100">
            <AskAssistant subject={{ kind: 'service', id: service.name, name: service.name, range: assistantRange }} />
          </span>
        </div>
        {scope && <span className="block text-xs leading-4 text-muted">{scope}</span>}
        <div className="mt-1 flex flex-wrap gap-x-2 text-xs text-muted @[640px]:hidden">
          <span>{labels.requests} {rps}</span>
          <span>{labels.errorRate} {errors}</span>
          <span>{labels.p99} {p99}</span>
        </div>
        <div className="text-xs text-muted @[800px]:hidden">{labels.instances} {instances}</div>
        {service.dependencies.length > 0 && <div className="text-xs text-muted @[1000px]:hidden">{labels.dependencies} <Dependencies service={service} /></div>}
      </Td>
      <Td className="text-center"><ServiceStatusButton key={serviceStatusKey(service)} service={service} range={range} metrics={metrics} timeZone={timeZone} /></Td>
      <Metric value={service.rps}>{rps}</Metric>
      <Metric value={service.error_rate} highlight={service.reason_code === 'error_rate' ? service.status : undefined}>{errors}</Metric>
      <Metric value={service.p99_seconds} highlight={service.reason_code === 'slow_p99' ? service.status : undefined}>{p99}</Metric>
      <Td className="hidden @[1000px]:table-cell"><Sparkline service={service} timeZone={timeZone} /></Td>
      <Td className="hidden text-right @[800px]:table-cell">
        {service.instances === null ? <Tooltip content={t('services.instancesHint')}><span className="text-dim">—</span></Tooltip> : instances}
      </Td>
      <Td className="hidden text-muted @[1000px]:table-cell">
        {service.dependencies.length ? <Dependencies service={service} /> : <span className="text-dim">{labels.noDependencies}</span>}
      </Td>
    </>
  );
});

// Resolving asset links should not render the filters, statistics and table header again.
const ServiceRows = memo(function ServiceRows({ rows, range, metrics, timeZone, config, origin, placeholder }:
  Omit<ServiceCellProps, 'service' | 'assistantRange' | 'labels'> & { rows: ServiceSummary[]; origin: AssetOrigin; placeholder: boolean }) {
  const { t } = useTranslation('telemetry');
  const labels = useMemo(() => ({
    requests: t('services.table.requests'),
    errorRate: t('services.table.errorRate'),
    p99: t('services.table.p99'),
    instances: t('services.table.instances'),
    dependencies: t('services.table.dependencies'),
    noDependencies: t('services.dependencies.none'),
  }), [t]);
  const assistantRange = useMemo(() => rangeToIso(range), [range]);
  const keys = useMemo(() => rows.map(identityKey), [rows]);
  const entries = useQuery(serviceEntriesQuery(keys));
  const pages = useMemo(() => new Map((entries.data?.items ?? []).map(entry => [identityKey(entry), entry.id])), [entries.data]);
  useAssetFocus(origin, !placeholder && !!entries.data);
  return (
    <ServicePages.Provider value={pages}>
      {rows.map((service, index) => {
        const key = keys[index];
        return (
          <Tr key={key} data-asset-row={pages.get(key)} className="group align-middle">
            <ServiceCells service={service} range={range} metrics={metrics} timeZone={timeZone}
              config={config} assistantRange={assistantRange} labels={labels} />
          </Tr>
        );
      })}
    </ServicePages.Provider>
  );
});

function ServicesPage({ origin }: { origin: AssetOrigin }) {
  const { search: query } = useLocation();
  const telemetry = useTelemetryConfig().data;
  const config = telemetry?.grafana_url && telemetry.explore.prometheus ? telemetry : undefined;
  const { t } = useTranslation('telemetry');
  const timeZone = useTimezone();
  const [params, setParams] = useSearchParams();
  const { range, seconds, setSeconds, refresh } = useTimeRange(parseRangeSeconds(params.get('range')), undefined, useContext(ServiceRangeEnd));
  const [refreshSeq, setRefreshSeq] = useState(0);
  const [pin, setPin] = useState<{ range: TimeRange; token: string }>();
  const snapshot = pin?.range === range ? pin.token : undefined;
  const search = params.get('q') ?? '';
  const filters = useMemo(() => serviceFilters(params), [params]);
  const { namespace, sort: sortKey, statuses } = filters;
  const sortDesc = filters.order === 'desc';
  // Keep the URL and text field immediate, but avoid a telemetry request for each keystroke.
  const [settled, setSettled] = useState(filters.q);
  useEffect(() => {
    if (settled === filters.q) return;
    const timer = window.setTimeout(() => setSettled(filters.q), 250);
    return () => window.clearTimeout(timer);
  }, [filters.q, settled]);
  const update = (changes: Record<string, string>) => {
    const next = new URLSearchParams(params);
    next.delete('page');
    for (const [key, value] of Object.entries(changes)) {
      if (value) next.set(key, value);
      else next.delete(key);
    }
    setParams(next, { replace: true });
  };
  // The components below the table follow the filter only when it asks for trouble.
  const onlyAbnormal = statuses.length > 0 && statuses.every(status => status === 'down' || status === 'degraded');
  const setStatuses = (value: ServiceStatusKey[]) => {
    update({ status: value.length === 2 && value.includes('down') && value.includes('degraded') ? 'abnormal' : value.join(',') });
  };
  const changeRange = (value: number) => {
    setPin(undefined);
    setSeconds(value);
    update({ range: value === defaultRangeSeconds ? '' : String(value) });
  };
  const manualRefresh = () => {
    setPin(undefined);
    refresh();
    setRefreshSeq(n => n + 1);
  };
  const clearFilters = () => update({ q: '', namespace: '', status: '' });

  useAutoRefresh(refresh, snapshot ? 0 : refreshIntervalSeconds);

  const queryClient = useQueryClient();
  const services = useQuery({
    ...servicePageQuery(range, filters, refreshSeq, snapshot),
    enabled: settled === filters.q,
    placeholderData: keepPreviousData,
  });
  const data = services.data;
  const expired = services.error instanceof ApiError && services.error.code === 'telemetry.snapshot_expired';
  useEffect(() => {
    if (!data || services.isPlaceholderData) return;
    const token = data.snapshot;
    if (snapshot === 'create' && token) setPin({ range, token });
    if (data.page === filters.page && token === snapshot) return;
    // An out-of-range request already returned the last page. Correcting the URL must not fetch it again.
    queryClient.setQueryData(servicePageQuery(range, { ...filters, page: data.page }, refreshSeq, token).queryKey, data, { updatedAt: services.dataUpdatedAt });
    if (data.page === filters.page) return;
    const next = new URLSearchParams(params);
    if (data.page > 1) next.set('page', String(data.page));
    else next.delete('page');
    setParams(next, { replace: true });
  }, [data, filters, services.isPlaceholderData, services.dataUpdatedAt, queryClient, range, refreshSeq, snapshot, params, setParams]);
  const traceMetrics = data?.trace_metrics;
  const rows = data?.items ?? [];
  const namespaces = data?.namespaces;
  const options = useMemo(() => {
    if (!namespaces) return [];
    const names = namespace && !namespaces.includes(namespace) ? [namespace, ...namespaces] : namespaces;
    return names.length ? [{ value: '', label: t('common.all') }, ...names.map(name => ({ value: name, label: name }))] : [];
  }, [namespace, namespaces, t]);

  const sortHeader = (key: ServiceSortKey, label: string, className = '') => {
    const active = sortKey === key;
    const desc = active ? !sortDesc : key !== 'name';
    const Icon = active ? (sortDesc ? ArrowDown : ArrowUp) : ArrowUpDown;
    return (
      <Th className={className} aria-sort={active ? (sortDesc ? 'descending' : 'ascending') : undefined}>
        <button type="button" onClick={() => update({ sort: key, order: desc ? 'desc' : 'asc' })} className="inline-flex items-center gap-1 hover:text-fg">
          {label}<Icon aria-hidden size={12} className={active ? '' : 'opacity-45'} />
        </button>
      </Th>
    );
  };

  const count = (status: ServiceStatusKey) => data?.status_counts[status] ?? 0;
  const showComponents = !!data?.components.length && !namespace;
  const counts = data?.component_counts;
  const groups = counts ? Object.values(counts.roles).filter(Boolean).length + Number(counts.down + counts.partial > 0) : 0;
  const summaryColumns = !showComponents ? '' : groups === 1 ? 'xl:grid-cols-[minmax(0,4fr)_minmax(0,1fr)]'
    : groups === 2 ? 'xl:grid-cols-[minmax(0,2fr)_minmax(0,1fr)]' : 'xl:grid-cols-[minmax(0,4fr)_minmax(0,5fr)]';

  const ready = !!data && (data.service_count > 0 || data.components.length > 0);

  return (
    <PinnedPage
      scrollKey={query}
      header={
        <>
        <PageHeader
          title={data ? (
            <span className="inline-flex items-center gap-1.5">
              <span>{t('services.title')}</span>
              <InfoTip>{t('services.hint', { minutes: data.window_seconds / 60 })}</InfoTip>
            </span>
          ) : t('services.title')}
          actions={
            <>
              <TimeRangePicker seconds={seconds} onChange={changeRange} />
              <ServiceDrawerButton range={range} rows={rows} />
              {data?.requests_query && <GrafanaExploreLink config={config} source="prometheus" query={data.requests_query} range={range} />}
              {snapshot ? (
                <Button onClick={manualRefresh} title={t('services.resume')}>
                  <Play size={14} aria-hidden />
                  {t('services.resume')}
                </Button>
              ) : (
                <>
                  {data && data.service_count > data.page_size && (
                    <Button onClick={() => setPin({ range, token: 'create' })} disabled={services.isFetching} title={t('services.freezeHint')}>
                      <Pause size={14} aria-hidden />{t('services.freeze')}
                    </Button>
                  )}
                  <Button onClick={manualRefresh}>
                    <RefreshCw size={14} aria-hidden className={services.isFetching ? 'animate-spin' : ''} />
                    {t('common.refresh')}
                  </Button>
                </>
              )}
            </>
          }
        />
          {ready && data && (
            <>
                <div className="flex flex-wrap items-center gap-2">
                  <SearchBox
                    label={t('services.search.label')}
                    placeholder={t('services.search.placeholder')}
                    value={search}
                    onChange={q => update({ q })}
                    className="min-w-0 flex-[1_1_186px] max-w-80"
                  />
                  <ToggleChips
                    aria-label={t('services.statusFilter')}
                    value={statuses.length === 0 ? ['all'] : statuses}
                    onChange={next => setStatuses(next.includes('all') && statuses.length > 0 ? [] : next.filter((value): value is ServiceStatusKey => value !== 'all'))}
                    options={[
                      { value: 'all' as const, label: <ChipCount label={t('common.all')} count={data.stats.count} /> },
                      ...serviceStatusKeys
                        .filter(status => count(status) > 0 || statuses.includes(status))
                        .map(status => ({ value: status, label: <ChipCount label={t(`services.status.${status}`)} count={count(status)} dot={statusDot[status]} /> })),
                    ]}
                  />
                  {options.length > 0 && <span aria-hidden className="mx-1 hidden h-4 w-px bg-line-strong xl:block" />}
                  {options.length > 0 && (
                    <FilterSelect
                      label={t('services.namespaceFilter')}
                      value={namespace}
                      className="min-w-0 max-w-full sm:max-w-64 [&_button]:min-w-0 [&_button>span]:truncate"
                      onChange={value => update({ namespace: value })}
                      options={options}
                    />
                  )}
                  {snapshot && !services.isError && (
                    <span role="status" className="inline-flex items-center gap-1.5 text-xs tabular-nums text-muted">
                      <Pause size={12} aria-hidden />
                      {snapshot === 'create' ? t('services.freezing') : t('services.frozen', { time: formatTime(range.end * 1000, timeZone) })}
                    </span>
                  )}
                  <span className="ml-auto"><ServiceDrawerButton instrumentation /></span>
                </div>
            </>
          )}
        </>
      }
    >
      {expired ? (
        <Panel><EmptyState title={t('services.expired')} action={<Button onClick={manualRefresh}>{t('services.resume')}</Button>} /></Panel>
      ) : services.isError && !data ? (
        <Panel>
          <SourceErrorState error={services.error} onRetry={manualRefresh} />
        </Panel>
      ) : services.isPending || !data ? (
        <Panel>
          <div className="p-4"><Skeleton height={160} /></div>
        </Panel>
      ) : (
        <>
          {services.isError && <StaleStrip onRetry={manualRefresh} />}

          {ready && <div className={`grid gap-3 ${summaryColumns}`}>
            <ServiceStats data={data} />
            {showComponents && (
              <ServiceComponents items={data.components} counts={data.component_counts} search={settled} onlyAbnormal={onlyAbnormal} seconds={seconds} />
            )}
          </div>}

          {data.warnings.length > 0 && (
            <div role="status" className="rounded-lg border border-line px-3 py-2 text-xs leading-5 text-warn [overflow-wrap:anywhere]">
              {data.warnings.map(warning => (
                <p key={warning.code}>{t(`services.warnings.${warning.code}`, { ...warningValues(warning.params), defaultValue: warning.code })}</p>
              ))}
              <div className="mt-1 flex flex-wrap gap-x-4 text-accent-fg">
                {data.requests_query && <Link to={metricsHref(data.requests_query, undefined, { from: range.start, to: range.end })}>{t('services.check.metrics')}</Link>}
                <button type="button" onClick={manualRefresh}>{t('common.retry')}</button>
              </div>
            </div>
          )}

          {data.service_count === 0 ? (
            <div className="flex flex-wrap items-center justify-between gap-2 rounded-lg border border-line bg-panel px-4 py-2.5 text-[13px] text-muted">
              <span>{t(data.warnings.some(warning => warning.code === 'trace_probe_unavailable') ? 'services.unverified' : data.components.length ? 'services.noTraced' : 'services.empty')}</span>
              {!ready && <ServiceDrawerButton instrumentation />}
              {!data.warnings.length && <Button size="sm" variant="ghost" onClick={manualRefresh}>{t('common.refresh')}</Button>}
            </div>
          ) : data.total === 0 ? (
            <Panel>
              <EmptyState title={t('services.noMatch')} action={<Button size="sm" onClick={clearFilters}>{t('services.clearFilters')}</Button>} />
            </Panel>
          ) : (
          <Panel className="@container overflow-hidden" footer={data.total > data.page_size && (
            <Pagination page={data.page} pageSize={data.page_size} total={data.total} onPage={n => update({ page: String(n) })} />
          )}>
            <Table density="compact" busy={services.isPlaceholderData} aria-label={t('services.table.label')} className="w-full table-fixed tabular-nums [overflow-wrap:anywhere] [&_th]:whitespace-nowrap">
              <THead>
                <Tr>
                  {sortHeader('name', t('services.table.service'), 'text-left')}
                  {sortHeader('status', t('services.table.status'), 'w-[42%] text-center @[380px]:w-36 @[800px]:w-40')}
                  {sortHeader('rps', t('services.table.requests'), 'hidden w-28 text-right @[640px]:table-cell')}
                  {sortHeader('error_rate', t('services.table.errorRate'), 'hidden w-24 text-right @[640px]:table-cell')}
                  {sortHeader('p99_seconds', t('services.table.p99'), 'hidden w-28 text-right @[640px]:table-cell')}
                  <Th className="hidden w-36 text-left @[1000px]:table-cell">{t('services.table.trend')}</Th>
                  {sortHeader('instances', t('services.table.instances'), 'hidden w-24 text-right @[800px]:table-cell')}
                  <Th className="hidden w-[15%] text-left @[1000px]:table-cell">{t('services.table.dependencies')}</Th>
                </Tr>
              </THead>
              <TBody inert={services.isPlaceholderData && (data.page !== filters.page || settled !== filters.q)}>
                <ServiceRows rows={rows} range={range} metrics={traceMetrics} timeZone={timeZone}
                  config={config} origin={origin} placeholder={services.isPlaceholderData} />
              </TBody>
            </Table>
          </Panel>
          )}

        </>
      )}
    </PinnedPage>
  );
}
