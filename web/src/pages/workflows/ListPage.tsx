import { ArrowRight, BarChart3, ChevronDown, ChevronUp, Sparkles, Trash2 } from 'lucide-react';
import { useQueries, useQueryClient } from '@tanstack/react-query';
import { useState } from 'react';
import { useTranslation } from 'react-i18next';
import { useNavigate } from 'react-router';
import { api, sessionDraft } from '../../lib/api';
import { useCanOperate, useIsAdmin, useTimezone } from '../../lib/session';
import {
  Ago,
  Badge,
  Button,
  ConfirmDialog,
  EmptyState,
  IconButton,
  PageHeader,
  Panel,
  PinnedPage,
  QuadrantScatterChart,
  Segmented,
  SkeletonRows,
  Swap,
  Switch,
  toast,
  Tooltip,
  TrendComboChart,
  useLeaving,
  type BubblePoint,
  type TrendSeries,
} from '../../ui';
import {
  listKey,
  useCatalog,
  useDeleteWorkflow,
  useSetEnabled,
  useWorkflows,
  useWorkflowStats,
  type Definition,
  type RunStatus,
  type Step,
  type Workflow,
  type WorkflowRecentRunBrief,
} from './api';
import { EnableDialog } from './confirm';
import { CopilotDialog } from './CopilotDialog';
import { sameRevision } from './model';
import { RefreshWarning, RunStatusBadge, TypeMark, useTriggerSummary } from './parts';
import { BriefPresetHeader, NewWorkflowMenu, PresetBriefCards, TemplateCards } from './templates';

const maxPreviewSteps = 4;

const shortDay = (ymd: string) => (ymd.length >= 10 ? ymd.slice(5) : ymd);

const sparkColor: Record<RunStatus, string> = {
  succeeded: 'bg-ok',
  failed: 'bg-bad',
  interrupted: 'bg-warn',
  waiting: 'bg-warn',
  running: 'bg-info',
  queued: 'bg-line-strong',
  skipped: 'bg-line-strong',
  cancelled: 'bg-line-strong',
};

function OutcomeSparkStrip({
  workflowId,
  runs,
  onOpenRun,
}: {
  workflowId: number;
  runs: WorkflowRecentRunBrief[];
  onOpenRun: (runId: number) => void;
}) {
  const { t } = useTranslation('workflows');
  if (runs.length === 0) return null;
  return (
    <div
      className="relative z-10 inline-flex items-center gap-0.5"
      aria-label={t('charts.recentRuns', { count: runs.length })}
      onClick={e => e.stopPropagation()}
      onKeyDown={e => e.stopPropagation()}
    >
      {runs.map(run => (
        <Tooltip key={run.id} content={`#${run.id} · ${t(`runStatus.${run.status}`)}`}>
          <button
            type="button"
            aria-label={`#${run.id} ${t(`runStatus.${run.status}`)}`}
            onClick={() => onOpenRun(run.id)}
            className={`motion-fast h-3 w-1.5 cursor-pointer rounded-[2px] transition-transform hover:scale-y-125 focus-visible:outline-2 focus-visible:outline-offset-1 focus-visible:outline-accent ${sparkColor[run.status]}`}
            data-workflow={workflowId}
          />
        </Tooltip>
      ))}
    </div>
  );
}

function orderedSteps(definition: Definition | undefined): Step[] {
  if (!definition || definition.steps.length === 0) return [];
  const byId = new Map(definition.steps.map(step => [step.id, step]));
  const adj = new Map<string, string[]>();
  for (const edge of definition.edges) {
    const next = adj.get(edge.from);
    if (next) next.push(edge.to);
    else adj.set(edge.from, [edge.to]);
  }
  const seen = new Set<string>();
  const ordered: Step[] = [];
  const queue: string[] = [...(adj.get('trigger') ?? [])];
  while (queue.length > 0) {
    const id = queue.shift()!;
    if (seen.has(id)) continue;
    const step = byId.get(id);
    if (!step) continue;
    seen.add(id);
    ordered.push(step);
    for (const target of adj.get(id) ?? []) {
      if (!seen.has(target)) queue.push(target);
    }
  }
  for (const step of definition.steps) {
    if (!seen.has(step.id)) ordered.push(step);
  }
  return ordered;
}

