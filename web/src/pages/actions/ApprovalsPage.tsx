import { CheckCircle2, ClipboardList } from 'lucide-react';
import { useEffect, useMemo, useState } from 'react';
import { useTranslation } from 'react-i18next';
import { useSearchParams } from 'react-router';
import { Ago, Button, EmptyState, PageHeader, Pagination, PinnedPage, Select, SelectContent, SelectItem, SelectTrigger, SelectValue, Swap, Table, TBody, Td, Th, THead, Tooltip, Tr, Tabs, TabsList, TabsTrigger, useKept } from '../../ui';
import { useTimezone } from '../incidents/time';
import { SkeletonRows } from '../mcp/parts';
import { pageSize, useApproval, useApprovals, type ActionRequest, type ApprovalType, type Scope } from './api';
import { ApprovalDrawer } from './ApprovalDrawer';
import { ProposeDialog } from './ProposeDialog';
import { TerminalSummary } from '../terminal/parts';
import { isChangeGroup, isMcp, isTerminal, NoApproverTag, riskOf, RiskBadge, SourceTag, StatusBadge, useActionName, useCanOperate, useParamSummary, useRequester } from './parts';

const scopes: Scope[] = ['todo', 'waiting', 'mine', 'all'];
const types: ApprovalType[] = ['all', 'action', 'managed'];

function Row({ request, selected, onOpen }: { request: ActionRequest; selected: boolean; onOpen: () => void }) {
  const { t } = useTranslation('actions');
  const name = useActionName();
  const timezone = useTimezone();
  const formatParams = useParamSummary();
  const summary = request.source === 'managed' ? t(`managed.trigger.${request.params.trigger}`) : formatParams(request.params);
  const requester = useRequester();
  const group = isChangeGroup(request);
  const groupCount = request.change?.group?.length ?? Number(request.params.steps || 0);
  return (
    <Tr
      selected={selected} onClick={onOpen} tabIndex={0} aria-selected={selected}
      onKeyDown={event => { if (event.key === 'Enter' || event.key === ' ') { event.preventDefault(); onOpen(); } }}
      data-quiet-focus className="motion-fast h-[58px] transition-colors focus-visible:bg-panel-2 focus-visible:shadow-[inset_0_0_0_1.5px_var(--color-accent-fg)]"
    >
      <Td className="w-[1%] whitespace-nowrap">
        <Swap token={request.status}><StatusBadge status={request.status} action={request.action} errorCode={request.error_code} /></Swap>
        {request.status === 'pending' && request.no_approver && <NoApproverTag />}
      </Td>
      <Td className="max-w-0">
        <span className="block truncate font-medium text-fg">{name(request.action)}</span>
        {isTerminal(request)
          ? <span className="block truncate text-xs text-dim"><TerminalSummary request={request} /></span>
          : isMcp(request) ? request.mcp && <span className="block truncate font-mono text-xs text-dim">{request.mcp.tool}</span>
          : group ? <span className="block truncate text-xs text-dim">{t('change.group', { count: groupCount })}</span>
          : summary && <span className="block truncate text-xs text-dim">{summary}</span>}
      </Td>
      <Td className="w-[18%] max-w-0 truncate text-muted">{isMcp(request) ? request.mcp?.server : group ? (request.change?.skill_name || '—') : request.device_name}</Td>
      <Td className="w-[20%] whitespace-nowrap">
        <span className="block text-fg">{requester(request)}</span>
        <SourceTag request={request} />
      </Td>
      <Td className="w-[1%] whitespace-nowrap"><RiskBadge risk={riskOf(request)} /></Td>
      <Td className="w-[1%] whitespace-nowrap text-right"><Ago at={request.created_at} timezone={timezone} /></Td>
    </Tr>
  );
}

