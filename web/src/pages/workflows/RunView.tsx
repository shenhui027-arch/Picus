import { applyNodeChanges, ReactFlowProvider, type NodeChange } from '@xyflow/react';
import { ArrowLeft, ArrowUpRight, BarChart3, CircleStop, Eye, History, Pencil, Sparkles, X } from 'lucide-react';
import { Fragment, memo, useCallback, useMemo, useState, type ReactNode } from 'react';
import { useTranslation } from 'react-i18next';
import { Link, useNavigate, useParams } from 'react-router';
import { ApiError } from '../../lib/api';
import { formatClock } from '../../lib/format';
import { useCanOperate, useTimezone } from '../../lib/session';
import { Badge, Button, buttonClass, ConfirmDialog, CopyButton, EmptyState, gridRow, IconButton, Page, Panel, Spinner, Swap, TimelineWaterfallChart, toast, Tooltip, useKept, type Tone, type WaterfallRow } from '../../ui';
import { cx } from '../../ui/cx';
import { isMcp } from '../actions/parts';
import { PageArtifactCard } from '../assistant/PageCard';
import type { PageReceipt } from '../assistant/types';
import { DeliveryBadge, DeliveryError } from '../notify/DeliveryStatus';
import { runActive, stepDeliveries, useCancelRun, useCatalog, useRun, useVersion, type Definition, type Run, type RunStep, type SkillGap } from './api';
import { Canvas } from './Canvas';
import { toFlow, TRIGGER, type WfEdge, type WfNode } from './model';
import { McpProposal, RefreshWarning, RunStatusBadge, SkillGaps, StepStatusBadge, TypeMark, typeText, useElapsed, useFormatDurationMs, useReason } from './parts';
import { RunsDrawer, TriggerTag } from './runs';

/** A JSON value, indented and quietly colored: keys, strings, numbers, and true / false / null. */
const JsonText = memo(function JsonText({ value }: { value: unknown }) {
  const text = typeof value === 'string' ? value : JSON.stringify(value, null, 2) ?? 'null';
  if (typeof value === 'string') return <>{text}</>;
  const parts: ReactNode[] = [];
  const token = /("(?:\\.|[^"\\])*")(\s*:)?|\b(true|false|null)\b|(-?\d+(?:\.\d+)?(?:[eE][+-]?\d+)?)/g;
  let last = 0;
  for (const match of text.matchAll(token)) {
    const at = match.index ?? 0;
    if (at > last) parts.push(text.slice(last, at));
    const [whole, string, colon, literal, number] = match;
    const className = string ? (colon ? 'text-accent-text' : 'text-ok') : literal ? 'text-warn' : number ? 'text-info' : '';
    parts.push(<span key={at} className={className}>{string ?? whole}</span>);
    if (colon) parts.push(colon);
    last = at + whole.length;
  }
  parts.push(text.slice(last));
  return <>{parts}</>;
});

function JsonBlock({ title, value, aside }: { title: string; value: unknown; aside?: ReactNode }) {
  const { t } = useTranslation('workflows');
  const empty = value === null || value === undefined;
  const text = typeof value === 'string' ? value : JSON.stringify(value, null, 2) ?? '';
  return (
    <section className="flex flex-col gap-1.5">
      <div className="flex items-center gap-2">
        <h3 className="m-0 flex-1 text-xs font-semibold text-muted">{title}</h3>
        {aside}
        {!empty && <CopyButton text={text} label={t('detail.copy', { what: title })} showText={false} />}
      </div>
      {empty ? (
        <p className="m-0 rounded-lg border border-dashed border-line px-3 py-2 text-xs text-dim">—</p>
      ) : (
        <pre className="m-0 max-h-[340px] overflow-auto overscroll-contain whitespace-pre-wrap break-words rounded-lg border border-line bg-code-bg px-3 py-2.5 font-mono text-xs leading-5 text-code-fg">
          <JsonText value={value} />
        </pre>
      )}
    </section>
  );
}

