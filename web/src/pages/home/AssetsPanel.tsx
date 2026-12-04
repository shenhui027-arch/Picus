import type { TFunction } from 'i18next';
import type { UseQueryResult } from '@tanstack/react-query';
import { Activity, Box, ChevronRight, Cpu, Network, Server, ShipWheel, type LucideIcon } from 'lucide-react';
import { useTranslation } from 'react-i18next';
import { Link } from 'react-router';
import { formatNumber } from '../../lib/format';
import { BlockError, StatusPill, type Tone } from '../../ui';
import { cx } from '../../ui/cx';
import { assetKinds, idleSplit, type Asset, type AssetHealth, type AssetKind, type HomeAssets } from './api';
import { HealthBar, HomePanel, SkeletonRows } from './parts';

const icons: Record<AssetKind, LucideIcon> = {
  hosts: Server,
  clusters: ShipWheel,
  nodes: Cpu,
  pods: Box,
  network: Network,
  services: Activity,
};

function target(asset: Asset): string {
  const troubled = asset.warn + asset.bad > 0;
  const cluster = asset.focus > 0 ? `/kube/${asset.focus}` : '';
  switch (asset.kind) {
    case 'hosts':
      return troubled ? '/devices?health=abnormal' : '/devices';
    case 'clusters':
      return cluster || '/kube';
    case 'nodes':
      return cluster ? `${cluster}/nodes` : '/kube';
    case 'pods':
      return cluster ? `${cluster}/pods${asset.bad > 0 ? '?health=unhealthy' : ''}` : '/kube';
    case 'network':
      return '/topology?type=net';
    case 'services':
      return troubled ? '/services?status=abnormal' : '/services';
  }
}

function setup(kind: AssetKind, admin: boolean): string | null {
  switch (kind) {
    case 'hosts':
      return '/settings/edge';
    case 'clusters':
    case 'nodes':
    case 'pods':
      return admin ? '/settings/kubernetes' : null;
    case 'services':
      return admin ? '/settings/datasources' : null;
    case 'network':
      return '/topology';
  }
}

function deriveHealth(asset: Asset): AssetHealth {
  if (asset.state === 'absent') return 'absent';
  if (asset.state === 'error') return 'error';
  if (asset.total === 0) return 'empty';
  if (asset.bad > 0) return 'bad';
  if (asset.warn > 0) return 'warn';
  if (asset.unknown > asset.total / 2) return 'unknown_majority';
  if (asset.unknown > 0) return 'unknown';
  if (asset.partial) return 'partial';
  if (asset.health && asset.health !== 'healthy') return asset.health;
  if (asset.ok === asset.total) return 'healthy';
  return 'idle';
}

const maxNamed = 2;

/** Idle without recent samples is not known to be idle: the uncertain reading wins. */
function idleLabel(asset: Asset, t: TFunction<'home'>): string {
  return (asset.traffic_unknown ?? 0) > 0 ? t('assets.health.trafficUnknown') : t('assets.health.idle');
}

/** The idle count, with the part that has no recent samples named for what it is. */
function IdleCounts({ asset }: { asset: Asset }) {
  const { t } = useTranslation('home');
  const { idle, trafficUnknown } = idleSplit(asset);
  return (
    <>
      {idle > 0 && <span className="text-dim">{t('assets.idleCount', { count: idle })}</span>}
      {trafficUnknown > 0 && (
        <span className="text-dim">{t('assets.trafficUnknownCount', { count: trafficUnknown })}</span>
      )}
    </>
  );
}

function healthDisplay(
  asset: Asset,
  health: AssetHealth,
  t: TFunction<'home'>,
): { tone: Tone; label: string } {
  switch (health) {
    case 'healthy':
      // Only complete, fully healthy data shows green normal.
      if (asset.bad > 0) return { tone: 'bad', label: t('assets.health.bad', { count: Math.max(1, asset.bad) }) };
      if (asset.warn > 0) return { tone: 'warn', label: t('assets.health.warn', { count: Math.max(1, asset.warn) }) };
      if (asset.partial || (asset.total > 0 && asset.ok < asset.total)) return { tone: 'warn', label: t('assets.health.partial') };
      return { tone: 'ok', label: t('assets.health.healthy') };
    case 'bad':
      return { tone: 'bad', label: t('assets.health.bad', { count: Math.max(1, asset.bad) }) };
    case 'warn':
      return { tone: 'warn', label: t('assets.health.warn', { count: Math.max(1, asset.warn) }) };
    case 'unknown_majority':
      return { tone: 'warn', label: t('assets.health.unknownMajority') };
    case 'unknown':
      return { tone: 'neutral', label: t('assets.health.unknown', { count: asset.unknown }) };
    case 'partial':
      return { tone: 'warn', label: t('assets.health.partial') };
    case 'idle':
      return { tone: 'neutral', label: idleLabel(asset, t) };
    case 'empty':
      return { tone: 'neutral', label: t('assets.health.empty') };
    case 'absent':
      return { tone: 'neutral', label: t('assets.absent') };
    case 'error':
      return { tone: 'bad', label: t('assets.health.error') };
  }
}