/** Approvals: actions waiting for a second person, and the record of what was decided and run. Scope, page and the open request live in the URL. */
export function ApprovalsPage() {
  const { t } = useTranslation('actions');
  const canOperate = useCanOperate();
  const [params, setParams] = useSearchParams();
  const scope = scopes.find(value => value === params.get('scope')) ?? 'todo';
  const type = types.find(value => value === params.get('type')) ?? 'all';
  const page = Math.max(1, Number(params.get('page')) || 1);
  const openID = Number(params.get('id')) || null;
  const list = useApprovals(scope, page, type);
  const items = list.data?.items ?? [];
  const listMatch = openID !== null ? items.find(item => item.id === openID) ?? null : null;
  const detail = useApproval(openID, listMatch);
  const [proposing, setProposing] = useState<{ key: number; open: boolean } | null>(null);

  const open = openID !== null ? (detail.data ?? listMatch) : null;
  const liveDrawer = useMemo(() => (openID === null ? null : {
    id: openID,
    request: open,
    loading: detail.isPending && !open,
    error: detail.isError ? detail.error : null,
  }), [openID, open, detail.isPending, detail.isError, detail.error]);
  const kept = useKept(liveDrawer);

  function update(changes: Record<string, string | null>) {
    const next = new URLSearchParams(params);
    for (const [key, value] of Object.entries(changes)) {
      if (value === null || (key === 'scope' && value === 'todo') || (key === 'page' && value === '1') || (key === 'type' && value === 'all')) next.delete(key);
      else next.set(key, value);
    }
    // Opening and closing a request does not add a history entry; switching scope or page does.
    setParams(next, { replace: Object.keys(changes).join() === 'id' });
  }

  // A page past the end (rows moved to another scope while it was open) falls back to the last page.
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

  const propose = () => setProposing({ key: Date.now(), open: true });
  const proposeButton = <Button variant="primary" disabled={!canOperate} onClick={propose}>{t('propose.open')}</Button>;
  const emptyShowsPropose = Boolean(list.data) && items.length === 0 && (scope === 'mine' || scope === 'all') && canOperate && type !== 'managed';
  const todo = list.data?.todo_count ?? 0;
  const waiting = list.data?.waiting_count ?? 0;
  const counts: Partial<Record<Scope, number>> = { todo, waiting };

  const empty = {
    // Nothing to decide, but some of one's own wait for someone else: say so, since that is where they are.
    todo: waiting > 0
      ? { icon: <CheckCircle2 size={18} strokeWidth={1.8} />, title: t('empty.todo'), text: t('empty.todoWaiting', { count: waiting }), action: <Button size="sm" onClick={() => update({ scope: 'waiting', page: null })}>{t('empty.showWaiting')}</Button> }
      : { icon: <CheckCircle2 size={18} strokeWidth={1.8} />, title: t('empty.todo'), action: <Button size="sm" onClick={() => update({ scope: 'all', page: null })}>{t('empty.showAll')}</Button> },
    waiting: { icon: <ClipboardList size={18} strokeWidth={1.8} />, title: t('empty.waiting'), action: <Button size="sm" onClick={() => update({ scope: 'mine', page: null })}>{t('scope.mine')}</Button> },
    mine: { icon: <ClipboardList size={18} strokeWidth={1.8} />, title: t('empty.mine'), action: emptyShowsPropose ? <Button variant="primary" onClick={propose}>{t('propose.open')}</Button> : undefined },
    all: { icon: <ClipboardList size={18} strokeWidth={1.8} />, title: t('empty.all'), action: emptyShowsPropose ? <Button variant="primary" onClick={propose}>{t('propose.open')}</Button> : undefined },
  }[scope];

  return (
    <Tabs value={scope} onValueChange={value => update({ scope: value, page: null })} className="flex min-h-0 flex-col md:h-full">
      <PinnedPage
        scroll="card"
        fill={total > pageSize}
        scrollKey={`${scope}:${type}:${page}`}
        footer={total > pageSize && <Pagination page={page} pageSize={pageSize} total={total} onPage={next => update({ page: String(next) })} />}
        header={(
          <>
            <PageHeader
              title={t('title')}
              actions={type !== 'managed' && !emptyShowsPropose ? (canOperate ? proposeButton : (
                <Tooltip content={t('readOnly')}><span tabIndex={0} className="inline-flex rounded-lg [&>button]:pointer-events-none">{proposeButton}</span></Tooltip>
              )) : undefined}
            />
            <div className="flex flex-wrap items-center gap-2">
              <TabsList aria-label={t('scope.label')}>
                {scopes.map(value => (
                  <TabsTrigger key={value} value={value}>
                    {t(`scope.${value}`)}
                    {(counts[value] ?? 0) > 0 && (
                      <Swap token={String(counts[value])}><span className={`rounded-full px-1.5 text-xs font-semibold leading-[18px] tabular-nums ${value === 'todo' ? 'bg-accent-soft text-accent-text' : 'bg-panel-2 text-muted'}`}>{counts[value]}</span></Swap>
                    )}
                  </TabsTrigger>
                ))}
              </TabsList>
              <Select value={type} onValueChange={value => update({ type: value, page: null })}>
                <SelectTrigger aria-label={t('type.label')} className="ml-auto w-auto"><SelectValue /></SelectTrigger>
                <SelectContent>{types.map(value => <SelectItem key={value} value={value}>{t(`type.${value}`)}</SelectItem>)}</SelectContent>
              </Select>
            </div>
          </>
        )}
      >
        {list.isPending && <div role="status" aria-label={t('propose.loading')}><SkeletonRows rows={5} /></div>}
        {list.isError && !list.data && (
          <EmptyState tone="bad" title={t('list.failed')} action={<Button size="sm" onClick={() => void list.refetch()}>{t('retry')}</Button>}>{list.error.message}</EmptyState>
        )}
        {list.data && items.length === 0 && (
          <div className="page-enter">
            <EmptyState icon={empty.icon} title={empty.title} action={empty.action}>
              {'text' in empty ? empty.text : undefined}
            </EmptyState>
          </div>
        )}
        {items.length > 0 && (
          <div className={`motion-fast transition-opacity ${list.isPlaceholderData ? 'opacity-60' : ''}`}>
            <Table className="min-w-[760px]">
              <THead>
                <Tr>
                  <Th>{t('list.status')}</Th><Th>{t('list.action')}</Th><Th>{t('list.device')}</Th><Th>{t('list.requester')}</Th><Th>{t('list.risk')}</Th>
                  <Th className="text-right">{t('list.time')}</Th>
                </Tr>
              </THead>
              <TBody>
                {items.map(request => <Row key={request.id} request={request} selected={request.id === openID} onOpen={() => update({ id: String(request.id) })} />)}
              </TBody>
            </Table>
          </div>
        )}

      <ApprovalDrawer
        open={openID !== null} id={kept?.id ?? null} request={kept?.request ?? null}
        loading={kept?.loading} error={kept?.error ?? null} onRetry={() => void detail.refetch()}
        onClose={() => update({ id: null })}
      />
      {proposing && (
        <ProposeDialog
          key={proposing.key} open={proposing.open} onClose={() => setProposing({ ...proposing, open: false })}
          onCreated={request => { setProposing({ ...proposing, open: false }); update({ id: String(request.id) }); }}
        />
      )}
      </PinnedPage>
    </Tabs>
  );
}
