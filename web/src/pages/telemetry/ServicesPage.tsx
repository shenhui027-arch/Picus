import { useMemo, useState, type ReactNode } from 'react';
import { keepPreviousData, useQueries, useQuery } from '@tanstack/react-query';
import { ArrowDown, ArrowUp, ArrowUpDown, RefreshCw, ShieldCheck } from 'lucide-react';
import { useTranslation } from 'react-i18next';
import i18n from '../../i18n';
import { errorText } from '../../lib/api';
import { Link, Navigate, Route, Routes, useLocation, useSearchParams } from 'react-router';
import { formatNumber } from '../../lib/format';
import { useTimezone } from '../../lib/session';
import { AskAssistant, Badge, Button, EmptyState, FilterSelect, InfoTip, PageHeader, Pagination, Panel, PinnedPage, SearchBox, StaleStrip, StatusPill, Table, TBody, Td, Th, THead, ToggleChips, Tooltip, Tr, type Tone } from '../../ui';
import { fetchApmCoverage, hasEbpfInstrumentation, type ApmCoverage } from './apmApi';
import { defaultRangeSeconds, formatDuration, formatPercent, formatTime, GrafanaLink, parseRangeSeconds, rangeToIso, Skeleton, SourceErrorState, TimeRangePicker, useAutoRefresh, useTimeRange } from './common';
import { serviceCallsQuery, tracesHref } from './links';
import { fetchServices, type ServiceDependency, type ServiceStatus, type ServiceSummary } from './servicesApi';
import { ServiceComponents } from './ServiceComponents';
import { InstrumentationButton } from './InstrumentationDrawer';
import { useServiceEntries } from '../devices/api';
import { lazyRetry } from '../../app/ErrorBoundary';
import { useAssetFocus, useAssetOrigin, type AssetOrigin } from '../devices/assetOrigin';
import { ServiceScopeButton } from './scope/ScopeDrawer';

const ServiceDetail = lazyRetry(async () => ({ default: (await import('../devices/ServiceDetail')).ServiceDetail }));
const pageSize = 25;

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


// Literal class names so Tailwind can see them.
const emphasis: Partial<Record<ServiceStatus, string>> = { down: 'font-semibold text-bad', degraded: 'font-semibold text-warn', idle: 'text-muted' };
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

function Sparkline({ service }: { service: ServiceSummary }) {
  const { t } = useTranslation('telemetry');
  const timeZone = useTimezone();
  const [hoverIdx, setHoverIdx] = useState<number | null>(null);
  const pts = service.trend;
  const empty = pts.length === 0;
  const { peak, scalePeak, path } = useMemo(() => {
    const peak = pts.reduce((max, point) => Math.max(max, point[1]), 0);
    const scalePeak = Math.max(peak, 0.05);
    return { peak, scalePeak, path: pts.length ? trendPath(pts, scalePeak) : 'M0 14h120' };
  }, [pts]);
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
        <path d={path} pathLength={empty ? undefined : 1} className={empty ? 'stroke-line-strong' : `spark-draw ${trendColors[service.status] ?? 'stroke-ok'}`} strokeWidth="1.8" strokeLinejoin="round" />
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
  if (value === null) return <Td className="hidden text-right text-dim @[640px]:table-cell">—</Td>;
  return <Td className={`hidden text-right @[640px]:table-cell ${emphasis[service.status] ?? ''}`}>{children}</Td>;
}

function serviceStatusKey(service: ServiceSummary): StatusKey {
  return service.reason_code === 'no_recent_samples' ? 'trafficUnknown' : service.status;
}

type StatusKey = ServiceStatus | 'trafficUnknown';
/** The status chips, worst first. */
const statusKeys: StatusKey[] = ['down', 'degraded', 'ok', 'idle', 'trafficUnknown', 'unknown'];
const statusDot: Record<StatusKey, string> = { down: 'bg-bad', degraded: 'bg-warn', ok: 'bg-ok', idle: 'bg-dim', trafficUnknown: 'bg-dim', unknown: 'bg-dim' };

/** `?status=`: a comma list of statuses; "abnormal" (the home page's link) is down and degraded. */
function parseStatuses(param: string | null): StatusKey[] {
  if (!param) return [];
  if (param === 'abnormal') return ['down', 'degraded'];
  const asked = new Set(param.split(','));
  return statusKeys.filter(status => asked.has(status));
}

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

const sortKeys = ['status', 'name', 'rps', 'error_rate', 'p99_seconds', 'instances'] as const;
type ServiceSortKey = typeof sortKeys[number];
const statusSeverity: Record<ServiceStatus, number> = { down: 4, degraded: 3, unknown: 2, ok: 1, idle: 0 };

