import { ChevronRight, ChevronUp, LoaderCircle } from 'lucide-react';
import { Suspense, useEffect, useLayoutEffect, useRef, useState } from 'react';
import { useTranslation } from 'react-i18next';
import { lazyRetry } from '../../app/ErrorBoundary';
import { formatPercent } from '../../lib/format';
import { formatTokens } from '../../lib/tokens';
import { BlockError, Dialog, DialogContent, InteractiveChartFrame, SkeletonRows, TimelineWaterfallChart, type WaterfallRow } from '../../ui';
import { failedStep } from '../assistant/activity';
import { ModelCalls } from '../assistant/ModelCalls';
import { retryParams } from '../assistant/retry';
import { useToolDisplayName } from '../assistant/toolDisplay';
import type { Step } from '../assistant/types';
import { EvidenceContent } from '../evidence/EvidenceDrawer';
import { processEvidence } from './reportEvidence';
import { fetchReportStep, fetchReportThinking, useStepPages, type Report } from './api';
import { formatSpan } from './format';
import './investigation-process.css';

const ProcessTurns = lazyRetry(async () => ({ default: (await import('./ProcessTurns')).ProcessTurns }));

type Pages = ReturnType<typeof useStepPages>;

interface ProcessProps {
  report: Report;
  onStepsChange?: (steps: Step[] | undefined) => void;
}

function LiveProgress({ report, pages }: { report: Report; pages: Pages }) {
  const { t } = useTranslation('investigate');
  const { t: assistant } = useTranslation('assistant');
  const toolDisplay = useToolDisplayName();
  const calls = report.process_purged_at ? [] : pages.data?.steps.filter(step => step.kind === 'tool' || step.kind === 'delegate') ?? [];
  const running = calls.filter(step => step.status === 'running');
  const current = running.at(-1);
  const failed = calls.filter(failedStep).length;
  const label = report.retry
    ? assistant('notices.model_retry', retryParams(report.retry))
    : current
      ? t('progress.runningStep', { name: toolDisplay(current.name, current.kind === 'delegate') })
      : t('investigatingNote');

  return (
    <span role="status" className="process-live-status">
      <LoaderCircle size={14} aria-hidden className="shrink-0 motion-safe:animate-spin" />
      <span className="min-w-0 flex-1 font-medium text-fg">
        {label}{!report.retry && running.length > 1 && ` (+${running.length - 1})`}
      </span>
      {calls.length > 0 && (
        <span className="text-xs text-muted">
          {t(pages.hasEarlier ? 'progress.loadedCompletedSteps' : 'progress.completedSteps', { count: calls.length - running.length })}
        </span>
      )}
      {failed > 0 && <span className="text-xs text-bad-text">{t('progress.failedSteps', { count: failed })}</span>}
    </span>
  );
}

// Replays, result pagination and workflow controls stay in the timeline, not the list of new findings.
const controls = new Set(['read_result', 'submit_report', 'load_skill', 'load_tools', 'ask_user', 'propose_action']);

function LiveEvidence({ report, pages }: { report: Report; pages: Pages }) {
  const { t } = useTranslation('investigate');
  const toolDisplay = useToolDisplayName();
  const [open, setOpen] = useState<number | null>(null);
  const list = useRef<HTMLOListElement>(null);
  const follow = useRef(true);
  const steps = pages.data?.steps ?? [];
  const evidence = steps.filter(step =>
    step.run_id === report.run_id && step.id > 0 && step.kind === 'tool' && step.status === 'ok' &&
    step.ref?.trim() && !step.origin && !step.observation && !controls.has(step.name) &&
    (step.summary?.trim() || step.result?.trim() || step.full_result?.trim()));
  const latest = evidence.at(-1)?.id;
  useLayoutEffect(() => {
    const el = list.current;
    if (el && follow.current && open === null && !el.contains(document.activeElement)) el.scrollTop = el.scrollHeight;
  }, [latest, open]);

  if (!evidence.length) return !pages.error && steps.some(step => step.kind === 'tool' && step.status !== 'running')
    ? <p className="m-0 text-xs text-muted">{t('progress.noEvidence')}</p> : null;
  return (
    <div className="min-w-0">
      <h3 className="investigation-heading">{t(pages.hasEarlier ? 'progress.loadedEvidence' : 'evidenceCollected')} · {evidence.length}</h3>
      <ol ref={list} className="investigation-evidence ui-scroll max-h-[min(22rem,50dvh)] overflow-y-auto"
        onScroll={({ currentTarget: el }) => { follow.current = el.scrollHeight - el.scrollTop - el.clientHeight < 24; }}>
        {evidence.map(step => {
          const expanded = open === step.id;
          return (
            <li key={step.id} className="investigation-evidence-row">
              <code className="investigation-evidence-meta pointer-events-none text-xs font-medium text-accent-fg">{step.ref}</code>
              <button type="button" className="investigation-evidence-toggle" aria-expanded={expanded}
                onClick={() => setOpen(expanded ? null : step.id)}>
                <span className="min-w-0 truncate text-xs font-medium text-muted">{toolDisplay(step.name)}</span>
                <span className="investigation-finding-text line-clamp-2">{step.summary?.trim() || t('progress.noSummary')}</span>
                <ChevronRight size={14} aria-hidden className={`motion-fast text-dim transition-transform ${expanded ? 'rotate-90' : ''}`} />
              </button>
              {expanded && (
                <div className="col-span-full min-w-0 px-1 py-2">
                  <EvidenceContent item={processEvidence(step, id => fetchReportStep(report.id, id))} />
                </div>
              )}
            </li>
          );
        })}
      </ol>
    </div>
  );
}

