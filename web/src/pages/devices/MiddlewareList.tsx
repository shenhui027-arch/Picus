import { useMemo } from 'react';
import { useAssetFocus, type AssetOrigin } from './assetOrigin';
import { useTranslation } from 'react-i18next';
import { Link, useLocation, useNavigate } from 'react-router';
import { MissingValue } from '../../../packages/ui/src/data.js';
import { formatAgo } from '../../lib/format';
import { useTimezone } from '../../lib/session';
import { Badge, Button, buttonClass, Donut, EmptyState, HorizontalBarChart, LegendItem, Pagination, PinnedPage, SkeletonRows, StackBar, StaleStrip, Table, TBody, Td, Th, THead, Tooltip, Tr, type ChartSegment } from '../../ui';
import { nodeDisplayName, siteTime, typeName } from '../topology/format';
import { endpointText, middlewarePageSize, useMiddlewareList, type AssetNode, type MiddlewareInstance } from './api';
import { AssetFilters, useAssetPage } from './AssetFilters';
import { LivenessBadge, sourceText } from './blocks';
import { deriveMiddlewareSummary } from './resourceBuckets';
import { ResourcesHeader } from './ResourcesHeader';

// Keep identity, listening state and stale evidence together, even in a narrow split view.
const typeColumn = 'hidden w-28 @[740px]:table-cell';
const hostColumn = 'hidden w-36 @[560px]:table-cell @[1200px]:w-44';
const portColumn = 'hidden w-[72px] text-right @[740px]:table-cell';
const dependentColumn = 'hidden w-[17%] @[920px]:table-cell';
const sourceColumn = 'hidden w-[14%] @[1080px]:table-cell';
const timeColumn = 'hidden w-36 text-right @[440px]:table-cell @[920px]:w-40';
const shownDependents = 2;

/** The services that use an instance: the first two by name, the rest folded into "+n" with all of them on hover. */
/** traced: the instance is in the service graph, the only source of who depends on it. */
function Dependents({ items, traced }: { items: AssetNode[]; traced: boolean }) {
  const { t } = useTranslation('devices');
  if (items.length === 0) return traced
    ? <MissingValue label={t('middleware.noDependents')} />
    : <span className="block truncate text-xs text-muted" title={t('middleware.noTraces')}>{t('middleware.noTraces')}</span>;
  const names = items.map(nodeDisplayName);
  const preview = names.slice(0, shownDependents).join(t('middleware.separator'));
  const head = <span title={preview} className="truncate font-mono text-xs">{preview}</span>;
  if (names.length <= shownDependents) return <span className="flex min-w-0">{head}</span>;
  return (
    <Tooltip content={names.join(t('middleware.separator'))}>
      <span tabIndex={0} className="flex min-w-0 items-center gap-1 rounded-sm outline-offset-2">
        {head}
        <span className="shrink-0 rounded bg-panel-2 px-1 text-xs tabular-nums text-muted">+{names.length - shownDependents}</span>
      </span>
    </Tooltip>
  );
}

