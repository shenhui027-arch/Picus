import { keepPreviousData, useQuery } from '@tanstack/react-query';
import { ChevronRight } from 'lucide-react';
import { useTranslation } from 'react-i18next';
import { Link } from 'react-router';
import { canVisitPath } from '../../app/nav';
import type { NavCountEntry } from '../../app/navApi';
import { api } from '../../lib/api';
import { useMe, useTimezone } from '../../lib/session';
import { Ago, Badge, BlockError, gridRow, LegendItem, Meter, StackBar, StatusDot, TagCell, Tooltip, type ChartSegment, type PanelHeight, type PanelHeightBreak, type Tone } from '../../ui';
import { cx } from '../../ui/cx';
import { endpointText, type Device, type Liveness, type MiddlewareInstance } from '../devices/api';
import { LivenessBadge } from '../devices/blocks';
import { currentMetrics, DeviceStatus } from '../devices/status';
import type { Change } from '../home/api';
import { CardSummary, HomePanel, panelLink, SkeletonRows, useAuditActionName } from '../home/parts';
import { type Finding, type Level } from '../security/api';
import { allRuleNamespaces, LevelBadge, useRuleText } from '../security/parts';
import { typeName } from '../topology/format';

const hostHealthRank: Record<Device['health'], number> = {
  offline: 0,
  warn: 1,
  ok: 2,
};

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
  return `${Math.round(valid.reduce((sum, v) => sum + v, 0) / valid.length)}%`;
}

function HostsOverviewPanel({
  items,
  loading,
  error,
  onRetry,
  scrollHeight,
  scrollAt,
  className,
}: {
  items: Device[];
  loading: boolean;
  error?: boolean;
  onRetry?: () => void;
  scrollHeight?: PanelHeight;
  scrollAt?: PanelHeightBreak;
  className?: string;
}) {
  const { t } = useTranslation(['common', 'devices']);
  const timezone = useTimezone();

  if (loading) {
    return (
      <HomePanel title={t('overview.dashboard.hostsTitle')} scrollHeight={scrollHeight} scrollAt={scrollAt} className={className}>
        <SkeletonRows rows={3} />
      </HomePanel>
    );
  }
  if (error && items.length === 0) {
    return (
      <HomePanel title={t('overview.dashboard.hostsTitle')} scrollHeight={scrollHeight} scrollAt={scrollAt} className={className}>
        <BlockError message={t('loadFailed')} onRetry={onRetry} />
      </HomePanel>
    );
  }
  if (items.length === 0) return null;

  const abnormal = items.filter(device => device.health !== 'ok').length;
  const online = items.filter(device => device.health !== 'offline').length;
  const sorted = [...items]
    .sort((a, b) => {
      const rank = hostHealthRank[a.health] - hostHealthRank[b.health];
      return rank !== 0 ? rank : a.name.localeCompare(b.name);
    })
    .slice(0, 30);

  const hostMetrics = items.map(device => currentMetrics(device));
  const avgCpu = averagePercent(hostMetrics.map(m => m?.cpu_percent));
  const avgMem = averagePercent(hostMetrics.map(m => m?.memory_percent));
  const avgDisk = averagePercent(hostMetrics.map(m => m?.disk_percent));

  return (
    <HomePanel
      title={t('overview.dashboard.hostsTitle')}
      count={items.length}
      scrollHeight={scrollHeight}
      scrollAt={scrollAt}
      className={className}
      action={
        <span className="flex items-center gap-3">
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
      <ul className="grid grid-cols-[auto_minmax(0,1fr)_auto] gap-x-2.5 @[520px]:grid-cols-[auto_minmax(0,1fr)_auto_auto] 2xl:grid-cols-[auto_minmax(0,1fr)_auto_auto_auto]">
        {sorted.map(device => {
          const metrics = currentMetrics(device);
          const waiting = device.health === 'offline' && device.last_seen_at === null;
          return (
            <li key={device.id} className={cx(gridRow, 'border-t border-panel-2 first:border-t-0')}>
              <Link to={`/devices/hosts/${device.id}`} data-quiet-focus className={cx(gridRow, 'motion-fast px-4 py-2.5 text-[13px] transition-colors hover:bg-panel-2/60 focus-visible:bg-panel-2 focus-visible:shadow-[inset_0_0_0_1.5px_var(--color-accent-fg)]')}>
                <StatusDot tone={waiting ? 'neutral' : hostDotTone[device.health]} size="xs" />
                <span className="flex min-w-0 items-baseline gap-2.5">
                  <span className="min-w-0 truncate font-mono font-medium text-fg">{device.name}</span>
                  {device.primary_ip && <span className="hidden shrink-0 font-mono text-xs text-dim 2xl:inline">{device.primary_ip}</span>}
                </span>
                <TagCell>
                  {device.health === 'offline' ? (
                    <Badge tone={waiting ? 'neutral' : 'bad'}>{waiting ? t('devices:status.waiting') : t('devices:status.offline')}</Badge>
                  ) : (
                    <DeviceStatus device={device} />
                  )}
                </TagCell>
                <span className="hidden items-center gap-3 @[520px]:flex">
                  <Meter label={t('overview.dashboard.cpu')} value={metrics?.cpu_percent} />
                  <Meter label={t('overview.dashboard.mem')} value={metrics?.memory_percent} />
                  <Meter label={t('overview.dashboard.disk')} value={metrics?.disk_percent} />
                </span>
                <span className="hidden text-right 2xl:block">
                  {device.last_seen_at && <Ago at={device.last_seen_at} timezone={timezone} className="whitespace-nowrap text-xs tabular-nums text-dim" />}
                </span>
              </Link>
            </li>
          );
        })}
      </ul>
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
          <span className="tabular-nums">{t('overview.dashboard.avgUsage', { cpu: avgCpu, mem: avgMem, disk: avgDisk })}</span>
        </CardSummary>
      ) : null}
    </HomePanel>
  );
}

