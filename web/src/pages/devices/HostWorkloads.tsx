import { ChevronRight } from 'lucide-react';
import { useTranslation } from 'react-i18next';
import { Link } from 'react-router';
import { useTimezone } from '../../lib/session';
import { Badge, BlockError, panelHeightClass, ScrollFade, Tooltip, useArrivals } from '../../ui';
import { cx } from '../../ui/cx';
import { HomePanel, SkeletonRows } from '../home/parts';
import { reasonText, siteTime } from '../topology/format';
import { useHostWorkloads, type AssetNode } from './api';
import { Missing, NodeStatus, TypeChip } from './blocks';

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
  const timezone = useTimezone();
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
            <ul>
              {items.map(({ node, via, stale, last_seen_at: seen }) => {
                const why = node.reason ? reasonText(node.reason) : '';
                return (
                  <li key={node.id} className={cx('border-t border-panel-2 first:border-t-0', arrived(node.id) && 'ui-reveal')}>
                    <Link to={nodeHref(node)} data-quiet-focus className="group motion-fast flex flex-wrap items-center gap-x-2 gap-y-1.5 px-4 py-2.5 @[540px]:flex-nowrap @[540px]:gap-x-3 text-[13px] transition-colors hover:bg-panel-2 focus-visible:bg-panel-2">
                      <span className="mr-auto @[540px]:mr-0 @[540px]:w-28 @[540px]:shrink-0"><TypeChip node={node} /></span>
                      <span className="order-first flex min-w-0 basis-full flex-col @[540px]:order-none @[540px]:flex-1">
                        <span className="truncate font-mono text-xs font-medium text-fg">{node.name}</span>
                        {why && <span className="truncate text-xs text-muted">{why}</span>}
                      </span>
                      {seen ? (
                        <Tooltip content={t('workloads.seenAt', { time: siteTime(seen, timezone) })}>
                          <span tabIndex={0} className="hidden shrink-0 rounded-sm text-xs text-dim outline-offset-2 @[540px]:inline">
                            {t(`workloads.via.${via || 'unknown'}`, { defaultValue: via })}
                          </span>
                        </Tooltip>
                      ) : (
                        <span className="hidden shrink-0 text-xs text-dim @[540px]:inline">
                          {t(`workloads.via.${via || 'unknown'}`, { defaultValue: via })}
                        </span>
                      )}
                      {(stale || node.stale) && <Badge tone="warn">{t('workloads.stale')}</Badge>}
                      <NodeStatus status={node.status} />
                      <ChevronRight size={14} aria-hidden className="motion-fast shrink-0 text-dim transition-transform group-hover:translate-x-0.5" />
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