function StatCell({ label, value, sub, tone }: { label: string; value: ReactNode; sub?: ReactNode; tone?: 'bad' | 'warn' }) {
  return (
    <div className="flex min-w-0 flex-col gap-1 px-3 py-2.5">
      <span className="truncate text-xs text-muted">{label}</span>
      <span className={`text-base font-semibold leading-6 tabular-nums [overflow-wrap:anywhere] sm:text-xl sm:leading-7 ${tone === 'bad' ? 'text-bad-text' : tone === 'warn' ? 'text-warn' : 'text-fg'}`}>{value}</span>
      <span className="hidden truncate text-xs leading-4 text-muted sm:block">{sub ?? ' '}</span>
    </div>
  );
}

/** The traced services at a glance: how many and how they are, total traffic, overall error rate, the slowest. */
function ServiceStats({ items, rate }: { items: ServiceSummary[]; rate: (rps: number) => string }) {
  const { t } = useTranslation('telemetry');
  const busy = items.filter(item => item.rps !== null && item.rps > 0);
  const totalRps = busy.reduce((sum, item) => sum + (item.rps ?? 0), 0);
  const failing = busy.reduce((sum, item) => sum + (item.rps ?? 0) * (item.error_rate ?? 0), 0);
  const errorRate = totalRps > 0 && busy.every(item => item.error_rate !== null) ? failing / totalRps : null;
  const top = (key: 'rps' | 'error_rate' | 'p99_seconds') => items.reduce<ServiceSummary | null>((best, item) => (item[key] ?? 0) > (best?.[key] ?? 0) ? item : best, null);
  const busiest = top('rps');
  const worst = top('error_rate');
  const slowest = top('p99_seconds');
  const down = items.filter(item => item.status === 'down').length;
  const degraded = items.filter(item => item.status === 'degraded').length;
  return (
    <section aria-label={t('services.stats.label')} className="grid grid-cols-2 divide-line overflow-hidden rounded-[10px] border border-line bg-panel sm:grid-cols-4 sm:divide-x">
      <StatCell
        label={t('services.stats.services')}
        value={formatNumber(items.length)}
        tone={down > 0 ? 'bad' : degraded > 0 ? 'warn' : undefined}
        sub={down + degraded > 0 ? `${t('services.status.down')} ${down} · ${t('services.status.degraded')} ${degraded}` : undefined}
      />
      <StatCell label={t('services.stats.requests')} value={busy.length > 0 ? rate(totalRps) : '—'} sub={busiest?.rps ? t('services.stats.most', { name: busiest.name }) : undefined} />
      <StatCell
        label={t('services.stats.errorRate')}
        value={errorRate === null ? '—' : formatPercent(errorRate)}
        tone={errorRate !== null && errorRate >= 0.05 ? 'bad' : errorRate !== null && errorRate >= 0.01 ? 'warn' : undefined}
        sub={worst?.error_rate ? t('services.stats.highest', { name: worst.name, value: formatPercent(worst.error_rate) }) : undefined}
      />
      <StatCell label={t('services.stats.p99')} value={slowest?.p99_seconds ? formatDuration(slowest.p99_seconds * 1000) : '—'} sub={slowest?.p99_seconds ? slowest.name : undefined} />
    </section>
  );
}

