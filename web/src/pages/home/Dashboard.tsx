import { keepPreviousData, useQuery } from '@tanstack/react-query';
import { ArrowUpRight, Box, Boxes, CheckCircle2, ChevronRight, CircleHelp, Cpu, LoaderCircle, Network, RotateCcw, Server, ShieldAlert, ShipWheel, Sparkles, TriangleAlert } from 'lucide-react';
import { useEffect, useMemo, useRef, useState } from 'react';
import { useTranslation } from 'react-i18next';
import { Link, useNavigate } from 'react-router';
import { formatClock, formatDuration, formatNumber, formatPercent } from '../../lib/format';
import { useComponents, useMe, useTimezone } from '../../lib/session';
import { KpiSparkCard, HScrollStrip, Segmented, StackBar, StatusDot, Tooltip, TrendComboChart, type ChartSegment, type KpiDelta, type Tone, type TrendSeries } from '../../ui';
import { cx } from '../../ui/cx';
import { useIncidentSummary, useIngestStatus, type Severity, type IncidentDailyPoint } from '../incidents/api';
import { incidentDuration, incidentTitle } from '../incidents/parts';
import { formatTime } from '../incidents/time';
import { useRestartSummary } from '../restarts/api';
import { useOverview as useSecurityOverview } from '../security/api';
import { formatDuration as latency, useAutoRefresh, useTelemetryConfig, useTimeRange, type TimeRange } from '../telemetry/common';
import { tracesHref } from '../telemetry/links';
import { ServiceTrend } from '../telemetry/ServiceTrend';
import { identityKey, serviceFilters, servicePageQuery, serviceStatusKey, type ServicePage } from '../telemetry/servicesApi';
import { TrafficChart, useTraffic, type MetricMarkArea, type MetricMarkPoint } from '../telemetry/Traffic';
import { assetKinds, idleSplit, useHomeAssets, useHomeChanges, useHomeChangesSummary, useHomeIncidents, useHomeTodo, type ActiveIncident, type Asset, type AssetKind } from './api';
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

/** Honest delta comparing the first half vs second half of valid samples; undefined when sparse. */
function computeHalfDelta(points: [number, number | null][] | undefined, polarity: KpiDelta['polarity']): KpiDelta | undefined {
  if (!points) return undefined;
  const values = points.flatMap(([, v]) => (typeof v === 'number' && Number.isFinite(v) ? [v] : []));
  if (values.length < 4) return undefined;
  const mid = Math.floor(values.length / 2);
  const prevAvg = values.slice(0, mid).reduce((a, b) => a + b, 0) / mid;
  const nextAvg = values.slice(mid).reduce((a, b) => a + b, 0) / (values.length - mid);
  if (prevAvg <= 0) return undefined;
  const ratio = (nextAvg - prevAvg) / prevAvg;
  return { ratio: Math.abs(ratio) < 0.0005 ? 0 : ratio, polarity };
}

export interface LongFaultWindow {
  id: number;
  label: string;
  tone: 'bad' | 'warn';
  startRatio: number;
  clippedLeft: boolean;
}

/**
 * Separates active incident windows on the traffic chart: long-running windows (>=55% of the plot
 * or already active before the window started) render as a crisp top accent bar + start hairline so
 * they never flood the #cefa46 throughput area with a muddy red-olive wash.
 */
