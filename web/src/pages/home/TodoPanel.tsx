import { ChevronRight } from 'lucide-react';
import type { UseQueryResult } from '@tanstack/react-query';
import { useState, type ReactNode } from 'react';
import { useTranslation } from 'react-i18next';
import { Link } from 'react-router';
import { formatAgo, formatDuration, formatNumber } from '../../lib/format';
import { BlockError, useArrivals, type PanelHeight, type PanelHeightBreak } from '../../ui';
import { cx } from '../../ui/cx';
import { RiskBadge, useActionName } from '../actions/parts';
import { incidentTitle, SeverityBadge } from '../incidents/parts';
import { actionableOrder, todoBreakdown, type HomeTodo, type TodoItem, type TodoKind, type TodoSourceName } from './api';
import { HomePanel, PanelFooter, panelLink, Quiet, SkeletonRows, useDepartures } from './parts';

/** Maximum waiting items shown in the home card before offering expansion or a full-list link. */
const maxVisible = 5;

const sourceOf: Record<TodoKind, TodoSourceName> = {
  approval: 'approvals', unclaimed: 'incidents', mine: 'incidents', terminal: 'terminal', rejected: 'requests', expired: 'requests', inspection: 'inspections',
};
const sourceList: Record<TodoSourceName, string> = {
  approvals: '/approvals', incidents: '/incidents', terminal: '/terminal', requests: '/approvals?scope=mine', inspections: '/inspections',
};

function target(item: TodoItem): string {
  switch (item.kind) {
    case 'approval': return `/approvals?id=${item.id}`;
    case 'rejected':
    case 'expired': return `/approvals?scope=mine&id=${item.id}`;
    case 'unclaimed':
    case 'mine': return `/incidents/${item.id}`;
    case 'terminal': return `/terminal/w/${item.id}`;
    case 'inspection': return `/inspections?task=${item.id}`;
  }
}

/** Under this long, an approval or a window is about to lapse and its time reads as a warning. */
const soonMs = 15 * 60_000;

function Lines({ item }: { item: TodoItem }) {
  const { t } = useTranslation(['home', 'incidents']);
  const actionName = useActionName();
  const now = Date.now();
  const left = item.until ? new Date(item.until).getTime() - now : null;
  const since = formatDuration(now - new Date(item.at).getTime());
  const remaining = left !== null && <span className={cx('whitespace-nowrap', left < soonMs && 'text-warn')}>{t('todo.left', { duration: formatDuration(left) })}</span>;
  const request = (
    <>
      <span className="truncate">{actionName(item.action)}</span>
      {item.device && <span className="truncate font-mono text-xs text-muted">{item.device}</span>}
    </>
  );
  let main: ReactNode;
  let lead: ReactNode = null;
  let aside: ReactNode = null;
  let sub: ReactNode;
  switch (item.kind) {
    case 'approval':
      main = request;
      if (item.risk) aside = <RiskBadge risk={item.risk} />;
      sub = <>{item.who && <span className="truncate">{t('todo.requestedBy', { name: item.who })}</span>}{remaining}</>;
      break;
    case 'unclaimed':
    case 'mine':
      if (item.severity) lead = <SeverityBadge severity={item.severity} />;
      main = <span className="truncate">{incidentTitle(item, t)}</span>;
      sub = <span className="truncate">{t(`todo.${item.kind}`, { duration: since })}</span>;
      break;
    case 'terminal':
      main = <><span className="shrink-0">{t('todo.terminal')}</span><span className="truncate font-mono text-xs text-muted">{item.device}</span></>;
      sub = remaining || <span>{formatAgo(item.at)}</span>;
      break;
    case 'rejected':
      main = request;
      sub = <span className="truncate">{item.note ? t('todo.rejectedNote', { name: item.who, note: item.note }) : t('todo.rejected', { name: item.who })}</span>;
      break;
    case 'expired':
      main = request;
      sub = <span className="truncate">{t('todo.expired', { ago: formatAgo(item.at) })}</span>;
      break;
    case 'inspection':
      main = <span className="truncate">{item.title}</span>;
      sub = <span className="truncate"><span className="text-bad">{item.count > 0 ? t('todo.failingChecks', { count: item.count }) : t('todo.runFailed')}</span> · {formatAgo(item.at)}</span>;
      break;
  }
  return (
    <>
      <span className="flex min-w-0 items-center gap-2">
        {lead}
        <span className="flex min-w-0 flex-1 items-baseline gap-2 font-medium">{main}</span>
        {aside}
      </span>
      <span className="flex min-w-0 gap-2 text-xs text-muted">{sub}</span>
    </>
  );
}

