import { ChevronRight, ExternalLink, History as HistoryIcon, Play, Siren, TrendingDown, TrendingUp, Undo2, Zap } from 'lucide-react';
import { useId, useMemo, useRef, useState } from 'react';
import { useTranslation } from 'react-i18next';
import { Link } from 'react-router';
import { StatusLabel } from '../../../packages/ui/src/data.js';
import { formatDateTime, formatNumber, formatPercent, formatRecent } from '../../lib/format';
import { useTimezone } from '../../lib/session';
import { Badge, BlockError, Button, buttonClass, ConfirmDialog, Drawer, EmptyState, Expand, InfoTip, Pagination, SkeletonRows, Segmented, StaleStrip, StatusHeatmapChart, Swap, Table, TBody, Td, Th, THead, Tabs, TabsContent, TabsList, TabsTrigger, Spinner, toast, Tooltip, Tr, TrendComboChart, type HeatmapCell, type TrendSeries } from '../../ui';
import { formatSpan } from '../investigate/format';
import { usePageBySource } from '../reports/api';
import type { PageDetail, PageSummary, ScorecardBlockData } from '../reports/types';
import { active, runsPageSize, useConvert, useRun, useRuns, type CheckStatus, type Result, type Run, type Task } from './api';
import { checkStatusTone, formatReading, RunButton, RunCounts, statusRank, thresholdText, useCheckName, useIntervalLabel, useReadingError, useReadingNote } from './parts';

const needsAction = (status: CheckStatus) => status === 'fail' || status === 'warn';

/** What changed since the task's previous finished run; nothing when the status is the same or the comparison says nothing. */
function changeOf(result: Result): { key: string; Icon: typeof Zap } | null {
  const { previous_status: before, status: now } = result;
  if (!before || before === now) return null;
  if (needsAction(now) && !needsAction(before)) return { key: 'new', Icon: Zap };
  if (now === 'pass' && needsAction(before)) return { key: 'recovered', Icon: Undo2 };
  if (before === 'warn' && now === 'fail') return { key: 'worse', Icon: TrendingUp };
  if (before === 'fail' && now === 'warn') return { key: 'better', Icon: TrendingDown };
  return null;
}

/** The reading that decides the check's status: the worst one, and among equals the furthest past the line. */
function primaryReading(result: Result) {
  const lowerWorse = result.unit === 'days';
  return [...result.readings].sort((a, b) =>
    statusRank[b.status] - statusRank[a.status] || ((b.value ?? -Infinity) - (a.value ?? -Infinity)) * (lowerWorse ? -1 : 1))[0];
}

function ConvertButton({ result, canOperate }: { result: Result; canOperate: boolean }) {
  const { t } = useTranslation('inspections', { keyPrefix: 'incident' });
  const convert = useConvert(result.id);
  const [confirming, setConfirming] = useState(false);
  const incidentID = result.incident_id ?? convert.data?.incident_id ?? null;
  if (incidentID !== null) {
    return (
      <Link to={`/incidents/${incidentID}`} className="ui-swap motion-fast inline-flex items-center gap-1 whitespace-nowrap text-xs font-medium text-accent-fg transition-colors hover:text-accent-text">
        <Siren size={13} aria-hidden />{t('link', { id: incidentID })}
      </Link>
    );
  }
  if (!needsAction(result.status)) return null;
  const button = <Button size="sm" disabled={!canOperate || convert.isPending} onClick={() => setConfirming(true)}>{t('convert')}</Button>;
  return (
    <>
      {canOperate ? button : <Tooltip content={t('readOnly')}><span tabIndex={0} className="inline-flex rounded-lg [&>button]:pointer-events-none">{button}</span></Tooltip>}
      <ConfirmDialog
        open={confirming} onOpenChange={setConfirming} title={t('title')} confirm={t('convert')} tone="primary"
        pending={convert.isPending}
        onConfirm={() => convert.mutate(undefined, {
          onSuccess: ({ incident_id }) => { setConfirming(false); toast({ title: t('done', { id: incident_id }), tone: 'ok' }); },
          onError: error => toast({ title: error.message, tone: 'bad' }),
        })}
      >
        {t('text', { severity: result.status === 'fail' ? 'P2' : 'P3' })}
      </ConfirmDialog>
    </>
  );
}

