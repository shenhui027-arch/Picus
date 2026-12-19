import { keepPreviousData, useQuery } from '@tanstack/react-query';
import { BarChart3, ChevronDown, ChevronRight, ChevronUp } from 'lucide-react';
import { useMemo, useState } from 'react';
import { useTranslation } from 'react-i18next';
import { Link, useNavigate } from 'react-router';
import { canVisitPath } from '../../app/nav';
import type { NavCountEntry } from '../../app/navApi';
import { api } from '../../lib/api';
import { formatPercent } from '../../lib/format';
import { useMe, useTimezone } from '../../lib/session';
import { Ago, Badge, Button, Donut, gridRow, HorizontalBarChart, LegendItem, Meter, QuadrantScatterChart, ScrollFade, StackBar, StatusDot, TagCell, Tooltip, type BubblePoint, type ChartSegment, type Tone } from '../../ui';
import { ChartWorkspace } from '../../ui/chart/ChartWorkspace';
import { cx } from '../../ui/cx';
import { OverviewPanel } from './OverviewPanel';
import { endpointText, useDevices, type Device, type Liveness, type MiddlewareInstance } from '../devices/api';
import { LivenessBadge } from '../devices/blocks';
import { buildHostResourceBuckets, groupHostPlatforms } from '../devices/resourceBuckets';
import { currentMetrics, DeviceStatus } from '../devices/status';
import type { Change } from '../home/api';
import { CardSummary, panelLink, useAuditActionName } from '../home/parts';
import { type Finding, type Level } from '../security/api';
import { allRuleNamespaces, LevelBadge, useRuleText } from '../security/parts';
import { nodeDisplayName, typeName } from '../topology/format';

const hostHealthRank: Record<Device['health'], number> = {
  warn: 0,
  offline: 1,
  ok: 2,
};

function peakUsage(device: Device): number {
  const m = currentMetrics(device);
  if (!m) return -1;
  let peak = -1;
  for (const val of [m.cpu_percent, m.memory_percent, m.disk_percent]) {
    if (val !== null && val !== undefined && Number.isFinite(val) && val > peak) peak = val;
  }
  return peak;
}

const hostDotTone: Record<Device['health'], Tone> = {
  offline: 'bad',
  warn: 'warn',
  ok: 'ok',
};

const levelRank: Record<Level, number> = {
  critical: 0,
  high: 1,
  medium: 2,
  low: 3,
};

const livenessRank: Record<Liveness, number> = {
  down: 0,
  unknown: 1,
  up: 2,
};

const livenessDotTone: Record<Liveness, Tone> = {
  down: 'bad',
  unknown: 'neutral',
  up: 'ok',
};

const assetChangePrefixes = [
  'host.',
  'middleware.',
  'edge.',
  'device.',
  'kube.',
  'cluster.',
  'security.',
  'hostsec.',
  'terminal.',
];

// Match LevelBadge tones in security/parts.tsx.
const levelInk: Record<Level, string> = {
  critical: 'var(--color-bad)',
  high: 'var(--color-warn)',
  medium: 'var(--color-info)',
  low: 'var(--color-line-strong)',
};

function averagePercent(values: (number | null | undefined)[]): string {
  const valid = values.filter((v): v is number => v !== null && v !== undefined && Number.isFinite(v));
  if (valid.length === 0) return '—';
  return formatPercent(valid.reduce((sum, v) => sum + v, 0) / valid.length, 'percent');
}