function Row({ item, now, timezone }: { item: MiddlewareInstance; now: string; timezone: string | undefined }) {
  const { t } = useTranslation(['devices', 'topology']);
  const navigate = useNavigate();
  const { pathname, search } = useLocation();
  const state = { from: pathname + search, rowId: item.id };
  const to = `/devices/middleware/${item.id}`;
  const hostTo = item.host ? (item.host.device_id ? `/devices/hosts/${item.host.device_id}` : `/topology?node=${item.host.id}`) : '';
  const sources = (item.sources ?? []).map(sourceText).join(t('topology:list.separator'));
  const type = typeName(item.kind, item.subtype);
  const address = item.address || item.peer_endpoints?.map(endpointText).join(', ');
  const seen = item.last_seen_at ? formatAgo(item.last_seen_at, now)
    : item.sources?.includes('manual') ? t('middleware.manual') : t('values.noData');
  return (
    <Tr data-asset-row={item.id} onClick={() => navigate(to, { state })} className="motion-fast transition-colors">
      <Td>
        <Link to={to} state={state} title={nodeDisplayName(item)} className="motion-fast block truncate rounded-sm font-mono font-medium leading-5 text-fg transition-colors hover:text-accent-fg">
          {nodeDisplayName(item)}
        </Link>
        <div className="flex items-baseline gap-1.5 text-xs text-muted">
          <span className="max-w-[45%] shrink-0 truncate @[740px]:hidden" title={type}>{type}</span>
          {!item.display_name && item.host && <span className="max-w-[55%] truncate font-mono @[560px]:hidden" title={item.host.name}>{item.host.name}</span>}
          <span title={address} className={`truncate ${address ? 'font-mono' : ''} ${item.host ? 'hidden @[560px]:block' : ''}`}>
            {address || t('middleware.noAddress')}
          </span>
        </div>
      </Td>
      <Td>
        <LivenessBadge liveness={item.liveness} reason={item.liveness_reason} />
        <span className="block truncate text-xs text-muted @[440px]:hidden">
          {item.stale ? <span className="text-warn">{t('middleware.stale')}</span> : seen}
        </span>
      </Td>
      <Td className={typeColumn}><span title={type} className="block truncate text-muted">{type}</span></Td>
      <Td className={hostColumn}>
        {item.host ? (
          <Link to={hostTo} state={item.host.device_id ? state : undefined} title={item.host.name} className="motion-fast block truncate rounded-sm font-mono text-xs text-fg transition-colors hover:text-accent-fg">{item.host.name}</Link>
        ) : <MissingValue label={t('middleware.noHost')} />}
      </Td>
      <Td className={portColumn}>{item.port > 0 ? item.port : <MissingValue label={t('middleware.unknownPort')} />}</Td>
      <Td className={dependentColumn}><Dependents items={item.dependents ?? []} traced={Boolean(item.sources?.includes('traces'))} /></Td>
      <Td className={sourceColumn}>
        {sources ? (
          <Tooltip content={sources}>
            <span tabIndex={0} data-row-tooltip="" className="block truncate rounded-sm text-xs text-muted outline-offset-2">{sources}</span>
          </Tooltip>
        ) : <MissingValue label={t('values.noData')} />}
      </Td>
      <Td className={`${timeColumn} text-muted`}>
        <span className="inline-flex flex-wrap items-center justify-end gap-x-1.5 gap-y-0.5">
          {item.last_seen_at ? (
            <Tooltip content={siteTime(item.last_seen_at, timezone)}>
              <time dateTime={item.last_seen_at} tabIndex={0} data-row-tooltip="" className="whitespace-nowrap rounded-sm outline-offset-2">{seen}</time>
            </Tooltip>
          ) : seen}
          {item.stale && <Badge tone="warn">{t('middleware.stale')}</Badge>}
        </span>
      </Td>
    </Tr>
  );
}

