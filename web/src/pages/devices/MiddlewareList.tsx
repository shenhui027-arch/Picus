import { Search } from 'lucide-react';
import { useEffect, useState } from 'react';
import { useTranslation } from 'react-i18next';
import { Link, useNavigate, useSearchParams } from 'react-router';
import { formatAgo } from '../../lib/format';
import { useSystemInfo } from '../../lib/session';
import { Badge, Button, buttonClass, EmptyState, Input, Page, Pagination, Panel, Table, TBody, Td, Th, THead, Tooltip, Tr } from '../../ui';
import { siteTime, typeName } from '../topology/format';
import { endpointText, middlewarePageSize, useMiddlewareList, type AssetNode, type MiddlewareInstance } from './api';
import { LivenessBadge, Rows, sourceText, StaleStrip } from './blocks';
import { ResourcesHeader } from './ResourcesHeader';

const debounceMs = 300;
const shownDependents = 2;

/** The services that use an instance: the first two by name, the rest folded into "+n" with all of them on hover. */
/** traced: the instance is in the service graph, the only source of who depends on it. */
function Dependents({ items, traced }: { items: AssetNode[]; traced: boolean }) {
  const { t } = useTranslation('devices');
  if (items.length === 0) return <span className="text-dim">{traced ? t('middleware.none') : t('middleware.noTraces')}</span>;
  const names = items.map(item => item.name);
  const head = <span className="truncate font-mono text-xs">{names.slice(0, shownDependents).join(t('middleware.separator'))}</span>;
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
  const to = `/devices/middleware/${item.id}`;
  const hostTo = item.host ? (item.host.device_id ? `/devices/hosts/${item.host.device_id}` : `/topology?node=${item.host.id}`) : '';
  const sources = (item.sources ?? []).map(sourceText);
  const peers = (item.peer_endpoints ?? []).map(endpointText).join(', ');
  return (
    <Tr onClick={() => navigate(to)} className="motion-fast transition-colors">
      <Td className="max-w-[240px]">
        <Link to={to} onClick={event => event.stopPropagation()} className="block truncate font-mono text-xs font-medium text-fg">{item.name}</Link>
        <span className={`block truncate text-xs ${item.address || peers ? 'font-mono text-muted' : 'text-dim'}`}>{item.address || peers || t('middleware.noAddress')}</span>
      </Td>
      <Td className="whitespace-nowrap text-muted">{typeName(item.kind, item.subtype)}</Td>
      <Td className="max-w-[180px]">
        {item.host ? (
          <Link to={hostTo} onClick={event => event.stopPropagation()} className="motion-fast block truncate font-mono text-xs text-fg transition-colors hover:text-accent-fg">{item.host.name}</Link>
        ) : <span className="text-dim">{t('middleware.none')}</span>}
      </Td>
      <Td className="text-right font-mono text-xs">{item.port > 0 ? item.port : <span className="font-sans text-dim">{t('middleware.none')}</span>}</Td>
      <Td><LivenessBadge liveness={item.liveness} reason={item.liveness_reason} /></Td>
      <Td className="max-w-[200px]"><Dependents items={item.dependents ?? []} traced={(item.sources ?? []).includes('traces')} /></Td>
      <Td className="max-w-[160px] truncate text-xs text-muted max-[1279px]:hidden" title={sources.join(t('topology:list.separator'))}>{sources.length ? sources.join(t('topology:list.separator')) : <span className="text-dim">{t('middleware.none')}</span>}</Td>
      <Td className="whitespace-nowrap text-muted">
        {item.last_seen_at ? (
          <span className="inline-flex items-center gap-1.5">
            <Tooltip content={siteTime(item.last_seen_at, timezone)}><span tabIndex={0} className="rounded-sm outline-offset-2">{formatAgo(item.last_seen_at, now)}</span></Tooltip>
            {item.stale && <Badge tone="warn">{t('middleware.stale')}</Badge>}
          </span>
        ) : <span className="text-dim">{t('middleware.manual')}</span>}
      </Td>
    </Tr>
  );
}

