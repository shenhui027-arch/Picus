import { BarChart3, CheckCircle2, ChevronDown, ChevronUp, ClipboardList } from 'lucide-react';
import { startTransition, useEffect, useMemo, useState } from 'react';
import { useTranslation } from 'react-i18next';
import { useSearchParams } from 'react-router';
import { useCanOperate, useTimezone } from '../../lib/session';
import { Ago, Badge, Button, Donut, EmptyState, FilterSelect, HorizontalBarChart, LegendItem, PageHeader, Pagination, PinnedPage, Segmented, SkeletonRows, StackBar, Swap, Table, TBody, Td, Th, THead, Tooltip, Tr, Tabs, TabsList, TabsTrigger, TrendComboChart, useKept, type ChartSegment, type Tone, type TrendSeries } from '../../ui';
import { formatSpan } from '../investigate/format';
import { pageSize, useApproval, useApprovals, useApprovalStats, type ActionRequest, type ApprovalType, type Scope } from './api';
import { ApprovalDrawer } from './ApprovalDrawer';
import { ProposeDialog } from './ProposeDialog';
import { TerminalSummary } from '../terminal/parts';
import { isChangeGroup, isMcp, isTerminal, NoApproverTag, riskOf, RiskBadge, SourceTag, StatusBadge, useActionName, useParamSummary, useRequester } from './parts';

