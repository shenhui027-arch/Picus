import { ChevronRight, History, OctagonX, Power, SquareArrowOutUpRight, Terminal } from 'lucide-react';
import { Fragment, useEffect, useState } from 'react';
import { useTranslation } from 'react-i18next';
import { Link, useNavigate, useSearchParams } from 'react-router';
import { ApiError } from '../../lib/api';
import { dayKey, formatClock, formatDateTime, formatDuration, formatNumber, formatRecent } from '../../lib/format';
import { Badge, BlockError, Button, buttonClass, ConfirmDialog, EmptyState, PageHeader, Pagination, PinnedPage, SkeletonRows, StaleStrip, StatusDot, Table, TBody, Td, Th, THead, toast, Tooltip, Tr, Tabs, TabsList, TabsTrigger } from '../../ui';
import { useIsAdmin, useTimezone } from '../../lib/session';
import { formatBytes } from '../devices/format';
import { pageSize, useEndWindow, useTerminate, useWindow, useWindows, windowEnd, type TerminalSession, type TerminalWindow, type WindowFilter } from './api';
import { clockText, useNow } from './clock';
import { EndReasonBadge, Identity, NotRecorded, ScopeBadges, TransferLine, useEndDetail, WindowEndBadge } from './parts';

const filters: WindowFilter[] = ['all', 'active', 'ended'];

function formatWindowRange(startsAt: string, endsAt: string, timezone: string | undefined): string {
  const startText = formatRecent(startsAt, timezone);
  if (dayKey(startsAt, timezone) === dayKey(endsAt, timezone)) {
    const endClock = formatDateTime(endsAt, timezone, { hour: '2-digit', minute: '2-digit', hourCycle: 'h23' });
    return `${startText}–${endClock}`;
  }
  return `${startText} – ${formatRecent(endsAt, timezone)}`;
}

/** The time left in an active window, counting down; amber in the last five minutes. */
function Remaining({ window }: { window: TerminalWindow }) {
  const { t } = useTranslation('terminal');
  const now = useNow(1000);
  const left = Date.parse(window.expires_at) - now;
  return <span className={`block text-xs tabular-nums ${left < 300_000 ? 'text-warn' : 'text-dim'}`}>{t('list.left', { time: clockText(left) })}</span>;
}

function SessionLine({ session, onTerminate }: { session: TerminalSession; onTerminate: () => void }) {
  const { t } = useTranslation('terminal');
  const timezone = useTimezone();
  const navigate = useNavigate();
  const now = useNow(session.status !== 'ended' ? 1000 : 3_600_000);
  const detail = useEndDetail()(session);
  const active = session.status !== 'ended';
  const end = session.ended_at ? Date.parse(session.ended_at) : now;
  return (
    <div className="flex min-h-8 flex-wrap items-center gap-x-4 gap-y-1 text-[13px] leading-5">
      <span className="shrink-0 whitespace-nowrap tabular-nums text-muted">{formatClock(session.started_at, timezone)}</span>
      <span className="min-w-[6.5rem] shrink-0 whitespace-nowrap tabular-nums text-muted">{formatDuration(end - Date.parse(session.started_at))}</span>
      <span className="min-w-0 flex-1">
        {active ? (
          <Badge tone="ok"><span className="inline-flex items-center gap-1.5"><StatusDot tone="ok" size="xs" pulse />{t('status.active')}</span></Badge>
        ) : (
          <span className="inline-flex flex-wrap items-center gap-1.5"><EndReasonBadge reason={session.end_reason} />{detail && <span className="text-xs text-dim">{detail}</span>}</span>
        )}
      </span>
      {session.recording_bytes > 0 && <span className="tabular-nums text-xs text-dim">{formatBytes(session.recording_bytes)}</span>}
      <span className="inline-flex shrink-0 items-center justify-end gap-1.5">
        {!session.recorded && !active && <NotRecorded />}
        {session.can_replay && <Button size="sm" onClick={() => navigate(`/terminal/sessions/${session.id}`)}><History size={13} aria-hidden />{t('list.replay')}</Button>}
        {session.can_terminate && <Button size="sm" variant="danger" onClick={onTerminate}><OctagonX size={13} aria-hidden />{t('list.terminate')}</Button>}
      </span>
    </div>
  );
}