export function TodoPanel({ query, activeFollowup, scrollHeight, scrollAt, className, id }: {
  query: UseQueryResult<HomeTodo>;
  activeFollowup?: { awaitingReview: number; unassigned: number };
  scrollHeight?: PanelHeight;
  scrollAt?: PanelHeightBreak;
  className?: string;
  id?: string;
}) {
  const { t } = useTranslation('home');
  const [open, setOpen] = useState(false);
  const { data } = query;
  const key = (item: TodoItem) => `${item.kind}:${item.id}`;
  const orderedItems = data
    ? actionableOrder.flatMap(name => (data.items ?? []).filter(item => sourceOf[item.kind] === name))
    : undefined;
  const requestItems = data ? (data.items ?? []).filter(item => sourceOf[item.kind] === 'requests') : [];
  const visibleItems = orderedItems
    ? (scrollHeight || open ? orderedItems : orderedItems.slice(0, maxVisible))
    : undefined;
  const arrived = useArrivals(visibleItems?.map(key));
  const { rows, done } = useDepartures(visibleItems, key);
  const sources = data?.sources ?? [];
  const actionableSources = todoBreakdown(sources);
  const failed = sources.filter(source => source.state === 'error').map(source => t(`todo.sources.${source.name}`));
  const total = Math.max(
    actionableSources.reduce((sum, source) => sum + source.total, 0),
    orderedItems?.length ?? 0,
  );
  const shownCount = visibleItems?.length ?? 0;
  const hiddenCount = orderedItems ? Math.max(0, total - shownCount) : 0;
  const overflowSources = orderedItems
    ? actionableOrder.filter(name => {
        const sourceTotal = Math.max(
          actionableSources.find(source => source.name === name)?.total ?? 0,
          orderedItems.filter(item => sourceOf[item.kind] === name).length,
        );
        const sourceShown = (visibleItems ?? []).filter(item => sourceOf[item.kind] === name).length;
        return sourceTotal > sourceShown;
      })
    : [];
  const canExpand = !scrollHeight && (orderedItems?.length ?? 0) > maxVisible;
  const singleOverflowSource = overflowSources.length === 1 ? overflowSources[0] : null;
  const showExpandFooter = !scrollHeight && !singleOverflowSource && (open || (canExpand && hiddenCount > 0));

  const groups = actionableOrder
    .map(name => ({ name, rows: rows.filter(row => sourceOf[row.item.kind] === name), total: actionableSources.find(source => source.name === name)?.total ?? 0 }))
    .filter(group => group.rows.length > 0);
  const requestsTotal = Math.max(
    sources.find(source => source.name === 'requests')?.total ?? 0,
    requestItems.length,
  );
  const visibleRequests = requestItems.slice(0, 3);

  const overflowFooter = singleOverflowSource && hiddenCount > 0 ? (
    <PanelFooter>
      <span className="tabular-nums text-dim">{t('moreCount', { count: hiddenCount })}</span>
      <Link
        to={sourceList[singleOverflowSource]}
        className={cx(panelLink, 'inline-flex items-center gap-0.5 text-xs whitespace-nowrap')}
      >
        <span>{t('viewAll')}</span>
        <ChevronRight size={13} aria-hidden />
      </Link>
    </PanelFooter>
  ) : showExpandFooter ? (
    <PanelFooter className={open ? 'justify-end' : undefined}>
      {!open && <span className="tabular-nums text-dim">{t('moreCount', { count: hiddenCount })}</span>}
      <button
        type="button"
        onClick={() => setOpen(value => !value)}
        className={cx(panelLink, 'text-xs whitespace-nowrap')}
      >
        {open ? t('changes.less') : t('viewAll')}
      </button>
    </PanelFooter>
  ) : undefined;

  return (
    <HomePanel
      id={id}
      title={t('todo.title')}
      count={data ? total : undefined}
      scrollHeight={scrollHeight}
      scrollAt={scrollAt}
      footer={scrollHeight && singleOverflowSource && hiddenCount > 0 ? overflowFooter : undefined}
      warning={failed.length > 0 ? t('todo.sourcesFailed', { sources: failed.join(t('todo.listSeparator')) }) : data && query.isError ? t('stale') : undefined}
      action={!scrollHeight && open ? (
        <button type="button" onClick={() => setOpen(false)} className={cx(panelLink, 'text-xs')}>
          {t('changes.less')}
        </button>
      ) : undefined}
      className={className}
    >
      {orderedItems ? (
        <div className="flex flex-1 flex-col justify-between">
          {groups.length === 0 ? (
            // With a source unread, an empty list is not the all-clear.
            failed.length > 0 || query.isError ? (
              <BlockError message={t('loadFailed')} retryLabel={t('retry')} onRetry={() => void query.refetch()} />
            ) : (
              <div className="flex flex-1 flex-col justify-between">
                {activeFollowup && activeFollowup.awaitingReview + activeFollowup.unassigned > 0 ? (
                  <Link
                    to="/incidents"
                    data-quiet-focus
                    className="motion-fast m-3 flex items-center justify-between gap-2 rounded-lg border border-accent-fg/30 bg-accent-soft/25 px-3 py-2 text-xs transition-colors hover:border-accent-fg/60 hover:bg-accent-soft/45"
                  >
                    <span className="flex min-w-0 flex-col gap-0.5">
                      <span className="font-medium text-fg">{t('todo.followupLead')}</span>
                      <span className="truncate text-muted">
                        {[
                          activeFollowup.awaitingReview > 0 && t('todo.followupReview', { count: activeFollowup.awaitingReview }),
                          activeFollowup.unassigned > 0 && t('todo.followupUnassigned', { count: activeFollowup.unassigned }),
                        ].filter(Boolean).join(' · ')}
                      </span>
                    </span>
                    <ChevronRight size={14} aria-hidden className="shrink-0 text-accent-fg" />
                  </Link>
                ) : <Quiet>{t('todo.none')}</Quiet>}
              </div>
            )
          ) : (
            <div className="flex flex-1 flex-col">
              <div className="flex grow flex-col pb-1.5">
                {groups.map(group => {
                  const listed = group.rows.filter(row => !row.gone).length;
                  return (
                    <section key={group.name} aria-label={t(`todo.sources.${group.name}`)} className="flex grow flex-col border-t border-panel-2 pt-1.5 first:border-t-0">
                      <h3 className="flex items-center gap-2 px-4 pb-0.5 pt-1 text-xs text-dim">
                        <span className="font-medium">{t(`todo.sources.${group.name}`)}</span>
                        <span className="tabular-nums">{formatNumber(Math.max(group.total, listed))}</span>
                      </h3>
                      <ul className="grid grow grid-cols-1 divide-y divide-panel-2">
                        {group.rows.map(({ item, key: id, gone }) => (
                          <li key={id} className={cx('grid grid-cols-1', arrived(id) && 'ui-reveal', gone && 'ui-leave')} onAnimationEnd={gone ? event => { if (event.target === event.currentTarget) done(id); } : undefined}>
                            <Link to={target(item)}
                              state={group.name === 'incidents' ? { from: `/?incident=${item.id}` } : undefined}
                              data-quiet-focus
                              className="motion-fast mx-1.5 flex min-h-10 flex-col justify-center gap-0.5 rounded-md px-2.5 py-1.5 text-[13px] transition-colors hover:bg-panel-2 focus-visible:bg-panel-2 focus-visible:shadow-[inset_0_0_0_1.5px_var(--color-accent-fg)] @[480px]:flex-row @[480px]:items-center @[480px]:justify-between @[480px]:gap-3 @[480px]:[&>span:last-child]:max-w-1/2">
                              <Lines item={item} />
                            </Link>
                          </li>
                        ))}
                      </ul>
                      {/* The source's total counts what each kind lists only in part (unclaimed and mine share one). */}
                      {group.total > listed && !singleOverflowSource && (scrollHeight || open || !canExpand) && (
                        <Link to={sourceList[group.name]} className={cx(panelLink, 'mx-4 mt-0.5 block w-fit text-xs')}>{t('todo.more', { count: group.total - listed })}</Link>
                      )}
                    </section>
                  );
                })}
              </div>
              {!scrollHeight && overflowFooter}
            </div>
          )}

          {visibleRequests.length > 0 && (
            <section aria-label={t('todo.fyiHeading')} className="mt-auto border-t border-panel-2 bg-bg/25 py-1.5">
              <div className="flex items-center justify-between gap-2 px-4 pb-0.5 pt-1 text-xs text-dim">
                <span className="font-medium">{t('todo.fyiHeading')}</span>
                <span className="tabular-nums">{formatNumber(requestsTotal)}</span>
              </div>
              <ul>
                {visibleRequests.map(item => (
                  <li key={key(item)}>
                    <Link
                      to={target(item)}
                      data-quiet-focus
                      className="motion-fast mx-1.5 flex flex-col gap-0.5 rounded-md px-2.5 py-1.5 text-[13px] text-muted transition-colors hover:bg-panel-2 hover:text-fg focus-visible:bg-panel-2 focus-visible:shadow-[inset_0_0_0_1.5px_var(--color-accent-fg)]"
                    >
                      <Lines item={item} />
                    </Link>
                  </li>
                ))}
              </ul>
              {requestsTotal > visibleRequests.length && (
                <Link to={sourceList.requests} className={cx(panelLink, 'mx-4 mt-0.5 block w-fit text-xs')}>
                  {t('todo.more', { count: requestsTotal - visibleRequests.length })}
                </Link>
              )}
            </section>
          )}
        </div>
      ) : query.isError ? (
        <BlockError message={t('loadFailed')} retryLabel={t('retry')} onRetry={() => void query.refetch()} />
      ) : (
        <SkeletonRows rows={3} />
      )}
    </HomePanel>
  );
}