function Evidence({ result }: { result: Result }) {
  const { t } = useTranslation('inspections');
  const note = useReadingNote();
  const readingError = useReadingError();
  const threshold = thresholdText(t, result.unit, result.warn, result.fail);
  const hasDetail = result.readings.some(r => r.error || (r.text && result.unit !== 'state'));
  return (
    <div className="flex min-w-0 flex-col gap-2 px-3 pb-3 text-xs leading-5 [overflow-wrap:anywhere] sm:pl-8">
      {threshold && <p className="m-0 text-muted">{threshold}</p>}
      {result.error_text && <p className="m-0 font-mono text-bad-text">{result.error_text}</p>}
      {result.readings.length > 0 && (
        <Table density="compact" className="inspection-evidence table-fixed text-xs">
          <THead>
            <Tr><Th>{t('evidence.target')}</Th><Th>{t('evidence.value')}</Th><Th>{t('evidence.status')}</Th>{hasDetail && <Th>{t('evidence.detail')}</Th>}</Tr>
          </THead>
          <TBody>
            {result.readings.map((reading, index) => (
              <Tr key={index}>
                <Td className="font-mono text-fg">{reading.target || '—'}</Td>
                <Td>{reading.value === null ? '—' : formatReading(t, result.unit, reading)}</Td>
                <Td><StatusLabel tone={checkStatusTone[reading.status]}>{t(`status.${reading.status}`)}</StatusLabel></Td>
                {hasDetail && <Td className="text-muted">{reading.error ? <span className="text-bad-text">{readingError(reading.error)}</span> : note(result.check_id, reading.text)}</Td>}
              </Tr>
            ))}
          </TBody>
        </Table>
      )}
    </div>
  );
}

function ResultRow({ result, canOperate }: { result: Result; canOperate: boolean }) {
  const { t } = useTranslation('inspections');
  const checkName = useCheckName();
  const [open, setOpen] = useState(false);
  const panelID = useId();
  const primary = primaryReading(result);
  const change = changeOf(result);
  const extra = result.readings.length - 1;
  const noData = result.error_code === 'device_offline' ? t('nodata.offline')
    : result.error_code ? t(`nodata.${result.error_code}`, { defaultValue: t('nodata.unread') }) : t('nodata.unread');
  return (
    <li className={`motion-fast border-b border-line transition-colors ${open ? 'bg-panel-2/40' : 'hover:bg-panel-2/30'}`}>
      <div className="inspection-line">
        <button
          type="button" aria-expanded={open} aria-controls={panelID} onClick={() => setOpen(!open)}
          className="inspection-reading text-left text-[13px] leading-5 focus-visible:-outline-offset-2"
        >
          <ChevronRight size={14} aria-hidden className={`motion-base text-dim transition-transform ${open ? 'rotate-90' : ''}`} />
          <span className="min-w-0">
            <span className="block font-medium [overflow-wrap:anywhere]">{checkName(result.check_id)}</span>
            {primary?.target && result.unit !== 'seconds' && (
              <span className="flex min-w-0 gap-1 font-mono text-xs text-muted">
                <span className="truncate">{primary.target}</span>
                {extra > 0 && <span className="shrink-0">{t('report.more', { count: extra })}</span>}
              </span>
            )}
          </span>
          <span className="inspection-device text-muted [overflow-wrap:anywhere]">{result.device_name}</span>
          <span className={`inspection-value text-right tabular-nums [overflow-wrap:anywhere] ${result.status === 'fail' ? 'font-semibold text-bad-text' : result.status === 'warn' ? 'font-semibold text-warn' : 'text-muted'}`}>
            {result.status === 'nodata' ? noData : primary ? formatReading(t, result.unit, primary) : '—'}
          </span>
          <span className="inspection-status">
            <StatusLabel tone={checkStatusTone[result.status]}>{t(`status.${result.status}`)}</StatusLabel>
            {change && (
              <Tooltip content={t('change.hint', { status: t(`status.${result.previous_status}`) })}>
                <span className="inline-flex items-center gap-1 text-xs text-muted"><change.Icon size={11} aria-hidden />{t(`change.${change.key}`)}</span>
              </Tooltip>
            )}
          </span>
        </button>
        {(needsAction(result.status) || result.incident_id !== null) && (
          <div className="inspection-action"><ConvertButton result={result} canOperate={canOperate} /></div>
        )}
      </div>
      <Expand open={open} id={panelID}><Evidence result={result} /></Expand>
    </li>
  );
}

