import type { UseQueryResult } from '@tanstack/react-query';
import { Activity, Box, ChevronRight, Cpu, Network, Server, ShipWheel, type LucideIcon } from 'lucide-react';
import { useTranslation } from 'react-i18next';
import { Link } from 'react-router';
import { Count, Swap, Tooltip, type Tone } from '../../ui';
import { cx } from '../../ui/cx';
import { assetKinds, type Asset, type AssetKind, type HomeAssets } from './api';
import { Dot, HealthBar, HomePanel, PanelError } from './parts';

const icons: Record<AssetKind, LucideIcon> = { hosts: Server, clusters: ShipWheel, nodes: Cpu, pods: Box, network: Network, services: Activity };

/** Where a row leads: the list behind it, already filtered to what is wrong when something is. */
function target(asset: Asset): string {
  const troubled = asset.warn + asset.bad > 0;
  const cluster = asset.focus > 0 ? `/kube/${asset.focus}` : '';
  switch (asset.kind) {
    case 'hosts': return troubled ? '/devices?health=abnormal' : '/devices';
    case 'clusters': return cluster || '/kube';
    case 'nodes': return cluster ? `${cluster}/nodes` : '/kube';
    case 'pods': return cluster ? `${cluster}/pods${asset.bad > 0 ? '?health=unhealthy' : ''}` : '/kube';
    case 'network': return '/topology?type=net';
    case 'services': return troubled ? '/services?status=abnormal' : '/services';
  }
}

/** Where to connect a class that has nothing yet; null when the caller cannot open that page. */
function setup(kind: AssetKind, admin: boolean): string | null {
  switch (kind) {
    case 'hosts': return '/settings/edge';
    case 'clusters':
    case 'nodes':
    case 'pods': return admin ? '/settings/kubernetes' : null;
    case 'services': return admin ? '/settings/datasources' : null;
    case 'network': return '/topology';
  }
}

const issueTone: Record<string, Tone> = { bad: 'bad', warn: 'warn', unknown: 'neutral' };
const maxNamed = 2;

/** The line beside the bar: what is wrong by name, or a short all-clear. */
function Note({ asset }: { asset: Asset }) {
  const { t } = useTranslation('home');
  if (asset.state === 'absent') return <span className="text-dim">{t('assets.absent')}</span>;
  if (asset.state === 'error') return <span className="inline-flex items-center gap-1.5 text-muted"><Dot tone="bad" />{t('loadFailed')}</span>;
  const issues = asset.issues ?? [];
  if (issues.length === 0) {
    if (asset.total === 0) return <span className="text-dim">{t('assets.none')}</span>;
    return <span className="inline-flex items-center gap-1.5 text-muted"><Dot tone="ok" />{t('assets.fine')}</span>;
  }
  // At most two names, those of one status sharing one word: "a、b 故障 · c 受影响，另 3 个".
  const listed = issues.slice(0, maxNamed);
  const groups = (['bad', 'warn', 'unknown'] as const)
    .map(status => ({ status, names: listed.filter(issue => issue.status === status).map(issue => issue.name) }))
    .filter(group => group.names.length > 0)
    .map(({ status, names }) => t('assets.issue', {
      names: names.join(t('assets.nameSeparator')),
      status: t(`assets.status.${asset.kind}.${status}`, { defaultValue: t(`assets.status.${status}`) }),
    }));
  const rest = Math.max(asset.warn + asset.bad, issues.length) - listed.length;
  const text = groups.join(t('assets.separator')) + (rest > 0 ? t('assets.more', { count: rest }) : '');
  const worst = issues.some(issue => issue.status === 'bad') ? 'bad' : issues.some(issue => issue.status === 'warn') ? 'warn' : 'neutral';
  return (
    <span className="flex min-w-0 items-center gap-1.5">
      <Dot tone={issueTone[worst]} />
      <span className="truncate text-fg">{text}</span>
    </span>
  );
}