function IssueSummary({ asset, health, footnote }: { asset: Asset; health: AssetHealth; footnote?: string }) {
  const { t } = useTranslation('home');
  if (health === 'absent') return <span className="truncate text-dim">{t('assets.setupHint')}</span>;
  if (health === 'error') return <span className="truncate text-bad">{footnote ?? t('loadFailed')}</span>;
  if (health === 'empty') return <span className="truncate text-dim">{t('assets.none')}</span>;

  const issues = asset.issues ?? [];
  if (issues.length === 0) {
    if (health === 'healthy' && !asset.partial) {
      return <span className="truncate text-muted">{t('assets.fine')}</span>;
    }
    if (health === 'unknown_majority' || health === 'unknown') {
      const pct = asset.total > 0 ? Math.round((asset.unknown / asset.total) * 100) : 0;
      return (
        <span className="truncate text-dim">
          {t('assets.unknownCount', { count: asset.unknown, pct })}
        </span>
      );
    }
    if (asset.partial || health === 'partial') {
      return <span className="truncate text-warn">{t('assets.partialCoverage')}</span>;
    }
    return <span className="truncate text-dim">{idleLabel(asset, t)}</span>;
  }

  const listed = issues.slice(0, maxNamed);
  const groups = (['bad', 'warn', 'unknown'] as const)
    .map(status => ({ status, names: listed.filter(issue => issue.status === status).map(issue => issue.name) }))
    .filter(group => group.names.length > 0)
    .map(({ status, names }) =>
      t('assets.issue', {
        names: names.join(t('assets.nameSeparator')),
        status: t(`assets.status.${asset.kind}.${status}`, { defaultValue: t(`assets.status.${status}`) }),
      }),
    );
  const rest = Math.max(asset.warn + asset.bad, issues.length) - listed.length;
  const text = groups.join(t('assets.separator')) + (rest > 0 ? t('assets.more', { count: rest }) : '');
  return <span className="truncate text-fg">{text}</span>;
}

