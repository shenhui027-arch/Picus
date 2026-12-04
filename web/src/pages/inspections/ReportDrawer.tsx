import { ChevronRight, ExternalLink, History as HistoryIcon, LoaderCircle, Play, Siren, TrendingDown, TrendingUp, Undo2, Zap } from 'lucide-react';
import { useId, useMemo, useState } from 'react';
import { useTranslation } from 'react-i18next';
import { Link } from 'react-router';
import { formatDateTime, formatRecent } from '../../lib/format';
import { useTimezone } from '../../lib/session';
import { Badge, Button, ConfirmDialog, Drawer, EmptyState, Expand, Pagination, SkeletonRows, StatusDot, Switch, Swap, Table, TBody, Td, Th, THead, Tabs, TabsContent, TabsList, TabsTrigger, Spinner, toast, Tooltip, Tr, type Tone } from '../../ui';
import { formatSpan } from '../investigate/format';
import { usePageBySource } from '../reports/api';
import { ScorecardBlock, StatsBlock } from '../reports/blocks/CoreBlocks';
import { ChartBlock } from '../reports/blocks/VisualBlocks';
import type { ChartBlockData, PageDetail, PageSummary, ScorecardBlockData, StatsBlockData } from '../reports/types';
import { active, runsPageSize, useConvert, useRun, useRuns, type CheckStatus, type Result, type Run, type Task } from './api';
import { checkStatusTone, CountBar, formatReading, RunButton, statusRank, thresholdText, useCheckName, useIntervalLabel, useReadingError, useReadingNote } from './parts';

const needsAction = (status: CheckStatus) => status === 'fail' || status === 'warn';

/** What changed since the task's previous finished run; nothing when the status is the same or the comparison says nothing. */
function changeOf(result: Result): { key: string; tone: Tone; Icon: typeof Zap } | null {
  const { previous_status: before, status: now } = result;
  if (!before || before === now) return null;
  if (needsAction(now) && !needsAction(before)) return { key: 'new', tone: now === 'fail' ? 'bad' : 'warn', Icon: Zap };
  if (now === 'pass' && needsAction(before)) return { key: 'recovered', tone: 'ok', Icon: Undo2 };
  if (before === 'warn' && now === 'fail') return { key: 'worse', tone: 'bad', Icon: TrendingUp };
  if (before === 'fail' && now === 'warn') return { key: 'better', tone: 'info', Icon: TrendingDown };
  return null;
}

/** The reading that decides the check's status: the worst one, and among equals the furthest past the line. */
function primaryReading(result: Result) {
  const lowerWorse = result.unit === 'days';
  return [...result.readings].sort((a, b) =>
    statusRank[b.status] - statusRank[a.status] || ((b.value ?? -Infinity) - (a.value ?? -Infinity)) * (lowerWorse ? -1 : 1))[0];
}

