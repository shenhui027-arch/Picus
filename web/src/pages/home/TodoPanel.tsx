import { CircleCheck } from 'lucide-react';
import type { UseQueryResult } from '@tanstack/react-query';
import type { ReactNode } from 'react';
import { useTranslation } from 'react-i18next';
import { Link } from 'react-router';
import { formatAgo, formatDuration, formatNumber } from '../../lib/format';
import { useArrivals } from '../../ui';
import { cx } from '../../ui/cx';
import { RiskBadge, useActionName } from '../actions/parts';
import { SeverityBadge } from '../incidents/parts';
import type { HomeTodo, TodoItem, TodoKind, TodoSourceName } from './api';
import { HomePanel, PanelError, panelLink, Quiet, SkeletonRows, useDepartures } from './parts';

const sourceOf: Record<TodoKind, TodoSourceName> = {
  approval: 'approvals', unclaimed: 'incidents', mine: 'incidents', terminal: 'terminal', rejected: 'requests', expired: 'requests', inspection: 'inspections',
};
const sourceOrder: TodoSourceName[] = ['approvals', 'incidents', 'terminal', 'requests', 'inspections'];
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
  const { t } = useTranslation('home');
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
      main = <span className="truncate">{item.title}</span>;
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
      sub = <span className="truncate"><span className="text-bad-text">{item.count > 0 ? t('todo.failingChecks', { count: item.count }) : t('todo.runFailed')}</span> · {formatAgo(item.at)}</span>;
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

export function TodoPanel({ query, className, id }: { query: UseQueryResult<HomeTodo>; className?: string; id?: string }) {
  const { t } = useTranslation('home');
  const { data } = query;
  const items = data ? data.items ?? [] : undefined;
  const key = (item: TodoItem) => `${item.kind}:${item.id}`;
  const arrived = useArrivals(items?.map(key));
  const { rows, done } = useDepartures(items, key);
  const sources = data?.sources ?? [];
  const failed = sources.filter(source => source.state === 'error').map(source => t(`todo.sources.${source.name}`));
  const total = sources.reduce((sum, source) => sum + source.total, 0);

  const groups = sourceOrder
    .map(name => ({ name, rows: rows.filter(row => sourceOf[row.item.kind] === name), total: sources.find(source => source.name === name)?.total ?? 0 }))
    .filter(group => group.rows.length > 0);

  if (items && groups.length === 0 && failed.length === 0 && !query.isError) {
    return (
      <section
        id={id}
        aria-label={t('todo.title')}
        className={cx(
          'flex min-h-[44px] items-center justify-between gap-3 rounded-[10px] border border-line bg-panel px-4 text-[13px]',
          className,
        )}
      >
        <span className="flex items-center gap-2 font-medium text-fg">
          <CircleCheck size={15} aria-hidden className="shrink-0 text-ok" />
          {t('todo.title')}
        </span>
        <span className="text-xs text-muted">{t('todo.none')}</span>
      </section>
    );
  }

  return (
    <HomePanel
      id={id}
      title={t('todo.title')}
      count={data ? total : undefined}
      warning={failed.length > 0 ? t('todo.sourcesFailed', { sources: failed.join(t('todo.listSeparator')) }) : data && query.isError ? t('stale') : undefined}
      className={className}
    >
      {items ? (
        groups.length === 0 ? (
          // With a source unread, an empty list is not the all-clear.
          failed.length > 0 ? <PanelError onRetry={() => void query.refetch()} /> : <Quiet>{t('todo.none')}</Quiet>
        ) : (
          <div className="flex flex-col pb-1.5">
            {groups.map(group => {
              const listed = group.rows.filter(row => !row.gone).length;
              return (
                <section key={group.name} aria-label={t(`todo.sources.${group.name}`)} className="border-t border-panel-2 pt-1.5 first:border-t-0">
                  <h3 className="flex items-center gap-2 px-4 pb-0.5 pt-1 text-xs text-dim">
                    <span className="font-medium">{t(`todo.sources.${group.name}`)}</span>
                    <span className="tabular-nums">{formatNumber(Math.max(group.total, listed))}</span>
                  </h3>
                  <ul>
                    {group.rows.map(({ item, key: id, gone }) => (
                      <li key={id} className={cx(arrived(id) && 'ui-reveal', gone && 'ui-leave')} onAnimationEnd={gone ? () => done(id) : undefined}>
                        <Link to={target(item)} data-quiet-focus className="motion-fast mx-1.5 flex flex-col gap-0.5 rounded-md px-2.5 py-1.5 text-[13px] transition-colors hover:bg-panel-2 focus-visible:bg-panel-2 focus-visible:shadow-[inset_0_0_0_1.5px_var(--color-accent-fg)]">
                          <Lines item={item} />
                        </Link>
                      </li>
                    ))}
                  </ul>
                  {/* The source's total counts what each kind lists only in part (unclaimed and mine share one). */}
                  {group.total > listed && (
                    <Link to={sourceList[group.name]} className={cx(panelLink, 'mx-4 mt-0.5 block w-fit text-xs')}>{t('todo.more', { count: group.total - listed })}</Link>
                  )}
                </section>
              );
            })}
          </div>
        )
      ) : query.isError ? (
        <PanelError onRetry={() => void query.refetch()} />
      ) : (
        <SkeletonRows rows={3} />
      )}
    </HomePanel>
  );
}
