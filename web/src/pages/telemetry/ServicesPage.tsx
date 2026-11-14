import { useMemo, useState } from 'react';
import { keepPreviousData, useQuery } from '@tanstack/react-query';
import { RefreshCw, Search } from 'lucide-react';
import { useTranslation } from 'react-i18next';
import i18n from '../../i18n';
import { errorText } from '../../lib/api';
import { Link, Navigate, Route, Routes, useSearchParams } from 'react-router';
import { formatNumber } from '../../lib/format';
import { AskAssistant, Button, EmptyState, InfoTip, Input, Page, PageHeader, Panel, Popover, PopoverContent, PopoverTrigger, StatusPill, Table, TBody, Td, Th, THead, Tooltip, Tr, type Tone } from '../../ui';
import { formatDuration, formatPercent, GrafanaLink, rangeToIso, Skeleton, TimeRangePicker, useAutoRefresh, useTimeRange } from './common';
import { fetchServices, type LivenessCheck, type ServiceDependency, type ServiceStatus, type ServiceSummary } from './servicesApi';
import { useServiceEntries } from '../devices/api';
import { ServiceDetail } from '../devices/ServiceDetail';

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

const grafanaQuery = 'sum by (service, service_namespace, deployment_environment) (rate(traces_spanmetrics_calls_total{span_kind=~"SPAN_KIND_SERVER|SPAN_KIND_CONSUMER"}[5m]))';
const refreshIntervalSeconds = 30;

const statusTones: Record<ServiceStatus, Tone> = {
  ok: 'ok',
  degraded: 'warn',
  down: 'bad',
  idle: 'neutral',
  unknown: 'warn',
  untraced: 'neutral',
};

/** What "abnormal only" keeps: the services that are down or degraded (the home page counts the same). */
const abnormal = (service: ServiceSummary) => service.status === 'down' || service.status === 'degraded';

