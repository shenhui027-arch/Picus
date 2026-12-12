import { ChevronRight } from 'lucide-react';
import { useTranslation } from 'react-i18next';
import { Link } from 'react-router';
import { Badge, BlockError, gridRow, panelHeightClass, ScrollFade, TagCell, Tooltip, useArrivals } from '../../ui';
import { cx } from '../../ui/cx';
import { HomePanel, SkeletonRows } from '../home/parts';
import { reasonText } from '../topology/format';
import { useHostWorkloads, type AssetNode } from './api';
import { Missing, NodeStatus, ObservedTime, TypeChip } from './blocks';

/** Where a node opens: a service, a middleware instance or a managed host its own page, anything else its place on the topology. */
export function nodeHref(node: Pick<AssetNode, 'id' | 'kind' | 'device_id'>): string {
  if (node.kind === 'middleware') return `/devices/middleware/${node.id}`;
  if (node.kind === 'service') return `/services/${node.id}`;
  if (node.kind === 'host' && node.device_id) return `/devices/hosts/${node.device_id}`;
  // Containers are folded into their host on the canvas unless asked for.
  return `/topology?${new URLSearchParams({ node: String(node.id), ...(node.kind === 'container' ? { containers: '1' } : {}) })}`;
}

/** The services, middleware and workloads the topology says run on this machine. */
export function HostWorkloads({ deviceId }: { deviceId: number }) {
  const { t } = useTranslation(['devices', 'topology']);
  const query = useHostWorkloads(deviceId);
  const { data } = query;
  const items = data?.items ?? [];
  const arrived = useArrivals(data ? items.map(item => item.node.id) : undefined);
  const services = items.filter(item => item.node.kind === 'service').length;
  const middleware = items.filter(item => item.node.kind === 'middleware').length;
  const others = items.length - services - middleware;
  const summary = items.length > 0 && (
    <span className="text-[13px] tabular-nums text-muted">
      {t(others ? 'workloads.mixedSummary' : 'workloads.summary', { services, middleware, others })}
    </span>
  );
  return (
    <HomePanel title={t(others ? 'workloads.mixedTitle' : 'workloads.title')} hint={t('workloads.hint')} action={summary} warning={data && query.isError ? t('stale') : undefined}>
      {data ? (
        data.state === 'not_in_topology' ? (
          <Missing>{t('workloads.notInTopology')}</Missing>
        ) : items.length === 0 ? (
          <Missing>{t('workloads.none')}</Missing>
        ) : (
          <ScrollFade className={panelHeightClass('lg', 'max')}>
            <ul className="grid grid-cols-[minmax(0,1fr)_auto_auto] gap-x-3 @[540px]:grid-cols-[auto_minmax(0,1fr)_auto_auto]">
              {items.map(({ node, via, stale, last_seen_at: seen }) => {
                const why = node.reason ? reasonText(node.reason) : '';
                return (
                  <li key={node.id} className={cx(gridRow, 'border-t border-panel-2 first:border-t-0', arrived(node.id) && 'ui-reveal')}>
                    <Link to={nodeHref(node)} data-quiet-focus className={cx(gridRow, 'group motion-fast gap-y-1 px-4 py-2.5 text-[13px] transition-colors hover:bg-panel-2 focus-visible:bg-panel-2')}>
                      <span className="col-span-full flex min-w-0 flex-col gap-0.5 @[540px]:col-span-1 @[540px]:col-start-2 @[540px]:row-start-1">
                        <Tooltip content={<span className="font-mono [overflow-wrap:anywhere]">{node.name}</span>}>
                          <span className="line-clamp-2 font-mono font-medium text-fg [overflow-wrap:anywhere]">{node.name}</span>
                        </Tooltip>
                        {(via || seen || why) && (
                          <span className="flex min-w-0 flex-wrap items-baseline gap-x-2 text-xs text-muted [overflow-wrap:anywhere]">
                            {via && <span>{t(`workloads.via.${via}`, { defaultValue: via })}</span>}
                            {seen && <span>{t('middleware.columns.lastSeen')} <ObservedTime at={seen} now={data.now} inLink /></span>}
                            {why && <span>{why}</span>}
                          </span>
                        )}
                      </span>
                      <span className="justify-self-start @[540px]:col-start-1 @[540px]:row-start-1 @[540px]:justify-self-stretch"><TagCell><TypeChip node={node} /></TagCell></span>
                      <span className="flex flex-wrap items-center justify-end gap-2">
                        {(stale || node.stale) && <Badge tone="warn">{t('workloads.stale')}</Badge>}
                        {(node.status !== 'unknown' || !why) && <NodeStatus status={node.status} />}
                      </span>
                      <ChevronRight size={14} aria-hidden className="motion-fast text-dim transition-transform group-hover:translate-x-0.5" />
                    </Link>
                  </li>
                );
              })}
            </ul>
          </ScrollFade>
        )
      ) : query.isError ? (
        <BlockError message={query.error.message} onRetry={() => void query.refetch()} />
      ) : (
        <SkeletonRows rows={7} lead />
      )}
    </HomePanel>
  );
}