/** `/devices/middleware`: the databases and middleware the topology knows of, searched and paged on the server. */
export function MiddlewareList() {
  const { t } = useTranslation(['devices', 'topology']);
  const [params, setParams] = useSearchParams();
  const timezone = useSystemInfo().data?.site.timezone;
  const q = params.get('q') ?? '';
  const rawPage = Number(params.get('page'));
  const page = Number.isSafeInteger(rawPage) && rawPage >= 1 ? rawPage : 1;
  const [draft, setDraft] = useState(q);
  const list = useMiddlewareList(q, page);

  // Back and forward (or a link) change the URL under the box: follow it.
  useEffect(() => setDraft(q), [q]);
  // Typing settles before it searches; a new search starts on its first page.
  useEffect(() => {
    if (draft.trim() === q) return;
    const timer = window.setTimeout(() => {
      setParams(previous => {
        const next = new URLSearchParams(previous);
        if (draft.trim()) next.set('q', draft.trim());
        else next.delete('q');
        next.delete('page');
        return next;
      }, { replace: true });
    }, debounceMs);
    return () => window.clearTimeout(timer);
  }, [draft, q, setParams]);

  const goTo = (value: number) => setParams(previous => {
    const next = new URLSearchParams(previous);
    if (value > 1) next.set('page', String(value));
    else next.delete('page');
    return next;
  });
  const clearSearch = () => {
    setDraft('');
    setParams(previous => {
      const next = new URLSearchParams(previous);
      next.delete('q');
      next.delete('page');
      return next;
    }, { replace: true });
  };

  const data = list.data;
  const items = data?.items ?? [];
  const isEmpty = Boolean(data && data.total === 0 && !q && !draft.trim());
  const showSearch = !isEmpty && !(list.isError && !data);

  return (
    <Page>
      <ResourcesHeader />

      {showSearch && (
        <div className="flex flex-wrap items-center gap-x-3 gap-y-2">
          <div className="relative flex-[1_1_220px] sm:flex-[0_1_300px]">
            <Search size={16} strokeWidth={1.8} aria-hidden className="pointer-events-none absolute left-2.5 top-2 text-muted" />
            <Input type="search" value={draft} onChange={event => setDraft(event.target.value)} aria-label={t('middleware.searchLabel')} placeholder={t('middleware.searchPlaceholder')} className="h-[34px] pl-8 [&::-webkit-search-cancel-button]:appearance-none" />
          </div>
        </div>
      )}

      {data && list.isError && <StaleStrip onRetry={() => void list.refetch()} />}

      {list.isPending ? (
        <div className="rounded-[10px] border border-line bg-panel"><Rows count={4} height="h-9" /></div>
      ) : list.isError && !data ? (
        <Panel>
          <EmptyState tone="bad" title={t('middleware.loadFailed', { reason: list.error.message })} action={<Button size="sm" onClick={() => void list.refetch()}>{t('list.retry')}</Button>} />
        </Panel>
      ) : data && data.total === 0 && !q ? (
        <Panel>
          <EmptyState title={t('middleware.empty')} action={<Link to="/topology?type=mw" className={buttonClass()}>{t('middleware.openTopology')}</Link>} />
        </Panel>
      ) : data && (
        <section aria-label={t('middleware.regionLabel')} className={`overflow-hidden rounded-[10px] border border-line bg-panel transition-opacity motion-fast ${list.isPlaceholderData ? 'opacity-60' : ''}`}>
          {items.length === 0 && data.total > 0 ? (
            <EmptyState title={t('middleware.pastEnd')} action={<Button onClick={() => goTo(1)}>{t('middleware.firstPage')}</Button>} />
          ) : items.length === 0 ? (
            <EmptyState title={t('middleware.noMatch')} action={<Button onClick={clearSearch}>{t('filters.clear')}</Button>} />
          ) : (
            <>
              <div className="overflow-x-auto">
                <Table aria-label={t('middleware.tableLabel')} className="min-w-[780px]">
                  <THead>
                    <tr>
                      <Th>{t('middleware.columns.name')}</Th>
                      <Th>{t('middleware.columns.type')}</Th>
                      <Th>{t('middleware.columns.host')}</Th>
                      <Th className="text-right">{t('middleware.columns.port')}</Th>
                      <Th>{t('middleware.columns.liveness')}</Th>
                      <Th>{t('middleware.columns.dependents')}</Th>
                      <Th className="max-[1279px]:hidden">{t('middleware.columns.sources')}</Th>
                      <Th>{t('middleware.columns.lastSeen')}</Th>
                    </tr>
                  </THead>
                  <TBody>
                    {items.map(item => <Row key={item.id} item={item} now={data.now} timezone={timezone} />)}
                  </TBody>
                </Table>
              </div>
              {(data.total > middlewarePageSize || page > 1) && (
                <Pagination page={page} pageSize={middlewarePageSize} total={data.total} onPage={goTo} />
              )}
            </>
          )}
        </section>
      )}
    </Page>
  );
}