function Fact({ label, children }: { label: string; children: ReactNode }) {
  return (
    <>
      <dt className="text-dim">{label}</dt>
      <dd className="m-0 min-w-0 truncate tabular-nums text-fg">{children}</dd>
    </>
  );
}

function extractPageReceipt(step: RunStep | undefined): PageReceipt | null {
  if (!step?.output || typeof step.output !== 'object' || Array.isArray(step.output)) return null;
  const out = step.output as Record<string, unknown>;
  const candidate = step.type === 'page' ? out : step.type === 'ai' ? out.page : null;
  if (!candidate || typeof candidate !== 'object' || Array.isArray(candidate)) return null;
  const obj = candidate as Record<string, unknown>;
  if (typeof obj.page_id === 'number' && typeof obj.version === 'number' && typeof obj.path === 'string') {
    return obj as unknown as PageReceipt;
  }
  return null;
}

/** One step of the run: its state, why, what went in and what came out. */
function StepDetail({ node, step, run, snapshotAt, onClose }: { node: WfNode; step: RunStep | undefined; run: Run; snapshotAt: string | null; onClose: () => void }) {
  const { t } = useTranslation('workflows');
  const timezone = useTimezone();
  const reason = useReason();
  const elapsed = useElapsed();
  const formatMs = useFormatDurationMs();
  const canOperate = useCanOperate();
  const isTrigger = node.type === 'trigger';
  const type = isTrigger ? 'trigger' : node.data.step.type;
  const name = isTrigger ? t(`trigger.type.${node.data.trigger.type}`) : step?.name || node.data.step.name;
  const status = isTrigger ? null : step?.status ?? (run.status === 'skipped' ? 'skipped' : 'pending');
  const output = step?.output as Record<string, unknown> | null | undefined;
  const hiddenMcp = !canOperate && !isTrigger && node.data.step.type === 'propose' && isMcp(node.data.step.config)
    ? node.data.step.config : null;
  // JsonBlock also supplies the clipboard. Show only the approval receipt to viewers.
  const visibleOutput = hiddenMcp && output ? {
    request_id: output.request_id, existing: output.existing, status: output.status, mcp_tool: output.mcp_tool,
    decided_by: output.decided_by, decision_note: output.decision_note, exit_code: output.exit_code,
  } : type === 'ai' && output && typeof output.text === 'string' ? output.text : step?.output;
  const requestID = type === 'propose' && output && typeof output.request_id === 'number' ? output.request_id : null;
  const pageReceipt = !isTrigger ? extractPageReceipt(step) : null;
  const deliveries = stepDeliveries(step);
  const pageIssues =
    step?.reason_code === 'page_invalid' && Array.isArray(step.reason_params?.issues)
      ? (step.reason_params.issues as { at?: string; code?: string; hint?: string }[])
      : [];
  const clock = (at: string | null | undefined) => (at ? formatClock(at, timezone, true) : '—');
  return (
    <div key={node.id} className="ui-swap flex h-full flex-col">
      <header className="flex shrink-0 items-start gap-2.5 border-b border-panel-2 px-4 py-3">
        <TypeMark type={type} trigger={isTrigger ? node.data.trigger.type : undefined} />
        <div className="min-w-0 flex-1">
          <p className={cx('m-0 text-xs font-semibold leading-4', typeText[type])}>{isTrigger ? t('trigger.title') : t(`type.${type}`)}</p>
          <p className="m-0 truncate text-sm font-semibold leading-6">{name}</p>
        </div>
        {status && <Swap token={status}><StepStatusBadge status={status} /></Swap>}
        <IconButton label={t('editor.closePanel')} onClick={onClose}><X size={15} aria-hidden /></IconButton>
      </header>
      <div className="flex min-h-0 flex-1 flex-col gap-4 overflow-y-auto overscroll-contain px-4 py-4">
        {isTrigger ? (
          <>
            <dl className="m-0 grid grid-cols-[max-content_minmax(0,1fr)] gap-x-4 gap-y-1.5 text-[13px]">
              <Fact label={t('detail.kind')}><TriggerTag run={run} /></Fact>
              {run.trigger?.event && <Fact label={t('detail.event')}>{t(`trigger.event.${run.trigger.event}`, { defaultValue: run.trigger.event })}</Fact>}
              <Fact label={t('detail.created')}>{clock(run.created_at)}</Fact>
            </dl>
            {run.trigger?.incident && typeof run.trigger.incident.id === 'number' && (
              <Link to={`/incidents/${run.trigger.incident.id}`} className="motion-fast inline-flex items-center gap-1 self-start text-[13px] text-accent-fg transition-colors hover:text-accent-text">
                {t('detail.incident', { id: run.trigger.incident.id })}<ArrowUpRight size={13} aria-hidden />
              </Link>
            )}
            <JsonBlock title={t('detail.payload')} value={run.trigger} />
          </>
        ) : (
          <>
            <dl className="m-0 grid grid-cols-[max-content_minmax(0,1fr)] gap-x-4 gap-y-1.5 text-[13px]">
              <Fact label={t('detail.started')}>{clock(step?.started_at)}</Fact>
              <Fact label={t('detail.finished')}>{clock(step?.finished_at)}</Fact>
              <Fact label={t('detail.duration')}>
                {typeof step?.duration_ms === 'number' ? formatMs(step.duration_ms) : elapsed(step?.started_at ?? null, step?.finished_at ?? snapshotAt)}
              </Fact>
              {typeof step?.attempt === 'number' && step.attempt > 1 && (
                <Fact label={t('detail.attempt')}>{t('detail.attemptValue', { count: step.attempt })}</Fact>
              )}
            </dl>
            {step?.reason_code && (
              <div className={cx(
                'ui-reveal rounded-lg border px-3 py-2 text-[13px] leading-5',
                step.status === 'failed' && step.reason_code !== 'cancelled' ? 'border-bad-line bg-bad-soft text-bad-text' : step.reason_code === 'cancelled' || step.status === 'skipped' ? 'border-line bg-panel-2 text-muted' : 'border-warn/40 bg-warn-soft text-warn',
              )}>
                <p className="m-0">{reason(step.reason_code, step.reason_params)}</p>
                {pageIssues.length > 0 && (
                  <ul className="m-0 mt-1.5 flex list-disc flex-col gap-0.5 pl-4 text-xs">
                    {pageIssues.map((iss, idx) => (
                      <li key={idx}>
                        {iss.at && <span className="mr-1 font-mono text-[11px] opacity-85">{iss.at}:</span>}
                        <span>{t(`issue.${iss.code ?? ''}`, { defaultValue: iss.hint || iss.code || '' })}</span>
                        {iss.hint && <span className="ml-1 opacity-80">({iss.hint})</span>}
                      </li>
                    ))}
                  </ul>
                )}
              </div>
            )}
            {deliveries.length > 0 && (
              <section>
                <h3 className="m-0 flex items-center justify-between text-xs font-semibold text-muted">
                  {t('detail.deliveries')}
                  {step?.output_truncated && <Badge tone="warn">{t('detail.truncated')}</Badge>}
                </h3>
                <ul aria-live="polite" className="m-0 grid max-h-[340px] list-none grid-cols-[minmax(0,1fr)_max-content] gap-x-3 divide-y divide-panel-2 overflow-y-auto p-0">
                  {deliveries.map(delivery => (
                    <li key={delivery.id} className={cx(gridRow, 'py-2 text-[13px]')}>
                      <div className="min-w-0 [overflow-wrap:anywhere]">
                        {delivery.channel || `#${delivery.id}`}
                        {delivery.recipient && <span className="block font-mono text-xs text-muted">{delivery.recipient}</span>}
                      </div>
                      <span className="justify-self-end"><DeliveryBadge delivery={delivery} /></span>
                      <span className="col-span-full mt-1 text-xs [overflow-wrap:anywhere] empty:hidden"><DeliveryError delivery={delivery} /></span>
                    </li>
                  ))}
                </ul>
              </section>
            )}
            {pageReceipt && (
              <section className="flex flex-col gap-2">
                <div className="flex items-center justify-between gap-2">
                  <h3 className="m-0 text-xs font-semibold text-muted">{t('detail.generatedPage')}</h3>
                  <span className="font-mono text-[11px] tabular-nums text-dim">
                    {t('detail.pageVersion', { version: pageReceipt.version })}
                  </span>
                </div>
                <PageArtifactCard receipt={pageReceipt} />
              </section>
            )}
            {requestID !== null && (
              <Link
                to={`/approvals?scope=all&id=${requestID}`}
                className={cx(buttonClass({ size: 'sm' }), 'self-start text-accent-fg')}
              >
                {t('detail.approval', { id: requestID })}<ArrowUpRight size={13} aria-hidden />
              </Link>
            )}
            {type === 'ai' && Array.isArray(output?.skill_gaps) && <SkillGaps gaps={output.skill_gaps as SkillGap[]} />}
            {hiddenMcp && step?.input != null
              ? <McpProposal config={hiddenMcp} />
              : <JsonBlock title={t('detail.input')} value={step?.input} />}
            <JsonBlock
              title={t('detail.output')} value={visibleOutput}
              aside={
                <>
                  {type === 'ai' && step?.output != null && <Badge tone="accent"><span className="inline-flex items-center gap-1"><Sparkles size={11} aria-hidden />{t('ai.candidate')}</span></Badge>}
                  {step?.output_truncated && <Badge tone="warn">{t('detail.truncated')}</Badge>}
                </>
              }
            />
            {type === 'ai' && output && typeof output.text === 'string' && <JsonBlock title={t('detail.raw')} value={output} />}
          </>
        )}
      </div>
    </div>
  );
}

