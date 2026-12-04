import { useIsFetching, useQueryClient } from '@tanstack/react-query';
import type { TFunction } from 'i18next';
import { ArrowRight, RefreshCw } from 'lucide-react';
import { useMemo } from 'react';
import { useTranslation } from 'react-i18next';
import { Link } from 'react-router';
import { canAccessItem, primaryNavItems, type NavGroupKey, type NavItem } from '../../app/nav';
import { useNavCounts, type NavCountEntry, type NavCountState } from '../../app/navApi';
import { useComponents, useMe, type ComponentStatus } from '../../lib/session';
import { Ago, Button, Page, PageHeader, Panel, StatusPill, WarningBanner, type Tone } from '../../ui';
import { useHomeAssets, useHomeChanges, type Asset, type AssetKind, type Change } from '../home/api';
import { useAuditActionName } from '../home/parts';
import { useTimezone } from '../incidents/time';
import { AssetsDashboard } from './AssetsDashboard';
import { AutomationDashboard } from './AutomationDashboard';
import { ObserveDashboard } from './ObserveDashboard';

type OverviewGroup = Exclude<NavGroupKey, 'assistant'>;

const changePrefixesByModule: Record<string, string[]> = {
  devices: ['host.', 'middleware.', 'edge.', 'device.'],
  kube: ['kube.', 'cluster.'],
  security: ['security.', 'hostsec.'],
  terminal: ['terminal.'],
  workflows: ['workflow.'],
  inspections: ['inspection.'],
  approvals: ['approval.', 'action.'],
  skills: ['skill.', 'skills.'],
  mcp: ['mcp.'],
  topology: ['topology.'],
};

const assetKindByModule: Record<string, AssetKind> = {
  devices: 'hosts',
  kube: 'clusters',
  services: 'services',
  topology: 'network',
};

const componentKeysByModule: Record<string, string[]> = {
  explore: ['prometheus', 'loki', 'tempo'],
  services: ['tempo'],
};

const adminSetupModules = new Set(['explore', 'mcp']);

function assetSummaryTone(asset?: Asset): Tone | null {
  if (!asset || asset.state !== 'ok') return null;
  if (asset.bad > 0) return 'bad';
  if (asset.warn > 0) return 'warn';
  if (asset.unknown > asset.total / 2) return 'neutral';
  if (asset.ok === asset.total && asset.total > 0) return 'ok';
  return 'neutral';
}

function moduleBadge(
  item: NavItem,
  entry: NavCountEntry,
  asset: Asset | undefined,
  t: TFunction<'common'>,
): { tone: Tone; label: string } {
  const counts = entry.counts;
  if (item.key === 'services' && counts) {
    const down = counts.down ?? 0;
    const affected = counts.affected ?? 0;
    if (down > 0) return { tone: 'bad', label: t('overview.badges.down', { count: down }) };
    if (affected > 0) return { tone: 'warn', label: t('overview.badges.affected', { count: affected }) };
    return { tone: 'ok', label: t('overview.badges.healthy') };
  }
  if (item.key === 'security' && counts) {
    const highRisk = counts.high_risk ?? 0;
    if (highRisk > 0) return { tone: 'bad', label: t('overview.badges.highRisk', { count: highRisk }) };
    return { tone: 'warn', label: t('overview.badges.findings') };
  }
  if (item.key === 'approvals') {
    return { tone: 'warn', label: t('overview.badges.pending') };
  }
  const assetTone = assetSummaryTone(asset);
  if (assetTone) {
    if (assetTone === 'bad') return { tone: 'bad', label: t('overview.badges.abnormal') };
    if (assetTone === 'warn') return { tone: 'warn', label: t('overview.badges.attention') };
    if (assetTone === 'ok') return { tone: 'ok', label: t('overview.badges.healthy') };
    if (asset && asset.unknown > asset.total / 2) return { tone: 'neutral', label: t('overview.badges.unknownMajority') };
  }
  return { tone: 'ok', label: t('overview.badges.ready') };
}

function latestChangeFor(key: string, changes: Change[] | null | undefined): Change | undefined {
  if (!changes || changes.length === 0) return undefined;
  const prefixes = changePrefixesByModule[key];
  if (!prefixes) return undefined;
  return changes.find(change => prefixes.some(prefix => change.action.startsWith(prefix)));
}

function activeComponentsText(keys: string[] | undefined, components: ComponentStatus[] | undefined): string | null {
  if (!keys || !components) return null;
  const matched = components.filter(c => keys.includes(c.name.toLowerCase()) && c.status === 'ok');
  if (matched.length === 0) return null;
  return matched.map(c => c.name).join(' · ');
}

function setupTargetFor(key: string): string {
  if (key === 'explore') return '/settings/datasources';
  if (key === 'workflows') return '/workflows/new';
  return '';
}