function Summary({ run, results, pageSummary, pageDetail }: {
  run: Run;
  results: Result[];
  pageSummary: PageSummary | null;
  pageDetail: PageDetail | null;
}) {
  const { t } = useTranslation('inspections');
  const timezone = useTimezone();
  const { pass, warn, fail, nodata } = run.counts;
  const { progress } = run;
  const judged = pass + warn + fail;
  const done = run.status === 'done';
  const sentence = active(run) ? t('summary.running')
    : !done ? t('summary.failed')
      : !judged && !nodata ? t('summary.empty')
        : !warn && !fail && !nodata ? t(progress?.skipped || progress?.failed ? 'counts.pass' : 'summary.allOk', { count: pass })
          : (['fail', 'warn', 'nodata'] as const).filter(key => run.counts[key]).map(key => t(`counts.${key}`, { count: run.counts[key] })).join(t('summary.join'));
  const meta = [
    run.trigger === 'manual' ? t('summary.manual', { name: run.triggered_by }) : t('summary.schedule'),
    formatRecent(run.started_at ?? run.created_at, timezone),
    run.started_at && run.finished_at ? t('summary.took', { span: formatSpan(Date.parse(run.finished_at) - Date.parse(run.started_at)) }) : '',
  ].filter(Boolean);
  const snapshot = pageDetail?.snapshot.blocks.find(b => b.type === 'scorecard')?.data as ScorecardBlockData | undefined;
  // Historical reports may have a coverage snapshot but no per-device execution counters.
  const { covered_devices: covered, devices } = snapshot?.coverage ?? {};
  const coverage = !progress && covered != null && devices != null && devices > 0 ? `${formatNumber(covered)}/${formatNumber(devices)}` : null;

  return (
    <section className="flex flex-wrap items-start justify-between gap-2">
      <div className="min-w-0 [overflow-wrap:anywhere]">
        <Swap token={sentence} className="flex items-center gap-2 text-base font-semibold leading-6">
          {active(run) && <Spinner size={15} />}
          <span className={run.status === 'failed' ? 'text-bad-text' : ''}>{sentence}</span>
        </Swap>
        <p className="m-0 mt-1 text-xs leading-5 text-muted">{meta.join(' · ')}</p>
        {progress && (
          <dl className="m-0 mt-1 flex flex-wrap gap-x-4 gap-y-1 text-[13px] leading-5 text-muted">
            {(['requested', 'completed', 'covered', 'skipped', 'failed'] as const).map(key => (
              <div key={key} className="flex items-center gap-1">
                <dt className="inline-flex items-center">{t(`progress.${key}`)}{key === 'covered' && <InfoTip>{t('progress.coverageHint')}</InfoTip>}</dt>
                <dd className="m-0 font-semibold tabular-nums text-fg">{formatNumber(progress[key])}</dd>
              </div>
            ))}
          </dl>
        )}
        {done && (judged + nodata > 0 || coverage) && (
          <p className="m-0 mt-1 flex flex-wrap gap-x-4 text-[13px] leading-5 tabular-nums text-muted">
            <span>{t('summary.passRate')} <strong className="font-semibold text-fg">{formatPercent(judged ? pass / judged : null)}</strong>
              {judged > 0 && <span className="ml-1 text-xs">({pass}/{judged})</span>}
            </span>
            {coverage && <span>{t('summary.coverage')} <strong className="font-semibold text-fg">{coverage}</strong></span>}
          </p>
        )}
        {!done && results.length > 0 && <p className="m-0 mt-1 text-xs text-muted">{t('summary.partial', { count: results.length })}</p>}
      </div>
      {pageSummary && (
        <Link to={pageSummary.path} className={buttonClass({ size: 'sm' })}>
          <span>{t('drawer.openReportPage')}</span><ExternalLink size={12} aria-hidden />
        </Link>
      )}
    </section>
  );
}

