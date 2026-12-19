import { TriangleAlert } from 'lucide-react';
import { useMemo, useState, type FormEvent } from 'react';
import { useTranslation } from 'react-i18next';
import { useNavigate } from 'react-router';
import { ApiError } from '../../lib/api';
import { useTimezone } from '../../lib/session';
import { Ago, Badge, Button, Dialog, DialogContent, DialogFooter, Drawer, EmptyState, Input, Pagination, SkeletonRows, Spinner, Swap, Table, TBody, Td, Th, THead, Tr, TrendComboChart, type TrendSeries } from '../../ui';
import { runActive, runsPageSize, useRuns, type ManualRunInput, type Run, type Trigger } from './api';
import { Row } from './fields';
import { limits } from './model';
import { RefreshWarning, RunStatusBadge, triggerIcons, useElapsed, useReason } from './parts';

const encoder = new TextEncoder();
/** Length as the server counts it: bytes of UTF-8 (a Chinese character is three). */
const bytes = (text: string) => encoder.encode(text).length;

/** How a run started: by hand (and by whom), by an incident, or on schedule. */
export function TriggerTag({ run }: { run: Pick<Run, 'trigger_kind' | 'triggered_by'> }) {
  const { t } = useTranslation('workflows');
  const kind = (['manual', 'incident', 'schedule'].includes(run.trigger_kind) ? run.trigger_kind : 'manual') as Trigger['type'];
  const Icon = triggerIcons[kind];
  return (
    <span className="inline-flex items-center gap-1.5 whitespace-nowrap text-muted">
      <Icon size={13} aria-hidden className="shrink-0 text-dim" />
      {t(`runKind.${run.trigger_kind}`, { defaultValue: run.trigger_kind })}
      {run.trigger_kind === 'manual' && run.triggered_by && <span className="text-dim">· {run.triggered_by}</span>}
    </span>
  );
}

