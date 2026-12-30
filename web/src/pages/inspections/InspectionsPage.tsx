import { BarChart3, ChevronDown, ChevronUp, ClipboardCheck, Pencil } from 'lucide-react';
import { useEffect, useMemo, useState } from 'react';
import { useTranslation } from 'react-i18next';
import { useSearchParams } from 'react-router';
import { ApiError } from '../../lib/api';
import { formatDateTime, formatPercent, formatRecent } from '../../lib/format';
import { useCanOperate, useTimezone } from '../../lib/session';
import {
  Ago, Badge, Button, Donut, EmptyState, IconButton, LegendItem, PageHeader, PinnedPage,
  RadarCompareChart, Segmented, SkeletonRows, Spinner, StackBar, Switch, Swap, Table, TBody, Td, Th, THead,
  toast, Tooltip, Tr, TrendComboChart, useKept, type ChartSegment, type RadarDimension, type RadarSeries, type TrendSeries,
} from '../../ui';
import { positiveId } from '../reports/format';
import { active, useInspectionStats, useRunTask, useTask, useTasks, useToggleTask, type Task } from './api';
import { CountBar, RunButton, useIntervalLabel } from './parts';
import { ReportDrawer } from './ReportDrawer';
import { TaskDialog } from './TaskDialog';
import './inspections.css';

const shortDay = (ymd: string) => (ymd.length >= 10 ? ymd.slice(5) : ymd);

function LastResult({ task }: { task: Task }) {
  const { t } = useTranslation('inspections');
  const run = task.last_run;
  if (!run) return <span className="text-xs text-muted">{t('report.never')}</span>;
  const token = active(run) ? 'active' : run.status;
  return (
    <Swap token={token} className="flex min-w-0">
      {active(run) ? (
        <Badge tone="accent"><span className="inline-flex items-center gap-1"><Spinner size={11} />{t('runStatus.running')}</span></Badge>
      ) : run.status === 'failed' ? <Badge tone="bad">{t('runStatus.failed')}</Badge> : <CountBar counts={run.counts} />}
    </Swap>
  );
}

function Row({ task, selected, canOperate, running, onOpen, onRun, onEdit }: {
  task: Task; selected: boolean; canOperate: boolean; running: boolean; onOpen: () => void; onRun: () => void; onEdit: () => void;
}) {
  const { t } = useTranslation('inspections');
  const timezone = useTimezone();
  const interval = useIntervalLabel();
  const toggle = useToggleTask();
  const last = task.last_run;
  const stop = (event: { stopPropagation: () => void }) => event.stopPropagation();
  const enable = (
    <Switch
      checked={task.enabled} disabled={!canOperate || toggle.isPending} aria-label={t('list.enable', { name: task.name })}
      onClick={stop}
      onCheckedChange={enabled => toggle.mutate({ task, enabled }, { onError: error => toast({ title: t('list.toggleFailed'), description: error.message, tone: 'bad' }) })}
    />
  );
  return (
    <Tr selected={selected} onClick={onOpen}>
      <Td className="inspection-name max-w-[320px]">
        <span className="block truncate font-medium text-fg" title={task.name}>{task.name}</span>
        <span className="block text-xs text-muted">
          <span className="inspection-mobile-label">{interval(task.interval_minutes)} · </span>
          {t('scope.checks', { count: task.checks.length })} · {task.device_ids.length === 0 ? t('scope.allDevices') : t('scope.devices', { count: task.device_ids.length })}
        </span>
      </Td>
      <Td className="inspection-outcome"><LastResult task={task} /></Td>
      <Td className="inspection-last text-muted">
        <span className="inspection-mobile-label">{t('list.lastRun')} </span>
        {last ? <Ago at={last.started_at ?? last.created_at} timezone={timezone} /> : <span className="text-dim">—</span>}
      </Td>
      <Td className="inspection-cycle whitespace-nowrap text-muted">{interval(task.interval_minutes)}</Td>
      <Td className="inspection-next">
        <span className="inspection-mobile-label">{t('list.nextRun')} </span>
        {task.enabled && task.next_run_at ? (
          <Tooltip content={formatDateTime(task.next_run_at, timezone)}><span tabIndex={0} data-row-tooltip="" className="rounded-sm tabular-nums text-muted">{formatRecent(task.next_run_at, timezone)}</span></Tooltip>
        ) : <span className="text-dim">—</span>}
      </Td>
      <Td className="inspection-toggle w-[1%]">{canOperate ? enable : <Tooltip content={t('readOnly')}><span tabIndex={0} className="inline-flex rounded-full">{enable}</span></Tooltip>}</Td>
      <Td className="inspection-actions w-[1%] whitespace-nowrap">
        <span className="flex items-center justify-end gap-0.5" onClick={stop} onKeyDown={stop}>
          <RunButton name={task.name} running={running} canOperate={canOperate} onRun={onRun} />
          {canOperate && <IconButton label={t('list.edit', { name: task.name })} onClick={onEdit}><Pencil size={15} aria-hidden /></IconButton>}
        </span>
      </Td>
    </Tr>
  );
}

