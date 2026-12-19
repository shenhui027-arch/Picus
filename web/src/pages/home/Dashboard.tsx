import { keepPreviousData, useQuery } from '@tanstack/react-query';
import { Activity, ArrowUpRight, Box, Boxes, ChevronRight, CircleHelp, Cpu, LoaderCircle, Network, Radio, Server, ShipWheel, Timer, TriangleAlert } from 'lucide-react';
import { useTranslation } from 'react-i18next';
import { Link } from 'react-router';
import { formatClock, formatDuration, formatNumber, formatPercent } from '../../lib/format';
import { useComponents, useMe, useTimezone } from '../../lib/session';
import { Segmented, StackBar, Tooltip, type ChartSegment } from '../../ui';
import { cx } from '../../ui/cx';
import { useIngestStatus, type Severity } from '../incidents/api';
import { incidentDuration, incidentTitle } from '../incidents/parts';
import { formatTime } from '../incidents/time';
import { formatDuration as latency, useAutoRefresh, useTelemetryConfig, useTimeRange, type TimeRange } from '../telemetry/common';
import { tracesHref } from '../telemetry/links';
import { ServiceTrend } from '../telemetry/ServiceTrend';
import { identityKey, serviceFilters, servicePageQuery, serviceStatusKey, type ServicePage } from '../telemetry/servicesApi';
import { TrafficChart, TrafficSpark, useTraffic } from '../telemetry/Traffic';
import { assetKinds, idleSplit, useHomeAssets, useHomeIncidents, useHomeTodo, type ActiveIncident, type Asset, type AssetKind } from './api';
import { HomePanel, SkeletonRows } from './parts';
import { byPriority, situation, type Situation } from './situation';
import './dashboard.css';

const periods = [900, 3600, 21600, 86400];
const filters = { ...serviceFilters(new URLSearchParams()), page_size: 5 };
const severityClass = { P1: 'text-bad', P2: 'text-bad', P3: 'text-warn', P4: 'text-muted' };
const statusColor = { down: 'text-bad', degraded: 'text-warn', ok: 'text-ok', idle: 'text-dim', unknown: 'text-dim', trafficUnknown: 'text-dim' };

function More({ to, label }: { to: string; label: string }) {
  return <Link to={to} className="home-more">{label}<ArrowUpRight size={14} aria-hidden /></Link>;
}

function Metrics({ status, traffic }: { status: Situation; traffic: ReturnType<typeof useTraffic> }) {
  const { t } = useTranslation('home');
  const { active, state, stale } = status;
  const counts = active?.by_severity;
  const total = (state === 'disconnected' || state === 'loading') && !active?.total ? undefined : active?.total;
  const metrics = [
    ['rps', Activity, '/s', 1],
    ['errorRate', TriangleAlert, '%', 2],
    ['p99', Timer, 'ms', 0],
  ] as const;
  return (
    <div className="dashboard-metrics">
      <Link to="/incidents" className="dashboard-stat">
        <span className="dashboard-label"><Radio size={16} aria-hidden />{t('incidents.title')}</span>
        <span className="dashboard-value">{total == null ? '—' : formatNumber(total)}</span>
        <span className="dashboard-counts">
          {stale ? <span className="text-xs text-warn">{t('notes.previous')}</span>
            : (['P1', 'P2', 'P3', 'P4'] as Severity[]).map(key => counts?.[key]
              ? <span className={cx('dashboard-severity', severityClass[key])} key={key}>{key} · {formatNumber(counts[key]!)}</span>
              : null)}
        </span>
      </Link>
      {metrics.map(([metric, Icon, unit, digits]) => {
        const value = traffic[metric];
        return (
          <div className="dashboard-stat" key={metric}>
            <span className="dashboard-label"><Icon size={16} aria-hidden />{t(`dashboard.${metric}`)}</span>
            <span className="dashboard-value">
              {value == null ? '—' : <>
                {formatNumber(metric === 'errorRate' ? value * 100 : value, {
                  minimumFractionDigits: metric === 'errorRate' ? 2 : 0,
                  maximumFractionDigits: metric === 'rps' && value < 0.1 ? 2 : digits,
                })}
                <small>{unit}</small>
              </>}
            </span>
            <div className="dashboard-spark"><TrafficSpark traffic={traffic} metric={metric} /></div>
          </div>
        );
      })}
    </div>
  );
}

