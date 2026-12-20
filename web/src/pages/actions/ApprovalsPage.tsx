import { BarChart3, CheckCircle2, ChevronDown, ChevronUp, ClipboardList } from 'lucide-react';
import { startTransition, useEffect, useMemo, useState } from 'react';
import { useTranslation } from 'react-i18next';
import { useSearchParams } from 'react-router';
import { useCanOperate, useTimezone } from '../../lib/session';
import {
  Ago, Badge, Button, Donut, EmptyState, FilterSelect, HorizontalBarChart, HScrollStrip,
  LegendItem, MatrixHeatmapChart, MetricGauge, PageHeader, Pagination, PinnedPage, Segmented, SkeletonRows,
  StackBar, Swap, Table, TBody, Td, Th, THead, Tooltip, Tr, Tabs, TabsList, TabsTrigger, TrendComboChart,
  useKept, type ChartSegment, type HorizontalBarItem, type MatrixHeatmapCell, type Tone, type TrendSeries,
} from '../../ui';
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
  const analyticsOpen = analyticsPref[scope] ?? false;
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
      { name: t('status.succeeded'), type: 'bar', aggregate: 'sum', stack: 'outcome', tone: 'ok', data: daily.map(p => p.succeeded), barMaxWidth: 16 },
      { name: t('status.failed'), type: 'bar', aggregate: 'sum', stack: 'outcome', tone: 'bad', data: daily.map(p => p.failed), barMaxWidth: 16 },
      { name: t('status.rejected'), type: 'bar', aggregate: 'sum', stack: 'outcome', tone: 'warn', data: daily.map(p => p.rejected), barMaxWidth: 16 },
      { name: t('charts.active'), type: 'bar', aggregate: 'sum', stack: 'outcome', tone: 'info', data: daily.map(p => p.pending + p.approved + p.running), barMaxWidth: 16 },
      { name: t('charts.other'), type: 'bar', aggregate: 'sum', stack: 'outcome', tone: 'neutral', data: daily.map(p => p.expired + p.cancelled + p.unknown), barMaxWidth: 16 },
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
  const hasP50Decide = latency?.p50_decide_ms !== null && latency?.p50_decide_ms !== undefined;
  const hasP90Decide = latency?.p90_decide_ms !== null && latency?.p90_decide_ms !== undefined;
  const hasP50Exec = latency?.p50_exec_ms !== null && latency?.p50_exec_ms !== undefined;
  const hasAnyLatency = hasP50Decide || hasP90Decide || hasP50Exec;
  const showTopActions = topActionItems.length > 0;
  const formatLatency = (ms: number | null | undefined) => (ms !== null && ms !== undefined ? formatSpan(ms) : '—');

  const approvalCounts = useMemo<HorizontalBarItem[]>(() => {
    const f = stats.data?.funnel;
    if (!f || f.requested <= 0) return [];
    return [
      { key: 'requested', label: t('charts.funnel.requested'), value: f.requested, tone: 'info' },
      { key: 'pending', label: t('status.pending'), value: f.pending, tone: 'info' },
      { key: 'approved', label: t('charts.funnel.approved'), value: f.approved, tone: 'accent' },
      { key: 'rejected', label: t('status.rejected'), value: f.rejected, tone: 'warn' },
      { key: 'expired', label: t('status.expired'), value: f.expired, tone: 'neutral' },
      { key: 'cancelled', label: t('status.cancelled'), value: f.cancelled, tone: 'neutral' },
      { key: 'succeeded', label: t('status.succeeded'), value: f.succeeded, tone: 'ok' },
      { key: 'failed', label: t('status.failed'), value: f.failed, tone: 'bad' },
      { key: 'unknown', label: t('status.unknown'), value: f.unknown, tone: 'neutral' },
    ];
  }, [stats.data?.funnel, t]);

  const riskSourceMatrix = useMemo(() => {
    const rows = stats.data?.risk_source_matrix ?? [];
    if (rows.length === 0) return null;
    const yRisks = (['high', 'medium', 'low'] as const).filter(r => rows.some(row => row.risk === r));
    const yLabels = (yRisks.length > 0 ? yRisks : [...new Set(rows.map(r => r.risk))]).map(r => ({
      key: r,
      label: t(`risk.${r}`, { defaultValue: r }),
    }));
    const xSources = [...new Set(rows.map(r => r.source))].sort();
    const xLabels = xSources.map(s => t(`source.${s}`, { defaultValue: s }));
    const yIndex = new Map(yLabels.map((item, idx) => [item.key, idx]));
    const xIndex = new Map(xSources.map((item, idx) => [item, idx]));
    const cells: MatrixHeatmapCell[] = [];
    for (const row of rows) {
      const xi = xIndex.get(row.source);
      const yi = yIndex.get(row.risk);
      if (xi === undefined || yi === undefined) continue;
      cells.push({
        x: xi,
        y: yi,
        value: Number((row.friction_rate * 100).toFixed(1)),
        detail: t('charts.frictionDetail', {
          count: row.count,
          rejected: row.rejected_count,
          expired: row.expired_count,
        }),
      });
    }
    return { xLabels, yLabels: yLabels.map(i => i.label), cells };
  }, [stats.data?.risk_source_matrix, t]);

  const slaRate = useMemo(() => {
    const f = stats.data?.funnel;
    if (f) {
      return f.requested > 0 ? Number((((f.requested - f.expired) / f.requested) * 100).toFixed(1)) : null;
    }
    const daily = stats.data?.daily ?? [];
    const totalReq = daily.reduce(
      (s, p) => s + p.pending + p.approved + p.running + p.succeeded + p.failed + p.unknown + p.rejected + p.expired + p.cancelled,
      0,
    );
    const totalExp = daily.reduce((s, p) => s + p.expired, 0);
    return totalReq > 0 ? Number((((totalReq - totalExp) / totalReq) * 100).toFixed(1)) : null;
  }, [stats.data]);

  const empty = {
    // Nothing to decide, but some of one's own wait for someone else: say so, since that is where they are.
    todo: waiting > 0
      ? { icon: <CheckCircle2 size={18} strokeWidth={1.8} />, title: t('empty.todo'), text: t('empty.todoWaiting', { count: waiting }), action: <Button size="sm" onClick={() => update({ scope: 'waiting', page: null })}>{t('empty.showWaiting')}</Button> }
      : { icon: <CheckCircle2 size={18} strokeWidth={1.8} />, title: t('empty.todo'), action: <Button size="sm" onClick={() => update({ scope: 'all', page: null })}>{t('empty.showAll')}</Button> },
    waiting: { icon: <ClipboardList size={18} strokeWidth={1.8} />, title: t('empty.waiting'), action: <Button size="sm" onClick={() => update({ scope: 'mine', page: null })}>{t('scope.mine')}</Button> },
    mine: { icon: <ClipboardList size={18} strokeWidth={1.8} />, title: t('empty.mine'), action: emptyShowsPropose ? <Button variant="primary" onClick={propose}>{t('propose.open')}</Button> : undefined },
    all: { icon: <ClipboardList size={18} strokeWidth={1.8} />, title: t('empty.all'), action: emptyShowsPropose ? <Button variant="primary" onClick={propose}>{t('propose.open')}</Button> : undefined },
  }[scope];

  const pagination = total > pageSize ? <Pagination page={page} pageSize={pageSize} total={total} onPage={next => update({ page: String(next) })} /> : undefined;

  return (
    <Tabs value={scope} onValueChange={value => update({ scope: value, page: null })} className="flex min-h-0 flex-col md:h-full">
      <PinnedPage
        scroll="page"
        scrollKey={`${scope}:${type}:${page}`}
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
                <div className="ml-auto flex min-w-0 max-w-full items-center gap-2">
                  {hasAnyLatency && (
                    <HScrollStrip aria-label={t('charts.latencySummary')} className="min-w-0 flex-1 items-center gap-2 py-0.5">
                      {hasP50Decide && <Badge tone="neutral" className="shrink-0 snap-start">{t('charts.p50Decide')} <span className="ml-1 tabular-nums text-fg">{formatLatency(latency?.p50_decide_ms)}</span></Badge>}
                      {hasP90Decide && <Badge tone="neutral" className="shrink-0 snap-start">{t('charts.p90Decide')} <span className="ml-1 tabular-nums text-fg">{formatLatency(latency?.p90_decide_ms)}</span></Badge>}
                      {hasP50Exec && <Badge tone="neutral" className="shrink-0 snap-start">{t('charts.p50Exec')} <span className="ml-1 tabular-nums text-fg">{formatLatency(latency?.p50_exec_ms)}</span></Badge>}
                    </HScrollStrip>
                  )}
                  <Button
                    size="sm"
                    variant="ghost"
                    className="shrink-0"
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
          </>
        )}
      >
        <div className="flex flex-col gap-3">
          {analyticsOpen && stats.data && (
            <section className="rounded-[var(--radius-panel)] border border-line bg-panel px-4 py-3">
              <div className="mb-3 flex flex-wrap items-center justify-between gap-2">
                <span className="text-xs font-medium text-muted">{t('charts.analytics')}</span>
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
              <div className={`grid grid-cols-1 gap-4 ${showTopActions ? 'lg:grid-cols-[minmax(0,1.4fr)_minmax(0,1fr)_minmax(0,1fr)]' : 'lg:grid-cols-[minmax(0,1.4fr)_minmax(0,1fr)]'}`}>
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
                  <div className="flex flex-wrap items-center justify-around gap-x-4 gap-y-2">
                    {slaRate != null && <MetricGauge
                      value={slaRate}
                      min={0}
                      max={100}
                      target={95}
                      unit="%"
                      size={80}
                      strokeWidth={7}
                      label={t('charts.slaTimely')}
                      bands={[
                        { from: 0, to: 80, tone: 'bad' },
                        { from: 80, to: 95, tone: 'warn' },
                        { from: 95, to: 100, tone: 'ok' },
                      ]}
                    />}
                    {sourceSegments.length > 0 && (
                      <div className="flex min-w-0 flex-1 items-center gap-2.5">
                        <Donut subject={t('charts.bySource')} segments={sourceSegments} size={48} thickness={5} />
                        <div className="flex min-w-0 flex-col gap-1">
                          <span className="text-xs font-medium text-muted">{t('charts.bySource')}</span>
                          <div className="flex flex-wrap gap-x-2.5 gap-y-0.5">
                            {sourceSegments.map(seg => <LegendItem key={seg.label} segment={seg} />)}
                          </div>
                        </div>
                      </div>
                    )}
                  </div>
                  <div className="flex flex-col gap-1.5">
                    <span className="text-xs font-medium text-muted">{t('charts.byRisk')}</span>
                    <StackBar subject={t('charts.byRisk')} segments={riskSegments} className="h-2" />
                    <div className="flex flex-wrap gap-x-2.5 gap-y-0.5">
                      {riskSegments.filter(s => s.value > 0).map(seg => <LegendItem key={seg.label} segment={seg} />)}
                    </div>
                  </div>
                </div>
                {showTopActions && (
                  <HorizontalBarChart
                    sourceKey={`approvals-top-actions-${days}`}
                    title={t('charts.topActions')}
                    ariaLabel={t('charts.topActions')}
                    items={topActionItems}
                    height={200}
                  />
                )}
              </div>
              {(approvalCounts.length > 0 || riskSourceMatrix) && (
                <div className={`mt-4 grid grid-cols-1 gap-4 border-t border-panel-2 pt-3 ${approvalCounts.length > 0 && riskSourceMatrix ? 'lg:grid-cols-2' : ''}`}>
                  {approvalCounts.length > 0 && (
                    <HorizontalBarChart
                      sourceKey={`approval-counts-${days}`}
                      title={t('charts.funnel.title')}
                      ariaLabel={t('charts.funnel.title')}
                      items={approvalCounts}
                      height={250}
                    />
                  )}
                  {riskSourceMatrix && (
                    <MatrixHeatmapChart
                      sourceKey={`approvals-risk-source-${days}`}
                      title={t('charts.riskSourceMatrix')}
                      ariaLabel={t('charts.riskSourceMatrix')}
                      xLabels={riskSourceMatrix.xLabels}
                      yLabels={riskSourceMatrix.yLabels}
                      cells={riskSourceMatrix.cells}
                      mode="continuous"
                      min={0}
                      max={100}
                      valueUnit="%"
                      showValues
                      height={220}
                    />
                  )}
                </div>
              )}
            </section>
          )}
          <section className="ui-list overflow-x-auto">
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
          </section>
          {pagination && (
            <div className="overflow-hidden rounded-[var(--radius-panel)] border border-line bg-panel [&>nav]:border-t-0">{pagination}</div>
          )}
        </div>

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