/** The runs of one workflow, newest first; a row opens that run on the canvas. */
export function RunsDrawer({ workflowID, open, currentRun, onClose }: { workflowID: number | null; open: boolean; currentRun?: number; onClose: () => void }) {
  const { t } = useTranslation('workflows');
  const navigate = useNavigate();
  const timezone = useTimezone();
  const elapsed = useElapsed();
  const reason = useReason();
  const [page, setPage] = useState(1);
  const runs = useRuns(workflowID, open, page);
  const items = useMemo(() => runs.data?.items ?? [], [runs.data]);
  const stale = runs.isError || runs.isPaused;
  const snapshotAt = stale && runs.dataUpdatedAt ? new Date(runs.dataUpdatedAt).toISOString() : null;
  const chartRuns = useMemo(() => [...items].reverse(), [items]);
  const chartDates = useMemo(() => chartRuns.map(r => `#${r.id}`), [chartRuns]);
  const chartSeries = useMemo<TrendSeries[]>(() => {
    const endFallback = snapshotAt ? Date.parse(snapshotAt) : Date.now();
    const duration = (r: Run) => {
      if (!r.started_at) return 0;
      const end = r.finished_at ? Date.parse(r.finished_at) : endFallback;
      return Number(Math.max(0, (end - Date.parse(r.started_at)) / 1000).toFixed(1));
    };
    return [
      { name: t('runStatus.succeeded'), type: 'bar', stack: 'outcome', tone: 'ok', data: chartRuns.map(r => (r.status === 'succeeded' ? duration(r) : 0)), barMaxWidth: 16 },
      { name: t('runStatus.failed'), type: 'bar', stack: 'outcome', tone: 'bad', data: chartRuns.map(r => (r.status === 'failed' ? duration(r) : 0)), barMaxWidth: 16 },
      { name: t('runStatus.interrupted'), type: 'bar', stack: 'outcome', tone: 'warn', data: chartRuns.map(r => (r.status === 'interrupted' || r.status === 'waiting' ? duration(r) : 0)), barMaxWidth: 16 },
      { name: t('runStatus.cancelled'), type: 'bar', stack: 'outcome', tone: 'neutral', data: chartRuns.map(r => (r.status === 'succeeded' || r.status === 'failed' || r.status === 'interrupted' || r.status === 'waiting' ? 0 : duration(r))), barMaxWidth: 16 },
    ];
  }, [chartRuns, snapshotAt, t]);
  const go = (run: Run) => { onClose(); void navigate(`/workflows/${run.workflow_id}/runs/${run.id}`); };
  return (
    <Drawer open={open} onClose={onClose} title={t('runs.title')} width="w-[min(680px,100vw)]" meta={runs.data && runs.data.total > 0 ? <span className="text-xs text-dim">{t('runs.total', { count: runs.data.total })}</span> : undefined}>
      {runs.isPending && <SkeletonRows rows={5} />}
      {runs.isError && !runs.data && (
        <EmptyState tone="bad" title={t('runs.failed')} action={<Button size="sm" onClick={() => void runs.refetch()}>{t('retry')}</Button>}>{runs.error.message}</EmptyState>
      )}
      {stale && runs.data && !runs.isPlaceholderData && <RefreshWarning query={runs} />}
      {runs.data && items.length === 0 && <EmptyState title={t('runs.empty')} />}
      {items.length > 0 && (
        <div className="flex flex-col gap-3">
          {chartRuns.filter(r => r.started_at !== null).length >= 2 && (
            <div className="border-b border-panel-2 px-4 py-3">
              <TrendComboChart
                sourceKey={`workflow-runs-${workflowID}-${page}`}
                title={t('charts.runsDuration')}
                ariaLabel={t('charts.runsDuration')}
                dates={chartDates}
                series={chartSeries}
                yAxis={[{ name: t('charts.durationSec'), minInterval: 1 }]}
                height={180}
                onPointClick={(_d, idx) => {
                  const target = chartRuns[idx];
                  if (target) go(target);
                }}
              />
            </div>
          )}
          <div className="overflow-x-auto">
          <Table>
          <THead>
            <Tr><Th>{t('runs.status')}</Th><Th>{t('runs.trigger')}</Th><Th>{t('runs.time')}</Th><Th className="text-right">{t('runs.duration')}</Th><Th className="text-right">{t('runs.version')}</Th></Tr>
          </THead>
          <TBody>
            {items.map(run => (
              <Tr
                key={run.id} selected={run.id === currentRun} onClick={() => go(run)} tabIndex={0}
                onKeyDown={event => { if (event.key === 'Enter' || event.key === ' ') { event.preventDefault(); go(run); } }}
                data-quiet-focus className="motion-fast transition-colors focus-visible:bg-panel-2"
              >
                <Td className="w-[1%] whitespace-nowrap">
                  <span className="inline-flex items-center gap-2"><Swap token={run.status}><RunStatusBadge status={run.status} /></Swap><span className="text-xs tabular-nums text-dim">#{run.id}</span></span>
                  {/* A run that did not go ahead says why: the concurrency limit, a cancellation. */}
                  {(run.status === 'skipped' || run.status === 'cancelled') && run.reason_code && run.reason_code !== 'cancelled' && (
                    <span className="mt-0.5 block max-w-[220px] truncate text-xs text-dim">{reason(run.reason_code, run.reason_params)}</span>
                  )}
                </Td>
                <Td><TriggerTag run={run} /></Td>
                <Td className="whitespace-nowrap"><Ago at={run.created_at} timezone={timezone} /></Td>
                <Td className="whitespace-nowrap text-right tabular-nums text-muted">{runActive(run.status) && !run.started_at ? '—' : elapsed(run.started_at, run.finished_at ?? snapshotAt)}</Td>
                <Td className="w-[1%] whitespace-nowrap text-right"><Badge>v{run.version}</Badge></Td>
              </Tr>
            ))}
          </TBody>
        </Table>
        </div>
        </div>
      )}
      {runs.data && runs.data.total > runsPageSize && <Pagination page={page} pageSize={runsPageSize} total={runs.data.total} onPage={setPage} />}
    </Drawer>
  );
}