function HostsOverviewPanel({
  items,
  loading,
  error,
  onRetry,
}: {
  items: Device[];
  loading: boolean;
  error?: boolean;
  onRetry?: () => void;
}) {
  const { t } = useTranslation(['common', 'devices']);
  const navigate = useNavigate();
  const timezone = useTimezone();
  const [chartsOpen, setChartsOpen] = useState(false);

  const abnormal = items.filter(device => device.health !== 'ok').length;
  const online = items.filter(device => device.health !== 'offline').length;
  const sorted = [...items]
    .sort((a, b) => {
      const rank = hostHealthRank[a.health] - hostHealthRank[b.health];
      if (rank !== 0) return rank;
      if (a.health === 'offline' && b.health === 'offline') {
        const aWaiting = a.last_seen_at === null ? 1 : 0;
        const bWaiting = b.last_seen_at === null ? 1 : 0;
        if (aWaiting !== bWaiting) return aWaiting - bWaiting;
      }
      const peakDiff = peakUsage(b) - peakUsage(a);
      if (peakDiff !== 0) return peakDiff;
      return a.name.localeCompare(b.name);
    })
    .slice(0, 30);

  const hostMetrics = items.map(device => currentMetrics(device));
  const avgCpu = averagePercent(hostMetrics.map(m => m?.cpu_percent));
  const avgMem = averagePercent(hostMetrics.map(m => m?.memory_percent));
  const avgDisk = averagePercent(hostMetrics.map(m => m?.disk_percent));

  const resourceDist = useMemo(() => buildHostResourceBuckets(items), [items]);
  const resourceStackedSeries = useMemo(() => [
    { name: t('devices:overview.buckets.lt50'), tone: 'ok' as const },
    { name: t('devices:overview.buckets.mid'), tone: 'info' as const },
    { name: t('devices:overview.buckets.warn'), tone: 'warn' as const },
    { name: t('devices:overview.buckets.high'), tone: 'bad' as const },
  ], [t]);
  const resourceBarItems = useMemo(() => [
    { key: 'cpu', label: t('devices:columns.cpu'), values: [resourceDist.cpu.lt50, resourceDist.cpu.mid, resourceDist.cpu.warn, resourceDist.cpu.high] },
    { key: 'memory', label: t('devices:columns.memory'), values: [resourceDist.memory.lt50, resourceDist.memory.mid, resourceDist.memory.warn, resourceDist.memory.high] },
    { key: 'disk', label: t('devices:columns.disk'), values: [resourceDist.disk.lt50, resourceDist.disk.mid, resourceDist.disk.warn, resourceDist.disk.high] },
  ], [resourceDist, t]);

  const platformSlices = useMemo(() => groupHostPlatforms(
    items,
    t('devices:overview.platformOther'),
    rt => t(`devices:edgeRuntime.${rt}`, { defaultValue: rt }),
  ), [items, t]);
  const singlePlatform = platformSlices.length <= 1;
  const platformPalette = ['var(--color-series-1)', 'var(--color-series-2)', 'var(--color-series-3)', 'var(--color-series-4)', 'var(--color-line-strong)'];
  const platformSegments: ChartSegment[] = platformSlices.map((slice, idx) => ({
    value: slice.count,
    // Keep a single-platform ring calm and neutral instead of a loud solid accent halo.
    color: singlePlatform ? 'var(--color-line-strong)' : platformPalette[idx % platformPalette.length],
    label: slice.label,
  }));

  const { points, missingCount } = useMemo(() => {
    const pts: BubblePoint[] = [];
    let missing = 0;
    for (const device of items) {
      const m = currentMetrics(device);
      const cpu = m?.cpu_percent;
      const mem = m?.memory_percent;
      if (cpu === null || cpu === undefined || !Number.isFinite(cpu) || mem === null || mem === undefined || !Number.isFinite(mem)) {
        missing += 1;
        continue;
      }
      const disk = m?.disk_percent;
      const hasDisk = disk !== null && disk !== undefined && Number.isFinite(disk);
      const maxReading = Math.max(cpu, mem, hasDisk ? disk : 0);
      const tone: Tone = maxReading >= 90 ? 'bad' : maxReading >= 75 ? 'warn' : 'ok';
      pts.push({
        key: String(device.id),
        label: device.name,
        x: cpu,
        y: mem,
        size: hasDisk ? Math.max(6, disk) : 6,
        tone,
        detail: `${t('devices:columns.disk')}: ${hasDisk ? formatPercent(disk, 'percent') : '—'}`,
      });
    }
    return { points: pts, missingCount: missing };
  }, [items, t]);

  const hasCharts = resourceDist.hasAny || points.length > 0;
  const showCharts = chartsOpen && hasCharts;

  return (
    <OverviewPanel
      scrollHeight={false}
      className={showCharts ? 'overview-assets-expanded' : undefined}
      loading={loading}
      error={error}
      empty={items.length === 0}
      onRetry={onRetry}
      title={t('overview.dashboard.hostsTitle')}
      count={items.length}
      action={
        <span className="flex flex-wrap items-center gap-x-3 gap-y-1">
          {abnormal > 0 && (
            <Link to="/devices?health=abnormal" className={cx(panelLink, 'inline-flex items-center gap-1 whitespace-nowrap text-bad hover:opacity-80')}>
              <StatusDot tone="bad" size="xs" />
              <span>{t('overview.dashboard.abnormalHosts')}</span>
            </Link>
          )}
          <Link to="/devices" className={cx(panelLink, 'inline-flex items-center gap-0.5 whitespace-nowrap')}>
            <span>{t('overview.dashboard.allHosts')}</span>
            <ChevronRight size={13} aria-hidden />
          </Link>
        </span>
      }
    >
      <div className="shrink-0 border-b border-panel-2 px-4 py-2">
        <div className="flex flex-wrap items-center justify-between gap-x-3 gap-y-1.5">
          <div className="flex min-w-0 flex-wrap items-center gap-x-3 gap-y-1">
            <div className="flex items-center gap-2">
              <Donut
                subject="assets:host-platforms"
                size={26}
                thickness={singlePlatform ? 3.5 : 4}
                segments={platformSegments}
                center={<span className="text-[9px] tabular-nums">{items.length}</span>}
              />
              <span className="sr-only">{t('devices:overview.platformDist')}</span>
            </div>
            <div className="flex min-w-0 flex-wrap gap-x-3 gap-y-0.5">
              {platformSegments.map(seg => <LegendItem key={seg.label} segment={seg} />)}
            </div>
            {missingCount > 0 && (
              <span className="text-xs tabular-nums text-dim">
                {t('devices:overview.missingMetrics', { count: missingCount })}
              </span>
            )}
          </div>
          {hasCharts && (
            <Button size="sm" variant="ghost" aria-expanded={showCharts} onClick={() => setChartsOpen(v => !v)}>
              <BarChart3 size={14} aria-hidden />
              <span>{t('devices:overview.chartsToggle')}</span>
              {showCharts ? <ChevronUp size={14} aria-hidden /> : <ChevronDown size={14} aria-hidden />}
            </Button>
          )}
        </div>
        {showCharts && (
          <div className={cx('mt-2.5 grid gap-4 border-t border-panel-2 pt-3', resourceDist.hasAny && points.length > 0 ? '@[760px]:grid-cols-[minmax(0,1fr)_minmax(0,1.2fr)]' : 'grid-cols-1')}>
            {resourceDist.hasAny && (
              <HorizontalBarChart
                sourceKey="assets-host-resources"
                title={t('devices:overview.resourceDist')}
                ariaLabel={t('devices:overview.resourceDist')}
                items={resourceBarItems}
                stackedSeries={resourceStackedSeries}
                height={188}
              />
            )}
            {points.length > 0 && (
              <ChartWorkspace scope="assets-hosts">
                <QuadrantScatterChart
                  sourceKey="assets-host-quadrant"
                  title={t('devices:overview.quadrantTitle')}
                  ariaLabel={t('devices:overview.quadrantTitle')}
                  hint={t('devices:overview.quadrantHint')}
                  points={points}
                  xName={`${t('devices:columns.cpu')} %`}
                  yName={`${t('devices:columns.memory')} %`}
                  xThreshold={75}
                  yThreshold={75}
                  xThresholdLabel={t('devices:overview.quadrantThreshold75')}
                  yThresholdLabel={t('devices:overview.quadrantThreshold75')}
                  xFormat={v => `${Math.round(v)}%`}
                  yFormat={v => `${Math.round(v)}%`}
                  quadrantLabels={{
                    topLeft: t('devices:overview.quadrantTopLeft'),
                    topRight: t('devices:overview.quadrantTopRight'),
                    bottomLeft: t('devices:overview.quadrantBottomLeft'),
                    bottomRight: t('devices:overview.quadrantBottomRight'),
                  }}
                  height={208}
                  onPointClick={key => void navigate(`/devices/hosts/${key}`)}
                />
              </ChartWorkspace>
            )}
          </div>
        )}
      </div>
      <ScrollFade className="max-h-[320px]">
        <ul className="grid grid-cols-[auto_minmax(0,1fr)_auto] gap-x-2.5 @[520px]:grid-cols-[auto_minmax(0,1fr)_auto_auto] @[680px]:grid-cols-[auto_minmax(0,1fr)_auto_auto_auto]">
          {sorted.map(device => {
            const metrics = currentMetrics(device);
            const waiting = device.health === 'offline' && device.last_seen_at === null;
            return (
              <li key={device.id} className={cx(gridRow, 'border-t border-panel-2 first:border-t-0')}>
                <Link to={`/devices/hosts/${device.id}`} data-quiet-focus className={cx(gridRow, 'overview-row')}>
                  <StatusDot tone={waiting ? 'neutral' : hostDotTone[device.health]} size="xs" />
                  <span className="flex min-w-0 flex-col gap-0.5">
                    <span className="min-w-0 truncate font-mono font-medium text-fg">{device.name}</span>
                    {device.primary_ip && <span className="truncate font-mono text-xs text-dim">{device.primary_ip}</span>}
                  </span>
                  <TagCell>
                    {device.health === 'offline' ? (
                      <Badge tone={waiting ? 'neutral' : 'bad'}>{waiting ? t('devices:status.waiting') : t('devices:status.offline')}</Badge>
                    ) : (
                      <DeviceStatus device={device} />
                    )}
                  </TagCell>
                  {metrics ? (
                    <span className="overview-meters col-span-full mt-1 flex items-center justify-between gap-2 @[520px]:col-auto @[520px]:mt-0">
                      <Meter subject={device.name} label={t('overview.dashboard.cpu')} value={metrics.cpu_percent} />
                      <Meter subject={device.name} label={t('overview.dashboard.mem')} value={metrics.memory_percent} />
                      <Meter subject={device.name} label={t('overview.dashboard.disk')} value={metrics.disk_percent} />
                    </span>
                  ) : (
                    <span className="col-span-full text-xs text-muted @[520px]:col-auto @[520px]:text-right @[680px]:col-span-2">
                      {device.last_seen_at ? <>{t('devices:columns.lastSeen')} <Ago at={device.last_seen_at} timezone={timezone} /></> : t('devices:values.never')}
                    </span>
                  )}
                  {metrics && <span className="hidden text-right @[680px]:block">
                    {device.last_seen_at && <Ago at={device.last_seen_at} timezone={timezone} className="whitespace-nowrap text-xs tabular-nums text-dim" />}
                  </span>}
                </Link>
              </li>
            );
          })}
        </ul>
      </ScrollFade>
      {items.length > sorted.length ? (
        <CardSummary>
          <span className="tabular-nums">{t('overview.dashboard.listTruncated', { shown: sorted.length, total: items.length })}</span>
        </CardSummary>
      ) : sorted.length <= 5 ? (
        <CardSummary>
          <span className="inline-flex items-center gap-1.5">
            <StatusDot tone={abnormal > 0 ? 'warn' : 'ok'} size="xs" />
            <span>
              {abnormal === 0
                ? t('overview.dashboard.hostsSummaryAllOk', { total: items.length })
                : t('overview.dashboard.hostsSummaryPartial', { online, total: items.length, abnormal })}
            </span>
          </span>
          {hostMetrics.some(Boolean) && <span className="tabular-nums">{t('overview.dashboard.avgUsage', { cpu: avgCpu, mem: avgMem, disk: avgDisk })}</span>}
        </CardSummary>
      ) : null}
    </OverviewPanel>
  );
}