export function partitionIncidentMarks(
  rpsSeries: [number, number | null][],
  activeItems: readonly Pick<ActiveIncident, 'id' | 'started_at' | 'severity' | 'service' | 'object'>[],
  prefix: string,
): { areas: MetricMarkArea[]; faults: LongFaultWindow[]; faultPoints: MetricMarkPoint[] } {
  if (rpsSeries.length < 2) return { areas: [], faults: [], faultPoints: [] };
  const winStart = rpsSeries[0][0];
  const winEnd = rpsSeries[rpsSeries.length - 1][0];
  const lastIdx = rpsSeries.length - 1;
  const areas: MetricMarkArea[] = [];
  const faults: LongFaultWindow[] = [];
  const faultPoints: MetricMarkPoint[] = [];

  for (const inc of activeItems) {
    const startedMs = Date.parse(inc.started_at);
    if (!Number.isFinite(startedMs) || startedMs > winEnd) continue;
    const clippedLeft = startedMs <= winStart;
    const fromIndex = clippedLeft ? 0 : nearestIndex(rpsSeries, startedMs);
    if (fromIndex < 0) continue;
    const spanRatio = (lastIdx - fromIndex) / lastIdx;
    const label = `${prefix} ${inc.severity}`;
    const tone: 'bad' | 'warn' = inc.severity === 'P1' || inc.severity === 'P2' ? 'bad' : 'warn';
    if (clippedLeft || spanRatio >= 0.55) {
      faults.push({
        id: inc.id,
        label,
        tone,
        startRatio: fromIndex / lastIdx,
        clippedLeft,
      });
      if (!clippedLeft && faultPoints.length < 2) {
        faultPoints.push({
          index: fromIndex,
          label,
          detail: inc.service || inc.object || label,
          tone,
        });
      }
    } else {
      areas.push({ fromIndex, toIndex: lastIdx, label, tone });
    }
    if (areas.length + faults.length >= 3) break;
  }
  return { areas, faults, faultPoints };
}

function nearestIndex(points: [number, number | null][], targetMs: number): number {
  let best = -1;
  let bestDiff = Infinity;
  for (let i = 0; i < points.length; i++) {
    const diff = Math.abs(points[i][0] - targetMs);
    if (diff < bestDiff) {
      bestDiff = diff;
      best = i;
    }
  }
  return best;
}