function AssetTile({
  asset,
  admin,
  wide = false,
  footnote,
  className,
}: {
  asset: Asset;
  admin: boolean;
  wide?: boolean;
  footnote?: string;
  className?: string;
}) {
  const { t } = useTranslation('home');
  const Icon = icons[asset.kind];
  const health = deriveHealth(asset);
  const badge = healthDisplay(asset, health, t);
  const live = asset.state === 'ok';
  const absent = asset.state === 'absent';
  const to = absent ? setup(asset.kind, admin) : target(asset);
  const knownIssuesCount = asset.bad + asset.warn;
  const unknownPct = asset.total > 0 ? Math.round((asset.unknown / asset.total) * 100) : 0;

  const content = wide ? (
    <div className="flex flex-col justify-between gap-3 @[640px]:flex-row @[640px]:items-center @[640px]:gap-6">
      <div className="flex min-w-0 flex-1 flex-col gap-1.5">
        <div className="flex items-center gap-2.5">
          <Icon size={15} strokeWidth={1.8} aria-hidden className="shrink-0 text-muted" />
          <span className="truncate text-[13px] font-medium text-fg">
            {t(`assets.kinds.${asset.kind}`)}
          </span>
          <StatusPill tone={badge.tone}>{badge.label}</StatusPill>
        </div>
        <div className="flex min-h-[18px] items-center text-xs">
          <IssueSummary asset={asset} health={health} footnote={footnote} />
        </div>
        {footnote && health !== 'error' && (
          <p className="m-0 truncate text-[11px] text-muted">{footnote}</p>
        )}
      </div>

      {live && (
        <div className="flex min-w-0 flex-col gap-1.5 @[640px]:w-[360px] @[640px]:shrink-0">
          <div className="flex flex-wrap items-baseline justify-between gap-2">
            <span className="tabular-nums text-[15px] font-semibold text-fg">
              {asset.ok < asset.total && (
                <span className="mr-1 text-xs font-normal text-dim">{t('assets.healthyPrefix')}</span>
              )}
              {formatNumber(asset.ok)}
              <span className="text-xs font-normal text-dim"> / {formatNumber(asset.total)}</span>
            </span>
            <span className="flex flex-wrap items-center gap-2 text-[11px] tabular-nums">
              {health === 'unknown_majority' && knownIssuesCount > 0 && (
                <span className={asset.bad > 0 ? 'text-bad' : 'text-warn'}>
                  {t('assets.knownIssues', { count: knownIssuesCount })}
                </span>
              )}
              <IdleCounts asset={asset} />
              {asset.unknown > 0 && (
                <span className="text-dim">
                  {t('assets.unknownCount', { count: asset.unknown, pct: unknownPct })}
                </span>
              )}
              {asset.partial && health !== 'partial' && (
                <span className="text-warn">{t('assets.health.partial')}</span>
              )}
            </span>
          </div>
          <HealthBar ok={asset.ok} warn={asset.warn} bad={asset.bad} total={asset.total} className="h-1.5" />
        </div>
      )}
    </div>
  ) : (
    <div className="flex h-full flex-col justify-between gap-2.5">
      <div className="flex items-start justify-between gap-2">
        <span className="flex min-w-0 items-center gap-2">
          <Icon size={15} strokeWidth={1.8} aria-hidden className={absent ? 'shrink-0 text-dim' : 'shrink-0 text-muted'} />
          <span className={cx('truncate text-[13px] font-medium', absent ? 'text-muted' : 'text-fg')}>
            {t(`assets.kinds.${asset.kind}`)}
          </span>
        </span>
        <StatusPill tone={badge.tone}>{badge.label}</StatusPill>
      </div>

      {live ? (
        <div className="flex flex-col gap-1.5">
          <div className="flex flex-wrap items-baseline justify-between gap-2">
            <span className="tabular-nums text-[15px] font-semibold text-fg">
              {asset.ok < asset.total && (
                <span className="mr-1 text-xs font-normal text-dim">{t('assets.healthyPrefix')}</span>
              )}
              {formatNumber(asset.ok)}
              <span className="text-xs font-normal text-dim"> / {formatNumber(asset.total)}</span>
            </span>
            <span className="flex flex-wrap items-center gap-2 text-[11px] tabular-nums">
              {health === 'unknown_majority' && knownIssuesCount > 0 && (
                <span className={asset.bad > 0 ? 'text-bad' : 'text-warn'}>
                  {t('assets.knownIssues', { count: knownIssuesCount })}
                </span>
              )}
              <IdleCounts asset={asset} />
              {asset.unknown > 0 && (
                <span className="text-dim">
                  {t('assets.unknownCount', { count: asset.unknown, pct: unknownPct })}
                </span>
              )}
              {asset.partial && health !== 'partial' && (
                <span className="text-warn">{t('assets.health.partial')}</span>
              )}
            </span>
          </div>
          <HealthBar ok={asset.ok} warn={asset.warn} bad={asset.bad} total={asset.total} className="h-1.5" />
        </div>
      ) : health === 'error' ? (
        <div className="flex h-6 flex-col justify-end">
          <div className="h-1.5 rounded-full bg-bad-soft/70" aria-hidden />
        </div>
      ) : (
        <div className="h-6" />
      )}

      <div className="flex min-h-[18px] items-center text-xs">
        <IssueSummary asset={asset} health={health} footnote={footnote} />
      </div>
      {footnote && health !== 'error' && (
        <p className="m-0 truncate text-[11px] text-muted">{footnote}</p>
      )}
    </div>
  );

  const cardClass = cx(
    'flex min-w-0 flex-col rounded-lg border border-line bg-bg/45 p-3.5',
    absent && 'opacity-80',
    to && 'motion-fast transition-colors hover:border-line-strong hover:bg-panel-2/60 focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-accent',
    className,
  );

  if (to) {
    return (
      <Link to={to} className={cardClass}>
        {content}
      </Link>
    );
  }
  return <div className={cardClass}>{content}</div>;
}