function WorkflowCard({
  workflow,
  definition,
  recentRuns,
  isAdmin,
  stale,
  onOpen,
  onOpenRun,
  onDelete,
  onEnable,
  rowProps,
}: {
  workflow: Workflow;
  definition?: Definition;
  recentRuns?: WorkflowRecentRunBrief[];
  isAdmin: boolean;
  stale: boolean;
  onOpen: () => void;
  onOpenRun: (runId: number) => void;
  onDelete: () => void;
  onEnable: () => void;
  rowProps: { className?: string; onAnimationEnd?: () => void };
}) {
  const { t } = useTranslation('workflows');
  const timezone = useTimezone();
  const summary = useTriggerSummary();
  const toggle = useSetEnabled();
  const last = workflow.last_run;
  const manual = workflow.trigger.type === 'manual';
  const stop = (event: { stopPropagation: () => void }) => event.stopPropagation();

  const steps = orderedSteps(definition);
  const shownSteps = steps.slice(0, maxPreviewSteps);
  const extraSteps = steps.length > maxPreviewSteps ? steps.length - maxPreviewSteps : 0;

  const enableSwitch = (
    <Switch
      checked={workflow.enabled}
      disabled={!isAdmin || stale || toggle.isPending}
      aria-label={t('list.enable', { name: workflow.name })}
      onClick={stop}
      onCheckedChange={enabled =>
        enabled
          ? onEnable()
          : toggle.mutate(
              { id: workflow.id, enabled, version: workflow.version },
              {
                onSuccess: () => toast({ title: t('list.disabledToast', { name: workflow.name }), tone: 'ok' }),
                onError: error => toast({ title: t('list.toggleFailed'), description: error.message, tone: 'bad' }),
              },
            )
      }
    />
  );

  return (
    <article
      {...rowProps}
      className={`group relative motion-fast flex min-h-[188px] min-w-0 flex-col justify-between gap-3 rounded-xl border border-line bg-panel p-4 transition-colors hover:border-line-strong hover:bg-panel-2/40 focus-within:bg-panel-2 ${rowProps.className ?? ''}`}
    >
      <div className="flex items-start justify-between gap-2.5">
        <div className="min-w-0 flex-1">
          <div className="flex items-start gap-2">
            <Tooltip content={workflow.name}>
              <button
                type="button"
                onClick={onOpen}
                className="min-w-0 cursor-pointer text-left focus-visible:outline-none after:absolute after:inset-0 after:rounded-xl focus-visible:after:outline-2 focus-visible:after:outline-offset-2 focus-visible:after:outline-accent"
              >
                <h2 className="min-w-0 line-clamp-2 [overflow-wrap:anywhere] text-sm font-semibold leading-5 text-fg">
                  {workflow.name}
                </h2>
              </button>
            </Tooltip>
            <span className="mt-0.5 shrink-0"><Badge>v{workflow.version}</Badge></span>
          </div>
          {workflow.description && (
            <p className="mt-1 line-clamp-2 [overflow-wrap:anywhere] text-xs leading-[18px] text-dim">
              {workflow.description}
            </p>
          )}
        </div>

        <div className="relative z-10 flex shrink-0 items-center gap-2" onClick={stop} onKeyDown={stop}>
          {!manual &&
            (isAdmin ? (
              enableSwitch
            ) : (
              <Tooltip content={t('list.adminOnly')}>
                <span tabIndex={0} className="inline-flex rounded-full">
                  {enableSwitch}
                </span>
              </Tooltip>
            ))}
          {isAdmin && (
            <IconButton label={t('list.delete', { name: workflow.name })} tone="danger" disabled={stale} onClick={onDelete}>
              <Trash2 size={15} aria-hidden />
            </IconButton>
          )}
        </div>
      </div>

      {/* Miniature trigger -> step flow chain */}
      <div className="flex flex-wrap items-center gap-1.5 rounded-lg border border-panel-2 bg-bg/50 px-2.5 py-2">
        <Tooltip content={summary(workflow.trigger)}>
          <span className="inline-flex min-w-0 max-w-full items-center gap-1.5 rounded-md border border-panel-2 bg-panel px-1.5 py-0.5 text-xs text-muted">
            <TypeMark type="trigger" trigger={workflow.trigger.type} size="sm" />
            <span className="max-w-[120px] truncate">{summary(workflow.trigger)}</span>
          </span>
        </Tooltip>

        {shownSteps.length > 0 ? (
          <>
            {shownSteps.map(step => (
              <span key={step.id} className="inline-flex items-center gap-1">
                <ArrowRight size={11} aria-hidden className="shrink-0 text-dim" />
                <Tooltip content={step.name || t(`type.${step.type}`)}>
                  <span className="inline-flex min-w-0 max-w-full items-center gap-1 rounded-md border border-panel-2 bg-panel px-1.5 py-0.5 text-xs text-fg">
                    <TypeMark type={step.type} size="sm" />
                    {step.name && <span className="max-w-[76px] truncate">{step.name}</span>}
                  </span>
                </Tooltip>
              </span>
            ))}
            {extraSteps > 0 && (
              <span className="rounded-md bg-panel-2 px-1.5 py-0.5 text-[11px] font-medium tabular-nums text-dim">
                +{extraSteps}
              </span>
            )}
          </>
        ) : (
          workflow.step_count > 0 && (
            <span className="inline-flex items-center gap-1 text-xs text-dim">
              <ArrowRight size={11} aria-hidden />
              <span>{t('list.steps', { count: workflow.step_count })}</span>
            </span>
          )
        )}
      </div>

      <div className="mt-auto flex items-center justify-between gap-2 border-t border-panel-2 pt-2.5 text-xs text-dim">
        {last ? (
          <span className="inline-flex min-w-0 items-center gap-2">
            <Swap token={last.status}>
              <RunStatusBadge status={last.status} />
            </Swap>
            <Ago at={last.created_at} timezone={timezone} />
          </span>
        ) : (
          <span>{t('list.neverRun')}</span>
        )}
        <div className="flex shrink-0 items-center gap-2.5">
          {recentRuns && recentRuns.length > 0 && (
            <OutcomeSparkStrip workflowId={workflow.id} runs={recentRuns} onOpenRun={onOpenRun} />
          )}
          {shownSteps.length > 0 && <span className="text-muted group-hover:text-fg">{t('list.steps', { count: workflow.step_count })}</span>}
        </div>
      </div>
    </article>
  );
}