/** Why a check has no data, in a word or two; the Edge's own words on hover. */
function NoData({ result }: { result: Result }) {
  const { t } = useTranslation('inspections', { keyPrefix: 'nodata' });
  const readingError = useReadingError();
  const detail = result.error_text || readingError(result.readings.find(reading => reading.error)?.error ?? '');
  const label = result.error_code === 'device_offline' ? t('offline') : result.error_code ? t(result.error_code, { defaultValue: t('unread') }) : t('unread');
  const text = <span className="text-dim">{label}</span>;
  return detail ? <Tooltip content={detail}><span tabIndex={0} className="cursor-help rounded-sm underline decoration-line-strong decoration-dotted underline-offset-4">{text}</span></Tooltip> : text;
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
  return (
    <div className="flex flex-col gap-2 pb-3 pl-9 pr-4 pt-0.5">
      <p className="m-0 text-xs text-dim">{thresholdText(t, result.unit, result.warn, result.fail)}</p>
      {result.error_text && <p className="m-0 break-words rounded-md bg-code-bg px-2.5 py-1.5 font-mono text-xs text-bad-text">{result.error_text}</p>}
      {result.readings.length > 0 && (
        <div className="overflow-x-auto rounded-lg border border-line">
          <Table className="text-xs">
            <THead className="bg-panel-2/50 text-dim">
              <Tr><Th>{t('evidence.target')}</Th><Th>{t('evidence.value')}</Th><Th>{t('evidence.status')}</Th><Th>{t('evidence.detail')}</Th></Tr>
            </THead>
            <TBody>
              {result.readings.map((reading, index) => (
                <Tr key={`${reading.target}-${index}`} className="align-top">
                  <Td className="whitespace-nowrap font-mono text-fg">{reading.target || '—'}</Td>
                  <Td className="whitespace-nowrap tabular-nums">{reading.value === null && result.unit !== 'state' ? <span className="text-dim">—</span> : formatReading(t, result.unit, reading)}</Td>
                  <Td className="whitespace-nowrap"><span className="inline-flex items-center gap-1.5"><StatusDot tone={checkStatusTone[reading.status]} />{t(`status.${reading.status}`)}</span></Td>
                  <Td className="min-w-[160px] break-words text-muted">{reading.error ? <span className="text-bad-text">{readingError(reading.error)}</span> : note(result.check_id, reading.text)}</Td>
                </Tr>
              ))}
            </TBody>
          </Table>
        </div>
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
  return (
    <li className={`motion-base border-t border-panel-2 transition-colors first:border-t-0 ${open ? 'bg-bg/40' : ''}`}>
      <div className="flex items-center gap-2 pr-4">
        <button
          type="button" aria-expanded={open} aria-controls={panelID} onClick={() => setOpen(!open)}
          className={`motion-fast flex min-w-0 flex-1 items-center gap-2.5 py-2 pl-4 text-left transition-colors focus-visible:-outline-offset-2 ${open ? '' : 'hover:bg-panel-2/40'}`}
        >
          <ChevronRight size={14} aria-hidden className={`motion-base shrink-0 text-dim transition-transform ${open ? 'rotate-90' : ''}`} />
          <StatusDot tone={checkStatusTone[result.status]} />
          <span className="sr-only">{t(`status.${result.status}`)}</span>
          <span className="min-w-0 flex-1 truncate text-[13px]">
            <span className="font-medium">{checkName(result.check_id)}</span>
            {primary?.target && result.unit !== 'seconds' && <span className="ml-2 font-mono text-xs text-dim">{primary.target}</span>}
            {extra > 0 && <span className="ml-1.5 text-xs text-dim">{t('report.more', { count: extra })}</span>}
          </span>
          <span className={`shrink-0 text-[13px] tabular-nums ${result.status === 'fail' ? 'font-semibold text-bad' : result.status === 'warn' ? 'font-semibold text-warn' : 'text-muted'}`}>
            {result.status === 'nodata' ? <NoData result={result} /> : primary ? formatReading(t, result.unit, primary) : '—'}
          </span>
        </button>
        {change && (
          <Tooltip content={t('change.hint', { status: t(`status.${result.previous_status}`) })}>
            <span tabIndex={0} className="inline-flex rounded"><Badge tone={change.tone}><span className="inline-flex items-center gap-1"><change.Icon size={11} aria-hidden />{t(`change.${change.key}`)}</span></Badge></span>
          </Tooltip>
        )}
        <ConvertButton result={result} canOperate={canOperate} />
      </div>
      <Expand open={open} id={panelID}><Evidence result={result} /></Expand>
    </li>
  );
}

interface Group { id: number; name: string; results: Result[]; worst: CheckStatus; offline: boolean }

/** Results by device, devices and checks that need someone first; within a status, the catalog's order. */
function groupResults(results: Result[], onlyProblems: boolean): Group[] {
  const groups = new Map<number, Group>();
  for (const result of results) {
    if (onlyProblems && result.status === 'pass') continue;
    const group = groups.get(result.device_id) ?? { id: result.device_id, name: result.device_name, results: [], worst: 'pass', offline: true };
    group.results.push(result);
    if (statusRank[result.status] > statusRank[group.worst]) group.worst = result.status;
    group.offline &&= result.error_code === 'device_offline';
    groups.set(result.device_id, group);
  }
  return [...groups.values()]
    .map(group => ({ ...group, results: group.results.map((result, index) => ({ result, index })).sort((a, b) => statusRank[b.result.status] - statusRank[a.result.status] || a.index - b.index).map(({ result }) => result) }))
    .sort((a, b) => statusRank[b.worst] - statusRank[a.worst] || a.name.localeCompare(b.name));
}

function Summary({
  run,
  results,
  pageSummary,
  pageDetail,
}: {
  run: Run;
  results: Result[];
  pageSummary: PageSummary | null;
  pageDetail: PageDetail | null;
}) {
  const { t } = useTranslation('inspections', { keyPrefix: 'summary' });
  const { t: tInsp } = useTranslation('inspections');
  const timezone = useTimezone();
  const { pass, warn, fail, nodata } = run.counts;
  const problems = warn + fail;
  const running = active(run);
  const sentence = running ? t('running')
    : run.status === 'failed' ? t('failed')
      : pass + problems + nodata === 0 ? t('empty')
        : [problems > 0 ? t('problems', { problems, ok: pass }) : t('allOk', { count: pass }), nodata > 0 && t('nodata', { count: nodata })].filter(Boolean).join(t('join'));
  const meta = [
    run.trigger === 'manual' ? t('manual', { name: run.triggered_by }) : t('schedule'),
    formatRecent(run.started_at ?? run.created_at, timezone),
    run.started_at && run.finished_at ? t('took', { span: formatSpan(Date.parse(run.finished_at) - Date.parse(run.started_at)) }) : '',
  ].filter(Boolean);

  const blocks = pageDetail?.snapshot.blocks ?? [];
  const snapScore = blocks.find(b => b.type === 'scorecard')?.data as ScorecardBlockData | undefined;
  const snapStats = blocks.find(b => b.type === 'stats')?.data as StatsBlockData | undefined;
  const snapDonut = blocks.find(b => b.type === 'chart')?.data as ChartBlockData | undefined;

  const totalDevices = new Set(results.map(r => r.device_id)).size;
  const coveredDevices = new Set(results.filter(r => r.status !== 'nodata').map(r => r.device_id)).size;
  const judged = pass + warn + fail;

  const scorecardData: ScorecardBlockData = snapScore ?? {
    score: judged > 0 ? (100 * pass) / judged : null,
    coverage: {
      passed: pass,
      judged,
      unknown: nodata,
      ...(totalDevices > 0 ? { devices: totalDevices, covered_devices: coveredDevices } : {}),
    },
    deductions: [
      { key: 'warn', count: warn },
      { key: 'fail', count: fail },
    ],
  };

  const statsData: StatsBlockData = snapStats ?? {
    items: [
      { label: tInsp('status.pass'), ref: '', pick: 'pass', value: pass, unit: 'count', state: 'ok' },
      { label: tInsp('status.warn'), ref: '', pick: 'warn', value: warn, unit: 'count', state: 'ok' },
      { label: tInsp('status.fail'), ref: '', pick: 'fail', value: fail, unit: 'count', state: 'ok' },
      { label: tInsp('status.nodata'), ref: '', pick: 'nodata', value: nodata, unit: 'count', state: 'ok' },
    ],
  };

  const donutData: ChartBlockData = snapDonut ?? {
    kind: 'donut',
    slices: [
      { key: 'pass', label: tInsp('status.pass'), value: pass, unit: 'count' },
      { key: 'warn', label: tInsp('status.warn'), value: warn, unit: 'count' },
      { key: 'fail', label: tInsp('status.fail'), value: fail, unit: 'count' },
      { key: 'nodata', label: tInsp('status.nodata'), value: nodata, unit: 'count' },
    ].filter(s => s.value > 0),
  };

  const showBlocks = !running && run.status === 'done' && pass + problems + nodata > 0;

  return (
    <section className="flex flex-col gap-3 rounded-[10px] border border-line bg-bg/40 p-3.5">
      <div className="flex flex-wrap items-center justify-between gap-2">
        <div className="min-w-0">
          <Swap token={sentence} className="flex items-center gap-2">
            {running && <LoaderCircle size={15} aria-hidden className="animate-spin text-accent-fg" />}
            <p className={`m-0 text-sm font-semibold leading-5 ${run.status === 'failed' ? 'text-bad' : ''}`}>{sentence}</p>
          </Swap>
          <p className="m-0 mt-0.5 flex flex-wrap gap-x-1.5 text-xs text-dim">
            {meta.map((part, index) => <span key={index}>{index > 0 && <span aria-hidden className="mr-1.5">·</span>}{part}</span>)}
          </p>
        </div>
        {pageSummary && (
          <Link
            to={pageSummary.path}
            className="inline-flex shrink-0 items-center gap-1 rounded-md border border-line bg-panel px-2.5 py-1 text-xs font-medium text-accent-fg hover:border-line-strong hover:underline"
          >
            <span>{tInsp('drawer.openReportPage')}</span>
            <ExternalLink size={12} aria-hidden />
          </Link>
        )}
      </div>

      {showBlocks && (
        <div className="grid grid-cols-1 gap-3 border-t border-panel-2 pt-3">
          <div className="rounded-lg border border-panel-2 bg-panel/60 p-3">
            <ScorecardBlock data={scorecardData} />
          </div>
          <StatsBlock data={statsData} compact />
          {(donutData.slices?.length ?? 0) > 0 && (
            <div className="rounded-lg border border-panel-2 bg-panel/60 p-3">
              <ChartBlock data={donutData} compact />
            </div>
          )}
        </div>
      )}
    </section>
  );
}

function Report({ runID, canOperate, onRun, runPending }: { runID: number; canOperate: boolean; onRun: () => void; runPending: boolean }) {
  const { t } = useTranslation('inspections');
  const run = useRun(runID);
  const pageQuery = usePageBySource('inspection_run', runID, run.data?.run.status === 'done');
  const [onlyProblems, setOnlyProblems] = useState(false);
  const switchID = useId();
  const groups = useMemo(() => groupResults(run.data?.results ?? [], onlyProblems), [run.data, onlyProblems]);

  if (run.isPending) return <div role="status" aria-label={t('loading')} className="px-5 py-4"><SkeletonRows rows={6} className="rounded-[10px] border border-line" /></div>;
  if (run.isError) {
    return <EmptyState tone="bad" title={t('report.failed')} action={<Button size="sm" onClick={() => void run.refetch()}>{t('retry')}</Button>}>{run.error.message}</EmptyState>;
  }
  const detail = run.data;
  const running = active(detail.run);
  return (
    <div key={detail.run.id} className={`ui-swap flex flex-col gap-4 px-5 py-4 motion-fast transition-opacity ${run.isPlaceholderData ? 'opacity-60' : ''}`}>
      <Summary run={detail.run} results={detail.results} pageSummary={pageQuery.summary} pageDetail={pageQuery.detail} />
      {running && detail.results.length === 0 && <SkeletonRows rows={4} className="rounded-[10px] border border-line" />}
      {detail.run.status === 'failed' && (
        <div><Button size="sm" disabled={!canOperate || runPending} onClick={onRun}><Play size={13} aria-hidden />{t('runAgain')}</Button></div>
      )}
      {detail.results.length > 0 && (
        <>
          <div className="flex items-center gap-2">
            <Switch id={switchID} checked={onlyProblems} onCheckedChange={setOnlyProblems} />
            <label htmlFor={switchID} className="cursor-pointer select-none text-[13px] text-muted">{t('report.onlyProblems')}</label>
          </div>
          {groups.length === 0 ? (
            <p className="ui-reveal m-0 rounded-[10px] border border-line px-4 py-3 text-[13px] text-muted">{t('report.noProblems')}</p>
          ) : groups.map(group => (
            <section key={group.id} aria-label={group.name} className="overflow-hidden rounded-[10px] border border-line">
              <h3 className="m-0 flex items-center gap-2 border-b border-panel-2 bg-panel-2/40 px-4 py-2 text-[13px] font-semibold">
                <StatusDot tone={checkStatusTone[group.worst]} />
                <span className="min-w-0 flex-1 truncate">{group.name}</span>
                {group.offline && <Badge>{t('nodata.offline')}</Badge>}
              </h3>
              <ul className="m-0 list-none p-0">{group.results.map(result => <ResultRow key={result.id} result={result} canOperate={canOperate} />)}</ul>
            </section>
          ))}
        </>
      )}
    </div>
  );
}

function History({ task, page, onPage, selected, onPick }: {
  task: Task; page: number; onPage: (page: number) => void; selected: number | null; onPick: (id: number) => void;
}) {
  const { t } = useTranslation('inspections');
  const timezone = useTimezone();
  const runs = useRuns(task.id, page, active(task.last_run));
  if (runs.isPending) return <div role="status" aria-label={t('loading')}><SkeletonRows rows={5} /></div>;
  if (runs.isError) return <EmptyState tone="bad" title={t('history.failed')} action={<Button size="sm" onClick={() => void runs.refetch()}>{t('retry')}</Button>}>{runs.error.message}</EmptyState>;
  if (runs.data.items.length === 0) return <EmptyState title={t('history.empty')} />;
  return (
    <div className={`motion-fast transition-opacity ${runs.isPlaceholderData ? 'opacity-60' : ''}`}>
      <ul className="m-0 list-none p-0">
        {runs.data.items.map(run => {
          const current = run.id === selected;
          return (
            <li key={run.id} className="border-b border-panel-2">
              <button
                type="button" onClick={() => onPick(run.id)} aria-current={current || undefined}
                className={`motion-fast relative flex w-full items-center gap-3 px-5 py-2.5 text-left text-[13px] transition-colors focus-visible:-outline-offset-2 ${current ? 'bg-selected' : 'hover:bg-panel-2/50'}`}
              >
                <span aria-hidden className={`motion-fast absolute inset-y-0 left-0 w-[3px] bg-accent-fg transition-opacity ${current ? 'opacity-100' : 'opacity-0'}`} />
                <Tooltip content={formatDateTime(run.created_at, timezone)}><span className="w-28 shrink-0 tabular-nums">{formatRecent(run.started_at ?? run.created_at, timezone)}</span></Tooltip>
                <span className="w-32 shrink-0 truncate text-xs text-dim">{run.trigger === 'manual' ? t('history.manual', { name: run.triggered_by }) : t('history.schedule')}</span>
                <span className="min-w-0 flex-1">
                  {run.status === 'done' ? <CountBar counts={run.counts} />
                    : active(run) ? <span className="inline-flex items-center gap-1.5 text-xs text-accent-fg"><Spinner size={13} />{t('runStatus.running')}</span>
                      : <Badge tone="bad">{t('runStatus.failed')}</Badge>}
                </span>
                <span className="shrink-0 text-xs tabular-nums text-dim">{run.started_at && run.finished_at ? formatSpan(Date.parse(run.finished_at) - Date.parse(run.started_at)) : ''}</span>
              </button>
            </li>
          );
        })}
      </ul>
      {runs.data.total > runsPageSize && <Pagination page={page} pageSize={runsPageSize} total={runs.data.total} onPage={onPage} />}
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

function Body({ task, canOperate, onRun, runPending }: { task: Task; canOperate: boolean; onRun: () => void; runPending: boolean }) {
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
            action={<Button size="sm" disabled={!canOperate || runPending} onClick={onRun}><Play size={13} aria-hidden />{t('runNow')}</Button>}
          />
        ) : <Report runID={runID} canOperate={canOperate} onRun={onRun} runPending={runPending} />}
      </TabsContent>
      <TabsContent value="history" className="pt-0">
        <History task={task} page={page} onPage={setPage} selected={runID} onPick={id => { setPicked(id === latest ? null : id); setTab('report'); }} />
      </TabsContent>
    </Tabs>
  );
}

/** A task's report: the latest run (or a past one) by device, with what changed since the run before. */
export function ReportDrawer({ open, task, canOperate, onClose, onRun, runPending }: {
  open: boolean; task: Task | null; canOperate: boolean; onClose: () => void; onRun: (task: Task) => void; runPending: boolean;
}) {
  const { t } = useTranslation('inspections');
  const interval = useIntervalLabel();
  const timezone = useTimezone();
  const running = active(task?.last_run) || runPending;
  return (
    <Drawer
      open={open} onClose={onClose} width="w-[min(720px,100vw)]"
      title={task?.name ?? ''}
      meta={task && (
        <span className="flex flex-wrap items-center gap-x-1.5 text-[13px] text-muted">
          <span>{interval(task.interval_minutes)}</span>
          <span aria-hidden className="text-dim">·</span>
          <span>{t('scope.checks', { count: task.checks.length })}</span>
          <span aria-hidden className="text-dim">·</span>
          <span>{task.device_ids.length === 0 ? t('scope.allDevices') : t('scope.devices', { count: task.device_ids.length })}</span>
          {task.enabled && task.next_run_at && (
            <>
              <span aria-hidden className="text-dim">·</span>
              <span>{t('drawer.next', { time: formatRecent(task.next_run_at, timezone) })}</span>
            </>
          )}
          {!task.enabled && <Badge>{t('list.disabled')}</Badge>}
        </span>
      )}
      actions={task && <RunButton name={task.name} running={running} canOperate={canOperate} onRun={() => onRun(task)} />}
    >
      {task && <Body key={task.id} task={task} canOperate={canOperate} onRun={() => onRun(task)} runPending={runPending} />}
    </Drawer>
  );
}
