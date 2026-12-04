import { useIsFetching, useQueryClient } from '@tanstack/react-query';
import type { TFunction } from 'i18next';
import { ArrowRight, RefreshCw } from 'lucide-react';
import { useMemo } from 'react';
import { useTranslation } from 'react-i18next';
import { Link } from 'react-router';
import { canAccessItem, primaryNavItems, type NavGroupKey, type NavItem } from '../../app/nav';
import { useNavCounts, type NavCountEntry, type NavCountState } from '../../app/navApi';
import { useComponents, useMe, type ComponentStatus } from '../../lib/session';
import { Ago, Button, Page, PageHeader, Panel, StatusPill, WarningBanner, buttonClass, type Tone } from '../../ui';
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

export function GroupOverviewPage({ group }: { group: OverviewGroup }) {
  const { t } = useTranslation();
  const queryClient = useQueryClient();
  const auditActionName = useAuditActionName();
  const timezone = useTimezone();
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

  const { active, compact } = useMemo(() => {
    const activeList: NavItem[] = [];
    const compactList: NavItem[] = [];
    for (const child of children) {
      const entry = countItems[child.key] as NavCountEntry | undefined;
      // A module the counts do not cover still gets its row, so the page never comes up blank.
      if (entry?.state === 'ok' && (entry.counts?.total ?? 0) > 0) activeList.push(child);
      else compactList.push(child);
    }
    return { active: activeList, compact: compactList };
  }, [children, countItems]);

  const canConfigure = user?.role === 'admin' || user?.role === 'operator';
  const isAdmin = user?.role === 'admin';
  const loading = countsQuery.isPending && !countsQuery.data;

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

      {loading ? (
        <div className="grid gap-4 md:grid-cols-2 xl:grid-cols-3">
          {children.slice(0, 3).map(child => (
            <Panel key={child.key} className="h-36 animate-pulse" children={null} />
          ))}
        </div>
      ) : (
        <div className="flex flex-col gap-5">
          {active.length > 0 && (
            <div className={`grid grid-cols-1 gap-4 ${active.length >= 2 ? 'md:grid-cols-2' : ''} ${active.length >= 3 ? 'xl:grid-cols-3' : ''}`}>
              {active.map(child => {
                const entry = countItems[child.key];
                const counts = entry.counts ?? {};
                const asset = assetKindByModule[child.key] ? assetByKind.get(assetKindByModule[child.key]) : undefined;
                const badge = moduleBadge(child, entry, asset, t);
                const recentChange = latestChangeFor(child.key, changesQuery.data?.items);
                const connectedText = activeComponentsText(componentKeysByModule[child.key], componentsQuery.data);
                const firstIssue = asset?.issues?.[0];

                let breakdown = t(`overview.modules.${child.key}.subtitle`, { defaultValue: '' });
                if (child.key === 'services') {
                  const parts: string[] = [];
                  if ((counts.down ?? 0) > 0) parts.push(t('overview.metrics.down', { count: counts.down ?? 0 }));
                  if ((counts.affected ?? 0) > 0) parts.push(t('overview.metrics.affected', { count: counts.affected ?? 0 }));
                  if ((counts.components ?? 0) > 0) parts.push(t('overview.metrics.components', { count: counts.components ?? 0 }));
                  if (parts.length > 0) breakdown = parts.join(' · ');
                } else if (child.key === 'devices') {
                  breakdown = t('overview.metrics.devicesBreakdown', {
                    hosts: counts.hosts ?? 0,
                    middleware: counts.middleware ?? 0,
                  });
                } else if (child.key === 'security') {
                  breakdown = t('overview.metrics.securityBreakdown', { count: counts.high_risk ?? 0 });
                } else if (child.key === 'explore' && connectedText) {
                  breakdown = connectedText;
                }

                const recentLabel = recentChange
                  ? auditActionName(recentChange.action) || recentChange.subject || recentChange.action
                  : '';

                const iconTone =
                  badge.tone === 'bad'
                    ? 'bg-bad-soft text-bad-text'
                    : badge.tone === 'warn'
                      ? 'bg-warn-soft text-warn'
                      : 'bg-panel-2 text-fg';

                const singleCard = active.length === 1;
                const footerText = recentChange ? (
                  <>
                    {recentLabel}
                    {recentChange.subject && recentChange.subject !== recentLabel ? ` · ${recentChange.subject}` : ''}
                    {' · '}
                    <Ago at={recentChange.at} timezone={timezone} />
                  </>
                ) : firstIssue ? (
                  `${t('overview.recentIssue')}: ${firstIssue.name}`
                ) : (
                  t(`overview.modules.${child.key}.actionHint`, { defaultValue: t('overview.openModule') })
                );

                return (
                  <Link
                    key={child.key}
                    to={child.path}
                    className={`group motion-fast flex min-w-0 flex-col justify-between rounded-xl border border-line bg-panel p-4 transition-colors hover:border-line-strong hover:bg-panel-2/40 focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-accent ${
                      singleCard ? '' : 'min-h-[148px]'
                    }`}
                  >
                    {singleCard ? (
                      <div className="flex flex-col justify-between gap-4 sm:flex-row sm:items-center">
                        <div className="flex min-w-0 flex-1 flex-col gap-2">
                          <div className="flex flex-wrap items-center gap-2.5">
                            <span className={`grid size-8 shrink-0 place-items-center rounded-lg ${iconTone}`}>
                              <child.icon size={16} strokeWidth={1.8} aria-hidden />
                            </span>
                            <span className="truncate text-sm font-semibold text-fg">{t(child.labelKey)}</span>
                            <StatusPill tone={badge.tone}>{badge.label}</StatusPill>
                          </div>
                          {breakdown && <div className="truncate text-xs text-muted">{breakdown}</div>}
                        </div>

                        <div className="flex shrink-0 items-center justify-between gap-6 border-t border-panel-2 pt-3 sm:border-t-0 sm:pt-0">
                          <div className="flex items-baseline gap-2">
                            <span className="text-[28px] font-semibold leading-none tabular-nums tracking-tight text-fg">
                              {counts.total ?? 0}
                            </span>
                            <span className="text-xs text-dim">
                              {t(`overview.modules.${child.key}.unit`, { defaultValue: t('overview.defaultUnit') })}
                            </span>
                          </div>
                          <div className="flex flex-col items-end gap-0.5 text-xs">
                            <span className="max-w-[240px] truncate text-dim">{footerText}</span>
                            <span className="motion-fast inline-flex shrink-0 items-center gap-1 font-medium text-muted group-hover:translate-x-0.5 group-hover:text-fg">
                              {t('overview.enter')}
                              <ArrowRight size={13} aria-hidden />
                            </span>
                          </div>
                        </div>
                      </div>
                    ) : (
                      <>
                        <div className="flex items-start justify-between gap-3">
                          <div className="flex min-w-0 items-center gap-2.5">
                            <span className={`grid size-8 shrink-0 place-items-center rounded-lg ${iconTone}`}>
                              <child.icon size={16} strokeWidth={1.8} aria-hidden />
                            </span>
                            <span className="truncate text-sm font-semibold text-fg">{t(child.labelKey)}</span>
                          </div>
                          <StatusPill tone={badge.tone}>{badge.label}</StatusPill>
                        </div>

                        <div className="my-2.5 flex items-baseline gap-2">
                          <span className="text-[28px] font-semibold leading-none tabular-nums tracking-tight text-fg">
                            {counts.total ?? 0}
                          </span>
                          <span className="text-xs text-dim">
                            {t(`overview.modules.${child.key}.unit`, { defaultValue: t('overview.defaultUnit') })}
                          </span>
                        </div>

                        <div className="flex flex-col gap-2 border-t border-panel-2 pt-2.5 text-xs">
                          {breakdown && <div className="truncate text-muted">{breakdown}</div>}
                          <div className="flex items-center justify-between gap-2 text-dim">
                            <span className="min-w-0 truncate">{footerText}</span>
                            <span className="motion-fast inline-flex shrink-0 items-center gap-1 font-medium text-muted group-hover:translate-x-0.5 group-hover:text-fg">
                              {t('overview.enter')}
                              <ArrowRight size={13} aria-hidden />
                            </span>
                          </div>
                        </div>
                      </>
                    )}
                  </Link>
                );
              })}
            </div>
          )}

          {group === 'observe' && <ObserveDashboard countItems={countItems} changes={changesQuery.data?.items} />}
          {group === 'assets' && <AssetsDashboard countItems={countItems} changes={changesQuery.data?.items} />}
          {group === 'automation' && (
            <AutomationDashboard countItems={countItems} changes={changesQuery.data?.items} canConfigure={canConfigure} />
          )}

          {compact.length > 0 && (
            <section aria-label={t('overview.inactiveSection')}>
              {active.length > 0 && (
                <h2 className="mb-2 text-xs font-medium text-dim">{t('overview.inactiveSection')}</h2>
              )}
              <Panel className="divide-y divide-panel-2 overflow-hidden">
                {compact.map(child => {
                  const entry = countItems[child.key] as NavCountEntry | undefined;
                  // No count for it: unknown, or unreadable when the counts themselves failed.
                  const state: NavCountState | 'unknown' = entry?.state ?? (countsQuery.isError ? 'error' : 'unknown');
                  const counts = entry?.counts;
                  const stateTone: Tone = state === 'error' ? 'bad' : 'neutral';
                  const stateLabel =
                    state === 'error'
                      ? t('overview.states.error')
                      : state === 'absent'
                        ? t('overview.states.absent')
                        : t('overview.states.empty');

                  const extraComponents =
                    child.key === 'services' && state === 'ok' && (counts?.components ?? 0) > 0
                      ? t('overview.metrics.discoveredComponents', { count: counts?.components ?? 0 })
                      : undefined;

                  const setupPath = setupTargetFor(child.key);
                  const allowSetup =
                    state === 'absent' &&
                    (!adminSetupModules.has(child.key) ? canConfigure : isAdmin);
                  const actionHref = state === 'absent' && allowSetup && setupPath ? setupPath : child.path;
                  const actionLabel =
                    state === 'absent'
                      ? allowSetup
                        ? t('overview.actions.connect')
                        : t('overview.actions.view')
                      : state === 'ok' || state === 'unknown'
                        ? canConfigure && state === 'ok' && (child.key === 'workflows' || child.key === 'inspections' || child.key === 'mcp')
                          ? t('overview.actions.create')
                          : t('overview.actions.open')
                        : t('overview.actions.view');

                  return (
                    <div
                      key={child.key}
                      className="motion-fast flex min-h-[46px] flex-wrap items-center justify-between gap-3 px-4 py-2.5 transition-colors hover:bg-panel-2/35"
                    >
                      <div className="flex min-w-0 flex-1 flex-wrap items-center gap-x-3 gap-y-1.5">
                        <div className="flex min-w-0 items-center gap-2.5 sm:w-48 sm:shrink-0">
                          <span className="grid size-7 shrink-0 place-items-center rounded-md bg-panel-2/70 text-dim">
                            <child.icon size={15} strokeWidth={1.8} aria-hidden />
                          </span>
                          <Link
                            to={child.path}
                            className="truncate text-sm font-medium text-fg hover:text-accent-text focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-accent"
                          >
                            {t(child.labelKey)}
                          </Link>
                        </div>
                        <span className="shrink-0 sm:w-28">
                          {state !== 'unknown' && <StatusPill tone={stateTone}>{stateLabel}</StatusPill>}
                        </span>
                        <span className="min-w-0 flex-1 truncate text-xs text-dim">
                          {extraComponents ??
                            (state === 'unknown'
                              ? t(`overview.modules.${child.key}.subtitle`, { defaultValue: '' })
                              : state === 'absent'
                              ? t(`overview.modules.${child.key}.absentHint`, { defaultValue: t('overview.defaultAbsentHint') })
                              : state === 'error'
                                ? t('overview.defaultErrorHint')
                                : t(`overview.modules.${child.key}.emptyHint`, { defaultValue: t('overview.defaultEmptyHint') }))}
                        </span>
                      </div>

                      <div className="flex shrink-0 items-center gap-2">
                        {state === 'error' && (
                          <Button size="sm" variant="ghost" onClick={() => void countsQuery.refetch()}>
                            {t('overview.actions.retry')}
                          </Button>
                        )}
                        <Link to={actionHref} className={buttonClass({ variant: 'ghost', size: 'sm' })}>
                          {actionLabel}
                          <ArrowRight size={13} aria-hidden />
                        </Link>
                      </div>
                    </div>
                  );
                })}
              </Panel>
            </section>
          )}
        </div>
      )}
    </Page>
  );
}