function RunFacts({ report, detailed }: { report: Report; detailed?: boolean }) {
  const { t } = useTranslation('investigate');
  const gaps = (report.gaps?.length ?? 0) + (report.system_gaps?.length ?? 0);
  const duration = report.duration_ms > 0 || (report.started_at && report.duration_ms === 0) ? formatSpan(report.duration_ms) : '—';
  return (
    <>
      {detailed && <span>{t('panel.statEvidence')} <b>{report.evidence?.length ?? 0}</b></span>}
      {detailed && <span className={gaps > 0 ? 'text-warn' : undefined}>{t('panel.statGaps')} <b>{gaps}</b></span>}
      <span>{t('panel.statCalls')} <b>{report.tool_calls ?? '—'}</b></span>
      <span>{t('panel.statDuration')} <b>{duration}</b></span>
      {report.model_name && <span className="process-model truncate" title={t('modelName', { name: report.model_name })}>{report.model_name}</span>}
    </>
  );
}

/** Report totals include earlier attempts. Per-call usage only describes the run whose steps we have. */
function Usage({ report, pages, cacheRate }: { report: Report; pages: Pages; cacheRate?: string }) {
  const { t } = useTranslation('investigate');
  const toolDisplay = useToolDisplayName();
  const { input_tokens: input, output_tokens: output } = report;
  const metered = (input ?? 0) > 0 || (output ?? 0) > 0;
  const counts = new Map<string, number>();
  for (const item of report.evidence ?? []) {
    if (item.tool) counts.set(item.tool, (counts.get(item.tool) ?? 0) + 1);
  }
  return (
    <div className="process-usage text-xs text-muted">
      {counts.size > 0 && (
        <div>
          <strong>{t('evidenceCollected')}</strong>
          {Array.from(counts, ([tool, count]) => (
            <span key={tool} title={tool}>{toolDisplay(tool)} <b>{count}</b></span>
          ))}
        </div>
      )}
      <div>
        {report.model_name && <strong>{t('modelName', { name: report.model_name })}</strong>}
        <span>{t('tokenUsage', {
          input: metered && input != null ? formatTokens(input) : '—',
          output: metered && output != null ? formatTokens(output) : '—',
        })}</span>
        {cacheRate && <span>{cacheRate}</span>}
      </div>
      {!report.process_purged_at && pages.data && !pages.hasEarlier && (
        <div className="text-accent-fg">
          {!!report.earlier_runs?.length && <span className="text-muted">{t('attempt', { n: report.earlier_runs.length + 1 })}</span>}
          <ModelCalls steps={pages.data.steps} />
        </div>
      )}
    </div>
  );
}

function StepWaterfall({ reportId, steps }: { reportId: number; steps: Step[] }) {
  const { t } = useTranslation('investigate');
  const toolDisplay = useToolDisplayName();
  const parsed = steps
    .map(step => {
      const startMs = Date.parse(step.started_at);
      if (!Number.isFinite(startMs)) return null;
      const dur = typeof step.duration_ms === 'number' && Number.isFinite(step.duration_ms) ? Math.max(1, step.duration_ms) : 1;
      const tone = failedStep(step) ? ('bad' as const) : step.status === 'running' ? ('info' as const) : step.kind === 'model' ? ('accent' as const) : ('ok' as const);
      const label = step.kind === 'model'
        ? `#${step.seq} ${step.name || 'model'}`
        : `#${step.seq} ${toolDisplay(step.name, step.kind === 'delegate') || step.kind}`;
      const row: WaterfallRow = {
        key: String(step.id),
        label,
        startMs,
        endMs: startMs + dur,
        tone,
        detail: `${step.status} · ${formatSpan(dur)}`,
      };
      return row;
    })
    .filter((row): row is WaterfallRow => row !== null);
  if (parsed.length === 0) return null;
  const originMs = Math.min(...parsed.map(r => r.startMs));
  return (
    <InteractiveChartFrame title={t('processWaterfall')} collapsible defaultCollapsed={parsed.length > 16} showTableToggle={false} className="mb-2">
      <TimelineWaterfallChart
        sourceKey={`investigate-steps-${reportId}`}
        ariaLabel={t('processWaterfall')}
        rows={parsed}
        originMs={originMs}
      />
    </InteractiveChartFrame>
  );
}

