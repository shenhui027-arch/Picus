import { useQueryClient } from '@tanstack/react-query';
import type { TFunction } from 'i18next';
import { RefreshCw } from 'lucide-react';
import { useMemo, useState } from 'react';
import { useTranslation } from 'react-i18next';
import { canAccessItem, primaryNavItems, type NavGroupKey, type NavItem } from '../../app/nav';
import { useNavCounts, type NavCountEntry, type NavCountState, type NavCountValues } from '../../app/navApi';
import { formatNumber } from '../../lib/format';
import { useCanOperate, useComponents, useIsAdmin, useMe, useTimezone, type ComponentStatus } from '../../lib/session';
import { Ago, Button, StackBar, PageHeader, PinnedPage, WarningBanner, type ChartSegment, type Tone } from '../../ui';
import { useSkills } from '../skills/api';
import { ResourcesHeader } from '../devices/ResourcesHeader';
import { useHomeAssets, useHomeChanges, type Asset, type AssetKind, type Change } from '../home/api';
import { useAuditActionName } from '../home/parts';
import { AssetsDashboard } from './AssetsDashboard';
import { AutomationDashboard, inspectionRunTone, useAutomationLists, wfDotTone } from './AutomationDashboard';
import { ObserveDashboard } from './ObserveDashboard';
import { OverviewCard } from './OverviewCard';
import './overview.css';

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
  if (asset.partial) return 'neutral';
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
  }
  if (item.key === 'security' && counts) {
    const highRisk = counts.high_risk ?? 0;
    if (highRisk > 0) return { tone: 'bad', label: t('overview.badges.highRisk', { count: highRisk }) };
    return { tone: 'warn', label: t('overview.badges.findings') };
  }
  if (item.key === 'approvals') {
    return { tone: 'warn', label: t('overview.badges.pending') };
  }
  if (asset?.state === 'error' || asset?.stale) return { tone: 'warn', label: t('overview.badges.partial') };
  const assetTone = assetSummaryTone(asset);
  if (assetTone) {
    if (assetTone === 'bad') return { tone: 'bad', label: t('overview.badges.abnormal') };
    if (assetTone === 'warn') return { tone: 'warn', label: t('overview.badges.attention') };
    if (assetTone === 'ok') return { tone: 'ok', label: t('overview.badges.healthy') };
    if (asset?.partial) return { tone: 'warn', label: t('overview.badges.attention') };
    if (asset && asset.unknown > asset.total / 2) return { tone: 'neutral', label: t('overview.badges.unknownMajority') };
    return { tone: 'neutral', label: t('overview.badges.partial') };
  }
  return { tone: 'neutral', label: t('overview.badges.ready') };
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

const toneOrder: Tone[] = ['ok', 'info', 'warn', 'bad', 'neutral'];

/** Latest-run outcomes counted by tone, in a fixed order so the bar reads the same every time. */
function toneSegments(tones: Tone[], t: TFunction): ChartSegment[] {
  return toneOrder.map(tone => ({ tone, value: tones.filter(item => item === tone).length, label: t(`overview.chart.run.${tone}`) }));
}

/** How a module's count splits, when there is something to split. */
function moduleSegments(key: string, counts: NavCountValues, asset: Asset | undefined, runTones: Tone[] | undefined, t: TFunction): ChartSegment[] | null {
  const total = counts.total ?? 0;
  if (key === 'security' && total > 0) {
    const high = counts.high_risk ?? 0;
    return [
      { tone: 'bad', value: high, label: t('overview.chart.highRisk') },
      { tone: 'warn', value: Math.max(0, total - high), label: t('overview.chart.otherRisk') },
    ];
  }
  if (asset?.state === 'ok' && !asset.stale && asset.total > 0) {
    return [
      { tone: 'ok', value: asset.ok, label: t('overview.chart.healthy') },
      { tone: 'warn', value: asset.warn, label: t('overview.chart.warn') },
      { tone: 'bad', value: asset.bad, label: t('overview.chart.bad') },
      { tone: 'neutral', value: asset.unknown + asset.idle, label: t('overview.chart.unknown') },
    ];
  }
  if (runTones && runTones.length > 0) return toneSegments(runTones, t);
  return null;
}