type Filter = 'all' | 'problems' | 'nodata' | 'pass';
const resultPageSize = 50;

function Results({ results, canOperate }: { results: Result[]; canOperate: boolean }) {
  const { t } = useTranslation('inspections');
  const checkName = useCheckName();
  const [filter, setFilter] = useState<Filter>('all');
  const [deviceFilter, setDeviceFilter] = useState<string | null>(null);
  const [page, setPage] = useState(1);
  const list = useRef<HTMLDivElement>(null);
  const ordered = useMemo(() => [...results].sort((a, b) => statusRank[b.status] - statusRank[a.status]), [results]);
  const { counts, visible } = useMemo(() => {
    const counts = { all: 0, problems: 0, nodata: 0, pass: 0 };
    const visible = ordered.filter(result => {
      if (deviceFilter && result.device_name !== deviceFilter) return false;
      counts.all++;
      const { status } = result;
      const group = status === 'fail' || status === 'warn' ? 'problems' : status;
      counts[group]++;
      return filter === 'all' || group === filter;
    });
    return { counts, visible };
  }, [deviceFilter, filter, ordered]);
  const current = Math.min(page, Math.max(1, Math.ceil(visible.length / resultPageSize)));
  const rows = visible.slice((current - 1) * resultPageSize, current * resultPageSize);

  const heatmap = useMemo(() => {
    const xLabels = [...new Set(results.map(r => r.check_id))];
    const yLabels = [...new Set(results.map(r => r.device_name))];
    const xIdx = new Map(xLabels.map((id, i) => [id, i]));
    const yIdx = new Map(yLabels.map((name, i) => [name, i]));
    const statusMap: Record<CheckStatus, HeatmapCell['status']> = {
      pass: 'ok',
      warn: 'warn',
      fail: 'bad',
      nodata: 'neutral',
    };
    const cells: HeatmapCell[] = results.map(r => ({
      x: xIdx.get(r.check_id) ?? 0,
      y: yIdx.get(r.device_name) ?? 0,
      status: statusMap[r.status],
      label: t(`status.${r.status}`),
      detail: `${r.device_name} · ${checkName(r.check_id)} · ${t(`status.${r.status}`)}`,
    }));
    return { xLabels: xLabels.map(checkName), yLabels, cells };
  }, [checkName, results, t]);

  const options = [
    { value: 'all', label: t('report.all') },
    { value: 'problems', label: t('report.problems') },
    { value: 'nodata', label: t('status.nodata') },
    { value: 'pass', label: t('status.pass') },
  ] as const;
  return (
    <div className="flex flex-col gap-3">
      {heatmap.yLabels.length >= 2 && heatmap.xLabels.length >= 2 && (
        <section className="rounded-[10px] border border-line bg-bg/30 px-3 py-2.5">
          <StatusHeatmapChart
            sourceKey="inspection-report-matrix"
            title={t('charts.heatmap')}
            ariaLabel={t('charts.heatmap')}
            xLabels={heatmap.xLabels}
            yLabels={heatmap.yLabels}
            cells={heatmap.cells}
            height={Math.max(140, Math.min(260, heatmap.yLabels.length * 24 + 62))}
            extra={
              deviceFilter ? (
                <Button size="sm" variant="ghost" onClick={() => { setDeviceFilter(null); setPage(1); }}>
                  {t('charts.clearDevice')} ({deviceFilter})
                </Button>
              ) : undefined
            }
            onCellClick={(_x, y) => {
              const target = heatmap.yLabels[y];
              if (!target) return;
              setDeviceFilter(prev => (prev === target ? null : target));
              setPage(1);
            }}
          />
        </section>
      )}
      <div ref={list}>
      <Segmented<Filter>
        className="inspection-filters mb-3" label={t('evidence.status')} value={filter} onChange={next => { setFilter(next); setPage(1); }}
        options={options.map(({ value, label }) => ({ value, label: <>{label}<span className="tabular-nums">{formatNumber(counts[value])}</span></> }))}
      />
      {visible.length === 0 ? <EmptyState compact title={t('report.noMatches')} /> : (
        <>
          <div className="inspection-line inspection-columns border-y border-line bg-panel-2/50 text-xs text-muted" aria-hidden>
            <div className="inspection-reading">
              <span /><span>{t('dialog.checks')}</span><span>{t('report.device')}</span>
              <span className="text-right">{t('evidence.value')}</span><span>{t('evidence.status')}</span>
            </div>
            <span className="text-right">{t('list.actions')}</span>
          </div>
          <ul className="m-0 list-none p-0">
            {rows.map(result => <ResultRow key={result.id} result={result} canOperate={canOperate} />)}
          </ul>
          {visible.length > resultPageSize && (
            <Pagination
              jump page={current} pageSize={resultPageSize} total={visible.length}
              onPage={next => { setPage(next); list.current?.scrollIntoView({ block: 'start' }); }}
            />
          )}
        </>
      )}
      </div>
    </div>
  );
}