// Literal class names so Tailwind can see them.
const emphasis: Partial<Record<ServiceStatus, string>> = { down: 'font-semibold text-bad', degraded: 'font-semibold text-warn' };
const trendColors: Partial<Record<ServiceStatus, string>> = { down: 'stroke-bad', degraded: 'stroke-warn', unknown: 'stroke-line-strong' };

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
  const empty = service.trend.length === 0;
  return (
    <svg role="img" aria-label={empty ? t('services.sparkline.empty') : t('services.sparkline.label', { name: service.name })} width="120" height="28" viewBox="0 0 120 28" fill="none">
      <path d="M0 26h120" className="stroke-line" />
      <path d={empty ? 'M0 14h120' : trendPath(service.trend)} className={empty ? 'stroke-line-strong' : (trendColors[service.status] ?? 'stroke-ok')} strokeWidth="1.8" strokeLinejoin="round" />
    </svg>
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
  if (service.status === 'untraced') return <span className="text-dim">{t('services.dependencies.unknown')}</span>;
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

const livenessTones: Record<NonNullable<ServiceSummary['liveness']>, Tone> = { up: 'ok', partial: 'warn', down: 'bad', unknown: 'neutral', '': 'neutral' };
const checkClasses: Record<LivenessCheck['state'], string> = { ok: 'text-muted', fail: 'text-bad', unknown: 'text-dim' };

/** Liveness of a service without traces; the popover lists what it was judged from. */
function Liveness({ service }: { service: ServiceSummary }) {
  const { t } = useTranslation('telemetry');
  const checkText = (check: LivenessCheck) =>
    [
      t(`services.liveness.check.${check.kind}.${check.state}`, { instance: check.instance, port: check.port }),
      check.process,
      check.host,
      check.reason && t(`services.liveness.reason.${check.reason}`),
    ].filter(Boolean).join(' · ');
  return (
    <Popover>
      <PopoverTrigger asChild>
        <button type="button" aria-label={t('services.liveness.evidence')} className="motion-fast rounded transition-opacity hover:opacity-80">
          <StatusPill tone={livenessTones[service.liveness]}>{t(`services.liveness.${service.liveness || 'unknown'}`)}</StatusPill>
        </button>
      </PopoverTrigger>
      <PopoverContent className="w-80">
        <ul className="flex flex-col gap-1.5">
          {service.checks.map((check, index) => (
            <li key={index} className={`break-words leading-5 ${checkClasses[check.state]}`}>{checkText(check)}</li>
          ))}
        </ul>
      </PopoverContent>
    </Popover>
  );
}

function Metric({ value, service, children }: { value: number | null; service: ServiceSummary; children: string }) {
  const { t } = useTranslation('telemetry');
  // A traced service can still lack a value (e.g. no latency histogram); only non-traced rows are "not connected".
  if (value === null) return <Td className="text-right text-dim">{service.source === 'traces' ? '—' : t('services.notConnected')}</Td>;
  return <Td className={`text-right ${emphasis[service.status] ?? ''}`}>{children}</Td>;
}

/** The values of a status reason, ready for the sentence: a list of services becomes one phrase in the user's language. */
function reasonValues(params: Record<string, unknown> | undefined) {
  const names = Array.isArray(params?.names) ? new Intl.ListFormat(i18n.language, { type: 'conjunction' }).format(params.names.map(String)) : undefined;
  return { ...params, names };
}

/** The values of a page warning; a data source's failure inside one is worded like any other error. */
function warningValues(params: Record<string, unknown> | undefined) {
  if (typeof params?.error_code !== 'string') return params;
  return { ...params, error: errorText(params.error_code, params.error_params as Record<string, unknown> | null, String(params.error ?? '')) };
}

export function ServicesPage() {
  const { t } = useTranslation('telemetry');
  const { range, seconds, setSeconds, refresh } = useTimeRange();
  const [search, setSearch] = useState('');
  const [namespace, setNamespace] = useState('');
  // "Abnormal only" lives in the URL (?status=abnormal) so the home page can link straight to it.
  const [params, setParams] = useSearchParams();
  const onlyAbnormal = params.get('status') === 'abnormal';
  const setOnlyAbnormal = (on: boolean) => {
    setParams(previous => {
      const next = new URLSearchParams(previous);
      if (on) next.set('status', 'abnormal');
      else next.delete('status');
      return next;
    }, { replace: true });
  };

  useAutoRefresh(refresh, refreshIntervalSeconds);

  // Keeping the previous rows while a refresh is in flight stops the table flashing every 30 seconds.
  const services = useQuery({ queryKey: ['telemetry', 'services', range.start, range.end], queryFn: () => fetchServices(range), staleTime: 30_000, retry: false, placeholderData: keepPreviousData });
  const data = services.data;
  // A traced service has a page of its own once discovery has made its node.
  const entries = useServiceEntries();
  const pages = useMemo(() => new Map((entries.data?.items ?? []).map(entry => [identityKey(entry.name, entry.namespace, entry.environment), entry.id])), [entries.data]);

  const namespaces = useMemo(() => [...new Set((data?.items ?? []).map(item => item.namespace).filter(Boolean))], [data]);
  const visible = useMemo(() => {
    const needle = search.trim().toLowerCase();
    return (data?.items ?? []).filter(item => (!onlyAbnormal || abnormal(item)) && (!namespace || item.namespace === namespace) && (!needle || item.name.toLowerCase().includes(needle) || item.namespace.toLowerCase().includes(needle) || item.environment.toLowerCase().includes(needle)));
  }, [data, search, namespace, onlyAbnormal]);

  const count = (status: ServiceStatus) => (data?.items ?? []).filter(item => item.status === status).length;
  const untraced = count('untraced');
  const unknown = count('unknown');
  const down = count('down');
  const notes = [untraced > 0 && t('services.stats.untraced', { count: untraced }), unknown > 0 && t('services.stats.unknown', { count: unknown })].filter(Boolean);
  const rate = (rps: number) => t('services.rate', { value: rps < 0.1 ? formatNumber(rps, { minimumFractionDigits: 2, maximumFractionDigits: 2 }) : formatNumber(rps, { maximumFractionDigits: 1 }) });

  return (
    <Page>
      <PageHeader
        title={t('services.title')}
        actions={
          <>
            <TimeRangePicker seconds={seconds} onChange={setSeconds} />
            <GrafanaLink source="prometheus" query={grafanaQuery} range={range} />
            <Button onClick={refresh}>
              <RefreshCw size={14} aria-hidden className={services.isFetching ? 'animate-spin' : ''} />
              {t('common.refresh')}
            </Button>
          </>
        }
      />

      {services.isError ? (
        <Panel>
          <EmptyState tone="bad" title={services.error.message} action={<Button onClick={() => void services.refetch()}>{t('common.retry')}</Button>} />
        </Panel>
      ) : services.isPending || !data ? (
        <Panel>
          <div className="p-4"><Skeleton height={160} /></div>
        </Panel>
      ) : data.items.length === 0 ? (
        <Panel>
          <EmptyState title={t('services.empty')} action={<Button onClick={refresh}>{t('common.refresh')}</Button>} />
        </Panel>
      ) : (
        <>
          <div className="grid grid-cols-2 gap-3 lg:grid-cols-4">
            <div className="rounded-[10px] border border-line bg-panel px-3.5 py-3">
              <span className="text-xs text-muted">{t('services.stats.services')}</span>
              <p className="mt-0.5 text-xl font-semibold leading-7 tabular-nums">{formatNumber(data.total)}</p>
              {notes.length > 0 && <p className="text-xs text-dim">{t('services.stats.including', { notes: notes.join(t('services.stats.separator')) })}</p>}
            </div>
            <div className="rounded-[10px] border border-line bg-panel px-3.5 py-3">
              <span className="text-xs text-muted">{t('services.status.ok')}</span>
              <p className="mt-0.5 text-xl font-semibold leading-7 tabular-nums text-ok">{formatNumber(count('ok'))}</p>
            </div>
            <div className="rounded-[10px] border border-line bg-panel px-3.5 py-3">
              <span className="text-xs text-muted">{t('services.status.degraded')}</span>
              <p className="mt-0.5 text-xl font-semibold leading-7 tabular-nums text-warn">{formatNumber(count('degraded'))}</p>
            </div>
            <div className={down > 0 ? 'rounded-[10px] border border-bad-line bg-bad-soft px-3.5 py-3' : 'rounded-[10px] border border-line bg-panel px-3.5 py-3'}>
              <span className={`text-xs ${down > 0 ? 'text-bad-text' : 'text-muted'}`}>{t('services.status.down')}</span>
              <p className={`mt-0.5 text-xl font-semibold leading-7 tabular-nums ${down > 0 ? 'text-bad' : ''}`}>{formatNumber(down)}</p>
            </div>
          </div>

          <div className="flex flex-wrap items-center gap-2">
            <div className="relative min-w-0 flex-[0_1_280px]">
              <Search size={14} aria-hidden className="pointer-events-none absolute left-2.5 top-1/2 -translate-y-1/2 text-muted" />
              <Input type="text" aria-label={t('services.search.label')} placeholder={t('services.search.placeholder')} value={search} onChange={event => setSearch(event.target.value)} className="pl-8" />
            </div>
            <button
              type="button"
              aria-pressed={onlyAbnormal}
              onClick={() => setOnlyAbnormal(!onlyAbnormal)}
              className={`motion-fast h-8 rounded-lg border px-3 text-[13px] transition-colors ${onlyAbnormal ? 'border-accent-fg bg-accent-soft font-semibold text-accent-fg' : 'border-line-strong bg-panel font-medium text-fg hover:bg-panel-2'}`}
            >
              {t('services.onlyAbnormal', { count: data.items.filter(abnormal).length })}
            </button>
            {['', ...namespaces].map(name => {
              const active = namespace === name;
              return (
                <button
                  key={name || 'all'}
                  type="button"
                  aria-pressed={active}
                  onClick={() => setNamespace(name)}
                  className={`h-8 rounded-full border px-3 text-[13px] font-medium motion-fast transition-colors ${active ? 'border-accent bg-accent-soft text-accent-text' : 'border-line-strong text-muted hover:bg-panel'}`}
                >
                  {name || t('common.all')}
                </button>
              );
            })}
            <span className="ml-auto"><InfoTip>{t('services.hint', { minutes: data.window_seconds / 60 })}</InfoTip></span>
          </div>

          {data.warnings.length > 0 && (
            <div role="status" className="rounded-lg border border-line px-3 py-2 text-xs leading-5 text-warn">
              {data.warning_details.map((warning, i) => (
                <p key={warning.code}>{t(`services.warnings.${warning.code}`, { ...warningValues(warning.params), defaultValue: data.warnings[i] })}</p>
              ))}
            </div>
          )}

          <Panel className="overflow-x-auto">
            <Table aria-label={t('services.table.label')} className="min-w-[860px] tabular-nums">
              <THead>
                <Tr>
                  <Th className="text-left">{t('services.table.service')}</Th>
                  <Th className="text-left">{t('services.table.status')}</Th>
                  <Th className="text-right">{t('services.table.requests')}</Th>
                  <Th className="text-right">{t('services.table.errorRate')}</Th>
                  <Th className="text-right">{t('services.table.p99')}</Th>
                  <Th className="text-left">{t('services.table.trend')}</Th>
                  <Th className="text-left">{t('services.table.instances')}</Th>
                  <Th className="text-left">{t('services.table.dependencies')}</Th>
                </Tr>
              </THead>
              <TBody>
                {visible.length === 0 && (
                  <Tr>
                    <Td colSpan={8} className="py-6 text-center text-muted">{t('services.noMatch')}</Td>
                  </Tr>
                )}
                {visible.map(service => (
                  <Tr key={JSON.stringify([service.environment, service.namespace, service.name, service.source])} className="group align-top">
                    <Td>
                      <div className="flex items-center gap-1.5">
                        {service.source === 'traces' && pages.has(identityKey(service.name, service.namespace, service.environment)) ? (
                          <Link to={`/services/${pages.get(identityKey(service.name, service.namespace, service.environment))}`} className="font-mono text-[13px] font-medium text-fg motion-fast transition-colors hover:text-accent-fg">{service.name}</Link>
                        ) : (service.source === 'traces' || service.source === 'scrape') && service.status !== 'untraced' ? (
                          <Link to={`/traces?service=${encodeURIComponent(service.name)}`} className="font-mono text-[13px] font-medium text-fg motion-fast transition-colors hover:text-accent-fg">{service.name}</Link>
                        ) : (
                          <span className="font-mono text-[13px] font-medium">{service.name}</span>
                        )}
                        {service.environment === 'demo' && <StatusPill tone="info">{t('common.demo')}</StatusPill>}
                        {service.source === 'traces' && (
                          <GrafanaLink compact source="prometheus" range={range}
                            query={`sum(rate(traces_spanmetrics_calls_total{service=${JSON.stringify(service.name)},span_kind=~"SPAN_KIND_SERVER|SPAN_KIND_CONSUMER"}[5m]))`} />
                        )}
                        {/* Beside the name, not at the row's end: the table scrolls sideways on narrow screens. */}
                        <span className="-my-1 [@media(hover:hover)]:opacity-0 motion-fast transition-opacity [@media(hover:hover)]:focus-within:opacity-100 [@media(hover:hover)]:group-hover:opacity-100">
                          <AskAssistant subject={{ kind: 'service', id: service.name, name: service.name, range: rangeToIso(range) }} />
                        </span>
                      </div>
                      <span className="text-xs text-muted">
                        {[service.namespace, service.environment].filter(Boolean).join(' · ')}
                        {(service.namespace || service.environment) && service.source !== 'traces' && ' · '}
                        {service.source === 'scrape' && t('services.scrape')}
                        {service.source === 'logs' && (
                          <Link to={`/logs?q=${encodeURIComponent(`{service_name="${service.name}"}`)}`} className="text-accent-fg hover:underline">{t('services.logsOnly')}</Link>
                        )}
                      </span>
                    </Td>
                    <Td>
                      <StatusPill tone={statusTones[service.status]}>{t(`services.status.${service.status}`)}</StatusPill>
                      {service.reason && <p className="mt-0.5 text-xs text-muted">{service.reason_code ? t(`services.reasons.${service.reason_code}`, { ...reasonValues(service.reason_params), defaultValue: service.reason }) : service.reason}</p>}
                    </Td>
                    <Metric value={service.rps} service={service}>{service.rps === null ? '' : rate(service.rps)}</Metric>
                    <Metric value={service.error_rate} service={service}>{service.error_rate === null ? '' : formatPercent(service.error_rate)}</Metric>
                    <Metric value={service.p99_seconds} service={service}>{service.p99_seconds === null ? '' : formatDuration(service.p99_seconds * 1000)}</Metric>
                    <Td><Sparkline service={service} /></Td>
                    <Td>
                      {service.liveness ? (
                        <Liveness service={service} />
                      ) : service.instances === null ? (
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
        </>
      )}
    </Page>
  );
}