/** One window opened up: its terminals and the files that went through it. */
function Detail({ id, onTerminate }: { id: number; onTerminate: (session: TerminalSession) => void }) {
  const { t } = useTranslation('terminal');
  const timezone = useTimezone();
  const detail = useWindow(id);
  if (detail.isPending) return <div className="px-4 py-3"><SkeletonRows rows={2} /></div>;
  if (detail.isError && !detail.data) {
    return <BlockError message={detail.error.message || t('list.detailFailed')} onRetry={() => void detail.refetch()} className="py-4" />;
  }
  const { sessions, transfers, max_transfers: maxTransfers, transfers_used: transfersUsed } = detail.data!;
  const showTransfers = transfers.length > 0 || Boolean(maxTransfers);
  return (
    <div className="ui-reveal @container">
      {detail.isError && <StaleStrip className="mx-4 mt-3" onRetry={() => void detail.refetch()} />}
      <div className={`grid grid-cols-[minmax(0,1fr)] gap-x-8 gap-y-4 px-4 py-3 ${showTransfers ? '@[1000px]:grid-cols-2' : ''}`}>
        <section className="flex min-w-0 flex-col gap-1">
          <h3 className="m-0 flex flex-wrap items-center gap-2 text-xs font-medium text-muted">
            <span>{t('windowDetail.terminals')}</span>
            {!showTransfers && <span className="font-normal text-dim">{t('windowDetail.noTransfers')}</span>}
          </h3>
          {sessions.length === 0 ? <p className="m-0 text-[13px] text-dim">{t('windowDetail.noTerminals')}</p> : sessions.map(session => <SessionLine key={session.id} session={session} onTerminate={() => onTerminate(session)} />)}
        </section>
        {showTransfers && (
          <section className="flex min-w-0 flex-col gap-1">
            <h3 className="m-0 flex items-baseline gap-2 text-xs font-medium text-muted">
              {t('windowDetail.transfers')}
              {maxTransfers ? <span className="font-normal tabular-nums text-dim">{t('list.used', { used: formatNumber(transfersUsed), max: formatNumber(maxTransfers) })}</span> : null}
            </h3>
            {transfers.length === 0 ? <p className="m-0 text-[13px] text-dim">{t('windowDetail.noTransfers')}</p> : transfers.map(transfer => <TransferLine key={transfer.id} transfer={transfer} time={formatClock(transfer.started_at, timezone)} />)}
          </section>
        )}
      </div>
    </div>
  );
}

function Row({ window, open, showActions, onToggle, onEnd }: { window: TerminalWindow; open: boolean; showActions: boolean; onToggle: () => void; onEnd: () => void }) {
  const { t } = useTranslation('terminal');
  const timezone = useTimezone();
  const navigate = useNavigate();
  const active = window.status === 'active';
  return (
    <Tr
      className="motion-fast h-[58px] transition-colors focus-visible:bg-panel-2 focus-visible:shadow-[inset_0_0_0_1.5px_var(--color-accent-fg)]" selected={open}
      onClick={onToggle} aria-expanded={open} data-quiet-focus
    >
      <Td className="w-9 pr-0">
        <span
          aria-hidden
          className="motion-fast grid size-6 place-items-center rounded text-muted"
        >
          <ChevronRight size={14} aria-hidden className={`motion-fast transition-transform ${open ? 'rotate-90' : ''}`} />
        </span>
      </Td>
      <Td className="max-w-0">
        <span className="block truncate font-mono text-xs font-medium text-fg">{window.device_name}</span>
        <Tooltip content={window.reason}><span tabIndex={0} data-row-tooltip="" className="block truncate text-xs text-dim">{window.reason}</span></Tooltip>
      </Td>
      <Td className="whitespace-nowrap text-fg">{window.user_display_name || window.username}</Td>
      <Td className="whitespace-nowrap text-muted">{window.approved_by || null}</Td>
      <Td className="whitespace-nowrap">{window.login_user || window.root ? <Identity root={window.root} user={window.login_user} size="sm" /> : null}</Td>
      <Td className="whitespace-nowrap"><ScopeBadges upload={window.upload} download={window.download} /></Td>
      <Td className="whitespace-nowrap text-muted">
        <span className="block tabular-nums">{formatWindowRange(window.starts_at, windowEnd(window), timezone)}</span>
        {active && <Remaining window={window} />}
      </Td>
      <Td className="whitespace-nowrap text-xs text-muted">
        <span className="block">{t('list.terminalsCount', { count: window.session_count, live: window.active_sessions })}</span>
        <span className="block">{t('list.transfersCount', { count: window.transfer_count })}</span>
        {window.max_transfers ? <span className="block text-dim">{t('list.used', { used: formatNumber(window.transfers_used), max: formatNumber(window.max_transfers) })}</span> : null}
      </Td>
      <Td className="whitespace-nowrap">
        {active ? (
          <Badge tone="ok"><span className="inline-flex items-center gap-1.5"><StatusDot tone="ok" size="xs" pulse />{t('status.active')}</span></Badge>
        ) : (
          <WindowEndBadge reason={window.end_reason} />
        )}
      </Td>
      {showActions && (
        <Td className="whitespace-nowrap text-right">
          <span className="inline-flex items-center justify-end gap-1.5" onClick={event => event.stopPropagation()} onKeyDown={event => event.stopPropagation()}>
            {window.can_use && <Button size="sm" onClick={() => navigate(`/terminal/w/${window.id}`)}><SquareArrowOutUpRight size={13} aria-hidden />{t('list.open')}</Button>}
            {window.can_end && <Button size="sm" variant="danger" onClick={onEnd}><Power size={13} aria-hidden />{t('list.end')}</Button>}
          </span>
        </Td>
      )}
    </Tr>
  );
}