function SecurityFindingsPanel({
  items,
  total,
  loading,
  error,
  onRetry,
}: {
  items: Finding[];
  total: number;
  loading: boolean;
  error?: boolean;
  onRetry?: () => void;
}) {
  const { t } = useTranslation(['common', 'security']);
  const timezone = useTimezone();
  const ruleText = useRuleText();

  const sorted = [...items].sort((a, b) => levelRank[a.level] - levelRank[b.level]);
  const highRisk = sorted.filter(f => f.level === 'critical' || f.level === 'high').length;
  const levelSegments: ChartSegment[] = (Object.keys(levelRank) as Level[]).map(level => ({
    value: sorted.filter(f => f.level === level).length,
    color: levelInk[level],
    label: t(`security:level.${level}`),
  }));

  return (
    <OverviewPanel
      scrollHeight="lg"
      loading={loading}
      error={error}
      empty={items.length === 0}
      onRetry={onRetry}
      title={t('overview.dashboard.securityFindingsTitle')}
      count={total}
      action={
        <Link to="/security" className={cx(panelLink, 'inline-flex items-center gap-0.5 whitespace-nowrap')}>
          <span>{t('overview.dashboard.allFindings')}</span>
          <ChevronRight size={13} aria-hidden />
        </Link>
      }
    >
      <div className="flex flex-col gap-2 border-b border-panel-2 px-4 py-3">
        <StackBar subject={t('overview.dashboard.securityFindingsTitle')} segments={levelSegments} />
        <div className="flex flex-wrap gap-x-4 gap-y-1">
          {total > sorted.length && (
            <span className="text-xs tabular-nums text-muted">{t('overview.dashboard.listTruncated', { shown: sorted.length, total })}</span>
          )}
          {levelSegments.filter(segment => segment.value > 0).map(segment => <LegendItem key={segment.label} segment={segment} />)}
        </div>
      </div>
      <ul className="grid grid-cols-[auto_minmax(0,1fr)_auto] gap-x-2.5">
        {sorted.map(finding => {
          const text = ruleText(finding.rule_id, finding.category);
          return (
            <li key={finding.id} className={cx(gridRow, 'border-t border-panel-2 first:border-t-0')}>
              <Link to={`/security?finding=${finding.id}`} data-quiet-focus className={cx(gridRow, 'items-start', 'overview-row')}>
                <span className="pt-0.5">
                  <TagCell>
                    <LevelBadge level={finding.level} />
                  </TagCell>
                </span>
                <span className="min-w-0">
                  <span className="flex min-w-0 flex-col @[480px]:flex-row @[480px]:items-baseline @[480px]:gap-2">
                    <span className="min-w-0 truncate font-medium text-fg">{text.title}</span>
                    {finding.device_name && (
                      <span className="truncate font-mono text-xs text-muted @[480px]:max-w-[38%] @[480px]:shrink-0">{finding.device_name}</span>
                    )}
                  </span>
                  {finding.summary && (
                    <Tooltip content={finding.summary}>
                      <span className="block truncate text-xs text-dim">{finding.summary}</span>
                    </Tooltip>
                  )}
                </span>
                <Ago
                  at={finding.last_seen_at}
                  timezone={timezone}
                  className="whitespace-nowrap pt-0.5 text-right text-xs tabular-nums text-dim"
                />
              </Link>
            </li>
          );
        })}
      </ul>
      {total === sorted.length && sorted.length <= 4 ? (
        <CardSummary>
          <span className="tabular-nums">{t('overview.dashboard.findingsSummary', { total })}</span>
          {highRisk > 0 && (
            <span className="tabular-nums text-warn">{t('overview.dashboard.findingsHighRisk', { count: highRisk })}</span>
          )}
        </CardSummary>
      ) : null}
    </OverviewPanel>
  );
}