function Metrics({
  status,
  traffic,
  reviewCount,
  reviewHref,
  approvalsCount,
  restartsCount,
  restartsHref,
  securityHigh,
  securityHref,
  viewer,
}: {
  status: Situation;
  traffic: ReturnType<typeof useTraffic>;
  reviewCount: number | null;
  reviewHref: string;
  approvalsCount: number | null;
  restartsCount: number | null;
  restartsHref: string;
  securityHigh: number | null;
  securityHref: string;
  viewer: boolean;
}) {
  const { t } = useTranslation('home');
  const navigate = useNavigate();
  const { active, state, stale } = status;
  const counts = active?.by_severity;
  const p1 = counts?.P1 ?? 0;
  const p2 = counts?.P2 ?? 0;
  const total = (state === 'disconnected' || state === 'loading') && !active?.total ? null : (active?.total ?? null);
  const incidentTone: Tone = p1 > 0 ? 'bad' : p2 > 0 ? 'warn' : total === 0 ? 'ok' : 'neutral';

  const rpsPoints = traffic.series?.rps;
  const errorPoints = traffic.series?.errorRate;
  const p99Points = traffic.series?.p99;

  const rpsDelta = computeHalfDelta(rpsPoints, 'neutral');
  const errorDelta = computeHalfDelta(errorPoints, 'up-bad');
  const p99Delta = computeHalfDelta(p99Points, 'up-bad');

  const hasSeverityBadges = Boolean(counts && (['P1', 'P2', 'P3', 'P4'] as Severity[]).some(key => counts[key]));
  const severityFootnote = stale ? (
    <span className="text-warn">{t('notes.previous')}</span>
  ) : hasSeverityBadges ? (
    <span className="inline-flex flex-wrap items-center gap-1.5">
      {(['P1', 'P2', 'P3', 'P4'] as Severity[]).map(key => counts?.[key]
        ? <span className={cx('dashboard-severity', severityClass[key])} key={key}>{key} · {formatNumber(counts[key]!)}</span>
        : null)}
    </span>
  ) : null;

  const capsules = [
    { key: 'review', to: reviewHref, icon: Sparkles, label: t('dashboard.review'), value: reviewCount, tone: reviewCount && reviewCount > 0 ? 'text-warn' : 'text-fg' },
    ...(!viewer ? [{ key: 'approvals', to: '/approvals', icon: CheckCircle2, label: t('dashboard.approvals'), value: approvalsCount, tone: approvalsCount && approvalsCount > 0 ? 'text-accent-fg' : 'text-fg' }] : []),
    { key: 'restarts', to: restartsHref, icon: RotateCcw, label: t('dashboard.restarts'), value: restartsCount, tone: restartsCount && restartsCount > 0 ? 'text-warn' : 'text-fg' },
    { key: 'security', to: securityHref, icon: ShieldAlert, label: t('dashboard.securityHigh'), value: securityHigh, tone: securityHigh && securityHigh > 0 ? 'text-bad' : 'text-fg' },
  ];

  const cards = (
    <>
      <KpiSparkCard
        className="dashboard-kpi dashboard-kpi-incidents"
        label={<span className="inline-flex items-center gap-1.5"><StatusDot tone={incidentTone} size="xs" /><span>{t('incidents.title')}</span></span>}
        value={total}
        loading={state === 'loading' && total === null}
        footnote={severityFootnote}
        onClick={() => void navigate('/incidents')}
      />
      <KpiSparkCard
        className="dashboard-kpi"
        label={t('dashboard.rps')}
        value={traffic.rps}
        unit="/s"
        loading={Boolean(traffic.loading && traffic.rps == null)}
        formatValue={v => formatNumber(v, { maximumFractionDigits: v < 0.1 ? 2 : 1 })}
        delta={rpsDelta}
        visual={rpsPoints?.some(([, v]) => v != null) ? { kind: 'spark', data: rpsPoints.map(([, v]) => v), tone: 'accent', height: 28 } : undefined}
      />
      <KpiSparkCard
        className="dashboard-kpi"
        label={t('dashboard.errorRate')}
        value={traffic.errorRate == null ? null : traffic.errorRate * 100}
        unit="%"
        loading={Boolean(traffic.loading && traffic.errorRate == null)}
        formatValue={v => formatNumber(v, { minimumFractionDigits: 2, maximumFractionDigits: 2 })}
        delta={errorDelta}
        visual={errorPoints?.some(([, v]) => v != null) ? { kind: 'spark', data: errorPoints.map(([, v]) => v), tone: 'bad', height: 28 } : undefined}
      />
      <KpiSparkCard
        className="dashboard-kpi"
        label={t('dashboard.p99')}
        value={traffic.p99}
        loading={Boolean(traffic.loading && traffic.p99 == null)}
        formatValue={latency}
        delta={p99Delta}
        visual={p99Points?.some(([, v]) => v != null) ? { kind: 'spark', data: p99Points.map(([, v]) => v), tone: 'warn', height: 28 } : undefined}
      />
      <nav aria-label={t('dashboard.loopTitle')} className="dashboard-capsules">
        {capsules.map(item => {
          const Icon = item.icon;
          return (
            <Link key={item.key} to={item.to} className="dashboard-capsule">
              <span className="inline-flex min-w-0 items-center gap-1.5 text-muted">
                <Icon size={13} aria-hidden className="shrink-0" />
                <span className="truncate">{item.label}</span>
              </span>
              <span className={cx('shrink-0 font-semibold tabular-nums', item.value == null ? 'text-dim' : item.tone)}>
                {item.value == null ? '—' : formatNumber(item.value)}
              </span>
            </Link>
          );
        })}
      </nav>
    </>
  );

  return (
    <HScrollStrip aria-label={t('dashboard.loopTitle')} className="dashboard-kpi-strip">
      {cards}
    </HScrollStrip>
  );
}