function Incident({ item, primary }: { item: ActiveIncident; primary: boolean }) {
  const { t } = useTranslation(['home', 'incidents', 'investigate']);
  const timezone = useTimezone();
  const finding = item.finding?.status;
  const hasReport = finding && finding !== 'skipped';
  const review = finding === 'awaiting_review';
  const subject = incidentTitle(item, t);
  const target = item.service || item.object;
  return (
    <Link to={`/incidents/${item.id}${hasReport ? '#investigation' : ''}`} state={{ from: '/' }} className="dashboard-incident">
      <div className="flex w-full items-center gap-2">
        <span className={cx('dashboard-severity', severityClass[item.severity])}>{item.severity}</span>
        <strong className="truncate font-semibold" title={subject}>{subject}</strong>
      </div>
      <div className="dashboard-meta">
        {target && <span className="truncate" title={target}>{target}</span>}
        <time dateTime={item.started_at}>{t('dashboard.started', { time: formatTime(item.started_at, timezone) })}</time>
        <span>{t('dashboard.elapsed', { time: formatDuration(incidentDuration(item)) })}</span>
      </div>
      <div className="flex w-full items-center justify-between gap-2 text-xs text-muted">
        <span className={cx('inline-flex min-w-0 items-center gap-1.5', review && 'text-warn')}>
          {review && <CircleHelp size={15} aria-hidden />}
          {finding === 'investigating' && <LoaderCircle size={15} aria-hidden className="motion-safe:animate-spin" />}
          <span className="truncate">{hasReport ? t(`investigate:status.${finding}`) : t(`incidents:status.${item.status}`)}</span>
        </span>
        <span className={cx('inline-flex shrink-0 items-center gap-1.5 rounded-md py-1.5', primary && 'bg-accent px-2.5 font-semibold text-on-accent')}>
          {t(hasReport ? 'current.investigate' : 'current.open')}<ArrowUpRight size={13} aria-hidden />
        </span>
      </div>
    </Link>
  );
}

function IncidentList({ status, retry }: { status: Situation; retry: () => void }) {
  const { t } = useTranslation('home');
  const { active, state, alerts } = status;
  const items = [...(active?.items ?? [])].sort(byPriority);
  const warning = status.stale ? t('coverage.stale') : active?.findings_state === 'error' ? t('incidents.findingsFailed')
    : items.length && status.limited ? t('notes.partial') : undefined;
  return (
    <HomePanel title={t('incidents.title')} count={active?.total} className="dashboard-panel"
      warning={warning} action={state !== 'denied' && <More to="/incidents" label={t('incidents.all')} />}>
      <div className="dashboard-list ui-scroll">
        {items.length ? items.map((item, index) => (
          <Incident key={item.id} item={item} primary={index === 0 && !status.stale} />
        )) : state === 'loading' ? <SkeletonRows rows={2} lead /> : (
          <div role="status" className="dashboard-empty">
            {alerts ? <More to="/incidents?view=alerts" label={t('current.firingTotal', { count: alerts })} />
              : state === 'active' ? t('incidents.none') : t(`coverage.${state}`)}
            {state === 'failed' && <button type="button" className="home-more" onClick={retry}>{t('retry')}</button>}
            {(state === 'partial' || state === 'disconnected') && <More to="/?view=watch" label={t('title')} />}
          </div>
        )}
      </div>
    </HomePanel>
  );
}

function ServiceTable({ page, range }: { page: ServicePage; range: TimeRange }) {
  const { t } = useTranslation(['home', 'telemetry']);
  const timezone = useTimezone();
  const seconds = range.end - range.start;
  return (
    <div className="dashboard-list ui-scroll">
      <table className="dashboard-table">
        <thead>
          <tr>
            <th>{t('dashboard.serviceName')}</th>
            <th>{t('telemetry:services.table.status')}</th>
            <th>{t('dashboard.trend')}</th>
            <th>{t('dashboard.rate')}</th>
            <th>{t('dashboard.errorRate')}</th>
            <th>P99</th>
          </tr>
        </thead>
        <tbody>
          {page.items.map(service => {
            const { node_id, name, namespace, environment, rps, error_rate, p99_seconds } = service;
            const key = serviceStatusKey(service);
            const label = [name, namespace, environment].filter(Boolean).join(' · ');
            const to = node_id ? `/services/${node_id}?range=${seconds}` : tracesHref(name, seconds, { namespace, environment, serviceScope: true });
            return (
              <tr key={identityKey(service)}>
                <td><Link to={to} title={label} aria-label={label} className="block truncate text-sm font-semibold">{name}</Link></td>
                <td><span className="inline-flex items-center gap-1.5"><i className={cx('dashboard-dot', statusColor[key])} />{t(`telemetry:services.status.${key}`)}</span></td>
                <td><ServiceTrend service={service} range={range} trendWindow={page.trend_window} timeZone={timezone} compact /></td>
                <td>{rps == null ? '—' : formatNumber(rps, { maximumFractionDigits: rps < 0.1 ? 2 : 1 })}</td>
                <td className={key === 'down' || key === 'degraded' ? statusColor[key] : undefined}>{formatPercent(error_rate)}</td>
                <td>{p99_seconds == null ? '—' : latency(p99_seconds * 1000)}</td>
              </tr>
            );
          })}
        </tbody>
      </table>
    </div>
  );
}

