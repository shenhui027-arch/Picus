import { Fragment, useMemo, useState } from 'react';
import { keepPreviousData, useQueries, useQuery } from '@tanstack/react-query';
import { ArrowDown, ArrowUp, ArrowUpDown, RefreshCw, Search, ShieldCheck } from 'lucide-react';
import { useTranslation } from 'react-i18next';
import i18n from '../../i18n';
import { errorText } from '../../lib/api';
import { Link, Navigate, Route, Routes, useSearchParams } from 'react-router';
import { formatNumber } from '../../lib/format';
import { AskAssistant, Badge, Button, EmptyState, InfoTip, Input, PageHeader, Panel, PinnedPage, Select, SelectContent, SelectItem, SelectTrigger, SelectValue, StatusPill, Table, TBody, Td, Th, THead, ToggleChips, Tooltip, Tr, type Tone } from '../../ui';
import { fetchApmCoverage, hasEbpfInstrumentation, type ApmCoverage } from './apmApi';
import { defaultRangeSeconds, formatDuration, formatPercent, formatTime, GrafanaLink, parseRangeSeconds, rangeToIso, Skeleton, SourceErrorState, TimeRangePicker, useAutoRefresh, useSiteTimezone, useTimeRange } from './common';
import { serviceCallsQuery, tracesHref } from './links';
import { fetchServices, type ServiceDependency, type ServiceStatus, type ServiceSummary } from './servicesApi';
import { componentsAnchor, ServiceComponents } from './ServiceComponents';
import { useServiceEntries } from '../devices/api';
import { ServiceDetail } from '../devices/ServiceDetail';
import { ServiceScopeButton } from './scope/ScopeDrawer';

/** /services (the overview) and /services/:id (one service, by its topology node). */
export function ServicesRoutes() {
  return (
    <Routes>
      <Route index element={<ServicesPage />} />
      <Route path=":id" element={<ServiceDetail />} />
      <Route path="*" element={<Navigate to="/services" replace />} />
    </Routes>
  );
}

/** The identity a service row and a topology service node share. */
const identityKey = (name: string, namespace: string, environment: string) => JSON.stringify([environment, namespace, name]);

const refreshIntervalSeconds = 30;

const statusTones: Record<ServiceStatus, Tone> = {
  ok: 'ok',
  degraded: 'warn',
  down: 'bad',
  idle: 'neutral',
  unknown: 'neutral',
};

/** What "abnormal only" keeps: the services that are down or degraded (the home page counts the same). */
const abnormal = (service: ServiceSummary) => service.status === 'down' || service.status === 'degraded';