/** Which edges the run went along: from a step that succeeded (or failed with continue) or the trigger, to one that started, on the branch the condition took. */
function walkedEdges(edges: WfEdge[], steps: Map<string, RunStep>): { walked: Set<string>; running: Set<string> } {
  const walked = new Set<string>();
  const running = new Set<string>();
  for (const edge of edges) {
    const from = steps.get(edge.source);
    const to = steps.get(edge.target);
    const fromDone = edge.source === TRIGGER || from?.status === 'succeeded' || from?.status === 'failed';
    const reached = !!to && to.status !== 'pending' && to.status !== 'skipped';
    const branch = edge.data?.branch;
    const onBranch = !branch || String((from?.output as { result?: unknown } | null)?.result) === branch;
    if (fromDone && reached && onBranch) {
      walked.add(edge.id);
      if (to.status === 'running') running.add(edge.id);
    }
  }
  return { walked, running };
}

const waterfallTone: Record<RunStep['status'], Tone> = {
  succeeded: 'ok',
  failed: 'bad',
  waiting_approval: 'warn',
  unknown: 'warn',
  running: 'info',
  pending: 'neutral',
  skipped: 'neutral',
};

function RunCanvas({
  run,
  definition,
  notice,
  snapshotAt,
  waterfallOpen,
}: {
  run: Run;
  definition: Definition;
  notice?: ReactNode;
  snapshotAt: string | null;
  waterfallOpen: boolean;
}) {
  const { t } = useTranslation('workflows');
  const catalog = useCatalog();
  const steps = useMemo(() => new Map((run.steps ?? []).map(step => [step.step_id, step])), [run.steps]);
  // The graph is the run's version and does not change while the run is polled; only the states do.
  const [graph] = useState(() => {
    const flow = toFlow(definition);
    const first =
      (run.steps ?? []).find(step => step.status === 'failed' || step.status === 'waiting_approval' || step.reason_code === 'delivery_unknown') ??
      (run.steps ?? []).find(step => extractPageReceipt(step) !== null);
    return { nodes: flow.nodes.map(node => (node.id === first?.step_id ? { ...node, selected: true } : node)), edges: flow.edges };
  });
  const [nodes, setNodes] = useState<WfNode[]>(graph.nodes);
  const onNodesChange = useCallback((changes: NodeChange<WfNode>[]) => setNodes(current => applyNodeChanges(changes, current)), []);
  const { walked, running: runningEdges } = useMemo(() => walkedEdges(graph.edges, steps), [graph.edges, steps]);
  const selected = nodes.filter(node => node.selected);
  const open = selected.length === 1 ? selected[0] : null;
  const kept = useKept(open);
  const focusStep = useCallback((stepId: string) => {
    setNodes(current => current.map(node => ({ ...node, selected: node.id === stepId })));
  }, []);
  const { originMs, waterfallRows } = useMemo(() => {
    const nowFallback = snapshotAt ? Date.parse(snapshotAt) : Date.now();
    const timed = (run.steps ?? []).filter(s => s.started_at !== null);
    if (timed.length === 0) return { originMs: 0, waterfallRows: [] as WaterfallRow[] };
    const startTimes = timed.map(s => Date.parse(s.started_at!)).filter(Number.isFinite);
    const runStart = run.started_at ? Date.parse(run.started_at) : NaN;
    const origin = Number.isFinite(runStart) ? Math.min(runStart, ...startTimes) : Math.min(...startTimes);
    const rows: WaterfallRow[] = timed.map(s => {
      const startMs = Date.parse(s.started_at!);
      const endMs = s.finished_at ? Date.parse(s.finished_at) : nowFallback;
      return {
        key: s.step_id,
        label: s.name || t(`type.${s.type}`),
        startMs,
        endMs: Math.max(startMs, Number.isFinite(endMs) ? endMs : startMs),
        tone: waterfallTone[s.status],
        detail: `${t(`type.${s.type}`)} · ${t(`stepStatus.${s.status}`)}`,
      };
    });
    return { originMs: origin, waterfallRows: rows };
  }, [run.started_at, run.steps, snapshotAt, t]);
  const close = () => {
    const id = open?.id;
    setNodes(current => current.map(node => (node.selected ? { ...node, selected: false } : node)));
    // Focus goes back to the card the detail was about.
    if (id) requestAnimationFrame(() => document.querySelector<HTMLElement>(`.react-flow__node[data-id="${CSS.escape(id)}"]`)?.focus({ preventScroll: true }));
  };
  return (
    <div className={cx('flex min-h-0 flex-1 flex-col overflow-hidden', snapshotAt && '[&_.animate-spin]:animate-none')}>
      {waterfallOpen && waterfallRows.length > 0 && (
        <section className="max-h-[42vh] shrink-0 overflow-y-auto border-b border-panel-2 bg-panel px-5 py-2.5">
          <TimelineWaterfallChart
            sourceKey={`workflow-run-${run.id}`}
            title={t('charts.waterfall')}
            ariaLabel={t('charts.waterfall')}
            rows={waterfallRows}
            originMs={originMs}
            height={Math.max(160, Math.min(340, waterfallRows.length * 26 + 40))}
            onRowClick={focusStep}
          />
        </section>
      )}
      <div className="relative min-h-0 flex-1 overflow-hidden">
        <Canvas mode="run" nodes={nodes} edges={graph.edges} notes={definition.notes} catalog={catalog.data} runSteps={steps} runSkipped={run.status === 'skipped'} walked={walked} runningEdges={runningEdges} onNodesChange={onNodesChange} focusId={open?.id} panelOpen={!!open}>
          {notice}
        </Canvas>
        <aside
          data-open={!!open} inert={!open}
          className="wf-panel"
          onKeyDown={event => { if (event.key === 'Escape') close(); }}
        >
          {kept && <StepDetail node={kept} step={steps.get(kept.id)} run={run} snapshotAt={snapshotAt} onClose={close} />}
        </aside>
      </div>
    </div>
  );
}