/** Asks for the trigger's inputs and an optional incident before a manual run. */
export function RunDialog({ open, version, changed, unavailable, inputs, incident, dirty, pending, error, onClose, onRun }: {
  open: boolean;
  version: number;
  changed: boolean;
  unavailable: boolean;
  inputs: string[];
  /** Whether to offer an incident: the trigger reads one. */
  incident: boolean;
  /** Unsaved edits do not take part: the saved version runs. */
  dirty: boolean;
  pending: boolean;
  error: unknown;
  onClose: () => void;
  onRun: (input: ManualRunInput) => void;
}) {
  const { t } = useTranslation('workflows');
  const [values, setValues] = useState<Record<string, string>>({});
  const [incidentID, setIncidentID] = useState('');
  const [tried, setTried] = useState(false);
  const apiError = error instanceof ApiError ? error : null;
  const missingByServer = apiError?.code === 'workflows.input_required' ? String(apiError.details?.name ?? '') : '';
  const longByServer = apiError?.code === 'workflows.input_too_long' ? String(apiError.details?.name ?? '') : '';
  const tooLong = (name: string) => bytes(values[name] ?? '') > limits.inputBytes;
  const badIncident = apiError?.code === 'workflows.incident_not_found';
  const conflict = changed || apiError?.code === 'workflows.version_conflict';
  const blocked = pending || conflict || unavailable;
  const other = error instanceof Error && !missingByServer && !longByServer && !badIncident ? error.message : '';
  const message = conflict ? t('run.changed') : unavailable ? t('run.unavailable') : other;
  // "#12" or "12"; a bare "#" is left empty.
  const incidentText = incidentID.replace(/^#/, '');
  const incidentNumber = /^\d+$/.test(incidentText) ? Number(incidentText) : 0;
  const incidentWrong = tried && incidentText !== '' && incidentNumber < 1;
  const submit = (event: FormEvent) => {
    event.preventDefault();
    if (blocked) return;
    setTried(true);
    if (inputs.some(name => !values[name]?.trim() || tooLong(name))) return;
    if (incidentText !== '' && incidentNumber < 1) return;
    onRun({ version, inputs: Object.fromEntries(inputs.map(name => [name, values[name].trim()])), ...(incidentNumber > 0 ? { incident_id: incidentNumber } : {}) });
  };
  return (
    <Dialog open={open} onOpenChange={next => { if (!next) onClose(); }}>
      <DialogContent size="sm" title={t('run.title', { version })}>
        <form id="workflow-run" onSubmit={submit} noValidate className="flex flex-col gap-3.5">
          {inputs.map((name, index) => (
            <Row key={name} label={<span className="font-mono text-xs">{name}</span>} error={(tried && !values[name]?.trim()) || missingByServer === name ? t('issue.required') : tooLong(name) || longByServer === name ? t('run.tooLong', { max: limits.inputBytes }) : undefined}>
              {control => <Input {...control} data-autofocus={index === 0 || undefined} value={values[name] ?? ''} onChange={event => setValues({ ...values, [name]: event.target.value })} />}
            </Row>
          ))}
          {incident && (
            <Row label={t('run.incident')} optional={inputs.length > 0 || undefined} tip={t('run.incidentTip', { example: '{{ trigger.incident.… }}' })} error={incidentWrong ? t('run.badIncident') : badIncident ? apiError?.message : undefined}>
              {control => (
                <Input
                  {...control} data-autofocus={inputs.length === 0 || undefined} inputMode="numeric" placeholder="#" className="w-32 tabular-nums"
                  value={incidentID} onChange={event => setIncidentID(event.target.value.replace(/[^\d#]/g, ''))}
                />
              )}
            </Row>
          )}
          {dirty && (
            <p className="m-0 flex items-center gap-1.5 text-xs text-warn"><TriangleAlert size={13} aria-hidden className="shrink-0" />{t('run.unsaved')}</p>
          )}
          {message && <p role="alert" className="ui-reveal m-0 text-[13px] text-bad">{message}</p>}
        </form>
        <DialogFooter>
          <Button onClick={onClose}>{t('cancel')}</Button>
          <Button type="submit" form="workflow-run" variant="primary" disabled={blocked}>{pending && <Spinner />}{t(dirty ? 'editor.discardRun' : 'editor.run')}</Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}