/** One module of the group as a card: its count and health when it has data, otherwise how to get it going. */
function ModuleCard({
  item,
  entry,
  countsFailed,
  asset,
  change,
  connected,
  canConfigure,
  isAdmin,
}: {
  item: NavItem;
  entry: NavCountEntry | undefined;
  countsFailed: boolean;
  asset: Asset | undefined;
  change: Change | undefined;
  connected: string | null;
  canConfigure: boolean;
  isAdmin: boolean;
}) {
  const { t } = useTranslation();
  const auditActionName = useAuditActionName();
  const timezone = useTimezone();
  // No count for it: unknown, or unreadable when the counts themselves failed.
  const state: NavCountState | 'unknown' = entry?.state ?? (countsFailed ? 'error' : 'unknown');
  const counts = entry?.counts ?? {};
  const total = counts.total ?? 0;
  const live = entry !== undefined && state === 'ok' && total > 0;

  const badge: { tone: Tone; label: string } | null = live
    ? moduleBadge(item, entry, asset, t)
    : state === 'error'
      ? { tone: 'bad', label: t('overview.states.error') }
      : state === 'absent'
        ? { tone: 'neutral', label: t('overview.states.absent') }
        : null;

  let detail: string;
  if (live) {
    detail = t(`overview.modules.${item.key}.subtitle`, { defaultValue: '' });
    if (item.key === 'services') {
      const parts: string[] = [];
      if ((counts.down ?? 0) > 0) parts.push(t('overview.metrics.down', { count: counts.down ?? 0 }));
      if ((counts.affected ?? 0) > 0) parts.push(t('overview.metrics.affected', { count: counts.affected ?? 0 }));
      if ((counts.components ?? 0) > 0) parts.push(t('overview.metrics.components', { count: counts.components ?? 0 }));
      if (parts.length > 0) detail = parts.join(' · ');
    } else if (item.key === 'devices') {
      detail = t('overview.metrics.devicesBreakdown', { hosts: counts.hosts ?? 0, middleware: counts.middleware ?? 0 });
    } else if (item.key === 'security') {
      detail = t('overview.metrics.securityBreakdown', { count: counts.high_risk ?? 0 });
    } else if (item.key === 'explore' && connected) {
      detail = connected;
    }
  } else if (item.key === 'services' && state === 'ok' && (counts.components ?? 0) > 0) {
    detail = t('overview.metrics.discoveredComponents', { count: counts.components ?? 0 });
  } else if (state === 'absent') {
    detail = t(`overview.modules.${item.key}.absentHint`, { defaultValue: t('overview.defaultAbsentHint') });
  } else if (state === 'error') {
    detail = t('overview.defaultErrorHint');
  } else if (state === 'ok') {
    detail = t(`overview.modules.${item.key}.emptyHint`, { defaultValue: t('overview.defaultEmptyHint') });
  } else {
    detail = t(`overview.modules.${item.key}.subtitle`, { defaultValue: '' });
  }

  const setupPath = setupTargetFor(item.key);
  const allowSetup = state === 'absent' && (adminSetupModules.has(item.key) ? isAdmin : canConfigure);
  const to = allowSetup && setupPath ? setupPath : item.path;
  const action =
    state === 'absent'
      ? t(allowSetup ? 'overview.actions.connect' : 'overview.actions.view')
      : state === 'ok' && !live && canConfigure && (item.key === 'workflows' || item.key === 'inspections' || item.key === 'mcp')
        ? t('overview.actions.create')
        : t('overview.enter');

  const firstIssue = asset?.issues?.[0];
  const recentLabel = change ? auditActionName(change.action) || change.subject || change.action : '';
  const footer = live && change ? (
    <>
      {recentLabel}
      {change.subject && change.subject !== recentLabel ? ` · ${change.subject}` : ''}
      {' · '}
      <Ago at={change.at} timezone={timezone} />
    </>
  ) : live && firstIssue ? (
    `${t('overview.recentIssue')}: ${firstIssue.name}`
  ) : null;

  const iconTone = !live
    ? 'bg-panel-2/70 text-dim'
    : badge?.tone === 'bad'
      ? 'bg-bad-soft text-bad-text'
      : badge?.tone === 'warn'
        ? 'bg-warn-soft text-warn'
        : 'bg-accent-soft text-accent-text';

  return (
    <Link
      to={to}
      className="group motion-fast flex min-h-[156px] min-w-0 flex-col rounded-xl border border-line bg-panel p-4 transition-[background-color,border-color,transform] hover:-translate-y-px hover:border-line-strong hover:bg-panel-2/40 focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-accent"
    >
      <div className="flex items-start justify-between gap-3">
        <div className="flex min-w-0 items-center gap-2.5">
          <span className={`grid size-8 shrink-0 place-items-center rounded-lg ${iconTone}`}>
            <item.icon size={16} strokeWidth={1.8} aria-hidden />
          </span>
          <span className="truncate text-sm font-semibold text-fg">{t(item.labelKey)}</span>
        </div>
        {badge && <StatusPill tone={badge.tone}>{badge.label}</StatusPill>}
      </div>

      <div className="my-3 flex items-baseline gap-2">
        <span className={`text-[28px] font-semibold leading-none tabular-nums tracking-tight ${live ? 'text-fg' : 'text-dim'}`}>
          {state === 'ok' ? total : '—'}
        </span>
        {state === 'ok' && (
          <span className="text-xs text-dim">{t(`overview.modules.${item.key}.unit`, { defaultValue: t('overview.defaultUnit') })}</span>
        )}
      </div>

      <div className="mt-auto flex flex-col gap-2 border-t border-panel-2 pt-2.5 text-xs">
        {detail && <div className="line-clamp-2 text-muted">{detail}</div>}
        <div className="flex items-center justify-between gap-2 text-dim">
          <span className="min-w-0 truncate">{footer}</span>
          <span className="motion-fast inline-flex shrink-0 items-center gap-1 font-medium text-muted group-hover:translate-x-0.5 group-hover:text-fg">
            {action}
            <ArrowRight size={13} aria-hidden />
          </span>
        </div>
      </div>
    </Link>
  );
}