// Literal class names so Tailwind can see them.
const emphasis: Partial<Record<ServiceStatus, string>> = { down: 'font-semibold text-bad', degraded: 'font-semibold text-warn', idle: 'text-muted' };
const trendColors: Partial<Record<ServiceStatus, string>> = { down: 'stroke-bad', degraded: 'stroke-warn', unknown: 'stroke-line-strong', idle: 'stroke-line-strong' };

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
  const { t } = useTranslation('telemetry');
  const timeZone = useSiteTimezone();
  const [hoverIdx, setHoverIdx] = useState<number | null>(null);
  const pts = service.trend;
  const empty = pts.length === 0;
  const peak = empty ? 0 : Math.max(...pts.map(p => p[1]), 0);
  const scalePeak = Math.max(peak, 0.05);
  const safeIdx = hoverIdx !== null && hoverIdx < pts.length ? hoverIdx : null;
  const hx = safeIdx === null ? 0 : pts.length === 1 ? 60 : (safeIdx / (pts.length - 1)) * 120;
  const hy = safeIdx === null ? 14 : 26 - (pts[safeIdx][1] / scalePeak) * 24;

  return (
    <div className="relative inline-block">
      <svg
        role="img"
        aria-label={empty ? t('services.sparkline.empty') : t('services.sparkline.label', { name: service.name })}
        width="120"
        height="28"
        viewBox="0 0 120 28"
        fill="none"
        onMouseMove={e => {
          if (empty) return;
          const rect = e.currentTarget.getBoundingClientRect();
          const x = Math.max(0, Math.min(120, ((e.clientX - rect.left) / Math.max(1, rect.width)) * 120));
          const idx = pts.length === 1 ? 0 : Math.round((x / 120) * (pts.length - 1));
          setHoverIdx(Math.min(pts.length - 1, Math.max(0, idx)));
        }}
        onMouseLeave={() => setHoverIdx(null)}
        className={empty ? '' : 'cursor-crosshair'}
      >
        <path d="M0 26h120" className="stroke-line" />
        <path d={empty ? 'M0 14h120' : trendPath(pts)} pathLength={empty ? undefined : 1} className={empty ? 'stroke-line-strong' : `spark-draw ${trendColors[service.status] ?? 'stroke-ok'}`} strokeWidth="1.8" strokeLinejoin="round" />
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

function CoverageBadges({ coverage }: { coverage?: ApmCoverage }) {
  const { t } = useTranslation('telemetry');
  if (!coverage) return null;
  const ebpf = hasEbpfInstrumentation(coverage.instrumentation);
  const hits = t(coverage.search_limit_reached ? 'apm.traceMatchesLimited' : 'apm.traceMatches', { traces: coverage.traces_found });
  const tip = [hits, t('apm.samplingUnknown'), t('apm.redObserved')].join(' · ');
  return (
    <span className="inline-flex items-center gap-1" onClick={e => e.stopPropagation()}>
      {ebpf && (
        <Tooltip content={coverage.instrumentation.join(', ')}>
          <Badge tone="info">
            <span className="inline-flex items-center gap-0.5"><ShieldCheck size={10} aria-hidden />{t('apm.ebpf')}</span>
          </Badge>
        </Tooltip>
      )}
      <InfoTip>{tip}</InfoTip>
    </span>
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
  if (all.length === 0) return <span className="text-dim">{t('services.dependencies.none')}</span>;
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

function Metric({ value, service, children }: { value: number | null; service: ServiceSummary; children: string }) {
  // A traced service can still lack a value (e.g. no latency histogram).
  if (value === null) return <Td className="text-right text-dim">—</Td>;
  return <Td className={`whitespace-nowrap text-right ${emphasis[service.status] ?? ''}`}>{children}</Td>;
}

function serviceStatusKey(service: ServiceSummary) {
  return service.reason_code === 'no_recent_samples' ? 'trafficUnknown' : service.status;
}

function serviceReasonKey(code: string, params: Record<string, unknown> | undefined) {
  if (code === 'no_recent_samples' && typeof params?.minutes === 'number') return 'no_recent_samples_ago';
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

type ServiceSortKey = 'status' | 'name' | 'rps' | 'error_rate' | 'p99_seconds' | 'instances';
const statusSeverity: Record<ServiceStatus, number> = { down: 4, degraded: 3, unknown: 2, ok: 1, idle: 0 };

function ServicesPage() {
  const { t } = useTranslation('telemetry');
  const timeZone = useSiteTimezone();
  // "Abnormal only" and time range live in the URL (?status=abnormal&range=…) so links and reloads preserve them.
  const [params, setParams] = useSearchParams();
  const { range, seconds, setSeconds, refresh } = useTimeRange(parseRangeSeconds(params.get('range')));
  const [refreshSeq, setRefreshSeq] = useState(0);
  const [search, setSearch] = useState('');
  const [namespace, setNamespace] = useState('');
  const [sortKey, setSortKey] = useState<ServiceSortKey>('status');
  const [sortDesc, setSortDesc] = useState(true);
  const [openComponentsSignal, setOpenComponentsSignal] = useState(0);
  const onlyAbnormal = params.get('status') === 'abnormal';
  const setOnlyAbnormal = (on: boolean) => {
    setParams(previous => {
      const next = new URLSearchParams(previous);
      if (on) next.set('status', 'abnormal');
      else next.delete('status');
      return next;
    }, { replace: true });
  };
  const changeRange = (value: number) => {
    setSeconds(value);
    setParams(previous => {
      const next = new URLSearchParams(previous);
      if (value === defaultRangeSeconds) next.delete('range');
      else next.set('range', String(value));
      return next;
    }, { replace: true });
  };
  const manualRefresh = () => {
    refresh();
    setRefreshSeq(n => n + 1);
  };
  const clearFilters = () => {
    setSearch('');
    setNamespace('');
    setOnlyAbnormal(false);
  };

  useAutoRefresh(refresh, refreshIntervalSeconds);

  // Keeping the previous rows while a refresh is in flight stops the table flashing every 30 seconds.
  const services = useQuery({ queryKey: ['telemetry', 'services', range.start, range.end, refreshSeq], queryFn: () => fetchServices(range), staleTime: 30_000, retry: false, placeholderData: keepPreviousData });
  const data = services.data;
  const traceMetrics = data?.trace_metrics;
  // A traced service has a page of its own once discovery has made its node.
  const entries = useServiceEntries();
  const pages = useMemo(() => new Map((entries.data?.items ?? []).map(entry => [identityKey(entry.name, entry.namespace, entry.environment), entry.id])), [entries.data]);

  const namespaces = useMemo(() => {
    const found = [...new Set((data?.items ?? []).map(item => item.namespace).filter(Boolean))];
    if (namespace && !found.includes(namespace)) found.unshift(namespace);
    return found;
  }, [data, namespace]);
  const visible = useMemo(() => {
    const needle = search.trim().toLowerCase();
    const filtered = (data?.items ?? []).filter(item => (!onlyAbnormal || abnormal(item)) && (!namespace || item.namespace === namespace) && (!needle || item.name.toLowerCase().includes(needle) || item.namespace.toLowerCase().includes(needle) || item.environment.toLowerCase().includes(needle)));
    return [...filtered].sort((a, b) => {
      let diff = 0;
      if (sortKey === 'name') diff = a.name.localeCompare(b.name);
      else if (sortKey === 'status') diff = statusSeverity[a.status] - statusSeverity[b.status];
      else diff = (a[sortKey] ?? -1) - (b[sortKey] ?? -1);
      if (diff !== 0) return sortDesc ? -diff : diff;
      return (b.rps ?? -1) - (a.rps ?? -1) || a.name.localeCompare(b.name);
    });
  }, [data, search, namespace, onlyAbnormal, sortKey, sortDesc]);

  const toggleSort = (col: ServiceSortKey) => {
    if (sortKey === col) setSortDesc(d => !d);
    else {
      setSortKey(col);
      setSortDesc(col !== 'name');
    }
  };

  // Lazy-load instrumentation and search coverage without blocking table render.
  const coverageTargets = useMemo(() => visible.slice(0, 12), [visible]);
  const coverageQueries = useQueries({
    queries: coverageTargets.map(svc => ({
      queryKey: ['telemetry', 'apm', 'coverage', svc.name, svc.namespace, svc.environment, range.start, range.end],
      queryFn: () => fetchApmCoverage({ service: svc.name, namespace: svc.namespace || undefined, environment: svc.environment || undefined }, range),
      staleTime: 60_000,
      retry: false,
    })),
  });
  const coverageMap = useMemo(() => {
    const map = new Map<string, ApmCoverage>();
    coverageTargets.forEach((svc, idx) => {
      const res = coverageQueries[idx]?.data;
      if (res) map.set(identityKey(svc.name, svc.namespace, svc.environment), res);
    });
    return map;
  }, [coverageTargets, coverageQueries]);

  const count = (status: ReturnType<typeof serviceStatusKey>) => (data?.items ?? []).filter(item => serviceStatusKey(item) === status).length;
  const unknown = count('unknown');
  const down = count('down');
  const failedComponents = data ? data.component_counts.down + data.component_counts.partial : 0;
  const abnormalCount = data
    ? data.items.filter(item => (!namespace || item.namespace === namespace) && abnormal(item)).length + (namespace ? 0 : failedComponents)
    : 0;
  const rate = (rps: number) => t('services.rate', { value: rps < 0.1 ? formatNumber(rps, { minimumFractionDigits: 2, maximumFractionDigits: 2 }) : formatNumber(rps, { maximumFractionDigits: 1 }) });

  const ready = !services.isError && !!data && (data.items.length > 0 || data.components.length > 0);

  return (
    <PinnedPage
      header={
        <>
        <PageHeader
          title={t('services.title')}
          actions={
            <>
              <TimeRangePicker seconds={seconds} onChange={changeRange} />
              <ServiceScopeButton services={(data?.items ?? []).map(item => item.name)} />
              {data?.requests_query && <GrafanaLink source="prometheus" query={data.requests_query} range={range} />}
              <Button onClick={manualRefresh}>
                <RefreshCw size={14} aria-hidden className={services.isFetching ? 'animate-spin' : ''} />
                {t('common.refresh')}
              </Button>
            </>
          }
        />
          {ready && data && (
            <>
                <div className="flex flex-wrap items-center gap-x-4 gap-y-1.5 rounded-lg border border-line bg-panel px-3.5 py-2 text-xs text-muted">
                  <span>
                    {t('services.stats.services')}{' '}
                    <strong className="font-semibold tabular-nums text-fg">{formatNumber(data.total)}</strong>
                    {unknown > 0 && <span className="ml-1 text-dim">({t('services.stats.unknown', { count: unknown })})</span>}
                  </span>
                  <span aria-hidden className="text-line-strong">·</span>
                  <span className="inline-flex items-center gap-1.5">
                    <span aria-hidden className="size-1.5 rounded-full bg-ok" />
                    {t('services.status.ok')}{' '}
                    <strong className="font-semibold tabular-nums text-ok">{formatNumber(count('ok'))}</strong>
                  </span>
                  <span aria-hidden className="text-line-strong">·</span>
                  <span className="inline-flex items-center gap-1.5">
                    <span aria-hidden className="size-1.5 rounded-full bg-warn" />
                    {t('services.status.degraded')}{' '}
                    <strong className={`font-semibold tabular-nums ${count('degraded') > 0 ? 'text-warn' : 'text-fg'}`}>
                      {formatNumber(count('degraded'))}
                    </strong>
                  </span>
                  <span aria-hidden className="text-line-strong">·</span>
                  <span className="inline-flex items-center gap-1.5">
                    <span aria-hidden className={`size-1.5 rounded-full ${down > 0 ? 'bg-bad' : 'bg-dim'}`} />
                    {t('services.status.down')}{' '}
                    <strong className={`font-semibold tabular-nums ${down > 0 ? 'text-bad' : 'text-fg'}`}>
                      {formatNumber(down)}
                    </strong>
                  </span>
                  {(['idle', 'trafficUnknown'] as const).map(status => {
                    const total = count(status);
                    return total > 0 && (
                      <Fragment key={status}>
                        <span aria-hidden className="text-line-strong">·</span>
                        <span className="inline-flex items-center gap-1.5">
                          <span aria-hidden className="size-1.5 rounded-full bg-dim" />
                          {t(`services.status.${status}`)}{' '}
                          <strong className="font-semibold tabular-nums text-muted">
                            {formatNumber(total)}
                          </strong>
                        </span>
                      </Fragment>
                    );
                  })}
                </div>

                <div className="flex flex-wrap items-center gap-2">
                  <div className="relative min-w-0 flex-[0_1_280px]">
                    <Search size={14} aria-hidden className="pointer-events-none absolute left-2.5 top-1/2 -translate-y-1/2 text-muted" />
                    <Input type="text" aria-label={t('services.search.label')} placeholder={t('services.search.placeholder')} value={search} onChange={event => setSearch(event.target.value)} className="pl-8" />
                  </div>
                  <ToggleChips
                    aria-label={t('services.abnormalFilter')}
                    value={onlyAbnormal ? ['abnormal'] : []}
                    onChange={next => setOnlyAbnormal(next.includes('abnormal'))}
                    options={[{ value: 'abnormal', label: t('services.onlyAbnormal', { count: abnormalCount }) }]}
                  />
                  {namespaces.length > 0 && (
                    <ToggleChips
                      single
                      aria-label={t('services.namespaceFilter')}
                      value={[namespace]}
                      onChange={([next]) => setNamespace(next)}
                      options={['', ...namespaces].map(name => ({ value: name, label: name || t('common.all') }))}
                    />
                  )}
                  {data.items.length < 6 && (
                    <Select value={sortKey} onValueChange={v => { setSortKey(v as ServiceSortKey); setSortDesc(v !== 'name'); }}>
                      <SelectTrigger aria-label={t('services.sort.label')} className="h-8 !w-auto min-w-[130px] border-line bg-panel text-xs">
                        <span className="text-dim">{t('services.sort.label')}: </span>
                        <SelectValue />
                      </SelectTrigger>
                      <SelectContent>
                        <SelectItem value="status">{t('services.sort.status')}</SelectItem>
                        <SelectItem value="rps">{t('services.sort.rps')}</SelectItem>
                        <SelectItem value="error_rate">{t('services.sort.errorRate')}</SelectItem>
                        <SelectItem value="p99_seconds">{t('services.sort.p99')}</SelectItem>
                        <SelectItem value="instances">{t('services.sort.instances')}</SelectItem>
                        <SelectItem value="name">{t('services.sort.name')}</SelectItem>
                      </SelectContent>
                    </Select>
                  )}
                  <span className="ml-auto"><InfoTip>{t('services.hint', { minutes: data.window_seconds / 60 })}</InfoTip></span>
                </div>
            </>
          )}
        </>
      }
    >
      {services.isError ? (
        <Panel>
          <SourceErrorState error={services.error} onRetry={manualRefresh} />
        </Panel>
      ) : services.isPending || !data ? (
        <Panel>
          <div className="p-4"><Skeleton height={160} /></div>
        </Panel>
      ) : data.items.length === 0 && data.components.length === 0 ? (
        <Panel>
          <EmptyState title={t('services.empty')} action={<Button size="sm" onClick={manualRefresh}>{t('common.refresh')}</Button>} />
        </Panel>
      ) : (
        <>

          {failedComponents > 0 && !namespace && (
            <button
              type="button"
              onClick={() => {
                setOpenComponentsSignal(n => n + 1);
                const reduce = window.matchMedia('(prefers-reduced-motion: reduce)').matches;
                document.getElementById(componentsAnchor)?.scrollIntoView({ behavior: reduce ? 'auto' : 'smooth', block: 'start' });
              }}
              className="motion-fast group flex items-center gap-2 rounded-lg border border-bad-line bg-bad-soft px-3 py-2 text-left text-[13px] text-bad-text transition-[filter] hover:brightness-125"
            >
              <span aria-hidden className="size-1.5 shrink-0 rounded-full bg-bad" />
              <span className="min-w-0 flex-1">{t('services.components.alert', { count: failedComponents })}</span>
              <ArrowDown size={14} aria-hidden className="motion-fast shrink-0 transition-transform group-hover:translate-y-0.5" />
            </button>
          )}

          {data.warnings.length > 0 && (
            <div role="status" className="rounded-lg border border-line px-3 py-2 text-xs leading-5 text-warn">
              {data.warnings.map(warning => (
                <p key={warning.code}>{t(`services.warnings.${warning.code}`, { ...warningValues(warning.params), defaultValue: warning.code })}</p>
              ))}
            </div>
          )}

          {data.items.length === 0 ? (
            <div className="flex flex-wrap items-center justify-between gap-2 rounded-lg border border-line bg-panel px-4 py-2.5 text-[13px] text-muted">
              <span>{t('services.noTraced')}</span>
              <Button size="sm" variant="ghost" onClick={manualRefresh}>{t('common.refresh')}</Button>
            </div>
          ) : visible.length === 0 ? (
            <Panel>
              <EmptyState title={t('services.noMatch')} action={<Button size="sm" onClick={clearFilters}>{t('services.clearFilters')}</Button>} />
            </Panel>
          ) : data.items.length < 6 ? (
            <div className="grid grid-cols-1 gap-3 md:grid-cols-2 xl:grid-cols-3">
              {visible.map(service => {
                const detailId = pages.get(identityKey(service.name, service.namespace, service.environment));
                const href = detailId !== undefined ? `/services/${detailId}` : tracesHref(service.name, seconds);
                const meta = [service.namespace, service.environment].filter(Boolean).join(' · ');
                return (
                  <article
                    key={JSON.stringify([service.environment, service.namespace, service.name])}
                    className="group motion-fast flex min-h-[216px] min-w-0 flex-col justify-between gap-3 rounded-xl border border-line bg-panel p-4 transition-colors hover:border-line-strong hover:bg-panel-2/40"
                  >
                    <div className="flex items-start justify-between gap-2">
                      <div className="min-w-0 flex-1">
                        <div className="flex flex-wrap items-center gap-1.5">
                          <Link to={href} className="truncate font-mono text-sm font-semibold text-fg motion-fast transition-colors hover:text-accent-fg">
                            {service.name}
                          </Link>
                          {service.environment === 'demo' && <StatusPill tone="info">{t('common.demo')}</StatusPill>}
                          <CoverageBadges coverage={coverageMap.get(identityKey(service.name, service.namespace, service.environment))} />
                        </div>
                        {meta && <p className="mt-0.5 truncate text-xs text-dim">{meta}</p>}
                      </div>
                      <StatusPill tone={statusTones[service.status]}>{t(`services.status.${serviceStatusKey(service)}`)}</StatusPill>
                    </div>

                    {service.reason_code && (
                      <p className="line-clamp-2 [overflow-wrap:anywhere] text-xs text-muted">
                        {t(`services.reasons.${serviceReasonKey(service.reason_code, service.reason_params)}`, { ...reasonValues(service.reason_params, timeZone), defaultValue: service.reason_code })}
                      </p>
                    )}

                    <div className="grid grid-cols-3 gap-2 rounded-lg bg-bg/50 px-3 py-2 tabular-nums">
                      <div>
                        <span className="block text-[11px] text-dim">{t('services.table.requests')}</span>
                        <span className={`text-[13px] font-medium ${service.rps === null ? 'text-dim' : emphasis[service.status] ?? 'text-fg'}`}>
                          {service.rps === null ? '—' : rate(service.rps)}
                        </span>
                      </div>
                      <div>
                        <span className="block text-[11px] text-dim">{t('services.table.errorRate')}</span>
                        <span className={`text-[13px] font-medium ${service.error_rate === null ? 'text-dim' : emphasis[service.status] ?? 'text-fg'}`}>
                          {service.error_rate === null ? '—' : formatPercent(service.error_rate)}
                        </span>
                      </div>
                      <div>
                        <span className="block text-[11px] text-dim">{t('services.table.p99')}</span>
                        <span className={`text-[13px] font-medium ${service.p99_seconds === null ? 'text-dim' : emphasis[service.status] ?? 'text-fg'}`}>
                          {service.p99_seconds === null ? '—' : formatDuration(service.p99_seconds * 1000)}
                        </span>
                      </div>
                    </div>

                    <div className="flex items-center justify-between gap-2">
                      <Sparkline service={service} />
                      <span className="flex items-center gap-1.5 text-xs text-muted tabular-nums">
                        {service.instances !== null && (
                          <span>{t('services.cardInstances', { count: service.instances })}</span>
                        )}
                        {traceMetrics && <GrafanaLink compact source="prometheus" range={range}
                          query={serviceCallsQuery(traceMetrics, service.name, service.namespace, service.environment, false)} />}
                        <AskAssistant subject={{ kind: 'service', id: service.name, name: service.name, range: rangeToIso(range) }} />
                      </span>
                    </div>

                    <div className="mt-auto border-t border-panel-2 pt-2 text-xs text-muted">
                      <Dependencies service={service} />
                    </div>
                  </article>
                );
              })}
            </div>
          ) : (
          <Panel className="overflow-x-auto">
            <Table aria-label={t('services.table.label')} className="min-w-[860px] tabular-nums [&_th]:whitespace-nowrap">
              <THead>
                <Tr>
                  <Th className="text-left">
                    <button type="button" onClick={() => toggleSort('name')} className="inline-flex items-center gap-1 hover:text-fg">
                      {t('services.table.service')}
                      {sortKey === 'name' ? (sortDesc ? <ArrowDown size={12} /> : <ArrowUp size={12} />) : <ArrowUpDown size={11} className="opacity-45" />}
                    </button>
                  </Th>
                  <Th className="text-left">
                    <button type="button" onClick={() => toggleSort('status')} className="inline-flex items-center gap-1 hover:text-fg">
                      {t('services.table.status')}
                      {sortKey === 'status' ? (sortDesc ? <ArrowDown size={12} /> : <ArrowUp size={12} />) : <ArrowUpDown size={11} className="opacity-45" />}
                    </button>
                  </Th>
                  <Th className="text-right">
                    <button type="button" onClick={() => toggleSort('rps')} className="inline-flex items-center justify-end gap-1 hover:text-fg">
                      {t('services.table.requests')}
                      {sortKey === 'rps' ? (sortDesc ? <ArrowDown size={12} /> : <ArrowUp size={12} />) : <ArrowUpDown size={11} className="opacity-45" />}
                    </button>
                  </Th>
                  <Th className="text-right">
                    <button type="button" onClick={() => toggleSort('error_rate')} className="inline-flex items-center justify-end gap-1 hover:text-fg">
                      {t('services.table.errorRate')}
                      {sortKey === 'error_rate' ? (sortDesc ? <ArrowDown size={12} /> : <ArrowUp size={12} />) : <ArrowUpDown size={11} className="opacity-45" />}
                    </button>
                  </Th>
                  <Th className="text-right">
                    <button type="button" onClick={() => toggleSort('p99_seconds')} className="inline-flex items-center justify-end gap-1 hover:text-fg">
                      {t('services.table.p99')}
                      {sortKey === 'p99_seconds' ? (sortDesc ? <ArrowDown size={12} /> : <ArrowUp size={12} />) : <ArrowUpDown size={11} className="opacity-45" />}
                    </button>
                  </Th>
                  <Th className="text-left">{t('services.table.trend')}</Th>
                  <Th className="text-left">
                    <button type="button" onClick={() => toggleSort('instances')} className="inline-flex items-center gap-1 hover:text-fg">
                      {t('services.table.instances')}
                      {sortKey === 'instances' ? (sortDesc ? <ArrowDown size={12} /> : <ArrowUp size={12} />) : <ArrowUpDown size={11} className="opacity-45" />}
                    </button>
                  </Th>
                  <Th className="text-left">{t('services.table.dependencies')}</Th>
                </Tr>
              </THead>
              <TBody>
                {visible.map(service => (
                  <Tr key={JSON.stringify([service.environment, service.namespace, service.name])} className="group align-top">
                    <Td>
                      {/* One row: a long name breaks inside its own box, so the hover-only button never takes an empty line of its own. */}
                      <div className="flex items-center gap-1.5">
                        {pages.has(identityKey(service.name, service.namespace, service.environment)) ? (
                          <Link to={`/services/${pages.get(identityKey(service.name, service.namespace, service.environment))}`} className="min-w-0 font-mono text-[13px] font-medium text-fg [overflow-wrap:anywhere] motion-fast transition-colors hover:text-accent-fg">{service.name}</Link>
                        ) : (
                          <Link to={tracesHref(service.name, seconds)} className="min-w-0 font-mono text-[13px] font-medium text-fg [overflow-wrap:anywhere] motion-fast transition-colors hover:text-accent-fg">{service.name}</Link>
                        )}
                        {service.environment === 'demo' && <StatusPill tone="info">{t('common.demo')}</StatusPill>}
                        <CoverageBadges coverage={coverageMap.get(identityKey(service.name, service.namespace, service.environment))} />
                        {traceMetrics && <GrafanaLink compact source="prometheus" range={range}
                          query={serviceCallsQuery(traceMetrics, service.name, service.namespace, service.environment, false)} />}
                        {/* Beside the name, not at the row's end: the table scrolls sideways on narrow screens. */}
                        <span className="-my-1 shrink-0 [@media(hover:hover)]:opacity-0 motion-fast transition-opacity [@media(hover:hover)]:focus-within:opacity-100 [@media(hover:hover)]:group-hover:opacity-100">
                          <AskAssistant subject={{ kind: 'service', id: service.name, name: service.name, range: rangeToIso(range) }} />
                        </span>
                      </div>
                      <span className="text-xs text-muted">{[service.namespace, service.environment].filter(Boolean).join(' · ')}</span>
                    </Td>
                    <Td>
                      <StatusPill tone={statusTones[service.status]}>{t(`services.status.${serviceStatusKey(service)}`)}</StatusPill>
                      {service.reason_code && <p className="mt-0.5 text-xs text-muted">{t(`services.reasons.${serviceReasonKey(service.reason_code, service.reason_params)}`, { ...reasonValues(service.reason_params, timeZone), defaultValue: service.reason_code })}</p>}
                    </Td>
                    <Metric value={service.rps} service={service}>{service.rps === null ? '' : rate(service.rps)}</Metric>
                    <Metric value={service.error_rate} service={service}>{service.error_rate === null ? '' : formatPercent(service.error_rate)}</Metric>
                    <Metric value={service.p99_seconds} service={service}>{service.p99_seconds === null ? '' : formatDuration(service.p99_seconds * 1000)}</Metric>
                    <Td><Sparkline service={service} /></Td>
                    <Td>
                      {service.instances === null ? (
                        <Tooltip content={t('services.instancesHint')}><span className="text-dim">—</span></Tooltip>
                      ) : (
                        formatNumber(service.instances)
                      )}
                    </Td>
                    <Td className="text-muted"><Dependencies service={service} /></Td>
                  </Tr>
                ))}
              </TBody>
            </Table>
          </Panel>
          )}

          {data.components.length > 0 && !namespace && (
            <ServiceComponents items={data.components} counts={data.component_counts} search={search} onlyAbnormal={onlyAbnormal} seconds={seconds} openSignal={openComponentsSignal} />
          )}
        </>
      )}
    </PinnedPage>
  );
}