function Report({ runID, canOperate, onRun, runPending }: { runID: number; canOperate: boolean; onRun?: () => void; runPending: boolean }) {
  const { t } = useTranslation('inspections');
  const run = useRun(runID);
  const pageQuery = usePageBySource('inspection_run', runID, run.data?.run.status === 'done');
  if (run.isPending) return <div className="px-5 py-4"><SkeletonRows rows={6} label={t('loading')} className="rounded-[10px] border border-line" /></div>;
  if (run.isError && !run.data) {
    return <EmptyState tone="bad" title={t('report.failed')} action={<Button size="sm" onClick={() => void run.refetch()}>{t('retry')}</Button>}>{run.error.message}</EmptyState>;
  }
  const detail = run.data!;
  const running = active(detail.run);
  return (
    <div key={detail.run.id} className={`inspection-report ui-swap flex flex-col gap-4 px-4 py-3 sm:px-5 motion-fast transition-opacity ${run.isPlaceholderData ? 'opacity-60' : ''}`}>
      {run.isError && <StaleStrip onRetry={() => void run.refetch()} />}
      <Summary run={detail.run} results={detail.results} pageSummary={pageQuery.summary} pageDetail={pageQuery.detail} />
      {running && detail.results.length === 0 && <SkeletonRows rows={4} className="rounded-[10px] border border-line" />}
      {detail.run.status === 'failed' && onRun && (
        <div><Button size="sm" disabled={!canOperate || runPending} onClick={onRun}><Play size={13} aria-hidden />{t('runAgain')}</Button></div>
      )}
      {detail.results.length > 0 && <Results results={detail.results} canOperate={canOperate} />}
    </div>
  );
}