function Timeline({ report, pages, live }: { report: Report; pages: Pages; live: boolean }) {
  const { t } = useTranslation('investigate');
  const steps = pages.data?.steps;
  const earlier = pages.data ? Math.max(0, pages.data.total - pages.data.steps.length) : 0;
  const loading = <SkeletonRows rows={2} label={t('processLoading')} />;
  return (
    <div className="process-timeline">
      {pages.isPending && loading}
      {pages.error && (
        <BlockError message={t('processFailed', { message: pages.error.message })} retryLabel={t('retry')} onRetry={pages.retry} className="px-0 py-2" />
      )}
      {live && <LiveEvidence key={report.run_id} report={report} pages={pages} />}
      {pages.hasEarlier && (
        <button
          type="button"
          disabled={pages.loadingEarlier}
          onClick={pages.loadEarlier}
          className="motion-fast inline-flex min-h-7 items-center gap-1.5 self-start rounded-md px-1.5 text-xs font-medium text-accent-fg transition-colors hover:bg-panel-2 disabled:opacity-60"
        >
          {pages.loadingEarlier ? <LoaderCircle size={14} aria-hidden className="motion-safe:animate-spin" /> : <ChevronUp size={14} aria-hidden />}
          {t('processEarlier', { count: earlier })}
        </button>
      )}
      {steps && steps.length === 0 && !pages.error && (
        <p className="m-0 flex items-center gap-2 text-xs text-muted">
          {t(live ? 'processEmptyRunning' : 'processEmpty')}
          {live && <span aria-hidden className="ui-skeleton h-1.5 w-28 rounded-full" />}
        </p>
      )}
      {steps && steps.length > 0 && (
        <>
          <StepWaterfall reportId={report.id} steps={steps} />
          <Suspense fallback={loading}>
            <ProcessTurns steps={steps} active={live} retrying={!!report.retry}
              loadStep={id => fetchReportStep(report.id, id)}
              loadThinking={live ? undefined : id => fetchReportThinking(report.id, id)} />
          </Suspense>
        </>
      )}
    </div>
  );
}

function ProcessRun({ report, onStepsChange }: ProcessProps) {
  const { t } = useTranslation('investigate');
  const live = report.status === 'investigating';
  const purged = report.process_purged_at != null;
  const [open, setOpen] = useState(false);
  const pages = useStepPages(report.id, report.run_id, (live || open) && !purged, live);
  const steps = purged ? undefined : pages.data?.steps;
  useEffect(() => { onStepsChange?.(steps); }, [onStepsChange, steps]);
  useEffect(() => () => onStepsChange?.(undefined), [onStepsChange]);

  const timeline = purged
    ? <p className="m-0 text-xs text-muted">{t('processPurged')}</p>
    : <Timeline report={report} pages={pages} live={live} />;
  if (live) return (
    <section className="investigation-process" aria-label={t('panel.process')} data-retrying={!!report.retry}>
      {!purged && <LiveProgress report={report} pages={pages} />}
      {timeline}
    </section>
  );

  const cacheRate = report.input_tokens && report.cache_read_tokens != null
    ? t('runCacheHitRate', { rate: formatPercent(report.cache_read_tokens / report.input_tokens) }) : undefined;
  return (
    <Dialog open={open} onOpenChange={setOpen}>
      <button type="button" aria-haspopup="dialog" aria-description={cacheRate}
        title={[t('viewProcess'), cacheRate].filter(Boolean).join(' · ')} className="process-summary"
        onClick={() => setOpen(true)}>
        {purged ? t('processPurged') : <RunFacts report={report} />}
        <span className="process-toggle">
          {purged ? t('panel.usageEvidence') : t('panel.process')}
          <ChevronRight size={13} aria-hidden />
        </span>
      </button>
      <DialogContent size="xl" className="investigation-dialog investigation-process" title={t('panel.process')}>
        <div className="investigation-dialog-body ui-scroll">
          <div className="process-facts"><RunFacts detailed report={report} /></div>
          <Usage report={report} pages={pages} cacheRate={cacheRate} />
          {timeline}
        </div>
      </DialogContent>
    </Dialog>
  );
}

export function InvestigationProcess(props: ProcessProps) {
  const { report } = props;
  if (report.status === 'skipped' || report.status === 'queued') return null;
  return <ProcessRun key={`${report.id}:${report.run_id}`} {...props} />;
}