const assetIcons: Record<AssetKind, typeof Server> = {
  hosts: Server,
  clusters: ShipWheel,
  nodes: Cpu,
  pods: Box,
  network: Network,
  services: Boxes,
};

function assetHref(kind: AssetKind, asset?: Asset): string {
  const cluster = asset?.focus && asset.focus > 0 ? `/kube/${asset.focus}` : '';
  switch (kind) {
    case 'hosts': return '/devices';
    case 'clusters': return cluster || '/kube';
    case 'nodes': return cluster ? `${cluster}/nodes` : '/kube';
    case 'pods': return cluster ? `${cluster}/pods` : '/kube';
    case 'network': return '/topology?type=net';
    case 'services': return '/services';
  }
}

function AssetGroup({ kind, asset }: { kind: AssetKind; asset?: Asset }) {
  const { t } = useTranslation('home');
  const Icon = assetIcons[kind];
  const hosts = kind === 'hosts';
  const readable = asset?.state === 'ok';
  const segments: ChartSegment[] = readable && asset.total > 0
    ? (() => {
        const { idle, trafficUnknown } = idleSplit(asset);
        const list: ChartSegment[] = [
          { value: asset.ok, tone: 'ok', label: `${t('assets.healthyPrefix')} ${formatNumber(asset.ok)}` },
          { value: asset.warn, tone: 'warn', label: t('assets.health.warn', { count: asset.warn }) },
          { value: asset.bad, tone: 'bad', label: t('assets.health.bad', { count: asset.bad }) },
          { value: asset.unknown, color: 'var(--color-dim)', label: t('assets.health.unknown', { count: asset.unknown }) },
          { value: idle, color: 'var(--color-line-strong)', label: t('assets.idleCount', { count: idle }) },
          { value: trafficUnknown, color: 'color-mix(in srgb, var(--color-traffic-unknown) 60%, transparent)', label: t('assets.trafficUnknownCount', { count: trafficUnknown }) },
        ];
        return list.filter(seg => seg.value > 0);
      })()
    : [];
  return (
    <Link className="dashboard-group" to={assetHref(kind, asset)}>
      <span className="flex flex-wrap items-center gap-2 text-[13px]">
        <Icon size={16} className="text-muted" aria-hidden /><strong>{t(`assets.kinds.${kind}`)}</strong>
        {(asset?.stale || asset?.partial) && <span className="text-xs text-warn">{t(asset.stale ? 'notes.previous' : 'notes.partial')}</span>}
        <span className="ml-auto text-muted">
          {readable ? <>
            <strong className="text-fg">{formatNumber(asset.ok + (hosts ? asset.warn : 0))}</strong>
            {' / '}{formatNumber(asset.total)} {t(hosts ? 'dashboard.online' : 'assets.fine')}
          </> : asset?.state === 'absent' ? t('assets.absent') : t('loadFailed')}
        </span>
      </span>
      {segments.length > 0 && (
        <>
          <StackBar segments={segments} />
          <span className="flex flex-wrap items-center gap-x-3 gap-y-0.5 text-xs text-muted">
            {segments.map(seg => (
              <span key={seg.label} className="inline-flex items-center gap-1.5">
                <span aria-hidden className="size-1.5 rounded-full" style={{ background: seg.color ?? `var(--color-${seg.tone})` }} />
                {seg.label}
              </span>
            ))}
          </span>
        </>
      )}
    </Link>
  );
}