/** `/workflows/:id/runs/:run`: one run on the canvas of the version it ran, each step's state laid over it. */
export function RunPage() {
  const { t } = useTranslation('workflows');
  const navigate = useNavigate();
  const params = useParams();
  const workflowID = Number(params.id);
  const runID = Number(params.runId);
  const run = useRun(workflowID, runID);
  const version = useVersion(workflowID, run.data && !run.data.definition ? run.data.version : null);
  const reason = useReason();
  const elapsed = useElapsed();
  const timezone = useTimezone();
  const [runsOpen, setRunsOpen] = useState(false);
  const [waterfallOpen, setWaterfallOpen] = useState(false);
  const [cancelling, setCancelling] = useState<number | null>(null);
  const cancel = useCancelRun(workflowID);
  const canOperate = useCanOperate();
  const data = run.data;
  const definition = data?.definition ?? version.data?.definition;
  const stale = run.isError || run.isPaused;
  const canCancel = canOperate && !stale && run.isFetchedAfterMount && data?.id === runID && data.workflow_id === workflowID && runActive(data.status);
  // A failed poll, finished run or new route invalidates any open confirmation.
  if (cancelling !== null && (!canCancel || cancelling !== runID)) setCancelling(null);

  if (run.isPending) {
    return <div className="grid h-full place-items-center"><Spinner size={18} /></div>;
  }
  if (run.isError && !data) {
    const missing = run.error instanceof ApiError && run.error.status === 404;
    return (
      <Page>
        <Panel>
          <EmptyState
            tone={missing ? 'neutral' : 'bad'} title={missing ? t('run.notFound') : t('run.loadFailed')}
            action={
              missing ? (
                <Button size="sm" onClick={() => navigate(`/workflows/${workflowID}`)}>{t('run.back')}</Button>
              ) : (
                <div className="flex flex-wrap items-center justify-center gap-2">
                  <Button size="sm" onClick={() => void run.refetch()}>{t('retry')}</Button>
                  <Button size="sm" variant="ghost" onClick={() => navigate(`/workflows/${workflowID}`)}>{t('run.back')}</Button>
                </div>
              )
            }
          >
            {missing ? undefined : run.error.message}
          </EmptyState>
        </Panel>
      </Page>
    );
  }
  const r = data!;
  const snapshotAt = stale ? new Date(run.dataUpdatedAt).toISOString() : null;
  const producedPage = (r.steps ?? []).map(extractPageReceipt).find((p): p is PageReceipt => p !== null) ?? null;
  const hasTimedSteps = (r.steps ?? []).some(step => step.started_at !== null);
  // The reason names a step by its id; the person knows it by the name on its card.
  const stepName = (id: unknown) => r.steps?.find(step => step.step_id === id)?.name || definition?.steps.find(step => step.id === id)?.name || id;
  const reasonParams = r.reason_params?.step ? { ...r.reason_params, step: stepName(r.reason_params.step) } : r.reason_params;
  const tone = r.status === 'failed' ? 'border-bad-line bg-bad-soft text-bad-text' : r.status === 'interrupted' || r.status === 'skipped' ? 'border-warn/40 bg-warn-soft text-warn' : 'border-line bg-panel-2 text-muted';
  return (
    <div className="flex h-full min-h-[560px] flex-col">
      <header className="flex shrink-0 flex-wrap items-center gap-x-2.5 gap-y-2 border-b border-panel-2 px-5 py-2.5">
        <IconButton size="md" label={t('run.back')} onClick={() => navigate(`/workflows/${workflowID}`)}><ArrowLeft size={16} aria-hidden /></IconButton>
        <h1 className="m-0 min-w-0 truncate text-base font-semibold max-sm:flex-[1_1_calc(100%-3rem)]">{r.workflow_name}</h1>
        <span className="text-[13px] tabular-nums text-dim">{t('run.number', { id: r.id })}</span>
        <Swap token={r.status}><RunStatusBadge status={r.status} /></Swap>
        <Tooltip content={t('run.openVersion')}><Link to={`/workflows/${workflowID}?version=${r.version}`} className="motion-fast rounded bg-panel-2 px-1.5 text-xs font-semibold leading-5 text-muted transition-colors hover:bg-line-strong hover:text-fg">v{r.version}</Link></Tooltip>
        <span className="ml-1 flex flex-wrap items-center gap-x-3 gap-y-1 text-[13px] text-muted">
          <TriggerTag run={r} />
          <span className="tabular-nums">{formatClock(r.created_at, timezone, true)}</span>
          {r.started_at && (
            <span className="inline-flex items-center gap-1.5 tabular-nums">
              {!stale && runActive(r.status) && <Spinner size={12} />}
              {elapsed(r.started_at, r.finished_at ?? snapshotAt)}
            </span>
          )}
        </span>
        <span className="ml-auto flex flex-wrap items-center gap-2">
          {producedPage && (
            <Link to={producedPage.path} className={buttonClass({ variant: 'primary' })}>
              <span>{t('detail.openPage', { version: producedPage.version })}</span>
              <ArrowUpRight size={13} aria-hidden />
            </Link>
          )}
          {canCancel && (
            <Button variant="danger" disabled={cancel.isPending} onClick={() => setCancelling(r.id)}>{cancel.isPending ? <Spinner /> : <CircleStop size={14} aria-hidden />}{t('run.cancel')}</Button>
          )}
          {hasTimedSteps && (
            <Button aria-expanded={waterfallOpen} onClick={() => setWaterfallOpen(v => !v)}>
              <BarChart3 size={14} aria-hidden />
              {t(waterfallOpen ? 'charts.hideWaterfall' : 'charts.showWaterfall')}
            </Button>
          )}
          <Button onClick={() => setRunsOpen(true)}><History size={14} aria-hidden />{t('editor.runs')}</Button>
          <Button onClick={() => navigate(`/workflows/${workflowID}`)}>
            {canOperate ? <Pencil size={14} aria-hidden /> : <Eye size={14} aria-hidden />}
            {t(canOperate ? 'run.edit' : 'templates.viewWorkflow')}
          </Button>
        </span>
      </header>
      {stale && <RefreshWarning query={run} />}
      {definition ? (
        <ReactFlowProvider>
          <Fragment key={`${r.id}-${r.version}`}>
            <RunCanvas
              run={r} definition={definition} snapshotAt={snapshotAt} waterfallOpen={waterfallOpen}
              // A cancelled run's reason would only repeat its status.
              notice={r.reason_code && r.reason_code !== 'cancelled' ? (
                // Floats over the canvas, so the graph does not jump when a run ends with a reason.
                <p role={r.status === 'failed' ? 'alert' : 'status'} className={cx('ui-reveal absolute left-4 top-3 z-10 m-0 max-w-[min(560px,calc(100%-2rem))] [overflow-wrap:anywhere] rounded-lg border px-3 py-1.5 text-[13px] shadow-float', tone)}>
                  {reason(r.reason_code, reasonParams)}
                </p>
              ) : undefined}
            />
          </Fragment>
        </ReactFlowProvider>
      ) : version.isError ? (
        <EmptyState tone="bad" title={t('run.versionFailed')} action={<Button size="sm" onClick={() => void version.refetch()}>{t('retry')}</Button>}>{version.error.message}</EmptyState>
      ) : (
        <div className="grid flex-1 place-items-center"><Spinner size={18} /></div>
      )}
      <RunsDrawer workflowID={workflowID} open={runsOpen} currentRun={r.id} onClose={() => setRunsOpen(false)} />
      <ConfirmDialog
        open={cancelling === r.id && canCancel} onOpenChange={open => { if (!open) setCancelling(null); }} title={t('run.cancelTitle', { id: r.id })} confirm={t('run.cancelConfirm')} pending={cancel.isPending}
        onConfirm={() => canCancel && cancelling === r.id && !cancel.isPending && cancel.mutate(r.id, {
          onSuccess: () => { setCancelling(null); toast({ title: t('run.cancelled', { id: r.id }), tone: 'ok' }); },
          onError: error => { setCancelling(null); toast({ title: t('run.cancelFailed'), description: error.message, tone: 'bad' }); void run.refetch(); },
        })}
      >
        {t('run.cancelText')}
      </ConfirmDialog>
    </div>
  );
}