/** How many of the skills are switched on, as a share. */
function SkillsEnabled() {
  const { t } = useTranslation();
  const items = useSkills().data?.items ?? [];
  if (items.length === 0) return null;
  const enabled = items.filter(skill => skill.enabled).length;
  return <span className="overview-enabled text-muted">{t('overview.dashboard.skillsEnabledSummary', { enabled, total: items.length })}</span>;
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
  runTones,
}: {
  item: NavItem;
  entry: NavCountEntry | undefined;
  countsFailed: boolean;
  asset: Asset | undefined;
  change: Change | undefined;
  connected: string | null;
  canConfigure: boolean;
  isAdmin: boolean;
  /** Latest-run outcomes of a module's workflows or inspection tasks. */
  runTones?: Tone[];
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
        : state === 'ok'
          ? { tone: 'neutral', label: t('overview.states.empty') }
          : null;

  let detail: string;
  if (live) {
    detail = t(`overview.modules.${item.key}.subtitle`, { defaultValue: '' });
    if (item.key === 'services') {
      const parts: string[] = [];
      // The most severe count already appears in the badge.
      if (counts.down && counts.affected) parts.push(t('overview.metrics.affected', { count: counts.affected }));
      if ((counts.components ?? 0) > 0) parts.push(t('overview.metrics.components', { count: counts.components ?? 0 }));
      if (parts.length > 0) detail = parts.join(' · ');
    } else if (item.key === 'devices') {
      detail = t('overview.metrics.devicesBreakdown', { hosts: counts.hosts ?? 0, middleware: counts.middleware ?? 0 });
    } else if (item.key === 'security' && !counts.high_risk) {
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

  const segments = live ? moduleSegments(item.key, counts, asset, runTones, t) : null;

  return (
    <OverviewCard
      to={to}
      visual={segments ? <StackBar subject={t(item.labelKey)} segments={segments} /> : live && item.key === 'skills' ? <SkillsEnabled /> : null}
      icon={item.icon}
      label={t(item.labelKey)}
      badge={badge}
      value={state === 'ok' ? formatNumber(total) : '—'}
      unit={state === 'ok' ? t(`overview.modules.${item.key}.unit`, { defaultValue: t('overview.defaultUnit') }) : undefined}
      live={live}
      detail={detail}
      footer={footer}
      action={action}
    />
  );
}

export function GroupOverviewPage({ group }: { group: OverviewGroup }) {
  const { t } = useTranslation(['common', 'home']);
  const queryClient = useQueryClient();
  const { data: user } = useMe();
  const countsQuery = useNavCounts();
  const componentsQuery = useComponents();
  const assetsQuery = useHomeAssets();
  const changesQuery = useHomeChanges();
  const [refreshing, setRefreshing] = useState(false);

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

  const canConfigure = useCanOperate();
  const isAdmin = useIsAdmin();
  const loading = countsQuery.isPending && !countsQuery.data;
  const hasItems = (key: string) => group === 'automation' && countItems[key]?.state === 'ok' && (countItems[key]?.counts?.total ?? 0) > 0;
  const { workflowsQuery, inspectionsQuery } = useAutomationLists(hasItems('workflows'), hasItems('inspections'));
  const runTonesByModule: Record<string, Tone[] | undefined> = {
    workflows: workflowsQuery.data?.items.flatMap(wf => (wf.last_run ? [wfDotTone[wf.last_run.status]] : [])),
    inspections: inspectionsQuery.data?.items.flatMap(task => (task.last_run ? [inspectionRunTone(task.last_run)] : [])),
  };

  async function refresh() {
    const keys =
      group === 'observe'
        ? [['telemetry', 'services'], ['assets', 'services'], ['topology', 'graph'], ['home', 'incidents']]
        : group === 'assets'
          ? [['devices'], ['assets', 'middleware'], ['host-security', 'findings']]
          : [['actions', 'approvals'], ['workflows', 'list'], ['inspections', 'tasks'], ['skills']];
    setRefreshing(true);
    try {
      await Promise.all([
        countsQuery.refetch(),
        assetsQuery.refetch(),
        changesQuery.refetch(),
        componentsQuery.refetch(),
        ...keys.map(queryKey => queryClient.refetchQueries({ queryKey, type: 'active' })),
      ]);
    } finally {
      setRefreshing(false);
    }
  }

  const title = t(`nav.${group}`);
  const partial =
    changesQuery.isError ||
    changesQuery.data?.sources?.some(source => source.state === 'error') ||
    (group !== 'automation' && assetsQuery.isError) ||
    (group === 'observe' && componentsQuery.isError);
  return (
    <PinnedPage
      scrollKey={group}
      header={
        group === 'assets' ? (
          <ResourcesHeader onRefresh={refresh} refreshing={refreshing} />
        ) : (
          <PageHeader
            className="overview-header"
            title={title}
            actions={
              <Button variant="secondary" onClick={refresh} disabled={refreshing} aria-busy={refreshing}>
                <RefreshCw size={15} className={refreshing ? 'animate-spin' : undefined} aria-hidden />
                {t('overview.refresh')}
              </Button>
            }
          />
        )
      }
    >
      <div className="overview-page">
        {countsQuery.isError ? (
          <WarningBanner title={t('overview.loadError')} />
        ) : partial ? (
          <WarningBanner title={t('home:refresh.failed')} />
        ) : null}
        <nav aria-label={title} aria-busy={loading} className="overview-modules" data-count={children.length}>
          {loading
            ? children.map(child => <div key={child.key} aria-hidden className="ui-skeleton overview-module" />)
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
                  runTones={runTonesByModule[child.key]}
                />
              ))}
        </nav>
        {group === 'observe' && <ObserveDashboard countItems={countItems} countsPending={loading} changes={changesQuery.data?.items} />}
        {group === 'assets' && <AssetsDashboard countItems={countItems} countsPending={loading} changes={changesQuery.data?.items} />}
        {group === 'automation' && (
          <AutomationDashboard countItems={countItems} countsPending={loading} changes={changesQuery.data?.items} canConfigure={canConfigure} />
        )}
      </div>
    </PinnedPage>
  );
}