function AbsentAssetChip({ asset, admin }: { asset: Asset; admin: boolean }) {
  const { t } = useTranslation('home');
  const Icon = icons[asset.kind];
  const to = setup(asset.kind, admin);

  const inner = (
    <>
      <Icon size={12} strokeWidth={1.8} aria-hidden className="shrink-0 text-dim" />
      <span className="truncate font-medium text-muted">{t(`assets.kinds.${asset.kind}`)}</span>
      {to && <ChevronRight size={11} aria-hidden className="shrink-0 text-dim" />}
    </>
  );

  const chipClass = cx(
    'inline-flex min-w-0 items-center gap-1.5 rounded-md border border-dashed border-line/80 bg-bg/40 px-2.5 py-1 text-xs',
    to && 'motion-fast transition-colors hover:border-line-strong hover:bg-panel-2/50 hover:text-fg focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-accent',
  );

  if (to) {
    return (
      <Link to={to} className={chipClass}>
        {inner}
      </Link>
    );
  }
  return <span className={chipClass}>{inner}</span>;
}

export function AssetsPanel({ query, admin, className }: { query: UseQueryResult<HomeAssets>; admin: boolean; className?: string }) {
  const { t } = useTranslation('home');
  const { data } = query;
  const byKind = new Map(data?.items.map(item => [item.kind, item]));
  const hasProblems =
    query.isError ||
    !!data?.items.some(item => item.stale || item.state === 'error' || item.partial);

  const ordered = assetKinds
    .map(kind => byKind.get(kind))
    .filter((asset): asset is Asset => Boolean(asset));
  const clusters = byKind.get('clusters');
  const clustersUnavailable = Boolean(
    clusters &&
    (clusters.state === 'error' ||
      (clusters.state === 'ok' && clusters.total > 0 && clusters.ok === 0 && clusters.bad === clusters.total)),
  );
  const collapseK8sChildren =
    clustersUnavailable &&
    ordered.some(asset => (asset.kind === 'nodes' || asset.kind === 'pods') && asset.state === 'error');
  const activeAssets = ordered.filter(asset => {
    if (asset.state === 'absent') return false;
    if (collapseK8sChildren && (asset.kind === 'nodes' || asset.kind === 'pods') && asset.state === 'error') {
      return false;
    }
    return true;
  });
  const absentAssets = ordered.filter(asset => asset.state === 'absent');

  return (
    <HomePanel
      title={t('assets.title')}
      warning={hasProblems ? t('assets.incomplete') : undefined}
      className={className}
    >
      {query.isError && !data ? (
        <BlockError message={t('loadFailed')} retryLabel={t('retry')} onRetry={() => void query.refetch()} />
      ) : !data ? (
        <SkeletonRows rows={3} />
      ) : (
        <div className="flex flex-col">
          {activeAssets.length > 0 && (
            <div
              className={cx(
                'grid grid-cols-1 gap-3 p-3.5',
                (activeAssets.length === 2 || activeAssets.length === 4) && '@[520px]:grid-cols-2',
                activeAssets.length === 5 && '@[520px]:grid-cols-2 @[820px]:grid-cols-6',
                (activeAssets.length === 3 || activeAssets.length >= 6) && '@[520px]:grid-cols-2 @[820px]:grid-cols-3',
              )}
            >
              {activeAssets.map((asset, index) => (
                <AssetTile
                  key={asset.kind}
                  asset={asset}
                  admin={admin}
                  wide={activeAssets.length === 1}
                  footnote={
                    collapseK8sChildren && asset.kind === 'clusters'
                      ? t('assets.k8sChildrenUnavailable')
                      : undefined
                  }
                  className={
                    activeAssets.length === 5
                      ? index < 3
                        ? '@[820px]:col-span-2'
                        : '@[820px]:col-span-3'
                      : undefined
                  }
                />
              ))}
            </div>
          )}
          {absentAssets.length > 0 && (
            <div
              className={cx(
                'flex flex-wrap items-center gap-2 px-3.5 py-2 text-xs',
                activeAssets.length > 0 && 'border-t border-panel-2 bg-bg/25',
              )}
            >
              <span className="text-dim">{t('assets.absentLabel')}</span>
              {absentAssets.map(asset => (
                <AbsentAssetChip key={asset.kind} asset={asset} admin={admin} />
              ))}
            </div>
          )}
        </div>
      )}
    </HomePanel>
  );
}
