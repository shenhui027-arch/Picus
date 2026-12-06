import { useIsFetching, useQueryClient } from '@tanstack/react-query';
import type { TFunction } from 'i18next';
import { RefreshCw } from 'lucide-react';
import { useMemo } from 'react';
import { useTranslation } from 'react-i18next';
import { canAccessItem, primaryNavItems, type NavGroupKey, type NavItem } from '../../app/nav';
import { useNavCounts, type NavCountEntry, type NavCountState, type NavCountValues } from '../../app/navApi';
import { useCanOperate, useComponents, useIsAdmin, useMe, useTimezone, type ComponentStatus } from '../../lib/session';
import { Ago, Button, Donut, Gauge, PageHeader, PinnedPage, WarningBanner, type ChartSegment, type Tone } from '../../ui';
import { useSkills } from '../skills/api';
import { useHomeAssets, useHomeChanges, type Asset, type AssetKind, type Change } from '../home/api';
import { useAuditActionName } from '../home/parts';
import { AssetsDashboard } from './AssetsDashboard';
import { AutomationDashboard, inspectionRunTone, useAutomationLists, wfDotTone } from './AutomationDashboard';
import { ObserveDashboard } from './ObserveDashboard';
import { OverviewCard } from './OverviewCard';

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
    if (asset?.partial) return { tone: 'warn', label: t('overview.badges.attention') };
    if (asset && asset.unknown > asset.total / 2) return { tone: 'neutral', label: t('overview.badges.unknownMajority') };
    return { tone: 'neutral', label: t('overview.badges.partial') };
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

const toneOrder: Tone[] = ['ok', 'info', 'warn', 'bad', 'neutral'];

/** Latest-run outcomes counted by tone, in a fixed order so the ring reads the same every time. */
function toneSegments(tones: Tone[], t: TFunction): ChartSegment[] {
  return toneOrder.map(tone => ({ tone, value: tones.filter(item => item === tone).length, label: t(`overview.chart.run.${tone}`) }));
}

/** How a module's count splits, when there is something to split. */
function moduleSegments(key: string, counts: NavCountValues, asset: Asset | undefined, runTones: Tone[] | undefined, t: TFunction): ChartSegment[] | null {
  const total = counts.total ?? 0;
  if (key === 'services' && total > 0) {
    const down = counts.down ?? 0;
    const affected = counts.affected ?? 0;
    return [
      { tone: 'ok', value: Math.max(0, total - down - affected), label: t('overview.chart.healthy') },
      { tone: 'warn', value: affected, label: t('overview.chart.degraded') },
      { tone: 'bad', value: down, label: t('overview.chart.down') },
    ];
  }
  if (key === 'security' && total > 0) {
    const high = counts.high_risk ?? 0;
    return [
      { tone: 'bad', value: high, label: t('overview.chart.highRisk') },
      { tone: 'warn', value: Math.max(0, total - high), label: t('overview.chart.otherRisk') },
    ];
  }
  if (asset && asset.total > 0) {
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
function SkillsGauge() {
  const { t } = useTranslation();
  const items = useSkills().data?.items ?? [];
  if (items.length === 0) return null;
  return <Gauge ratio={items.filter(skill => skill.enabled).length / items.length} size={52} label={t('overview.chart.enabled')} />;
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

  const segments = live ? moduleSegments(item.key, counts, asset, runTones, t) : null;

  return (
    <OverviewCard
      to={to}
      visual={segments ? <Donut segments={segments} size={52} /> : live && item.key === 'skills' ? <SkillsGauge /> : null}
      icon={item.icon}
      label={t(item.labelKey)}
      badge={badge}
      value={state === 'ok' ? total : '—'}
      unit={state === 'ok' ? t(`overview.modules.${item.key}.unit`, { defaultValue: t('overview.defaultUnit') }) : undefined}
      live={live}
      detail={detail}
      footer={footer}
      action={action}
    />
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

  const canConfigure = useCanOperate();
  const isAdmin = useIsAdmin();
  const loading = countsQuery.isPending && !countsQuery.data;
  const hasItems = (key: string) => group === 'automation' && countItems[key]?.state === 'ok' && (countItems[key]?.counts?.total ?? 0) > 0;
  const { workflowsQuery, inspectionsQuery } = useAutomationLists(hasItems('workflows'), hasItems('inspections'));
  const runTonesByModule: Record<string, Tone[] | undefined> = {
    workflows: workflowsQuery.data?.items.flatMap(wf => (wf.last_run ? [wfDotTone[wf.last_run.status]] : [])),
    inspections: inspectionsQuery.data?.items.flatMap(task => (task.last_run ? [inspectionRunTone(task.last_run)] : [])),
  };
  // One row of module cards on a wide screen, so the dashboard below keeps most of the height.
  const columns: Record<number, string> = { 4: 'xl:grid-cols-4', 5: 'xl:grid-cols-5' };
  const grid = `grid grid-cols-1 gap-4 sm:grid-cols-2 ${columns[children.length] ?? 'xl:grid-cols-3'}`;

  // One screen on a wide display: the module cards keep their height, the dashboard takes the rest and its panels
  // scroll inside. Narrower screens scroll the page as before.
  return (
    <PinnedPage
      header={
        <>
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
              void componentsQuery.refetch();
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
        </>
      }
    >
        <div className={grid}>
          {loading
            ? children.map(child => <div key={child.key} aria-hidden className="ui-skeleton h-[156px] rounded-[10px] border border-line" />)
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
        </div>

        {!loading && (
          <div className="flex min-w-0 flex-col xl:min-h-0 xl:flex-1">
            {group === 'observe' && <ObserveDashboard countItems={countItems} changes={changesQuery.data?.items} />}
            {group === 'assets' && <AssetsDashboard countItems={countItems} changes={changesQuery.data?.items} />}
            {group === 'automation' && (
              <AutomationDashboard countItems={countItems} changes={changesQuery.data?.items} canConfigure={canConfigure} />
            )}
          </div>
        )}
    </PinnedPage>
  );
}