function MiddlewareOverviewPanel({
  items,
  total,
  loading,
  error,
  onRetry,
}: {
  items: MiddlewareInstance[];
  total: number;
  loading: boolean;
  error?: boolean;
  onRetry?: () => void;
}) {
  const { t } = useTranslation(['common', 'topology']);

  const sorted = [...items]
    .sort((a, b) => {
      const rank = livenessRank[a.liveness] - livenessRank[b.liveness];
      if (rank !== 0) return rank;
      if (a.stale !== b.stale) return a.stale ? -1 : 1;
      return a.name.localeCompare(b.name);
    })
    .slice(0, 30);

  const up = sorted.filter(item => item.liveness === 'up').length;
  const down = sorted.filter(item => item.liveness === 'down').length;
  const unknown = sorted.length - up - down;

  return (
    <OverviewPanel
      scrollHeight="lg"
      loading={loading}
      error={error}
      empty={items.length === 0}
      onRetry={onRetry}
      title={t('common:overview.dashboard.middlewareTitle')}
      count={total}
      action={
        <Link to="/devices/middleware" className={cx(panelLink, 'inline-flex items-center gap-0.5 whitespace-nowrap')}>
          <span>{t('common:overview.dashboard.allMiddleware')}</span>
          <ChevronRight size={13} aria-hidden />
        </Link>
      }
    >
      <ul className="grid grid-cols-[auto_minmax(0,1fr)_auto] gap-x-2.5 @[560px]:grid-cols-[auto_minmax(0,1fr)_auto_auto]">
        {sorted.map(item => {
          const endpoint = item.address || (item.peer_endpoints ?? []).map(endpointText)[0] || '';
          const dependents = item.dependents?.length ?? 0;
          return (
            <li key={item.id} className={cx(gridRow, 'border-t border-panel-2 first:border-t-0')}>
              <Link to={`/devices/middleware/${item.id}`} data-quiet-focus className={cx(gridRow, 'overview-row')}>
                <StatusDot tone={livenessDotTone[item.liveness]} size="xs" />
                <span className="min-w-0">
                  <span title={nodeDisplayName(item)} className="block truncate font-mono font-medium text-fg">{nodeDisplayName(item)}</span>
                  {!item.display_name && <span className="block truncate text-xs text-muted">
                    {typeName(item.kind, item.subtype)}
                    {(item.host?.name || endpoint) && <span className="ml-2 font-mono text-dim">{item.host?.name || endpoint}</span>}
                  </span>}
                </span>
                <span className="hidden whitespace-nowrap text-xs text-dim @[560px]:block">
                  {dependents > 0 ? t('common:overview.dashboard.dependents', { count: dependents }) : ''}
                </span>
                <span className="justify-self-end">
                  <LivenessBadge liveness={item.liveness} reason={item.liveness_reason} />
                </span>
              </Link>
            </li>
          );
        })}
      </ul>
      {total > sorted.length ? (
        <CardSummary>
          <span className="tabular-nums">{t('common:overview.dashboard.listTruncated', { shown: sorted.length, total })}</span>
        </CardSummary>
      ) : sorted.length <= 5 ? (
        <CardSummary>
          <span className="tabular-nums">{t('common:overview.dashboard.middlewareSummary', { up, down, unknown })}</span>
        </CardSummary>
      ) : null}
    </OverviewPanel>
  );
}

