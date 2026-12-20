import type { TFunction } from 'i18next';
import type { UseQueryResult } from '@tanstack/react-query';
import { Activity, Box, ChevronRight, Cpu, Network, Server, ShipWheel, type LucideIcon } from 'lucide-react';
import { useTranslation } from 'react-i18next';
import { Link } from 'react-router';
import { formatNumber, formatPercent } from '../../lib/format';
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

/** Keep the legend and the bar in the same order, including idle assets without samples. */
export function HealthDistribution({ asset }: { asset: Asset }) {
  const { t } = useTranslation('home');
  const { idle, trafficUnknown } = idleSplit(asset);
  const entries = [
    [asset.ok, 'bg-plot-ok', `${t('assets.healthyPrefix')} ${formatNumber(asset.ok)}`],
    [asset.warn, 'bg-plot-warn', t('assets.health.warn', { count: asset.warn })],
    [asset.bad, 'bg-plot-bad', t('assets.health.bad', { count: asset.bad })],
    [asset.unknown, 'bg-dim', t('assets.health.unknown', { count: asset.unknown })],
    [idle, 'bg-line-strong', t('assets.idleCount', { count: idle })],
    [trafficUnknown, 'bg-traffic-unknown/60', t('assets.trafficUnknownCount', { count: trafficUnknown })],
  ] as const;
  const visible = entries.filter(([count]) => count > 0);
  return (
    <>
      <HealthBar total={asset.total} segments={visible} />
      <span className="flex flex-wrap items-center gap-x-4 gap-y-1 text-xs text-muted">
        {visible.map(([, color, label]) => (
          <span key={color} className="inline-flex items-center gap-1.5">
            <span aria-hidden className={cx('size-2 rounded-sm', color)} />
            {label}
          </span>
        ))}
      </span>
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
  if (health === 'absent') return <span className="truncate text-muted">{t('assets.setupHint')}</span>;
  if (health === 'error') return <span className="truncate text-bad">{footnote ?? t('loadFailed')}</span>;
  if (health === 'empty') return <span className="truncate text-muted">{t('assets.none')}</span>;

  const issues = asset.issues ?? [];
  if (issues.length === 0) {
    if (health === 'healthy' && !asset.partial) {
      return <span className="truncate text-muted">{t('assets.fine')}</span>;
    }
    if (health === 'unknown_majority' || health === 'unknown') {
      const pct = formatPercent(asset.total > 0 ? asset.unknown / asset.total : null);
      return (
        <span className="truncate text-muted">
          {t('assets.unknownCount', { count: asset.unknown, pct })}
        </span>
      );
    }
    if (asset.partial || health === 'partial') {
      return <span className="truncate text-warn">{t('assets.partialCoverage')}</span>;
    }
    return <span className="truncate text-muted">{idleLabel(asset, t)}</span>;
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
  return <span className="truncate text-muted">{text}</span>;
}

function AssetRow({ asset, stale, footnote }: { asset: Asset; stale: boolean; footnote?: string }) {
  const { t } = useTranslation('home');
  const Icon = icons[asset.kind];
  const health = deriveHealth(asset);
  const badge = healthDisplay(asset, health, t);
  const readable = asset.state === 'ok';
  const chart = readable && !stale && asset.total > 0;
  const showIssues = chart ? !!asset.issues?.length || asset.partial : health !== 'healthy';
  return (
    <Link to={target(asset)} className="motion-fast flex min-w-0 grow flex-col justify-center gap-2 px-4 py-3 text-[13px] transition-colors hover:bg-panel-2 focus-visible:-outline-offset-2">
      <div className="flex flex-wrap items-center gap-x-3 gap-y-1">
        <span className="inline-flex items-center gap-2 font-medium">
          <Icon size={15} aria-hidden className="text-muted" />{t(`assets.kinds.${asset.kind}`)}
        </span>
        {(!chart || asset.partial || health === 'unknown_majority') && (
          <StatusPill tone={stale ? 'warn' : badge.tone}>{stale ? t('notes.previous') : badge.label}</StatusPill>
        )}
        {readable && <span className="ml-auto flex items-center gap-1.5 text-xs text-muted">
          {t('assets.healthyPrefix')}
          <span className="text-sm font-medium tabular-nums text-fg">{formatNumber(asset.ok)} / {formatNumber(asset.total)}</span>
        </span>}
      </div>
      {chart && <HealthDistribution asset={asset} />}
      {(showIssues || footnote) && (
        <div className="flex min-w-0 flex-wrap items-center gap-x-3 gap-y-1 text-xs text-muted">
          <IssueSummary asset={asset} health={health} footnote={footnote} />
          {asset.partial && health !== 'partial' && <span className="text-warn">{t('assets.health.partial')}</span>}
          {footnote && health !== 'error' && <span>{footnote}</span>}
        </div>
      )}
    </Link>
  );
}

function AbsentAssetChip({ asset, admin }: { asset: Asset; admin: boolean }) {
  const { t } = useTranslation('home');
  const Icon = icons[asset.kind];
  const to = setup(asset.kind, admin);

  const inner = (
    <>
      <Icon size={12} strokeWidth={1.8} aria-hidden className="shrink-0 text-muted" />
      <span className="truncate font-medium text-muted">{t(`assets.kinds.${asset.kind}`)}</span>
      {to && <ChevronRight size={11} aria-hidden className="shrink-0 text-muted" />}
    </>
  );

  const chipClass = cx(
    'inline-flex min-h-8 min-w-0 items-center gap-1.5 rounded-md px-2 py-1 text-[13px] pointer-coarse:min-h-11',
    to && 'motion-fast transition-colors hover:bg-panel-2 hover:text-fg focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-accent',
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
      scrollHeight="fill"
      warning={hasProblems ? t('assets.incomplete') : undefined}
      className={className}
    >
      {query.isError && !data ? (
        <BlockError message={t('loadFailed')} retryLabel={t('retry')} onRetry={() => void query.refetch()} />
      ) : !data ? (
        <SkeletonRows rows={3} />
      ) : (
        <div className="flex grow flex-col">
          {activeAssets.length > 0 && (
            <div className="flex grow flex-col divide-y divide-line">
              {activeAssets.map(asset => (
                <AssetRow
                  key={asset.kind} asset={asset} stale={!!asset.stale || query.isError}
                  footnote={collapseK8sChildren && asset.kind === 'clusters' ? t('assets.k8sChildrenUnavailable') : undefined}
                />
              ))}
            </div>
          )}
          {absentAssets.length > 0 && (
            <div
              className={cx(
                'flex flex-wrap items-center gap-x-1 gap-y-1 px-4 py-2 text-xs',
                activeAssets.length > 0 && 'border-t border-line',
              )}
            >
              <span className="text-muted">{query.isError ? t('notes.previous') : t('assets.absentLabel')}</span>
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