const scopes: Scope[] = ['todo', 'waiting', 'mine', 'all'];
const types: ApprovalType[] = ['all', 'action', 'managed'];
const shortDay = (ymd: string) => (ymd.length >= 10 ? ymd.slice(5) : ymd);
const sourceTones: Record<string, Tone> = {
  manual: 'neutral',
  incident: 'warn',
  ai: 'accent',
  workflow: 'info',
  change_run: 'ok',
  managed: 'bad',
};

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
  const actionName = useActionName();
  const canOperate = useCanOperate();
  const [params, setParams] = useSearchParams();
  const scope = scopes.find(value => value === params.get('scope')) ?? 'todo';
  const type = types.find(value => value === params.get('type')) ?? 'all';
  const page = Math.max(1, Number(params.get('page')) || 1);
  const openID = Number(params.get('id')) || null;
  const list = useApprovals(scope, page, type);
  const [days, setDays] = useState<14 | 30>(14);
  const [analyticsPref, setAnalyticsPref] = useState<Partial<Record<Scope, boolean>>>({});
  const analyticsOpen = analyticsPref[scope] ?? scope === 'all';
  const stats = useApprovalStats(days);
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

  // Keep the opener focused while the dialog loads its device translations.
  const propose = () => startTransition(() => setProposing({ key: Date.now(), open: true }));
  const proposeButton = <Button variant="primary" disabled={!canOperate} onClick={propose}>{t('propose.open')}</Button>;
  const emptyShowsPropose = Boolean(list.data) && items.length === 0 && (scope === 'mine' || scope === 'all') && canOperate && type !== 'managed';
  const todo = list.data?.todo_count ?? 0;
  const waiting = list.data?.waiting_count ?? 0;
  const counts: Partial<Record<Scope, number>> = { todo, waiting };

  const trendDates = useMemo(() => (stats.data?.daily ?? []).map(p => shortDay(p.date)), [stats.data]);
  const trendSeries = useMemo<TrendSeries[]>(() => {
    const daily = stats.data?.daily ?? [];
    if (!daily.length) return [];
    return [
      { name: t('status.succeeded'), type: 'bar', stack: 'outcome', tone: 'ok', data: daily.map(p => p.succeeded), barMaxWidth: 16 },
      { name: t('status.failed'), type: 'bar', stack: 'outcome', tone: 'bad', data: daily.map(p => p.failed), barMaxWidth: 16 },
      { name: t('status.rejected'), type: 'bar', stack: 'outcome', tone: 'warn', data: daily.map(p => p.rejected), barMaxWidth: 16 },
      { name: t('status.pending'), type: 'bar', stack: 'outcome', tone: 'info', data: daily.map(p => p.pending + p.approved + p.running), barMaxWidth: 16 },
      { name: t('status.expired'), type: 'bar', stack: 'outcome', tone: 'neutral', data: daily.map(p => p.expired + p.cancelled + p.unknown), barMaxWidth: 16 },
    ];
  }, [stats.data, t]);

  const sourceSegments = useMemo<ChartSegment[]>(() => {
    const map = stats.data?.by_source ?? {};
    return Object.entries(map)
      .filter(([, count]) => count > 0)
      .sort((a, b) => b[1] - a[1])
      .map(([key, value]) => ({
        value,
        tone: sourceTones[key] ?? 'neutral',
        label: t(`source.${key}`, { defaultValue: key }),
      }));
  }, [stats.data, t]);

  const riskSegments = useMemo<ChartSegment[]>(() => {
    const map = stats.data?.by_risk ?? {};
    return (['high', 'medium', 'low'] as const).map(risk => ({
      value: map[risk] ?? 0,
      tone: risk === 'high' ? 'bad' : risk === 'medium' ? 'warn' : 'ok',
      label: t(`risk.${risk}`),
    }));
  }, [stats.data, t]);

  const topActionItems = useMemo(
    () =>
      (stats.data?.top_actions ?? []).map(item => ({
        key: item.name,
        label: actionName(item.name),
        value: item.count,
      })),
    [actionName, stats.data],
  );

  const latency = stats.data?.latency;
  const formatLatency = (ms: number | null | undefined) => (ms !== null && ms !== undefined ? formatSpan(ms) : '—');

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
            <TabsList aria-label={t('scope.label')}>
              {scopes.map(value => (
                <TabsTrigger key={value} value={value}>
                  {t(`scope.${value}`)}
                  {(counts[value] ?? 0) > 0 && (
                    <Swap token={String(counts[value])}><Badge tone={value === 'todo' ? 'accent' : 'neutral'}>{counts[value]}</Badge></Swap>
                  )}
                </TabsTrigger>
              ))}
            </TabsList>
            <div className="mt-2.5 flex flex-wrap items-center gap-2">
              <FilterSelect
                label={t('type.label')}
                value={type}
                onChange={value => update({ type: value, page: null })}
                options={types.map(value => ({ value, label: t(`type.${value}`) }))}
              />
              {stats.data && (
                <div className="ml-auto flex flex-wrap items-center gap-2">
                  <Badge tone="neutral">{t('charts.p50Decide')} <span className="ml-1 tabular-nums text-fg">{formatLatency(latency?.p50_decide_ms)}</span></Badge>
                  <Badge tone="neutral">{t('charts.p90Decide')} <span className="ml-1 tabular-nums text-fg">{formatLatency(latency?.p90_decide_ms)}</span></Badge>
                  <Badge tone="neutral">{t('charts.p50Exec')} <span className="ml-1 tabular-nums text-fg">{formatLatency(latency?.p50_exec_ms)}</span></Badge>
                  <Button
                    size="sm"
                    variant="ghost"
                    aria-expanded={analyticsOpen}
                    onClick={() => setAnalyticsPref(prev => ({ ...prev, [scope]: !analyticsOpen }))}
                  >
                    <BarChart3 size={14} aria-hidden />
                    <span>{t('charts.analytics')}</span>
                    {analyticsOpen ? <ChevronUp size={14} aria-hidden /> : <ChevronDown size={14} aria-hidden />}
                  </Button>
                </div>
              )}
            </div>
            {analyticsOpen && stats.data && (
              <section className="mt-2.5 max-h-[340px] overflow-y-auto rounded-[10px] border border-line bg-panel px-4 py-3">
                <div className="mb-2 flex items-center justify-end">
                  <Segmented<'14' | '30'>
                    label={t('charts.dailyTrend')}
                    value={String(days) as '14' | '30'}
                    onChange={v => setDays(v === '30' ? 30 : 14)}
                    options={[
                      { value: '14', label: t('charts.days14') },
                      { value: '30', label: t('charts.days30') },
                    ]}
                  />
                </div>
                <div className="grid grid-cols-1 gap-4 lg:grid-cols-3">
                  <TrendComboChart
                    sourceKey={`approvals-daily-${days}`}
                    title={t('charts.dailyTrend')}
                    ariaLabel={t('charts.dailyTrend')}
                    dates={trendDates}
                    series={trendSeries}
                    yAxis={[{ minInterval: 1 }]}
                    height={200}
                  />
                  <div className="flex flex-col justify-center gap-3">
                    {sourceSegments.length > 0 && (
                      <div className="flex items-center gap-3">
                        <Donut subject={t('charts.bySource')} segments={sourceSegments} size={52} thickness={6} />
                        <div className="flex flex-col gap-1">
                          <span className="text-xs font-medium text-muted">{t('charts.bySource')}</span>
                          <div className="flex flex-wrap gap-x-2.5 gap-y-0.5">
                            {sourceSegments.map(seg => <LegendItem key={seg.label} segment={seg} />)}
                          </div>
                        </div>
                      </div>
                    )}
                    <div className="flex flex-col gap-1.5">
                      <span className="text-xs font-medium text-muted">{t('charts.byRisk')}</span>
                      <StackBar subject={t('charts.byRisk')} segments={riskSegments} className="h-2" />
                      <div className="flex flex-wrap gap-x-2.5 gap-y-0.5">
                        {riskSegments.filter(s => s.value > 0).map(seg => <LegendItem key={seg.label} segment={seg} />)}
                      </div>
                    </div>
                  </div>
                  <HorizontalBarChart
                    sourceKey={`approvals-top-actions-${days}`}
                    title={t('charts.topActions')}
                    ariaLabel={t('charts.topActions')}
                    items={topActionItems}
                    height={200}
                  />
                </div>
              </section>
            )}
          </>
        )}
      >
        {list.isPending && <SkeletonRows rows={5} label={t('propose.loading')} />}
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