/** The server searches all visible instances. A single page cannot provide global counts or filters. */
export function MiddlewareList({ origin }: { origin?: AssetOrigin }) {
  const { t } = useTranslation(['devices', 'topology']);
  const { setParams, query, page, goTo, clearFilters } = useAssetPage();
  const timezone = useTimezone();
  const list = useMiddlewareList(query, page);
  // Previous results belong to another page or query. Never let a click open one as a new match.
  const data = list.isPlaceholderData ? undefined : list.data;
  useAssetFocus(origin, !!data);
  const items = data?.items ?? [];
  const isEmpty = data?.total === 0 && !query;
  const showSearch = !isEmpty && (!list.isError || Boolean(data || query));
  const hasPager = items.length > 0 && data && data.total > middlewarePageSize;

  const summary = useMemo(() => {
    if (!data) return undefined;
    if (data.summary) return data.summary;
    // Client-side fallback only when the entire result set is present.
    if (data.total <= (data.items?.length ?? 0) && (data.items?.length ?? 0) > 0) {
      return deriveMiddlewareSummary(data.items ?? []);
    }
    return undefined;
  }, [data]);

  const livenessSegments: ChartSegment[] = useMemo(() => {
    if (!summary) return [];
    return [
      { value: summary.liveness.up ?? 0, tone: 'ok', label: t('middleware.liveness.up') },
      { value: summary.liveness.down ?? 0, tone: 'bad', label: t('middleware.liveness.down') },
      { value: summary.liveness.unknown ?? 0, tone: 'neutral', label: t('middleware.liveness.unknown') },
    ];
  }, [summary, t]);
  const summaryTotal = livenessSegments.reduce((sum, seg) => sum + seg.value, 0);

  const subtypeBars = useMemo(() => {
    if (!summary) return [];
    return summary.subtypes.slice(0, 8).map(entry => ({
      key: entry.subtype,
      label: entry.subtype ? typeName('middleware', entry.subtype) : t('middleware.summary.otherSubtype'),
      value: entry.count,
      tone: (query && entry.subtype && query.toLowerCase() === entry.subtype.toLowerCase() ? 'accent' : 'info') as 'accent' | 'info',
    }));
  }, [summary, query, t]);

  const filterSubtype = (subtype: string) => {
    if (!subtype) return;
    setParams(previous => {
      const next = new URLSearchParams(previous);
      const current = next.get('q') ?? '';
      if (current.toLowerCase() === subtype.toLowerCase()) next.delete('q');
      else next.set('q', subtype);
      next.delete('page');
      return next;
    }, { replace: true });
  };

  return (
    <PinnedPage
      scroll="card"
      fill={hasPager}
      scrollKey={`${page}:${query}`}
      header={<>
        <ResourcesHeader hideEnroll now={data?.now} middleware={data?.middleware_total ?? (!query ? data?.total : undefined)} onRefresh={() => void list.refetch()} refreshing={list.isFetching} />
        {showSearch && (
          <AssetFilters
            label={t('middleware.searchLabel')}
            placeholder={t('middleware.searchPlaceholder')}
            matches={query ? data?.total : undefined}
          />
        )}
        {data && list.isError && <StaleStrip onRetry={() => void list.refetch()} />}
      </>}
      footer={hasPager && data && (
        <Pagination jump page={page} pageSize={middlewarePageSize} total={data.total} onPage={goTo} />
      )}
    >
      {list.isPending || list.isPlaceholderData ? (
        <SkeletonRows rows={4} />
      ) : list.isError && !data ? (
        <EmptyState tone="bad" title={t('middleware.loadFailed', { reason: list.error.message })} action={<Button size="sm" onClick={() => void list.refetch()}>{t('list.retry')}</Button>} />
      ) : isEmpty ? (
        <EmptyState title={t('middleware.empty')} action={<Link to="/topology?type=mw" className={buttonClass()}>{t('middleware.openTopology')}</Link>} />
      ) : data && (
        <section aria-label={t('middleware.regionLabel')} className="@container">
          {summary && summaryTotal > 0 && (
            <div className="grid gap-4 border-b border-line bg-bg/40 px-4 py-3 md:grid-cols-[minmax(0,260px)_minmax(0,1fr)] md:items-center">
              <div className="flex flex-col gap-2">
                <div className="flex items-center justify-between gap-2">
                  <span className="text-xs font-medium text-muted">{t('middleware.summary.liveness')}</span>
                  {summary.stale > 0 && (
                    <Badge tone="warn">{t('middleware.summary.staleCount', { count: summary.stale })}</Badge>
                  )}
                </div>
                <div className="flex items-center gap-3">
                  <Donut
                    subject="middleware:liveness"
                    size={54}
                    thickness={6}
                    segments={livenessSegments}
                    center={summaryTotal}
                  />
                  <div className="flex min-w-0 flex-1 flex-col gap-2">
                    <StackBar subject="middleware:liveness-bar" segments={livenessSegments} />
                    <div className="flex flex-wrap gap-x-3 gap-y-1">
                      {livenessSegments.map(seg => (
                        <LegendItem key={seg.label} segment={seg} />
                      ))}
                    </div>
                  </div>
                </div>
              </div>
              {subtypeBars.length > 0 && (
                <div className="min-w-0 border-t border-panel-2 pt-3 md:border-l md:border-t-0 md:pl-4 md:pt-0">
                  <HorizontalBarChart
                    sourceKey="middleware-subtypes"
                    title={t('middleware.summary.subtypes')}
                    ariaLabel={t('middleware.summary.subtypes')}
                    items={subtypeBars}
                    height={Math.max(120, Math.min(200, subtypeBars.length * 24 + 28))}
                    onItemClick={key => filterSubtype(key)}
                  />
                </div>
              )}
            </div>
          )}
          {items.length === 0 && data.total > 0 ? (
            <EmptyState title={t('middleware.pastEnd')} action={<Button onClick={() => goTo(1)}>{t('middleware.firstPage')}</Button>} />
          ) : items.length === 0 ? (
            <EmptyState title={t('middleware.noMatch')} action={<Button onClick={clearFilters}>{t('filters.clear')}</Button>} />
          ) : (
            <Table aria-label={t('middleware.tableLabel')} className="table-fixed">
              <THead>
                <tr>
                  <Th>{t('middleware.columns.name')}</Th>
                  <Th className="w-28">{t('middleware.columns.liveness')}</Th>
                  <Th className={typeColumn}>{t('middleware.columns.type')}</Th>
                  <Th className={hostColumn}>{t('middleware.columns.host')}</Th>
                  <Th className={portColumn}>{t('middleware.columns.port')}</Th>
                  <Th className={dependentColumn}>{t('middleware.columns.dependents')}</Th>
                  <Th className={sourceColumn}>{t('middleware.columns.sources')}</Th>
                  <Th className={timeColumn}>{t('middleware.columns.lastSeen')}</Th>
                </tr>
              </THead>
              <TBody>
                {items.map(item => <Row key={item.id} item={item} now={data.now} timezone={timezone} />)}
              </TBody>
            </Table>
          )}
        </section>
      )}
    </PinnedPage>
  );
}