function changeTarget(change: Change, role?: string): string | null {
  if (change.action.startsWith('device.') && change.action !== 'device.remove' && change.id > 0) {
    return `/devices/hosts/${change.id}`;
  }
  if (change.action.startsWith('kube.') && canVisitPath('/kube', role)) return '/kube';
  if ((change.action.startsWith('security.') || change.action.startsWith('hostsec.')) && canVisitPath('/security', role)) {
    return '/security';
  }
  if (change.kind === 'terminal' && canVisitPath('/terminal', role)) return '/terminal';
  return null;
}

function AssetChangesPanel({
  changes,
}: {
  changes: Change[];
}) {
  const { t } = useTranslation(['common', 'home']);
  const timezone = useTimezone();
  const auditActionName = useAuditActionName();
  const role = useMe().data?.role;

  return (
    <OverviewPanel scrollHeight="lg" title={t('common:overview.dashboard.recentAssetChanges')}>
      <ul className="py-1.5">
        {changes.map(change => {
          const to = changeTarget(change, role);
          const label =
            change.kind === 'terminal'
              ? t('home:changes.terminal.window')
              : (auditActionName(change.action) ?? change.action);
          const row = (
            <span className="flex min-w-0 flex-1 items-center gap-2.5">
              <Ago at={change.at} timezone={timezone} className="w-16 shrink-0 truncate text-right text-xs tabular-nums text-dim" />
              <span aria-hidden className="relative flex w-1.5 shrink-0 self-stretch items-center justify-center">
                <span className="absolute -bottom-4 -top-4 w-px bg-line group-first:top-1/2 group-last:bottom-1/2" />
                <StatusDot tone={change.action === 'edge.offline' ? 'warn' : 'neutral'} size="xs" className="relative" />
              </span>
              <span className="min-w-0 flex-1 truncate text-[13px] text-muted">
                <span>{label}</span>
                {change.subject && <span className="ml-1.5 font-mono text-xs text-fg">{change.subject}</span>}
              </span>
            </span>
          );
          return (
            <li key={`${change.kind}:${change.id}:${change.action}:${change.at}`} className="group">
              {to ? (
                <Link
                  to={to}
                  data-quiet-focus
                  className="flex overview-row"
                >
                  {row}
                </Link>
              ) : (
                <div className="flex overview-row">{row}</div>
              )}
            </li>
          );
        })}
      </ul>
      {changes.length <= 5 && (
        <CardSummary>
          <span className="tabular-nums">{t('common:overview.dashboard.changesSummary', { count: changes.length })}</span>
        </CardSummary>
      )}
    </OverviewPanel>
  );
}