/** Inspections: read-only checks run on a schedule across devices, each run a report. The open task lives in the URL. */
export function InspectionsPage() {
  const { t } = useTranslation('inspections');
  const canOperate = useCanOperate();
  const tasks = useTasks();
  const runTask = useRunTask();
  const [params, setParams] = useSearchParams();
  const openID = positiveId(params.get('task'));
  const [editing, setEditing] = useState<{ task?: Task; key: number; open: boolean } | null>(null);
  const [days, setDays] = useState<14 | 30>(14);
  const [trendOpen, setTrendOpen] = useState(false);

  const items = useMemo(() => tasks.data?.items.filter(task => !task.archived_at) ?? [], [tasks.data]);
  const stats = useInspectionStats(days, items.length > 0);
  const fleetCounts = useMemo(() => {
    const total = { pass: 0, warn: 0, fail: 0, nodata: 0 };
    for (const task of items) {
      if (task.last_run?.status === 'done') {
        total.pass += task.last_run.counts.pass;
        total.warn += task.last_run.counts.warn;
        total.fail += task.last_run.counts.fail;
        total.nodata += task.last_run.counts.nodata;
      }
    }
    return total;
  }, [items]);
  const fleetTotal = fleetCounts.pass + fleetCounts.warn + fleetCounts.fail + fleetCounts.nodata;
  const fleetJudged = fleetCounts.pass + fleetCounts.warn + fleetCounts.fail;
  const fleetPassRate = fleetJudged > 0 ? fleetCounts.pass / fleetJudged : null;
  const fleetSegments = useMemo<ChartSegment[]>(() => [
    { value: fleetCounts.pass, tone: 'ok', label: t('status.pass') },
    { value: fleetCounts.warn, tone: 'warn', label: t('status.warn') },
    { value: fleetCounts.fail, tone: 'bad', label: t('status.fail') },
    { value: fleetCounts.nodata, tone: 'neutral', label: t('status.nodata') },
  ], [fleetCounts, t]);
  const trendDates = useMemo(() => (stats.data?.daily ?? []).map(p => shortDay(p.date)), [stats.data]);
  const trendSeries = useMemo<TrendSeries[]>(() => {
    const daily = stats.data?.daily ?? [];
    if (!daily.length) return [];
    return [
      { name: t('status.pass'), type: 'bar', stack: 'checks', tone: 'ok', data: daily.map(p => p.pass), barMaxWidth: 16 },
      { name: t('status.warn'), type: 'bar', stack: 'checks', tone: 'warn', data: daily.map(p => p.warn), barMaxWidth: 16 },
      { name: t('status.fail'), type: 'bar', stack: 'checks', tone: 'bad', data: daily.map(p => p.fail), barMaxWidth: 16 },
      { name: t('status.nodata'), type: 'bar', stack: 'checks', tone: 'neutral', data: daily.map(p => p.nodata), barMaxWidth: 16 },
    ];
  }, [stats.data, t]);
  const radarDimensions = useMemo<RadarDimension[]>(() => [
    { key: 'pass', label: t('charts.passRate'), max: 100, unit: '%' },
    { key: 'coverage', label: t('charts.coverage'), max: 100, unit: '%' },
    { key: 'warn', label: t('status.warn'), max: 100, unit: '%' },
    { key: 'fail', label: t('status.fail'), max: 100, unit: '%' },
  ], [t]);

  const radarSeries = useMemo<RadarSeries[]>(() => {
    const taskStats = stats.data?.tasks ?? [];
    const byId = new Map(items.map(task => [task.id, task]));
    const tones = ['accent', 'info', 'ok'] as const;
    return [...taskStats]
      .filter(ts => ts.pass + ts.warn + ts.fail + ts.nodata > 0)
      .sort((a, b) => (b.pass + b.warn + b.fail + b.nodata) - (a.pass + a.warn + a.fail + a.nodata))
      .slice(0, 3)
      .map((ts, idx) => {
        const total = ts.pass + ts.warn + ts.fail + ts.nodata;
        const judged = ts.pass + ts.warn + ts.fail;
        const passPct = judged > 0 ? Number(((ts.pass / judged) * 100).toFixed(1)) : null;
        const covPct = total > 0 ? Number((((total - ts.nodata) / total) * 100).toFixed(1)) : null;
        const warnPct = judged > 0 ? Number(((ts.warn / judged) * 100).toFixed(1)) : null;
        const failPct = judged > 0 ? Number(((ts.fail / judged) * 100).toFixed(1)) : null;
        return {
          key: String(ts.task_id),
          name: byId.get(ts.task_id)?.name ?? `#${ts.task_id}`,
          values: [passPct, covPct, warnPct, failPct],
          tone: tones[idx % tones.length],
        };
      });
  }, [items, stats.data?.tasks]);

  const listed = tasks.data?.items.find(task => task.id === openID);
  const lookup = useTask(!listed && !tasks.isPending ? openID : null);
  const open = listed ?? lookup.data ?? null;
  const kept = useKept(open);
  const shown = openID === null ? kept : open;
  const notFound = lookup.error instanceof ApiError && lookup.error.status === 404;
  const setOpen = (id: number | null) => {
    const next = new URLSearchParams(params);
    if (id === null) next.delete('task');
    else next.set('task', String(id));
    setParams(next, { replace: true });
  };

  useEffect(() => {
    if (!params.has('task') || (openID !== null && !notFound)) return;
    toast({ title: t('errors.not_found'), tone: 'bad' });
    const next = new URLSearchParams(params);
    next.delete('task');
    setParams(next, { replace: true });
  }, [openID, notFound, params, setParams, t]);

  const isRunning = (task: Task) => active(task.last_run) || (runTask.isPending && runTask.variables === task.id);
  const run = (task: Task) => runTask.mutate(task.id, {
    onSuccess: () => toast({ title: t('started', { name: task.name }), tone: 'ok' }),
    onError: error => toast({ title: error.message, tone: 'bad' }),
  });
  const create = () => setEditing({ key: Date.now(), open: true });
  const createButton = <Button variant="primary" disabled={!canOperate} onClick={create}>{t('create')}</Button>;
  const emptyList = Boolean(tasks.data) && items.length === 0;
  const hasTrendCharts = trendDates.length > 0 || radarSeries.length > 0;
  const trendToggle = stats.data ? (
    <div className="flex items-center gap-2">
      {trendOpen && (
        <Segmented<'14' | '30'>
          label={t('charts.dailyTrend')}
          value={String(days) as '14' | '30'}
          onChange={v => setDays(v === '30' ? 30 : 14)}
          options={[
            { value: '14', label: t('charts.days14') },
            { value: '30', label: t('charts.days30') },
          ]}
        />
      )}
      <Button size="sm" variant="ghost" aria-expanded={trendOpen} onClick={() => setTrendOpen(v => !v)}>
        <BarChart3 size={14} aria-hidden />
        <span>{t('charts.dailyTrend')}</span>
        {trendOpen ? <ChevronUp size={14} aria-hidden /> : <ChevronDown size={14} aria-hidden />}
      </Button>
    </div>
  ) : null;
  const expandedTrendCharts = trendOpen && stats.data && hasTrendCharts ? (
    <div className={`grid grid-cols-1 gap-4 ${trendDates.length > 0 && radarSeries.length > 0 ? 'lg:grid-cols-[minmax(0,1.4fr)_minmax(0,1fr)]' : ''}`}>
      {trendDates.length > 0 && (
        <TrendComboChart
          sourceKey={`inspections-daily-${days}`}
          title={t('charts.dailyTrend')}
          ariaLabel={t('charts.dailyTrend')}
          dates={trendDates}
          series={trendSeries}
          yAxis={[{ minInterval: 1 }]}
          height={210}
        />
      )}
      {radarSeries.length > 0 && (
        <RadarCompareChart
          sourceKey={`inspections-radar-${days}`}
          title={t('charts.taskRadar')}
          ariaLabel={t('charts.taskRadar')}
          dimensions={radarDimensions}
          series={radarSeries}
          height={220}
        />
      )}
    </div>
  ) : null;
  const showHeaderTrend = items.length > 0 && fleetTotal === 0 && Boolean(trendToggle);
  const createAction = !emptyList ? (
    canOperate ? createButton : <Tooltip content={t('readOnly')}><span tabIndex={0} className="inline-flex rounded-lg [&>button]:pointer-events-none">{createButton}</span></Tooltip>
  ) : null;

  return (
    <PinnedPage scroll="page" header={
      <PageHeader
        title={t('title')}
        actions={showHeaderTrend || createAction ? (
          <div className="flex flex-wrap items-center gap-2">
            {showHeaderTrend && trendToggle}
            {createAction}
          </div>
        ) : undefined}
      />
    }>
      <div className="flex flex-col gap-3">
        {items.length > 0 && fleetTotal > 0 && (
          <section className="rounded-[var(--radius-panel)] border border-line bg-panel px-4 py-2.5">
            <div className="flex flex-wrap items-center gap-x-5 gap-y-2">
              <div className="flex items-center gap-2.5">
                <Donut
                  subject={t('charts.fleetHealth')}
                  segments={fleetSegments}
                  size={40}
                  thickness={5}
                  center={<span className="text-[10px] tabular-nums">{fleetPassRate !== null ? formatPercent(fleetPassRate) : '—'}</span>}
                />
                <div className="flex flex-col gap-0.5">
                  <span className="text-[11px] font-medium text-muted">{t('charts.fleetHealth')}</span>
                  <div className="flex flex-wrap items-center gap-x-2.5 gap-y-0.5">
                    {fleetSegments.filter(s => s.value > 0).map(s => <LegendItem key={s.label} segment={s} />)}
                  </div>
                </div>
              </div>
              <div className="min-w-[160px] flex-1">
                <StackBar subject={t('charts.fleetHealth')} segments={fleetSegments} className="h-2" />
              </div>
              {trendToggle && <div className="ml-auto">{trendToggle}</div>}
            </div>
            {expandedTrendCharts && (
              <div className="mt-3 border-t border-panel-2 pt-3">{expandedTrendCharts}</div>
            )}
          </section>
        )}
        {items.length > 0 && fleetTotal === 0 && expandedTrendCharts && (
          <section className="rounded-[var(--radius-panel)] border border-line bg-panel px-4 py-3">
            {expandedTrendCharts}
          </section>
        )}
        <section className="ui-list overflow-x-auto">
          <div className="inspection-list">
            {tasks.isPending && <SkeletonRows rows={4} label={t('loading')} />}
            {tasks.isError && !tasks.data && (
              <EmptyState tone="bad" title={t('list.failed')} action={<Button size="sm" onClick={() => void tasks.refetch()}>{t('retry')}</Button>}>{tasks.error.message}</EmptyState>
            )}
            {tasks.data && items.length === 0 && (
              <div className="page-enter">
                <EmptyState
                  icon={<ClipboardCheck size={18} strokeWidth={1.8} />}
                  title={t('list.empty')}
                  action={canOperate ? createButton : <Tooltip content={t('readOnly')}><span tabIndex={0} className="inline-flex rounded-lg [&>button]:pointer-events-none">{createButton}</span></Tooltip>}
                >
                  {t('list.emptyHint')}
                </EmptyState>
              </div>
            )}
            {items.length > 0 && (
              <Table className="inspection-tasks">
                <THead>
                  <Tr>
                    <Th>{t('list.task')}</Th><Th>{t('list.result')}</Th><Th>{t('list.lastRun')}</Th><Th>{t('list.interval')}</Th><Th>{t('list.nextRun')}</Th>
                    <Th>{t('list.enabled')}</Th><Th className="text-right">{t('list.actions')}</Th>
                  </Tr>
                </THead>
                <TBody>
                  {items.map(task => (
                    <Row
                      key={task.id} task={task} selected={task.id === openID} canOperate={canOperate} running={isRunning(task)}
                      onOpen={() => setOpen(task.id)} onRun={() => run(task)} onEdit={() => setEditing({ task, key: Date.now(), open: true })}
                    />
                  ))}
                </TBody>
              </Table>
            )}
          </div>
        </section>
      </div>

      <ReportDrawer
        open={openID !== null} task={shown} canOperate={canOperate} onClose={() => setOpen(null)}
        error={lookup.error} onRetry={() => void lookup.refetch()}
        onRun={run} runPending={runTask.isPending && runTask.variables === shown?.id}
      />
      {editing && (
        <TaskDialog
          key={editing.key} open={editing.open && (!editing.task || items.some(task => task.id === editing.task?.id))} task={editing.task}
          onClose={() => setEditing({ ...editing, open: false })}
        />
      )}
    </PinnedPage>
  );
}
