import { ChevronRight } from 'lucide-react';
import { useState } from 'react';
import { useTranslation } from 'react-i18next';
import { Link, useSearchParams } from 'react-router';
import { serviceContext } from '../telemetry/serviceContext';
import { Badge, BlockError, panelHeightClass, ScrollFade, SearchBox, Tooltip, useArrivals } from '../../ui';
import { CountFilter } from '../../../packages/ui/src/history.js';
import { FilterBar } from '../../../packages/ui/src/data.js';
import { cx } from '../../ui/cx';
import { HomePanel, SkeletonRows } from '../home/parts';
import { reasonText, typeName } from '../topology/format';
import { useHostWorkloads, type AssetNode } from './api';
import { Missing, NodeStatus, ObservedTime } from './blocks';

/** Where a node opens: a service, a middleware instance or a managed host its own page, anything else its place on the topology. */
export function nodeHref(node: Pick<AssetNode, 'id' | 'kind' | 'device_id'>, params?: URLSearchParams): string {
  if (node.kind === 'middleware') return `/devices/middleware/${node.id}`;
  const context = params && serviceContext(params).toString();
  const search = context ? `?${context}` : '';
  if (node.kind === 'service') return `/services/${node.id}${search}`;
  if (node.kind === 'host' && node.device_id) return `/devices/hosts/${node.device_id}${search}`;
  // Containers are folded into their host on the canvas unless asked for.
  const target = new URLSearchParams(context);
  target.set('node', String(node.id));
  if (node.kind === 'container') {
    target.set('view', 'deploy');
    target.set('containers', '1');
  }
  return `/topology?${target}`;
}

const category = (node: AssetNode) => node.kind === 'service' ? 'services' : node.kind === 'middleware' ? 'middleware' : 'others';

/** A runs_on edge links a topology node to this host. It does not establish process liveness. */
export function HostWorkloads({ deviceId, offline }: { deviceId: number; offline: boolean }) {
  const [params] = useSearchParams();
  const { t } = useTranslation(['devices', 'topology']);
  const [search, setSearch] = useState('');
  const [filter, setFilter] = useState('all');
  const query = useHostWorkloads(deviceId);
  const { data } = query;
  const items = data?.items ?? [];
  const arrived = useArrivals(data ? items.map(item => item.node.id) : undefined);
  const counts = { all: items.length, services: 0, middleware: 0, others: 0 };
  for (const { node } of items) counts[category(node)]++;
  const options = Object.entries(counts).filter(([, count]) => count > 0).map(([value, count]) => ({
    value, label: t(`workloads.${value}`), count,
  }));
  const selected = options.some(option => option.value === filter) ? filter : 'all';
  const needle = search.trim().toLowerCase();
  const shown = items.filter(({ node }) => (selected === 'all' || category(node) === selected) &&
    (!needle || node.name.toLowerCase().includes(needle) || typeName(node.kind, node.subtype).toLowerCase().includes(needle)));
  const historical = offline || query.isError || shown.every(item => item.stale || item.node.stale);
  const title = t(counts.others ? 'workloads.mixedTitle' : 'workloads.title');
  const summary = options.length === 2 && <span className="flex gap-1.5 text-[13px] text-muted">{options[1].label} {options[1].count}</span>;
  return (
    <HomePanel className="grow" title={title} hint={t('workloads.hint')} action={summary} warning={data && query.isError ? t('stale') : undefined}>
      {data ? (
        data.state === 'not_in_topology' ? (
          <Missing>{t('workloads.notInTopology')}</Missing>
        ) : items.length === 0 ? (
          <Missing>{t('workloads.none')}</Missing>
        ) : (
          <>
            {(options.length > 2 || items.length > 5 || search || historical) && (
              <div className="flex min-w-0 flex-col gap-2 border-b border-panel-2 px-4 py-2.5">
                <FilterBar label={title}>
                  {options.length > 2 && <CountFilter label={title} options={options} value={selected} onChange={setFilter} />}
                  {(items.length > 5 || search) && <SearchBox label={t('history.search')} placeholder={t('history.search')}
                    value={search} onChange={setSearch} className="min-w-0 flex-[1_1_10rem]" />}
                </FilterBar>
                {historical && shown.length > 0 && <p className="text-xs leading-5 text-muted">{t('workloads.historical')}</p>}
              </div>
            )}
            {!shown.length && <Missing>{t('history.noMatch')}</Missing>}
            {/* On wide screens the adjacent incident and restart lists set the available height. */}
            <ScrollFade key={selected + needle} className={cx(panelHeightClass('sm', 'max'), items.length > 5 && '@[840px]/host:basis-56 @[840px]/host:max-h-none')}>
              <ul>
                {shown.map(({ node, via, stale, last_seen_at: seen }) => {
                  const why = node.reason ? reasonText(node.reason) : '';
                  const old = historical || stale || node.stale;
                  return (
                    <li key={node.id} className={cx('border-t border-panel-2 first:border-t-0', arrived(node.id) && 'ui-reveal')}>
                      <Link to={nodeHref(node, params)} data-quiet-focus className="group motion-fast flex min-w-0 items-center gap-2 px-4 py-2.5 text-[13px] transition-colors hover:bg-panel-2 focus-visible:bg-panel-2">
                        <span className="flex min-w-0 flex-1 flex-col gap-0.5">
                          <Tooltip content={<span className="font-mono [overflow-wrap:anywhere]">{node.name}</span>}>
                            <span className="line-clamp-2 font-mono font-medium text-fg [overflow-wrap:anywhere]">{node.name}</span>
                          </Tooltip>
                          <span className="flex min-w-0 flex-wrap items-baseline gap-x-2 text-xs leading-5 text-muted [overflow-wrap:anywhere]">
                            <span>{typeName(node.kind, node.subtype)}</span>
                            {via && <span>{t(`workloads.via.${via}`, { defaultValue: via })}</span>}
                            {seen && <span>{t('middleware.columns.lastSeen')} <ObservedTime at={seen} now={data.now} inLink /></span>}
                            {why && <span>{why}</span>}
                          </span>
                        </span>
                        {!historical && (stale || node.stale) && <Badge tone="warn">{t('workloads.stale')}</Badge>}
                        {(node.status !== 'unknown' || !why) && (old
                          ? <span className="text-xs text-muted">{t(`topology:status.${node.status}`)}</span>
                          : <NodeStatus status={node.status} />)}
                        <ChevronRight size={14} aria-hidden className="motion-fast shrink-0 text-muted transition-transform group-hover:translate-x-0.5" />
                      </Link>
                    </li>
                  );
                })}
              </ul>
            </ScrollFade>
          </>
        )
      ) : query.isError ? (
        <BlockError message={query.error.message} onRetry={() => void query.refetch()} />
      ) : (
        <SkeletonRows rows={4} />
      )}
    </HomePanel>
  );
}