export function Dashboard() {
  const { t } = useTranslation(['home', 'telemetry', 'incidents', 'investigate']);
  const timezone = useTimezone();
  const role = useMe().data?.role;
  const todo = useHomeTodo(role === 'admin' || role === 'operator');
  const pending = (role === 'admin' || role === 'operator') && !todo.isError && todo.data?.actionable_total;
  const assets = useHomeAssets();
  const incidents = useHomeIncidents();
  const components = useComponents();
  const ingest = useIngestStatus();
  const status = situation(incidents, components, ingest, assets);
  const { range, seconds, setSeconds, refresh } = useTimeRange();
  useAutoRefresh(refresh, 30);
  const services = useQuery({ ...servicePageQuery(range, filters), placeholderData: keepPreviousData });
  const page = services.data;
  const config = useTelemetryConfig();
  const traffic = useTraffic(range, page?.trace_metrics ?? config.data?.trace_metrics);
  const ok = components.data?.filter(item => item.status === 'ok').length;
  const total = components.data?.length;
  const failed = traffic.failed || traffic.partial || services.isError || assets.isError || status.stale || incidents.isError
    || components.isError || status.assetGap || status.state === 'failed';
  const updated = status.active && (status.active.lastSuccessAt ?? incidents.dataUpdatedAt);
  const reload = () => {
    refresh();
    for (const query of [assets, incidents, components, ingest]) void query.refetch();
    if (config.isError) void config.refetch();
  };
  return (
    <div className="dashboard-viewport home-enter h-full">
      <div className="dashboard-board">
        <header className="dashboard-header">
          <div className="flex items-center gap-3">
            <h1>{t('dashboard.title')}</h1>
            <Link to="/?view=watch" className="home-switch">{t('dashboard.watch')}{!!pending && <b>{formatNumber(pending)}</b>}</Link>
            {page?.items?.some(item => item.environment === 'demo') && <span className="text-xs text-muted">{t('dashboard.demo')}</span>}
          </div>
          <div className="dashboard-tools">
            <Tooltip content={t(failed ? 'refresh.failedTip' : 'refresh.now')}>
              <button type="button" onClick={reload} aria-label={t('refresh.now')} className={cx('home-more', failed && 'text-warn')}>
                {failed && <TriangleAlert size={14} aria-label={t('refresh.failed')} />}
                {updated ? t('dashboard.updated', { time: formatClock(updated, timezone) }) : t(failed ? 'retry' : 'refresh.loading')}
              </button>
            </Tooltip>
            <Segmented label={t('dashboard.period')} className="dashboard-period" value={String(seconds)} onChange={v => setSeconds(Number(v))}
              options={periods.map(value => ({ value: String(value), label: t(`dashboard.periods.${value}`) }))} />
          </div>
        </header>
        <Metrics traffic={traffic} status={status} />
        <div className="dashboard-pair">
          <section className="dashboard-chart"><TrafficChart traffic={traffic} title={t('dashboard.traffic')} /></section>
          <IncidentList status={status} retry={() => void incidents.refetch()} />
        </div>
        <div className="dashboard-pair">
          <HomePanel title={t('dashboard.focus')} className="dashboard-panel" warning={page?.warnings?.length ? t('notes.partial') : undefined}
            action={<More to={`/services?range=${seconds}`} label={t('dashboard.allServices')} />}>
            {page?.items?.length ? <ServiceTable page={page} range={range} />
              : services.isPending ? <SkeletonRows rows={5} />
              : <div className="dashboard-empty">
                {services.isError ? <>{t('loadFailed')}<button type="button" className="home-more" onClick={() => void services.refetch()}>{t('retry')}</button></>
                  : t(page?.components?.length ? 'telemetry:services.noTraced' : 'telemetry:services.empty')}
              </div>}
          </HomePanel>
          <HomePanel title={t('assets.title')} className="dashboard-panel" warning={assets.isError && assets.data ? t('stale') : undefined}
            action={<More to="/assets" label={t('dashboard.assets')} />}>
            <div className="dashboard-health ui-scroll">
              {assets.isPending ? <SkeletonRows rows={2} lead /> : (() => {
                const byKind = new Map((assets.data?.items ?? []).map(item => [item.kind, item]));
                const nonEmpty = assetKinds.filter(kind => {
                  const a = byKind.get(kind);
                  return a && a.state === 'ok' && a.total > 0;
                });
                const displayed: AssetKind[] = nonEmpty.length > 0 ? nonEmpty : ['hosts', 'services'];
                return displayed.map(kind => (
                  <AssetGroup key={kind} kind={kind} asset={byKind.get(kind)} />
                ));
              })()}
            </div>
            <Link to="/?view=watch#home-components" className="dashboard-foot">
              <i className={cx('dashboard-dot', components.isError || !total ? 'text-dim' : total === ok ? 'text-ok' : 'text-warn')} />
              {t('components.title')}
              <span className="ml-auto text-xs text-muted">
                {components.isError ? t('loadFailed') : total ? t('dashboard.good', { ok, total }) : '—'}
              </span>
              <ChevronRight size={14} aria-hidden className="text-muted" />
            </Link>
          </HomePanel>
        </div>
      </div>
    </div>
  );
}