function PulseFallbackChart({
  changesDaily,
  incidentsDaily,
  timezone,
}: {
  changesDaily: { date: string; action: number; workflow: number; config: number; failed: number }[] | undefined;
  incidentsDaily: { date: string; p1: number; p2: number; p3: number; p4: number }[] | undefined;
  timezone: string | undefined;
}) {
  const { t } = useTranslation('home');
  const bodyRef = useRef<HTMLDivElement>(null);
  const [chartHeight, setChartHeight] = useState(210);
  useEffect(() => {
    const el = bodyRef.current;
    if (!el || typeof ResizeObserver === 'undefined') return;
    const measure = () => {
      const next = Math.floor(el.getBoundingClientRect().height - 16);
      if (next > 0) setChartHeight(Math.max(180, Math.min(360, next)));
    };
    measure();
    const observer = new ResizeObserver(measure);
    observer.observe(el);
    return () => observer.disconnect();
  }, []);
  const { dates, series } = useMemo(() => {
    const dateSet = new Set<string>();
    for (const d of changesDaily ?? []) dateSet.add(d.date);
    for (const d of incidentsDaily ?? []) dateSet.add(d.date);
    const ordered = [...dateSet].sort();
    const changeByDate = new Map((changesDaily ?? []).map(d => [d.date, d]));
    const incByDate = new Map((incidentsDaily ?? []).map(d => [d.date, d]));
    const nextSeries: TrendSeries[] = [];
    if (changesDaily?.length) {
      nextSeries.push(
        { name: t('charts.series.action'), type: 'bar', aggregate: 'sum', stack: 'chg', tone: 'accent', data: ordered.map(d => changeByDate.get(d)?.action ?? null) },
        { name: t('charts.series.workflow'), type: 'bar', aggregate: 'sum', stack: 'chg', tone: 'info', data: ordered.map(d => changeByDate.get(d)?.workflow ?? null) },
        { name: t('charts.series.config'), type: 'bar', aggregate: 'sum', stack: 'chg', tone: 'neutral', data: ordered.map(d => changeByDate.get(d)?.config ?? null) },
      );
    }
    if (incidentsDaily?.length) {
      nextSeries.push({
        name: t('dashboard.incidentsAxis'),
        type: 'line',
        aggregate: 'sum',
        yAxisIndex: changesDaily?.length ? 1 : 0,
        tone: 'bad',
        showSymbol: true,
        lineWidth: 2,
        data: ordered.map(d => {
          const item = incByDate.get(d);
          return item ? item.p1 + item.p2 + item.p3 + item.p4 : null;
        }),
      });
    }
    return {
      dates: ordered.map(d => (d.length >= 10 ? d.slice(5) : d)),
      series: nextSeries,
    };
  }, [changesDaily, incidentsDaily, t]);

  return (
    <div className="flex h-full min-h-0 flex-1 flex-col">
      <header className="flex min-h-[clamp(45px,5.9vh,57px)] flex-wrap items-center justify-between gap-x-3 gap-y-1 border-b border-line px-4 py-2">
        <h2 className="text-sm font-semibold">{t('dashboard.changesFallbackTitle')}</h2>
        <span className="truncate text-xs text-muted" title={timezone}>{t('dashboard.noTrafficFallback')}</span>
      </header>
      <div ref={bodyRef} className="min-h-0 flex-1 px-3 py-2">
        <TrendComboChart
          sourceKey="home-pulse-fallback"
          ariaLabel={t('dashboard.changesFallbackTitle')}
          dates={dates}
          series={series}
          yAxis={changesDaily?.length && incidentsDaily?.length
            ? [{ name: t('dashboard.changesAxis'), minInterval: 1 }, { name: t('dashboard.incidentsAxis'), minInterval: 1 }]
            : [{ minInterval: 1 }]}
          height={chartHeight}
          syncGroup="home-pulse"
          showTableToggle={false}
        />
      </div>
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

function IncidentList({ status, retry, daily }: {
  status: Situation; retry: () => void; daily?: IncidentDailyPoint[];
}) {
  const { t } = useTranslation('home');
  const { active, state, alerts } = status;
  const items = [...(active?.items ?? [])].sort(byPriority);
  const history = useMemo(() => {
    if (state !== 'empty' || !daily?.length) return null;
    const series: TrendSeries[] = [
      { name: 'P1', type: 'bar', aggregate: 'sum', stack: 'sev', tone: 'bad', data: daily.map(d => d.p1) },
      { name: 'P2', type: 'bar', aggregate: 'sum', stack: 'sev', tone: 'warn', data: daily.map(d => d.p2) },
      { name: 'P3', type: 'bar', aggregate: 'sum', stack: 'sev', tone: 'info', data: daily.map(d => d.p3) },
      { name: 'P4', type: 'bar', aggregate: 'sum', stack: 'sev', tone: 'neutral', data: daily.map(d => d.p4) },
    ];
    return {
      dates: daily.map(d => d.date.slice(5)),
      series: series.filter(line => line.data.some(v => v != null && v > 0)),
    };
  }, [state, daily]);
  const warning = status.stale ? t('coverage.stale') : active?.findings_state === 'error' ? t('incidents.findingsFailed')
    : items.length && status.limited ? t('notes.partial') : undefined;
  return (
    <HomePanel title={t('incidents.title')} count={active?.total} className="dashboard-panel"
      warning={warning} action={state !== 'denied' && <More to="/incidents" label={t('incidents.all')} />}>
      <div className="dashboard-list ui-scroll">
        {items.length ? items.map((item, index) => (
          <Incident key={item.id} item={item} primary={index === 0 && !status.stale} />
        )) : history?.series.length ? (
          <div className="px-4 py-2">
            <div role="status" className="mb-2 flex items-center gap-2 text-xs text-muted">
              <StatusDot tone="ok" size="xs" />{t('coverage.empty')}
            </div>
            <TrendComboChart
              sourceKey="home-new-incidents-7d"
              title={t('dashboard.newIncidentsWeek')}
              ariaLabel={t('dashboard.newIncidentsWeek')}
              dates={history.dates}
              series={history.series}
              yAxis={[{ minInterval: 1 }]}
              height={145}
            />
          </div>
        ) : state === 'loading' ? <SkeletonRows rows={2} lead /> : (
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
  const viewer = role !== 'admin' && role !== 'operator';
  const todo = useHomeTodo(!viewer);
  const pending = !viewer && !todo.isError && todo.data?.actionable_total;
  const assets = useHomeAssets();
  const incidents = useHomeIncidents();
  const incidentSummary = useIncidentSummary(7);
  const changes = useHomeChanges();
  const restarts = useRestartSummary(24);
  const securityOverview = useSecurityOverview();
  const components = useComponents();
  const ingest = useIngestStatus();
  const status = situation(incidents, components, ingest, assets);
  const { range, seconds, setSeconds, refresh } = useTimeRange();
  useAutoRefresh(refresh, 30);
  const services = useQuery({ ...servicePageQuery(range, filters), placeholderData: keepPreviousData });
  const page = services.data;
  const config = useTelemetryConfig();
  const traceMetrics = page?.trace_metrics ?? config.data?.trace_metrics;
  const changesSummary = useHomeChangesSummary(7, timezone, Boolean(timezone) && !traceMetrics && !config.isPending);
  const traffic = useTraffic(range, traceMetrics);
  const ok = components.data?.filter(item => item.status === 'ok').length;
  const total = components.data?.length;
  const failed = traffic.failed || traffic.partial || services.isError || assets.isError || status.stale || incidents.isError || incidentSummary.isError
    || components.isError || status.assetGap || status.state === 'failed';
  const updated = status.active && (status.active.lastSuccessAt ?? incidents.dataUpdatedAt);
  const reload = () => {
    refresh();
    for (const query of [assets, incidents, incidentSummary, changes, restarts, securityOverview, components, ingest]) {
      void query.refetch();
    }
    if (Boolean(timezone) && !traceMetrics && !config.isPending) void changesSummary.refetch();
    if (config.isError) void config.refetch();
  };

  const activeItems = status.active?.items ?? [];
  const awaitingItems = activeItems.filter(item => item.finding?.status === 'awaiting_review');
  const byInvestigation = incidentSummary.isError ? undefined : incidentSummary.data?.by_investigation_status;
  const reviewCount = byInvestigation ? byInvestigation.awaiting_review ?? 0 : null;
  const reviewHref = awaitingItems[0] ? `/incidents/${awaitingItems[0].id}#investigation` : '/incidents';

  const approvalsSource = todo.data?.sources?.find(s => s.name === 'approvals');
  const approvalsCount = approvalsSource?.state === 'ok' ? approvalsSource.total : null;

  const abnormalRestarts = useMemo(
    () => (restarts.data?.objects ?? []).filter(obj => obj.abnormal > 0),
    [restarts.data?.objects],
  );
  const restartsCount = restarts.data ? abnormalRestarts.length : null;
  const firstRestart = abnormalRestarts[0];
  const restartsHref = firstRestart?.last?.incident_id
    ? `/incidents/${firstRestart.last.incident_id}`
    : firstRestart?.device_id
      ? `/devices/hosts/${firstRestart.device_id}`
      : '/devices?health=abnormal';

  const secOpen = securityOverview.data?.open;
  const securityHigh = secOpen ? secOpen.critical + secOpen.high : null;
  const securityHref = secOpen?.critical
    ? '/security?level=critical'
    : secOpen?.high
      ? '/security?level=high'
      : '/security';

  const rpsSeries = traffic.series?.rps ?? [];
  const hasTrafficPoints = rpsSeries.some(([, v]) => v != null);
  const usePulseFallback = !traceMetrics && !traffic.loading && !hasTrafficPoints && !traffic.failed && !traffic.partial
    && Boolean(changesSummary.data?.daily?.length || incidentSummary.data?.daily?.length);

  const { markAreas, markPoints, longFaults } = useMemo(() => {
    const { areas, faults, faultPoints } = partitionIncidentMarks(rpsSeries, activeItems, t('dashboard.markIncident'));
    const pts: MetricMarkPoint[] = [...faultPoints];
    if (rpsSeries.length >= 2) {
      const winStart = rpsSeries[0][0];
      const winEnd = rpsSeries[rpsSeries.length - 1][0];
      for (const ch of (changes.data?.items ?? []).slice(0, 12)) {
        const atMs = Date.parse(ch.at);
        if (!Number.isFinite(atMs) || atMs < winStart || atMs > winEnd) continue;
        const index = nearestIndex(rpsSeries, atMs);
        if (index < 0) continue;
        pts.push({
          index,
          label: t('dashboard.markChange'),
          detail: ch.subject || ch.action,
          tone: ch.status === 'failed' ? 'bad' : 'accent',
        });
        if (pts.length >= 4) break;
      }
      for (const obj of abnormalRestarts.slice(0, 6)) {
        const rawAt = obj.last?.up_at || obj.last?.down_at;
        const atMs = rawAt ? Date.parse(rawAt) : NaN;
        if (!Number.isFinite(atMs) || atMs < winStart || atMs > winEnd) continue;
        const index = nearestIndex(rpsSeries, atMs);
        if (index < 0) continue;
        pts.push({
          index,
          label: t('dashboard.markRestart'),
          detail: obj.name,
          tone: 'warn',
        });
        if (pts.length >= 7) break;
      }
    }
    return { markAreas: areas, markPoints: pts, longFaults: faults };
  }, [rpsSeries, activeItems, changes.data?.items, abnormalRestarts, t]);

  return (
    <div className="dashboard-viewport home-enter min-h-full">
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
        <Metrics
          traffic={traffic}
          status={status}
          reviewCount={reviewCount}
          reviewHref={reviewHref}
          approvalsCount={approvalsCount}
          restartsCount={restartsCount}
          restartsHref={restartsHref}
          securityHigh={securityHigh}
          securityHref={securityHref}
          viewer={viewer}
        />
        <div className="dashboard-pair">
          <section className="dashboard-chart">
            {usePulseFallback ? (
              <PulseFallbackChart
                changesDaily={changesSummary.data?.daily}
                incidentsDaily={incidentSummary.data?.daily}
                timezone={timezone}
              />
            ) : (
              <>
                <TrafficChart
                  traffic={traffic}
                  title={t('dashboard.traffic')}
                  syncGroup="home-pulse"
                  markAreas={markAreas}
                  markPoints={markPoints}
                />
                {longFaults.length > 0 && hasTrafficPoints && (
                  <div className="dashboard-fault-overlay" aria-hidden={false}>
                    {longFaults.map(fault => (
                      <div
                        key={fault.id}
                        className="dashboard-fault-span"
                        data-tone={fault.tone}
                        style={{ left: `${(fault.startRatio * 100).toFixed(2)}%` }}
                      >
                        <span aria-hidden className="dashboard-fault-accent" />
                        <span aria-hidden className="dashboard-fault-hairline" />
                      </div>
                    ))}
                    <div className="dashboard-fault-pills">
                      {longFaults.map(fault => (
                        <Link
                          key={fault.id}
                          to={`/incidents/${fault.id}`}
                          className="dashboard-fault-pill"
                          data-tone={fault.tone}
                        >
                          <StatusDot tone={fault.tone} size="xs" />
                          <span>{fault.label}</span>
                        </Link>
                      ))}
                    </div>
                  </div>
                )}
              </>
            )}
          </section>
          <IncidentList status={status} daily={incidentSummary.isError ? undefined : incidentSummary.data?.daily} retry={() => void incidents.refetch()} />
        </div>
        <div className="dashboard-pair dashboard-pair-bottom">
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