function History({ task, page, onPage, selected, onPick }: {
  task: Task; page: number; onPage: (page: number) => void; selected: number | null; onPick: (id: number) => void;
}) {
  const { t } = useTranslation('inspections');
  const timezone = useTimezone();
  const runs = useRuns(task.id, page, active(task.last_run));
  const chartRuns = useMemo(() => [...(runs.data?.items ?? [])].reverse(), [runs.data]);
  const chartDates = useMemo(() => chartRuns.map(r => `#${r.id}`), [chartRuns]);
  const chartSeries = useMemo<TrendSeries[]>(() => [
    { name: t('status.pass'), type: 'bar', stack: 'checks', yAxisIndex: 0, tone: 'ok', data: chartRuns.map(r => r.counts.pass), barMaxWidth: 16 },
    { name: t('status.warn'), type: 'bar', stack: 'checks', yAxisIndex: 0, tone: 'warn', data: chartRuns.map(r => r.counts.warn), barMaxWidth: 16 },
    { name: t('status.fail'), type: 'bar', stack: 'checks', yAxisIndex: 0, tone: 'bad', data: chartRuns.map(r => r.counts.fail), barMaxWidth: 16 },
    { name: t('status.nodata'), type: 'bar', stack: 'checks', yAxisIndex: 0, tone: 'neutral', data: chartRuns.map(r => r.counts.nodata), barMaxWidth: 16 },
    {
      name: t('charts.passRate'),
      type: 'line',
      yAxisIndex: 1,
      tone: 'accent',
      lineWidth: 2,
      showSymbol: chartRuns.length <= 14,
      data: chartRuns.map(r => {
        const judged = r.counts.pass + r.counts.warn + r.counts.fail;
        return judged > 0 ? Number(((r.counts.pass / judged) * 100).toFixed(1)) : null;
      }),
    },
  ], [chartRuns, t]);
  if (runs.isPending) return <SkeletonRows rows={5} label={t('loading')} />;
  if (runs.isError && !runs.data) return <EmptyState tone="bad" title={t('history.failed')} action={<Button size="sm" onClick={() => void runs.refetch()}>{t('retry')}</Button>}>{runs.error.message}</EmptyState>;
  if (runs.data!.items.length === 0) return <EmptyState title={t('history.empty')} />;
  return (
    <div className={`motion-fast transition-opacity ${runs.isPlaceholderData ? 'opacity-60' : ''}`}>
      {chartRuns.length >= 2 && (
        <div className="border-b border-panel-2 px-5 py-3">
          <TrendComboChart
            sourceKey={`inspection-history-${task.id}-${page}`}
            title={t('charts.historyTrend')}
            ariaLabel={t('charts.historyTrend')}
            dates={chartDates}
            series={chartSeries}
            yAxis={[
              { minInterval: 1 },
              { name: '%', max: 100, minInterval: 25, formatLabel: v => `${v}%` },
            ]}
            height={190}
            onPointClick={(_date, idx) => {
              const target = chartRuns[idx];
              if (target) onPick(target.id);
            }}
          />
        </div>
      )}
      <ul className="m-0 list-none p-0">
        {runs.data!.items.map(run => {
          const current = run.id === selected;
          return (
            <li key={run.id} className="border-b border-panel-2">
              <button
                type="button" onClick={() => onPick(run.id)} aria-current={current || undefined}
                className={`motion-fast relative flex w-full flex-wrap items-center gap-x-3 gap-y-1.5 px-5 py-2.5 text-left text-[13px] transition-colors focus-visible:-outline-offset-2 ${current ? 'bg-selected' : 'hover:bg-panel-2/50'}`}
              >
                <Tooltip content={formatDateTime(run.created_at, timezone)}><span className="shrink-0 tabular-nums">{formatRecent(run.started_at ?? run.created_at, timezone)}</span></Tooltip>
                <span className="min-w-0 max-w-36 truncate text-xs text-dim">{run.trigger === 'manual' ? t('history.manual', { name: run.triggered_by }) : t('history.schedule')}</span>
                <span className="min-w-0 basis-full sm:flex-1">
                  {run.status === 'done' ? <RunCounts counts={run.counts} />
                    : active(run) ? <Badge tone="accent"><span className="inline-flex items-center gap-1"><Spinner size={11} />{t('runStatus.running')}</span></Badge>
                      : <Badge tone="bad">{t('runStatus.failed')}</Badge>}
                </span>
                <span className="shrink-0 text-xs tabular-nums text-dim">{run.started_at && run.finished_at ? formatSpan(Date.parse(run.finished_at) - Date.parse(run.started_at)) : ''}</span>
              </button>
            </li>
          );
        })}
      </ul>
      {runs.data!.total > runsPageSize && <Pagination page={page} pageSize={runsPageSize} total={runs.data!.total} onPage={onPage} />}
    </div>
  );
}

/** Says that the report is a past run, which one, and the way back to the latest. */
function PastBanner({ runID, onLatest }: { runID: number; onLatest: () => void }) {
  const { t } = useTranslation('inspections');
  const timezone = useTimezone();
  const run = useRun(runID).data?.run;
  return (
    <div className="ui-reveal flex items-center gap-2 border-b border-panel-2 bg-selected px-5 py-1.5 text-xs text-accent-text">
      <HistoryIcon size={14} aria-hidden className="shrink-0" />
      <span className="flex-1">{run ? t('drawer.past', { time: formatRecent(run.started_at ?? run.created_at, timezone) }) : t('drawer.pastLoading')}</span>
      <Button size="sm" variant="ghost" onClick={onLatest}>{t('drawer.latest')}</Button>
    </div>
  );
}