export function AssetsDashboard({
  countItems,
  countsPending = false,
  changes,
}: {
  countItems: Record<string, NavCountEntry>;
  countsPending?: boolean;
  changes: Change[] | null | undefined;
}) {
  // Every namespace the panels below use loads here, in one wait: a panel suspending on its own words can freeze a cold load.
  useTranslation(['common', 'home', 'topology', 'security', 'devices', ...allRuleNamespaces]);
  const hasHosts = countsPending || (countItems.devices?.state === 'ok' && (countItems.devices.counts?.hosts ?? 0) > 0);
  const hasMiddleware = countsPending || (countItems.devices?.state === 'ok' && (countItems.devices.counts?.middleware ?? 0) > 0);
  const hasSecurity = countsPending || (countItems.security?.state === 'ok' && (countItems.security.counts?.total ?? 0) > 0);

  const devicesQuery = useDevices(hasHosts);
  const middlewareQuery = useQuery({
    queryKey: ['assets', 'middleware', 'list', '', 1],
    queryFn: () => api<{ items: MiddlewareInstance[] | null; total: number }>('/assets/middleware?page=1&page_size=50'),
    enabled: hasMiddleware,
    refetchInterval: 30_000,
    retry: 1,
    placeholderData: keepPreviousData,
  });
  const findingsQuery = useQuery({
    queryKey: ['host-security', 'findings', 'status=open&limit=20'],
    queryFn: () => api<{ total: number; items: Finding[] }>('/host-security/findings?status=open&limit=20'),
    enabled: hasSecurity,
    placeholderData: keepPreviousData,
  });

  const assetChanges = (changes ?? [])
    .filter(change => assetChangePrefixes.some(prefix => change.action.startsWith(prefix)))
    .slice(0, 20);

  const hostItems = devicesQuery.data?.items ?? [];
  const middlewareItems = middlewareQuery.data?.items ?? [];
  const findingItems = findingsQuery.data?.items ?? [];
  if (!hasSecurity && !hasHosts && !hasMiddleware && !assetChanges.length) return null;

  return (
    <div className="overview-grid overview-assets">
      {hasSecurity && (
        <SecurityFindingsPanel
          items={findingItems}
          total={findingsQuery.data?.total ?? findingItems.length}
          loading={findingsQuery.isPending}
          error={findingsQuery.isError}
          onRetry={() => void findingsQuery.refetch()}
        />
      )}
      {hasHosts && (
        <HostsOverviewPanel
          items={hostItems}
          loading={devicesQuery.isPending}
          error={devicesQuery.isError}
          onRetry={() => void devicesQuery.refetch()}
        />
      )}
      {hasMiddleware && (
        <MiddlewareOverviewPanel
          items={middlewareItems}
          total={middlewareQuery.data?.total ?? middlewareItems.length}
          loading={middlewareQuery.isPending}
          error={middlewareQuery.isError}
          onRetry={() => void middlewareQuery.refetch()}
        />
      )}
      {assetChanges.length > 0 && <AssetChangesPanel changes={assetChanges} />}
    </div>
  );
}