function Row({ asset, admin }: { asset: Asset; admin: boolean }) {
  const { t } = useTranslation('home');
  const Icon = icons[asset.kind];
  const live = asset.state === 'ok';
  const absent = asset.state === 'absent';
  const to = absent ? setup(asset.kind, admin) : target(asset);
  const name = t(`assets.kinds.${asset.kind}`);
  const nameTone = absent ? 'text-muted' : 'text-fg';
  return (
    <li
      className={cx(
        'group relative grid grid-cols-[18px_minmax(0,1fr)_auto] items-center gap-x-3 gap-y-1.5 border-t border-panel-2 px-4 py-2.5 text-[13px] first:border-t-0 last:rounded-b-[9px]',
        '@[560px]:grid-cols-[18px_132px_52px_minmax(96px,1fr)_minmax(0,1.25fr)_14px] @[560px]:gap-y-0',
        to && 'motion-fast transition-colors hover:bg-panel-2 has-[a:focus-visible]:bg-panel-2 has-[a:focus-visible]:shadow-[inset_0_0_0_1.5px_var(--color-accent-fg)]',
      )}
    >
      <Icon size={16} strokeWidth={1.8} aria-hidden className={absent ? 'text-dim' : 'text-muted'} />
      {to ? (
        // The name carries the link and stretches over the row, so the hint beside the total stays its own control.
        <Link to={to} data-quiet-focus className={cx('truncate font-medium after:absolute after:inset-0 after:content-[\'\']', nameTone)}>{name}</Link>
      ) : (
        <span className={cx('truncate font-medium', nameTone)}>{name}</span>
      )}
      {live ? (
        <>
          <span className="flex items-center justify-end gap-1 text-right text-muted">
            {(asset.partial || asset.stale) && (
              <Tooltip content={t(asset.stale ? 'assets.stale' : 'assets.partial')}>
                <span tabIndex={0} aria-label={t(asset.stale ? 'assets.stale' : 'assets.partial')} className="ui-reveal relative z-10 grid size-4 place-items-center rounded-full"><Dot tone="warn" /></span>
              </Tooltip>
            )}
            <Count value={asset.total} />
          </span>
          <HealthBar ok={asset.ok} warn={asset.warn} bad={asset.bad} total={asset.total} className="col-span-2 col-start-2 @[560px]:col-span-1 @[560px]:col-start-auto" />
        </>
      ) : (
        // Nothing to count: no figure and no bar, the state alone on the right (narrow) or in the note column (wide).
        <span className="hidden @[560px]:col-span-2 @[560px]:block" />
      )}
      <Swap
        token={JSON.stringify([asset.state, asset.total === 0, asset.issues])}
        className={cx('flex min-w-0 @[560px]:col-span-1 @[560px]:col-start-auto @[560px]:justify-start', live ? 'col-span-2 col-start-2' : 'justify-end')}
      >
        <Note asset={asset} />
      </Swap>
      <ChevronRight size={14} aria-hidden className={cx('motion-fast hidden text-dim transition-transform group-hover:translate-x-0.5 @[560px]:block', !to && 'invisible')} />
    </li>
  );
}

export function AssetsPanel({ query, admin, className }: { query: UseQueryResult<HomeAssets>; admin: boolean; className?: string }) {
  const { t } = useTranslation('home');
  const { data } = query;
  return (
    <HomePanel title={t('assets.title')} warning={data && query.isError ? t('stale') : undefined} className={className}>
      {data ? (
        <ul>
          {data.items.map(asset => <Row key={asset.kind} asset={asset} admin={admin} />)}
        </ul>
      ) : query.isError ? (
        <PanelError onRetry={() => void query.refetch()} />
      ) : (
        <ul aria-hidden>
          {assetKinds.map((kind, row) => (
            <li key={kind} className="grid grid-cols-[18px_minmax(0,1fr)_auto] items-center gap-x-3 gap-y-1.5 border-t border-panel-2 px-4 py-2.5 first:border-t-0 @[560px]:grid-cols-[18px_132px_52px_minmax(96px,1fr)_minmax(0,1.25fr)_14px] @[560px]:gap-y-0">
              <span className="ui-skeleton size-4 rounded" />
              <span className="ui-skeleton my-1 h-3.5 rounded" style={{ width: `${50 + ((row * 13) % 35)}%` }} />
              <span className="ui-skeleton my-1 ml-auto h-3.5 w-7 rounded" />
              <span className="ui-skeleton col-span-2 col-start-2 h-1.5 rounded-full @[560px]:col-span-1 @[560px]:col-start-auto" />
              <span className="ui-skeleton col-span-2 col-start-2 my-1 h-3.5 w-1/2 rounded @[560px]:col-span-1 @[560px]:col-start-auto" />
              <span className="hidden @[560px]:block" />
            </li>
          ))}
        </ul>
      )}
    </HomePanel>
  );
}