function Body({ task, canOperate, onRun, runPending }: { task: Task; canOperate: boolean; onRun?: () => void; runPending: boolean }) {
  const { t } = useTranslation('inspections');
  const [picked, setPicked] = useState<number | null>(null);
  const [page, setPage] = useState(1);
  const [tab, setTab] = useState('report');
  const runID = picked ?? task.last_run?.id ?? null;
  const latest = task.last_run?.id ?? null;
  return (
    <Tabs value={tab} onValueChange={setTab}>
      <div className="flex items-center gap-3 px-5 pt-2">
        <TabsList aria-label={t('drawer.views')} className="flex-1">
          <TabsTrigger value="report">{t('drawer.report')}</TabsTrigger>
          <TabsTrigger value="history">{t('drawer.history')}</TabsTrigger>
        </TabsList>
      </div>
      <TabsContent value="report" className="pt-0">
        {picked !== null && picked !== latest && <PastBanner runID={picked} onLatest={() => setPicked(null)} />}
        {runID === null ? (
          <EmptyState
            title={t('report.never')}
            action={onRun && <Button size="sm" disabled={!canOperate || runPending} onClick={onRun}><Play size={13} aria-hidden />{t('runNow')}</Button>}
          />
        ) : <Report runID={runID} canOperate={canOperate} onRun={onRun} runPending={runPending} />}
      </TabsContent>
      <TabsContent value="history" className="pt-0">
        <History task={task} page={page} onPage={setPage} selected={runID} onPick={id => { setPicked(id === latest ? null : id); setTab('report'); }} />
      </TabsContent>
    </Tabs>
  );
}

/** A task's report: the latest run (or a past one) by severity, with what changed since the run before. */
export function ReportDrawer({ open, task, canOperate, onClose, onRun, runPending, error, onRetry }: {
  open: boolean; task: Task | null; canOperate: boolean; onClose: () => void; onRun: (task: Task) => void; runPending: boolean;
  error: Error | null; onRetry: () => void;
}) {
  const { t } = useTranslation('inspections');
  const interval = useIntervalLabel();
  const timezone = useTimezone();
  const running = active(task?.last_run) || runPending;
  const run = task && !task.archived_at ? () => onRun(task) : undefined;
  return (
    <Drawer
      open={open} onClose={onClose} width="w-[min(760px,100vw)]"
      title={<span className="[overflow-wrap:anywhere]">{task?.name ?? t('title')}</span>}
      meta={task && (
        <span className="flex flex-wrap items-center gap-x-1.5 text-[13px] text-muted">
          <span>{interval(task.interval_minutes)}</span>
          <span aria-hidden className="text-dim">·</span>
          <span>{t('scope.checks', { count: task.checks.length })}</span>
          <span aria-hidden className="text-dim">·</span>
          <span>{task.device_ids.length === 0 ? t('scope.allDevices') : t('scope.devices', { count: task.device_ids.length })}</span>
          {!task.archived_at && task.enabled && task.next_run_at && (
            <>
              <span aria-hidden className="text-dim">·</span>
              <span>{t('drawer.next', { time: formatRecent(task.next_run_at, timezone) })}</span>
            </>
          )}
          {task.archived_at ? <Badge>{t('drawer.archived')}</Badge> : !task.enabled && <Badge>{t('list.disabled')}</Badge>}
        </span>
      )}
      actions={task && run && <RunButton name={task.name} running={running} canOperate={canOperate} onRun={run} />}
    >
      {error && (task ? <StaleStrip onRetry={onRetry} /> : <BlockError message={error.message} onRetry={onRetry} />)}
      {!task && !error && <SkeletonRows rows={5} label={t('loading')} />}
      {task && <Body key={task.id} task={task} canOperate={canOperate} onRun={run} runPending={running} />}
    </Drawer>
  );
}