export function GroupOverviewPage({ group }: { group: OverviewGroup }) {
  const { t } = useTranslation();
  const queryClient = useQueryClient();
  const { data: user } = useMe();
  const countsQuery = useNavCounts();
  const componentsQuery = useComponents();
  const assetsQuery = useHomeAssets();
  const changesQuery = useHomeChanges();
  const fetchingActive = useIsFetching() > 0;

  const parent = primaryNavItems.find(item => item.group === group);
  const children = useMemo(
    () => (parent?.children ?? []).filter(child => canAccessItem(child, user?.role)),
    [parent, user?.role],
  );

  const countItems = countsQuery.data?.items ?? {};
  const assetByKind = useMemo(() => {
    const map = new Map<AssetKind, Asset>();
    for (const item of assetsQuery.data?.items ?? []) {
      map.set(item.kind, item);
    }
    return map;
  }, [assetsQuery.data?.items]);

  const canConfigure = user?.role === 'admin' || user?.role === 'operator';
  const isAdmin = user?.role === 'admin';
  const loading = countsQuery.isPending && !countsQuery.data;
  const grid = `grid grid-cols-1 gap-4 sm:grid-cols-2 ${children.length === 4 ? 'xl:grid-cols-4' : 'xl:grid-cols-3'}`;

  return (
    <Page>
      <PageHeader
        title={t(`nav.${group}`)}
        actions={
          <Button
            variant="secondary"
            size="sm"
            onClick={() => {
              void countsQuery.refetch();
              void assetsQuery.refetch();
              void changesQuery.refetch();
              const keys =
                group === 'observe'
                  ? [['telemetry', 'services'], ['topology', 'graph'], ['home', 'incidents']]
                  : group === 'assets'
                    ? [['devices'], ['assets', 'middleware'], ['host-security', 'findings']]
                    : [['actions', 'approvals'], ['workflows', 'list'], ['inspections', 'tasks'], ['skills']];
              for (const queryKey of keys) {
                void queryClient.refetchQueries({ queryKey, type: 'active' });
              }
            }}
          >
            <RefreshCw size={14} className={countsQuery.isFetching || fetchingActive ? 'animate-spin' : undefined} aria-hidden />
            {t('overview.refresh')}
          </Button>
        }
      />

      {countsQuery.isError && <WarningBanner title={t('overview.loadError')} />}

      <div className="flex flex-col gap-5">
        <div className={grid}>
          {loading
            ? children.map(child => <Panel key={child.key} className="h-[156px] animate-pulse" children={null} />)
            : children.map(child => (
                <ModuleCard
                  key={child.key}
                  item={child}
                  entry={countItems[child.key] as NavCountEntry | undefined}
                  countsFailed={countsQuery.isError}
                  asset={assetKindByModule[child.key] ? assetByKind.get(assetKindByModule[child.key]) : undefined}
                  change={latestChangeFor(child.key, changesQuery.data?.items)}
                  connected={activeComponentsText(componentKeysByModule[child.key], componentsQuery.data)}
                  canConfigure={canConfigure}
                  isAdmin={isAdmin}
                />
              ))}
        </div>

        {!loading && group === 'observe' && <ObserveDashboard countItems={countItems} changes={changesQuery.data?.items} />}
        {!loading && group === 'assets' && <AssetsDashboard countItems={countItems} changes={changesQuery.data?.items} />}
        {!loading && group === 'automation' && (
          <AutomationDashboard countItems={countItems} changes={changesQuery.data?.items} canConfigure={canConfigure} />
        )}
      </div>
    </Page>
  );
}