function ServicesPage({ origin }: { origin: AssetOrigin }) {
  const { pathname, search: query } = useLocation();
  const { t } = useTranslation('telemetry');
  const timeZone = useTimezone();
  const [params, setParams] = useSearchParams();
  const { range, seconds, setSeconds, refresh } = useTimeRange(parseRangeSeconds(params.get('range')));
  const [refreshSeq, setRefreshSeq] = useState(0);
  const search = params.get('q') ?? '';
  const namespace = params.get('namespace') ?? '';
  const sortKey = sortKeys.find(key => key === params.get('sort')) ?? 'status';
  const sortDesc = params.get('order') !== 'asc';
  const requestedPage = Number(params.get('page'));
  const update = (changes: Record<string, string>) => {
    const next = new URLSearchParams(params);
    next.delete('page');
    for (const [key, value] of Object.entries(changes)) {
      if (value) next.set(key, value);
      else next.delete(key);
    }
    setParams(next, { replace: true });
  };
  const statuses = useMemo(() => parseStatuses(params.get('status')), [params]);
  // The components below the table follow the filter only when it asks for trouble.
  const onlyAbnormal = statuses.length > 0 && statuses.every(status => status === 'down' || status === 'degraded');
  const setStatuses = (value: StatusKey[]) => {
    update({ status: value.length === 2 && value.includes('down') && value.includes('degraded') ? 'abnormal' : value.join(',') });
  };
  const changeRange = (value: number) => {
    setSeconds(value);
    update({ range: value === defaultRangeSeconds ? '' : String(value) });
  };
  const manualRefresh = () => {
    refresh();
    setRefreshSeq(n => n + 1);
  };
  const clearFilters = () => update({ q: '', namespace: '', status: '' });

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
  const inNamespace = useMemo(() => {
    const needle = search.trim().toLowerCase();
    return (data?.items ?? []).filter(item => (!namespace || item.namespace === namespace) &&
      (!needle || [item.name, item.namespace, item.environment].some(value => value.toLowerCase().includes(needle))));
  }, [data, search, namespace]);
  const visible = useMemo(() => {
    const filtered = inNamespace.filter(item => statuses.length === 0 || statuses.includes(serviceStatusKey(item)));
    return filtered.sort((a, b) => {
      let diff = 0;
      if (sortKey === 'name') diff = a.name.localeCompare(b.name);
      else if (sortKey === 'status') diff = statusSeverity[a.status] - statusSeverity[b.status];
      else diff = (a[sortKey] ?? -1) - (b[sortKey] ?? -1);
      if (diff !== 0) return sortDesc ? -diff : diff;
      return (b.rps ?? -1) - (a.rps ?? -1) || a.name.localeCompare(b.name);
    });
  }, [inNamespace, statuses, sortKey, sortDesc]);

  const page = Number.isSafeInteger(requestedPage) && requestedPage > 0
    ? Math.min(requestedPage, Math.max(1, Math.ceil(visible.length / pageSize))) : 1;
  const rows = useMemo(() => visible.slice((page - 1) * pageSize, page * pageSize), [visible, page]);
  useAssetFocus(origin, !!data && !!entries.data);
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

  // Lazy-load instrumentation and search coverage without blocking table render.
  const coverageTargets = useMemo(() => rows.slice(0, 12), [rows]);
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

  // The chips count within the chosen namespace, so each number is what clicking it shows.
  const count = (status: StatusKey) => inNamespace.filter(item => serviceStatusKey(item) === status).length;
  const rate = (rps: number) => t('services.rate', { value: rps < 0.1 ? formatNumber(rps, { minimumFractionDigits: 2, maximumFractionDigits: 2 }) : formatNumber(rps, { maximumFractionDigits: 1 }) });

  const ready = !!data && (data.items.length > 0 || data.components.length > 0);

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
                    onChange={next => setStatuses(next.includes('all') && statuses.length > 0 ? [] : next.filter((value): value is StatusKey => value !== 'all'))}
                    options={[
                      { value: 'all' as const, label: <ChipCount label={t('common.all')} count={inNamespace.length} /> },
                      ...statusKeys
                        .filter(status => count(status) > 0 || statuses.includes(status))
                        .map(status => ({ value: status, label: <ChipCount label={t(`services.status.${status}`)} count={count(status)} dot={statusDot[status]} /> })),
                    ]}
                  />
                  {namespaces.length > 0 && <span aria-hidden className="mx-1 hidden h-4 w-px bg-line-strong xl:block" />}
                  {namespaces.length > 0 && (
                    <FilterSelect
                      label={t('services.namespaceFilter')}
                      value={namespace}
                      className="min-w-0 max-w-full sm:max-w-64 [&_button]:min-w-0 [&_button>span]:truncate"
                      onChange={value => update({ namespace: value })}
                      options={['', ...namespaces].map(name => ({ value: name, label: name || t('common.all') }))}
                    />
                  )}
                  <span className="ml-auto"><InstrumentationButton /></span>
                </div>
            </>
          )}
        </>
      }
    >
      {services.isError && !data ? (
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
          {services.isError && <StaleStrip onRetry={manualRefresh} />}

          <div className={`grid gap-3 ${data.components.length > 0 && !namespace ? 'xl:grid-cols-[minmax(0,4fr)_minmax(0,5fr)]' : ''}`}>
            <ServiceStats items={inNamespace} rate={rate} />
            {data.components.length > 0 && !namespace && (
              <ServiceComponents items={data.components} counts={data.component_counts} search={search} onlyAbnormal={onlyAbnormal} seconds={seconds} />
            )}
          </div>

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
          ) : (
          <Panel className="@container overflow-hidden" footer={visible.length > pageSize && (
            <Pagination page={page} pageSize={pageSize} total={visible.length} onPage={n => update({ page: String(n) })} />
          )}>
            <Table aria-label={t('services.table.label')} className="w-full table-fixed tabular-nums [overflow-wrap:anywhere] [&_th]:whitespace-nowrap">
              <THead>
                <Tr>
                  {sortHeader('name', t('services.table.service'), 'text-left')}
                  {sortHeader('status', t('services.table.status'), 'w-[36%] text-center @[640px]:w-[18%] @[1000px]:w-[13%]')}
                  {sortHeader('rps', t('services.table.requests'), 'hidden w-28 text-right @[640px]:table-cell')}
                  {sortHeader('error_rate', t('services.table.errorRate'), 'hidden w-24 text-right @[640px]:table-cell')}
                  {sortHeader('p99_seconds', t('services.table.p99'), 'hidden w-28 text-right @[640px]:table-cell')}
                  <Th className="hidden w-36 text-left @[1000px]:table-cell">{t('services.table.trend')}</Th>
                  {sortHeader('instances', t('services.table.instances'), 'hidden w-20 text-right @[800px]:table-cell')}
                  <Th className="hidden w-[15%] text-left @[1000px]:table-cell">{t('services.table.dependencies')}</Th>
                </Tr>
              </THead>
              <TBody>
                {rows.map(service => {
                  const key = identityKey(service.name, service.namespace, service.environment);
                  const id = pages.get(key);
                  const rps = service.rps === null ? '—' : rate(service.rps);
                  const errors = service.error_rate === null ? '—' : formatPercent(service.error_rate);
                  const p99 = service.p99_seconds === null ? '—' : formatDuration(service.p99_seconds * 1000);
                  return (
                    <Tr key={key} data-asset-row={id} className="group align-middle">
                      <Td>
                        <div className="flex flex-wrap items-center gap-x-1.5 gap-y-1">
                          <Link
                            to={id ? `/services/${id}?range=${seconds}` : tracesHref(service.name, seconds, { namespace: service.namespace, environment: service.environment, serviceScope: true })}
                            state={id ? { from: pathname + query, rowId: id } : undefined}
                            className="min-w-0 font-mono text-[13px] font-medium text-fg motion-fast transition-colors hover:text-accent-fg"
                          >{service.name}</Link>
                          {service.environment === 'demo' && <StatusPill tone="info">{t('common.demo')}</StatusPill>}
                          <CoverageBadges coverage={coverageMap.get(key)} />
                          {traceMetrics && <GrafanaLink compact source="prometheus" range={range}
                            query={serviceCallsQuery(traceMetrics, service.name, service.namespace, service.environment, false)} />}

                          <span className="-my-1 shrink-0 [@media(hover:hover)]:opacity-0 motion-fast transition-opacity [@media(hover:hover)]:focus-within:opacity-100 [@media(hover:hover)]:group-hover:opacity-100">
                            <AskAssistant subject={{ kind: 'service', id: service.name, name: service.name, range: rangeToIso(range) }} />
                          </span>
                        </div>
                        <span className="text-xs text-muted">{[service.namespace, service.environment].filter(Boolean).join(' · ')}</span>
                        <div className="mt-1 flex flex-wrap gap-x-2 text-xs text-muted @[640px]:hidden">
                          <span>{t('services.table.requests')} {rps}</span>
                          <span>{t('services.table.errorRate')} {errors}</span>
                          <span>{t('services.table.p99')} {p99}</span>
                        </div>
                        <div className="text-xs text-muted @[800px]:hidden">{t('services.table.instances')} {service.instances ?? '—'}</div>
                        {service.dependencies.length > 0 && <div className="text-xs text-muted @[1000px]:hidden">{t('services.table.dependencies')} <Dependencies service={service} /></div>}
                      </Td>
                      <Td>
                        <span className="flex justify-center [&_.picus-badge]:w-20 [&_.picus-badge]:max-w-full">
                          <StatusPill tone={statusTones[service.status]}>{t(`services.status.${serviceStatusKey(service)}`)}</StatusPill>
                        </span>
                        {service.reason_code && <p className="mt-0.5 text-center text-xs text-muted">{t(`services.reasons.${serviceReasonKey(service.reason_code, service.reason_params)}`, { ...reasonValues(service.reason_params, timeZone), defaultValue: service.reason_code })}</p>}
                      </Td>
                      <Metric value={service.rps} service={service}>{rps}</Metric>
                      <Metric value={service.error_rate} service={service}>{errors}</Metric>
                      <Metric value={service.p99_seconds} service={service}>{p99}</Metric>
                      <Td className="hidden @[1000px]:table-cell"><Sparkline service={service} /></Td>
                      <Td className="hidden text-right @[800px]:table-cell">
                        {service.instances === null ? (
                          <Tooltip content={t('services.instancesHint')}><span className="text-dim">—</span></Tooltip>
                        ) : (
                          formatNumber(service.instances)
                        )}
                      </Td>
                      <Td className="hidden text-muted @[1000px]:table-cell"><Dependencies service={service} /></Td>
                    </Tr>
                  );
                })}
              </TBody>
            </Table>
          </Panel>
          )}

        </>
      )}
    </PinnedPage>
  );
}