/** Terminal windows, newest first: running ones with the time left, finished ones with how they ended. Filter and page live in the URL. */
export function SessionsPage() {
  const { t } = useTranslation('terminal');
  const [params, setParams] = useSearchParams();
  const filter = filters.find(value => value === params.get('filter')) ?? 'all';
  const page = Math.max(1, Number(params.get('page')) || 1);
  const list = useWindows(filter, page);
  // Everyone but an admin sees only the windows they asked for or approved.
  const admin = useIsAdmin();
  const endWindow = useEndWindow();
  const terminate = useTerminate();
  const [opened, setOpened] = useState<number | 'auto' | null>('auto');
  const [ending, setEnding] = useState<{ window: TerminalWindow; open: boolean } | null>(null);
  const [target, setTarget] = useState<{ session: TerminalSession; open: boolean } | null>(null);

  function update(changes: Record<string, string | null>) {
    const next = new URLSearchParams(params);
    for (const [key, value] of Object.entries(changes)) {
      if (value === null || (key === 'filter' && value === 'all') || (key === 'page' && value === '1')) next.delete(key);
      else next.set(key, value);
    }
    setParams(next);
  }

  function chooseFilter(value: string) {
    setOpened('auto');
    update({ filter: value, page: null });
  }

  // A page past the end (windows moved to the other filter) falls back to the last page.
  const items = list.data?.items ?? [];
  const total = list.data?.total ?? 0;
  const hasRowActions = items.some(w => w.can_use || w.can_end);
  const colCount = hasRowActions ? 10 : 9;
  const openedId = opened === 'auto' ? (items.length > 0 && items.length <= 3 ? items[0].id : null) : opened;
  const settled = !!list.data && !list.isPlaceholderData;
  const last = Math.max(1, Math.ceil(total / pageSize));
  useEffect(() => {
    if (settled && page > last) {
      const next = new URLSearchParams(params);
      if (last === 1) next.delete('page');
      else next.set('page', String(last));
      setParams(next, { replace: true });
    }
  }, [settled, page, last, params, setParams]);

  return (
    <Tabs value={filter} onValueChange={chooseFilter} className="flex min-h-0 flex-col md:h-full">
      <PinnedPage
        scroll="card"
        fill={total > pageSize}
        scrollKey={`${filter}:${page}`}
        footer={
          total > pageSize ? (
            <Pagination page={page} pageSize={pageSize} total={total} onPage={next => update({ page: String(next) })} />
          ) : undefined
        }
        header={(
          <>
            <PageHeader
              className="[&>div:first-child]:basis-28"
              title={t('title')}
              actions={items.length > 0 ? (
                <Link to="/devices" className={buttonClass({ variant: 'secondary', size: 'sm' })}>
                  {t('list.requestFromDevices')}
                </Link>
              ) : undefined}
            />
            <TabsList aria-label={t('filter.label')}>
              {filters.map(value => (
                <TabsTrigger key={value} value={value}>
                  {t(`filter.${value}`)}
                  {value === filter && list.data && total > 0 && (
                    <Badge tone="neutral">{formatNumber(total)}</Badge>
                  )}
                </TabsTrigger>
              ))}
            </TabsList>
            {list.isError && list.data && <StaleStrip onRetry={() => void list.refetch()} />}
          </>
        )}
      >
        {list.isPending && <SkeletonRows rows={5} />}
        {list.isError && !list.data && (list.error instanceof ApiError && list.error.status === 403 ? (
          <EmptyState title={list.error.message} />
        ) : (
          <EmptyState tone="bad" title={t('list.failed')} action={<Button size="sm" onClick={() => void list.refetch()}>{t('retry')}</Button>}>{list.error.message}</EmptyState>
        ))}
        {list.data && items.length === 0 && (
          <div className="page-enter">
            <EmptyState
              icon={<Terminal size={18} strokeWidth={1.8} />}
              title={t(filter === 'all' && !admin ? 'empty.mine' : `empty.${filter}`)}
              action={filter === 'all' ? (
                <Link to="/devices" className={buttonClass({ variant: 'primary', size: 'sm' })}>{t('empty.devices')}</Link>
              ) : (
                <Button size="sm" onClick={() => chooseFilter('all')}>{t('filter.all')}</Button>
              )}
            />
          </div>
        )}
        {items.length > 0 && (
          <div className={`motion-fast transition-opacity ${list.isPlaceholderData ? 'opacity-60' : ''}`}>
            <Table className="min-w-[920px]">
              <THead>
                <Tr>
                  <Th className="w-9"><span className="sr-only">{t('list.expand')}</span></Th>
                  <Th className="min-w-[160px] max-w-[260px]">{t('list.device')}</Th><Th>{t('list.requester')}</Th><Th>{t('list.approver')}</Th><Th>{t('list.loginUser')}</Th>
                  <Th>{t('list.scope')}</Th><Th>{t('list.time')}</Th><Th>{t('list.countsHead')}</Th><Th>{t('list.status')}</Th>{hasRowActions && <Th><span className="sr-only">{t('list.actions')}</span></Th>}
                </Tr>
              </THead>
              <TBody>
                {items.map(window => (
                  <Fragment key={window.id}>
                    <Row window={window} open={openedId === window.id} showActions={hasRowActions} onToggle={() => setOpened(openedId === window.id ? null : window.id)} onEnd={() => setEnding({ window, open: true })} />
                    {openedId === window.id && (
                      <tr className="border-t border-panel-2 bg-panel-2/40 shadow-[inset_3px_0_0_var(--color-accent-fg)]"><td colSpan={colCount} className="p-0"><Detail id={window.id} onTerminate={session => setTarget({ session, open: true })} /></td></tr>
                    )}
                  </Fragment>
                ))}
              </TBody>
            </Table>
          </div>
        )}

      {ending && (
        <ConfirmDialog
          open={ending.open} onOpenChange={next => { if (!next) setEnding({ ...ending, open: false }); }}
          title={t('endWindow.title', { device: ending.window.device_name })} confirm={t('endWindow.confirm')} pending={endWindow.isPending}
          onConfirm={() => endWindow.mutate(ending.window.id, {
            onSuccess: () => { toast({ title: t('endWindow.done') }); setEnding({ ...ending, open: false }); },
            onError: error => { toast({ title: error.message, tone: 'bad' }); setEnding({ ...ending, open: false }); },
          })}
        >
          {t('endWindow.text', { user: ending.window.user_display_name || ending.window.username })}
        </ConfirmDialog>
      )}

      {target && (
        <ConfirmDialog
          open={target.open} onOpenChange={next => { if (!next) setTarget({ ...target, open: false }); }}
          title={t('terminate.title', { device: target.session.device_name })} confirm={t('terminate.confirm')} pending={terminate.isPending}
          onConfirm={() => terminate.mutate(target.session.id, {
            onSuccess: () => { toast({ title: t('terminate.done') }); setTarget({ ...target, open: false }); },
            onError: error => { toast({ title: error.message, tone: 'bad' }); setTarget({ ...target, open: false }); },
          })}
        >
          {t('terminate.text', { user: target.session.user_display_name || target.session.username })}
        </ConfirmDialog>
      )}
      </PinnedPage>
    </Tabs>
  );
}