/** Workflows: fixed procedures started by hand, by an incident or on a schedule. */
export function ListPage() {
  const { t } = useTranslation('workflows');
  const navigate = useNavigate();
  const canOperate = useCanOperate();
  const isAdmin = useIsAdmin();
  const list = useWorkflows();
  const client = useQueryClient();
  const stale = list.isError || list.isPaused;
  const remove = useDeleteWorkflow();
  const leaving = useLeaving();
  const [deleting, setDeleting] = useState<Workflow | null>(null);
  const [copilotOpen, setCopilotOpen] = useState(false);
  const catalog = useCatalog();
  const [days, setDays] = useState<14 | 30>(14);
  const [statsOpen, setStatsOpen] = useState(false);
  const stats = useWorkflowStats(days);
  // Presets start folded once the team has workflows of its own; a click decides from then on.
  const [presetsChoice, setPresetsOpen] = useState<boolean | null>(null);
  const items = (list.data?.items ?? []).filter(item => !leaving.isHidden(item.id));
  const presetsOpen = presetsChoice ?? items.length === 0;
  const recentByWorkflow = new Map<number, WorkflowRecentRunBrief[]>();
  for (const entry of stats.data?.workflows ?? []) {
    recentByWorkflow.set(entry.workflow_id, entry.recent_runs);
  }
  const trendDates = (stats.data?.daily ?? []).map(p => shortDay(p.date));
  const trendSeries: TrendSeries[] = stats.data
    ? [
        { name: t('runStatus.succeeded'), type: 'bar', stack: 'outcome', tone: 'ok', data: stats.data.daily.map(p => p.succeeded), barMaxWidth: 18 },
        { name: t('runStatus.failed'), type: 'bar', stack: 'outcome', tone: 'bad', data: stats.data.daily.map(p => p.failed), barMaxWidth: 18 },
        { name: t('runStatus.interrupted'), type: 'bar', stack: 'outcome', tone: 'warn', data: stats.data.daily.map(p => p.interrupted), barMaxWidth: 18 },
        { name: t('runStatus.cancelled'), type: 'bar', stack: 'outcome', tone: 'neutral', data: stats.data.daily.map(p => p.cancelled), barMaxWidth: 18 },
        { name: t('runStatus.skipped'), type: 'bar', stack: 'outcome', tone: 'neutral', color: 'var(--color-line-strong)', data: stats.data.daily.map(p => p.skipped), barMaxWidth: 18 },
        { name: t('charts.active'), type: 'bar', stack: 'outcome', tone: 'info', data: stats.data.daily.map(p => p.active), barMaxWidth: 18 },
      ]
    : [];

  const triggerSeries: TrendSeries[] = stats.data
    ? [
        { name: t('trigger.type.manual'), type: 'line', stack: 'trigger', area: true, tone: 'accent', data: stats.data.daily.map(p => p.manual), showSymbol: false },
        { name: t('trigger.type.incident'), type: 'line', stack: 'trigger', area: true, tone: 'warn', data: stats.data.daily.map(p => p.incident), showSymbol: false },
        { name: t('trigger.type.schedule'), type: 'line', stack: 'trigger', area: true, tone: 'info', data: stats.data.daily.map(p => p.schedule), showSymbol: false },
      ]
    : [];
  const hasTriggerData = Boolean(stats.data?.daily.some(p => p.manual + p.incident + p.schedule > 0));

  const workflowById = new Map(items.map(wf => [wf.id, wf]));
  const quadrantPoints: BubblePoint[] = (stats.data?.workflows ?? []).flatMap(entry => {
    const runs = entry.recent_runs ?? [];
    if (runs.length === 0) return [];
    const ended = runs.filter(r => r.status === 'succeeded' || r.status === 'failed' || r.status === 'interrupted');
    const failures = ended.filter(r => r.status === 'failed' || r.status === 'interrupted').length;
    const failRate = ended.length > 0 ? Number(((failures / ended.length) * 100).toFixed(1)) : 0;
    const wf = workflowById.get(entry.workflow_id);
    return [{
      key: String(entry.workflow_id),
      label: wf?.name ?? `#${entry.workflow_id}`,
      x: runs.length,
      y: failRate,
      size: runs.length,
      tone: failRate >= 50 ? 'bad' : failRate >= 20 ? 'warn' : 'ok',
      detail: t('charts.quadrantDetail', { runs: runs.length, failures, rate: `${failRate}%` }),
    }];
  });
  const freqValues = quadrantPoints.map(p => p.x).sort((a, b) => a - b);
  const medianFreq = freqValues.length > 0 ? freqValues[Math.floor(freqValues.length / 2)] : 5;

  // Fetch definitions for cards on screen so each renders a real trigger -> step chain preview.
  const definitions = useQueries({
    queries: items.slice(0, 24).map(workflow => ({
      queryKey: ['workflows', 'one', workflow.id],
      queryFn: () => api<Workflow>(`/workflows/${workflow.id}`),
      staleTime: 60_000,
      retry: false,
    })),
  });
  const definitionMap = new Map<number, Definition | undefined>();
  items.slice(0, 24).forEach((wf, index) => {
    const current = definitions[index]?.data;
    definitionMap.set(wf.id, current?.version === wf.version ? current.definition : undefined);
  });

  const [enabling, setEnabling] = useState<{ id: number; open: boolean } | null>(null);
  if (deleting && (!isAdmin || stale || !sameRevision(deleting, items.find(item => item.id === deleting.id)))) setDeleting(null);
  if (stale && enabling) setEnabling(null);
  const confirmEnable = (id: number) => setEnabling({ id, open: true });
  const confirmDelete = () => {
    const target = deleting;
    if (!target || !isAdmin || stale) return;
    setDeleting(null);
    leaving.leave(target.id, () => {
      // The list can refresh during the exit animation, before DELETE is sent.
      const current = client.getQueryState<{ items: Workflow[] }>(listKey);
      if (current?.status !== 'success' || current.fetchStatus === 'paused' || !sameRevision(target, current.data?.items.find(item => item.id === target.id))) {
        leaving.restore(target.id);
        return;
      }
      remove.mutate(target.id, {
        onSuccess: () => toast({ title: t('list.deleted', { name: target.name }), tone: 'ok' }),
        onError: error => {
          leaving.restore(target.id);
          toast({ title: t('list.deleteFailed'), description: error.message, tone: 'bad' });
        },
      });
    });
  };

  const hasRunsInRange = Boolean(
    stats.data?.daily.some(p => p.succeeded + p.failed + p.interrupted + p.cancelled + p.skipped + p.active > 0),
  );
  const showStatsToggle = items.length > 0 && Boolean(stats.data && trendDates.length > 0 && (hasRunsInRange || statsOpen));

  return (
    <PinnedPage
      header={
        <PageHeader
          title={t('title')}
          actions={
            showStatsToggle || canOperate ? (
              <div className="flex flex-wrap items-center gap-2">
                {showStatsToggle && (
                  <Button size="sm" variant="ghost" aria-expanded={statsOpen} onClick={() => setStatsOpen(v => !v)}>
                    <BarChart3 size={14} aria-hidden />
                    <span>{t(days === 14 ? 'charts.trend14d' : 'charts.trend30d')}</span>
                    {statsOpen ? <ChevronUp size={14} aria-hidden /> : <ChevronDown size={14} aria-hidden />}
                  </Button>
                )}
                {canOperate && (
                  <Button size="sm" variant="secondary" onClick={() => setCopilotOpen(true)}>
                    <Sparkles size={14} aria-hidden className="text-accent-fg" />
                    <span>{t('copilot.listButton')}</span>
                  </Button>
                )}
                {canOperate && <NewWorkflowMenu />}
              </div>
            ) : undefined
          }
        />
      }
    >
      {list.isPending && (
        <Panel>
          <SkeletonRows rows={4} />
        </Panel>
      )}
      {list.isError && !list.data && (
        <Panel>
          <EmptyState
            tone="bad"
            title={t('list.failed')}
            action={
              <Button size="sm" onClick={() => void list.refetch()}>
                {t('retry')}
              </Button>
            }
          >
            {list.error.message}
          </EmptyState>
        </Panel>
      )}
      {stale && list.data && <RefreshWarning query={list} />}
      {list.data && items.length === 0 && (
        <div className="page-enter flex flex-col gap-5">
          <p role="status" className="m-0 text-sm text-muted">
            {t('list.empty')}
          </p>
          {canOperate && !stale && (
            <section className="space-y-3">
              <BriefPresetHeader />
              <PresetBriefCards onEnableExisting={confirmEnable} />
            </section>
          )}
          {canOperate && (
            <section className="space-y-3 border-t border-panel-2 pt-4">
              <h2 className="m-0 text-sm font-semibold text-fg">{t('templates.fromExample')}</h2>
              <TemplateCards />
            </section>
          )}
        </div>
      )}
      {items.length > 0 && (
        <div className="flex flex-col gap-5">
          {statsOpen && showStatsToggle && stats.data && (
            <Panel className="flex flex-col gap-4 px-4 py-3">
              <TrendComboChart
                sourceKey={`workflows-daily-${days}`}
                title={t(days === 14 ? 'charts.trend14d' : 'charts.trend30d')}
                ariaLabel={t(days === 14 ? 'charts.trend14d' : 'charts.trend30d')}
                dates={trendDates}
                series={trendSeries}
                yAxis={[{ minInterval: 1 }]}
                height={185}
                extra={
                  <Segmented<'14' | '30'>
                    label={t('charts.trend14d')}
                    value={String(days) as '14' | '30'}
                    onChange={v => setDays(v === '30' ? 30 : 14)}
                    options={[
                      { value: '14', label: t('charts.days14') },
                      { value: '30', label: t('charts.days30') },
                    ]}
                  />
                }
              />
              {(hasTriggerData || quadrantPoints.length > 0) && (
                <div className={`grid grid-cols-1 gap-4 border-t border-panel-2 pt-3 ${hasTriggerData && quadrantPoints.length > 0 ? 'lg:grid-cols-2' : ''}`}>
                  {hasTriggerData && (
                    <TrendComboChart
                      sourceKey={`workflows-trigger-share-${days}`}
                      title={t('charts.triggerShare')}
                      ariaLabel={t('charts.triggerShare')}
                      dates={trendDates}
                      series={triggerSeries}
                      stackMode="percent"
                      boundaryGap={false}
                      yAxis={[{ formatLabel: v => `${Math.round(v)}%` }]}
                      height={195}
                    />
                  )}
                  {quadrantPoints.length > 0 && (
                    <QuadrantScatterChart
                      sourceKey={`workflows-quadrant-${days}`}
                      title={t('charts.freqFailure')}
                      ariaLabel={t('charts.freqFailure')}
                      points={quadrantPoints}
                      xName={t('charts.recentRunsAxis')}
                      yName={t('charts.failurePctAxis')}
                      xThreshold={Math.max(2, medianFreq)}
                      yThreshold={25}
                      yFormat={v => `${Math.round(v)}%`}
                      quadrantLabels={{
                        topRight: t('charts.quadrant.highFreqRisky'),
                        topLeft: t('charts.quadrant.lowFreqRisky'),
                        bottomRight: t('charts.quadrant.highFreqStable'),
                        bottomLeft: t('charts.quadrant.lowFreqStable'),
                      }}
                      quadrantTones={{ topRight: 'bad', topLeft: 'warn', bottomRight: 'ok', bottomLeft: 'neutral' }}
                      height={195}
                      onPointClick={id => navigate(`/workflows/${id}`)}
                    />
                  )}
                </div>
              )}
            </Panel>
          )}
          <div className="grid grid-cols-1 gap-3.5 md:grid-cols-2 xl:grid-cols-3">
            {items.map(workflow => (
              <WorkflowCard
                key={workflow.id}
                workflow={workflow}
                definition={definitionMap.get(workflow.id)}
                recentRuns={recentByWorkflow.get(workflow.id)}
                isAdmin={isAdmin} stale={stale}
                rowProps={leaving.rowProps(workflow.id)}
                onOpen={() => navigate(`/workflows/${workflow.id}`)}
                onOpenRun={runId => navigate(`/workflows/${workflow.id}/runs/${runId}`)}
                onDelete={() => setDeleting(workflow)}
                onEnable={() => confirmEnable(workflow.id)}
              />
            ))}
          </div>

          {canOperate && !stale && (
            <section className="space-y-3 border-t border-panel-2 pt-4">
              <BriefPresetHeader open={presetsOpen} onToggle={() => setPresetsOpen(!presetsOpen)} />
              {presetsOpen && <PresetBriefCards existingWorkflows={items} onEnableExisting={confirmEnable} />}
            </section>
          )}
        </div>
      )}

      {enabling && <EnableDialog workflowID={enabling.id} open={enabling.open} onClose={() => setEnabling({ ...enabling, open: false })} />}
      {canOperate && (
        <CopilotDialog
          open={copilotOpen}
          catalog={catalog.data}
          onApply={draft => void navigate('/workflows/new', { state: { copilotDraft: sessionDraft(draft) } })}
          onClose={() => setCopilotOpen(false)}
        />
      )}
      <ConfirmDialog
        open={!!deleting}
        onOpenChange={open => {
          if (!open) setDeleting(null);
        }}
        title={t('list.deleteTitle', { name: deleting?.name ?? '' })}
        confirm={t('list.deleteConfirm')}
        onConfirm={confirmDelete}
      >
        {t('list.deleteText')}
      </ConfirmDialog>
    </PinnedPage>
  );
}