function SecurityFindingsPanel({
  items,
  total,
  loading,
  error,
  onRetry,
  scrollHeight,
  scrollAt,
  className,
}: {
  items: Finding[];
  total: number;
  loading: boolean;
  error?: boolean;
  onRetry?: () => void;
  scrollHeight?: PanelHeight;
  scrollAt?: PanelHeightBreak;
  className?: string;
}) {
  const { t } = useTranslation(['common', 'security']);
  const timezone = useTimezone();
  const ruleText = useRuleText();

  if (loading) {
    return (
      <HomePanel title={t('overview.dashboard.securityFindingsTitle')} scrollHeight={scrollHeight} scrollAt={scrollAt} className={className}>
        <SkeletonRows rows={3} />
      </HomePanel>
    );
  }
  if (error && items.length === 0) {
    return (
      <HomePanel title={t('overview.dashboard.securityFindingsTitle')} scrollHeight={scrollHeight} scrollAt={scrollAt} className={className}>
        <BlockError message={t('loadFailed')} onRetry={onRetry} />
      </HomePanel>
    );
  }
  if (items.length === 0) return null;

  const sorted = [...items].sort((a, b) => levelRank[a.level] - levelRank[b.level]);
  const highRisk = sorted.filter(f => f.level === 'critical' || f.level === 'high').length;
  const levelSegments: ChartSegment[] = (Object.keys(levelRank) as Level[]).map(level => ({
    value: sorted.filter(f => f.level === level).length,
    color: levelInk[level],
    label: t(`security:level.${level}`),
  }));

  return (
    <HomePanel
      title={t('overview.dashboard.securityFindingsTitle')}
      count={total}
      scrollHeight={scrollHeight}
      scrollAt={scrollAt}
      className={className}
      action={
        <Link to="/security" className={cx(panelLink, 'inline-flex items-center gap-0.5 whitespace-nowrap')}>
          <span>{t('overview.dashboard.allFindings')}</span>
          <ChevronRight size={13} aria-hidden />
        </Link>
      }
    >
      <div className="flex flex-col gap-2 border-b border-panel-2 px-4 py-3">
        <StackBar segments={levelSegments} />
        <div className="flex flex-wrap gap-x-4 gap-y-1">
          {levelSegments.filter(segment => segment.value > 0).map(segment => <LegendItem key={segment.label} segment={segment} />)}
        </div>
      </div>
      <ul className="grid grid-cols-[auto_minmax(0,1fr)_auto] gap-x-2.5">
        {sorted.map(finding => {
          const text = ruleText(finding.rule_id, finding.category);
          return (
            <li key={finding.id} className={cx(gridRow, 'border-t border-panel-2 first:border-t-0')}>
              <Link to={`/security?finding=${finding.id}`} data-quiet-focus className={cx(gridRow, 'items-start', 'motion-fast px-4 py-2.5 text-[13px] transition-colors hover:bg-panel-2/60 focus-visible:bg-panel-2 focus-visible:shadow-[inset_0_0_0_1.5px_var(--color-accent-fg)]')}>
                <span className="pt-0.5">
                  <TagCell>
                    <LevelBadge level={finding.level} />
                  </TagCell>
                </span>
                <span className="min-w-0">
                  <span className="flex items-baseline gap-2">
                    <span className="min-w-0 truncate font-medium text-fg">{text.title}</span>
                    {finding.device_name && (
                      <span className="shrink-0 font-mono text-xs text-muted">{finding.device_name}</span>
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
      {total > sorted.length ? (
        <CardSummary>
          <span className="tabular-nums">{t('overview.dashboard.listTruncated', { shown: sorted.length, total })}</span>
        </CardSummary>
      ) : sorted.length <= 4 ? (
        <CardSummary>
          <span className="tabular-nums">{t('overview.dashboard.findingsSummary', { total })}</span>
          {highRisk > 0 && (
            <span className="tabular-nums text-warn">{t('overview.dashboard.findingsHighRisk', { count: highRisk })}</span>
          )}
        </CardSummary>
      ) : null}
    </HomePanel>
  );
}

function MiddlewareOverviewPanel({
  items,
  total,
  loading,
  error,
  onRetry,
  scrollHeight,
  scrollAt,
  className,
}: {
  items: MiddlewareInstance[];
  total: number;
  loading: boolean;
  error?: boolean;
  onRetry?: () => void;
  scrollHeight?: PanelHeight;
  scrollAt?: PanelHeightBreak;
  className?: string;
}) {
  const { t } = useTranslation(['common', 'topology']);

  if (loading) {
    return (
      <HomePanel title={t('common:overview.dashboard.middlewareTitle')} scrollHeight={scrollHeight} scrollAt={scrollAt} className={className}>
        <SkeletonRows rows={3} />
      </HomePanel>
    );
  }
  if (error && items.length === 0) {
    return (
      <HomePanel title={t('common:overview.dashboard.middlewareTitle')} scrollHeight={scrollHeight} scrollAt={scrollAt} className={className}>
        <BlockError message={t('common:loadFailed')} onRetry={onRetry} />
      </HomePanel>
    );
  }
  if (items.length === 0) return null;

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
    <HomePanel
      title={t('common:overview.dashboard.middlewareTitle')}
      count={total}
      scrollHeight={scrollHeight}
      scrollAt={scrollAt}
      className={className}
      action={
        <Link to="/devices/middleware" className={cx(panelLink, 'inline-flex items-center gap-0.5 whitespace-nowrap')}>
          <span>{t('common:overview.dashboard.allMiddleware')}</span>
          <ChevronRight size={13} aria-hidden />
        </Link>
      }
    >
      <ul className="grid grid-cols-[auto_minmax(0,1fr)_auto_auto] gap-x-2.5 sm:grid-cols-[auto_minmax(0,1fr)_auto_auto_auto]">
        {sorted.map(item => {
          const endpoint = item.address || (item.peer_endpoints ?? []).map(endpointText)[0] || '';
          const dependents = item.dependents?.length ?? 0;
          return (
            <li key={item.id} className={cx(gridRow, 'border-t border-panel-2 first:border-t-0')}>
              <Link to={`/devices/middleware/${item.id}`} data-quiet-focus className={cx(gridRow, 'motion-fast px-4 py-2.5 text-[13px] transition-colors hover:bg-panel-2/60 focus-visible:bg-panel-2 focus-visible:shadow-[inset_0_0_0_1.5px_var(--color-accent-fg)]')}>
                <StatusDot tone={livenessDotTone[item.liveness]} size="xs" />
                <span className="flex min-w-0 items-center gap-2">
                  <span className="min-w-0 truncate font-mono font-medium text-fg">{item.name}</span>
                  <span className="shrink-0 rounded bg-panel-2 px-1.5 text-[11px] font-medium leading-4 text-muted">
                    {typeName(item.kind, item.subtype)}
                  </span>
                </span>
                <span className="max-w-[140px] truncate font-mono text-xs">
                  {item.host?.name ? <span className="text-muted">{item.host.name}</span> : <span className="text-dim">{endpoint}</span>}
                </span>
                <span className="hidden whitespace-nowrap text-xs text-dim sm:block">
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
    </HomePanel>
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
  scrollHeight,
  scrollAt,
  className,
}: {
  changes: Change[];
  scrollHeight?: PanelHeight;
  scrollAt?: PanelHeightBreak;
  className?: string;
}) {
  const { t } = useTranslation(['common', 'home']);
  const timezone = useTimezone();
  const auditActionName = useAuditActionName();
  const role = useMe().data?.role;

  if (changes.length === 0) return null;

  return (
    <HomePanel title={t('common:overview.dashboard.recentAssetChanges')} scrollHeight={scrollHeight} scrollAt={scrollAt} className={className}>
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
              <span aria-hidden className="relative flex w-1.5 shrink-0 justify-center">
                <span className="absolute -bottom-2 -top-2 w-px bg-line group-first:top-2 group-last:bottom-auto group-last:h-3.5" />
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
                  className="motion-fast flex px-4 py-1.5 transition-colors hover:bg-panel-2/60 focus-visible:bg-panel-2 focus-visible:shadow-[inset_0_0_0_1.5px_var(--color-accent-fg)]"
                >
                  {row}
                </Link>
              ) : (
                <div className="flex px-4 py-1.5">{row}</div>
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
    </HomePanel>
  );
}

export function AssetsDashboard({
  countItems,
  changes,
}: {
  countItems: Record<string, NavCountEntry>;
  changes: Change[] | null | undefined;
}) {
  // Every namespace the panels below use loads here, in one wait: a panel suspending on its own words can freeze a cold load.
  useTranslation(['common', 'home', 'topology', 'security', 'devices', ...allRuleNamespaces]);
  const hasHosts = countItems.devices?.state === 'ok' && (countItems.devices.counts?.hosts ?? 0) > 0;
  const hasMiddleware = countItems.devices?.state === 'ok' && (countItems.devices.counts?.middleware ?? 0) > 0;
  const hasSecurity = countItems.security?.state === 'ok' && (countItems.security.counts?.total ?? 0) > 0;

  const devicesQuery = useQuery({
    queryKey: ['devices'],
    queryFn: () => api<{ items: Device[]; total: number }>('/devices'),
    enabled: hasHosts,
    refetchInterval: 10_000,
  });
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
  const hostsLoading = hasHosts && devicesQuery.isPending && !devicesQuery.data;
  const hostsError = hasHosts && devicesQuery.isError && !devicesQuery.data;
  const showHosts = hostsLoading || hostsError || (hasHosts && hostItems.length > 0);

  const middlewareItems = middlewareQuery.data?.items ?? [];
  const middlewareLoading = hasMiddleware && middlewareQuery.isPending && !middlewareQuery.data;
  const middlewareError = hasMiddleware && middlewareQuery.isError && !middlewareQuery.data;
  const showMiddleware = middlewareLoading || middlewareError || (hasMiddleware && middlewareItems.length > 0);

  const findingItems = findingsQuery.data?.items ?? [];
  const findingsLoading = hasSecurity && findingsQuery.isPending && !findingsQuery.data;
  const findingsError = hasSecurity && findingsQuery.isError && !findingsQuery.data;
  const showSecurity = findingsLoading || findingsError || (hasSecurity && findingItems.length > 0);

  const showChanges = assetChanges.length > 0;

  const panelCount = [showSecurity, showHosts, showMiddleware, showChanges].filter(Boolean).length;
  if (panelCount === 0) return null;

  const spanLast = panelCount === 3;
  const lastPanelKey = showChanges ? 'changes' : showMiddleware ? 'middleware' : showHosts ? 'hosts' : 'security';
  const isFullRow = (key: string) => panelCount === 1 || (spanLast && lastPanelKey === key);

  return (
    <div
      className={cx(
        'grid grid-cols-1 gap-4 xl:h-full xl:min-h-[320px]',
        panelCount > 1 && 'xl:grid-cols-2',
        panelCount > 2 ? 'xl:grid-rows-[repeat(2,minmax(0,1fr))]' : 'xl:grid-rows-[minmax(0,1fr)]',
      )}
    >
      {showSecurity && (
        <SecurityFindingsPanel
          items={findingItems}
          total={findingsQuery.data?.total ?? findingItems.length}
          loading={findingsLoading}
          error={findingsError}
          onRetry={() => void findingsQuery.refetch()}
          scrollHeight="fill"
          scrollAt={isFullRow('security') ? 'max' : 'xl'}
          className={spanLast && lastPanelKey === 'security' ? 'xl:col-span-2' : undefined}
        />
      )}
      {showHosts && (
        <HostsOverviewPanel
          items={hostItems}
          loading={hostsLoading}
          error={hostsError}
          onRetry={() => void devicesQuery.refetch()}
          scrollHeight="fill"
          scrollAt={isFullRow('hosts') ? 'max' : 'xl'}
          className={spanLast && lastPanelKey === 'hosts' ? 'xl:col-span-2' : undefined}
        />
      )}
      {showMiddleware && (
        <MiddlewareOverviewPanel
          items={middlewareItems}
          total={middlewareQuery.data?.total ?? middlewareItems.length}
          loading={middlewareLoading}
          error={middlewareError}
          onRetry={() => void middlewareQuery.refetch()}
          scrollHeight="fill"
          scrollAt={isFullRow('middleware') ? 'max' : 'xl'}
          className={spanLast && lastPanelKey === 'middleware' ? 'xl:col-span-2' : undefined}
        />
      )}
      {showChanges && (
        <AssetChangesPanel
          changes={assetChanges}
          scrollHeight="fill"
          scrollAt={isFullRow('changes') ? 'max' : 'xl'}
          className={spanLast && lastPanelKey === 'changes' ? 'xl:col-span-2' : undefined}
        />
      )}
    </div>
  );
}
