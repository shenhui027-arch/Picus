import { History, OctagonX } from 'lucide-react';
import { useEffect, useState } from 'react';
import { useTranslation } from 'react-i18next';
import { Link, useNavigate, useSearchParams } from 'react-router';
import { formatDuration, formatRecent } from '../../lib/format';
import { Button, ConfirmDialog, EmptyState, Page, PageHeader, Pagination, Panel, Table, TBody, Td, Th, THead, toast, Tooltip, Tr, Tabs, TabsList, TabsTrigger } from '../../ui';
import { useMe } from '../../lib/session';
import { useTimezone } from '../incidents/time';
import { SkeletonRows } from '../mcp/parts';
import { pageSize, useSessions, useTerminate, type SessionFilter, type TerminalSession } from './api';
import { EndReasonBadge, useEndDetail } from './parts';
import { useNow } from './clock';

const filters: SessionFilter[] = ['all', 'active', 'ended'];

/** A pulsing dot for a session that is running right now. */
function LiveDot() {
  return (
    <span aria-hidden className="relative inline-flex size-2">
      <span className="absolute inline-flex size-full rounded-full bg-ok opacity-60 motion-safe:animate-ping" />
      <span className="relative inline-flex size-2 rounded-full bg-ok" />
    </span>
  );
}

function Length({ session }: { session: TerminalSession }) {
  const now = useNow(session.status === 'active' ? 1000 : 3_600_000);
  const end = session.ended_at ? Date.parse(session.ended_at) : now;
  return <>{formatDuration(end - Date.parse(session.started_at))}</>;
}

function Row({ session, onTerminate }: { session: TerminalSession; onTerminate: () => void }) {
  const { t } = useTranslation('terminal');
  const timezone = useTimezone();
  const navigate = useNavigate();
  const detail = useEndDetail()(session);
  const active = session.status === 'active';
  return (
    <Tr className="h-[58px]">
      <Td className="max-w-0">
        <span className="block truncate font-mono text-xs font-medium text-fg">{session.device_name}</span>
        <Tooltip content={session.reason}><span tabIndex={0} className="block truncate text-xs text-dim">{session.reason}</span></Tooltip>
      </Td>
      <Td className="whitespace-nowrap text-fg">{session.user_display_name || session.username}</Td>
      <Td className="whitespace-nowrap text-muted">{session.approved_by || '—'}</Td>
      <Td className="whitespace-nowrap font-mono text-xs text-muted">{session.login_user || '—'}</Td>
      <Td className="whitespace-nowrap text-muted">{formatRecent(session.started_at, timezone)}</Td>
      <Td className="whitespace-nowrap text-muted"><Length session={session} /></Td>
      <Td className="whitespace-nowrap">
        {active ? (
          <span className="inline-flex items-center gap-2 text-[13px] font-medium text-ok"><LiveDot />{t('status.active')}</span>
        ) : (
          <>
            <EndReasonBadge reason={session.end_reason} />
            {detail && <span className="mt-0.5 block text-xs text-dim">{detail}</span>}
          </>
        )}
      </Td>
      <Td className="whitespace-nowrap text-right">
        <span className="inline-flex items-center justify-end gap-1.5">
          {session.can_replay && <Button size="sm" onClick={() => navigate(`/terminal/sessions/${session.id}`)}><History size={13} aria-hidden />{t('list.replay')}</Button>}
          {session.can_terminate && <Button size="sm" variant="danger" onClick={onTerminate}><OctagonX size={13} aria-hidden />{t('list.terminate')}</Button>}
        </span>
      </Td>
    </Tr>
  );
}

/** Terminal sessions, newest first: running ones with a live mark, finished ones with how they ended. Filter and page live in the URL. */
export function SessionsPage() {
  const { t } = useTranslation('terminal');
  const [params, setParams] = useSearchParams();
  const filter = filters.find(value => value === params.get('filter')) ?? 'all';
  const page = Math.max(1, Number(params.get('page')) || 1);
  const list = useSessions(filter, page);
  // Everyone but an admin sees only the sessions they asked for or approved.
  const admin = useMe().data?.role === 'admin';
  const terminate = useTerminate();
  const [target, setTarget] = useState<{ session: TerminalSession; open: boolean } | null>(null);

  function update(changes: Record<string, string | null>) {
    const next = new URLSearchParams(params);
    for (const [key, value] of Object.entries(changes)) {
      if (value === null || (key === 'filter' && value === 'all') || (key === 'page' && value === '1')) next.delete(key);
      else next.set(key, value);
    }
    setParams(next);
  }

  // A page past the end (sessions moved to the other filter) falls back to the last page.
  const items = list.data?.items ?? [];
  const total = list.data?.total ?? 0;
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
    <Page>
      <PageHeader title={t('title')} />

      <Tabs value={filter} onValueChange={value => update({ filter: value, page: null })}>
        <TabsList aria-label={t('filter.label')}>
          {filters.map(value => <TabsTrigger key={value} value={value}>{t(`filter.${value}`)}</TabsTrigger>)}
        </TabsList>
      </Tabs>

      <Panel className="overflow-hidden">
        {list.isPending && <SkeletonRows rows={5} />}
        {list.isError && !list.data && (
          <EmptyState tone="bad" title={t('list.failed')} action={<Button size="sm" onClick={() => void list.refetch()}>{t('retry')}</Button>}>{list.error.message}</EmptyState>
        )}
        {list.data && items.length === 0 && (
          <div className="page-enter">
            <EmptyState title={t(filter === 'all' && !admin ? 'empty.mine' : `empty.${filter}`)} action={filter === 'all' ? <Link to="/devices" className="motion-fast text-[13px] text-accent-fg transition-colors hover:text-accent-text">{t('empty.devices')}</Link> : undefined} />
          </div>
        )}
        {items.length > 0 && (
          <>
            <div className={`motion-fast overflow-x-auto transition-opacity ${list.isPlaceholderData ? 'opacity-60' : ''}`}>
              <Table className="min-w-[980px]">
                <THead>
                  <Tr>
                    <Th className="w-[30%]">{t('list.device')}</Th><Th>{t('list.requester')}</Th><Th>{t('list.approver')}</Th><Th>{t('list.loginUser')}</Th>
                    <Th>{t('list.startedAt')}</Th><Th>{t('list.length')}</Th><Th>{t('list.status')}</Th><Th><span className="sr-only">{t('list.actions')}</span></Th>
                  </Tr>
                </THead>
                <TBody>
                  {items.map(session => <Row key={session.id} session={session} onTerminate={() => setTarget({ session, open: true })} />)}
                </TBody>
              </Table>
            </div>
            {total > pageSize && <Pagination page={page} pageSize={pageSize} total={total} onPage={next => update({ page: String(next) })} />}
          </>
        )}
      </Panel>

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
    </Page>
  );
}
