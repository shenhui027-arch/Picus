import { ChevronRight, ChevronUp, LoaderCircle, Sparkles } from 'lucide-react';
import { Suspense, useEffect, useState } from 'react';
import { createPortal } from 'react-dom';
import { useTranslation } from 'react-i18next';
import { lazyRetry } from '../../app/ErrorBoundary';
import { formatPercent } from '../../lib/format';
import { formatTokens } from '../../lib/tokens';
import { BlockError, Button, Dialog, DialogContent, SkeletonRows } from '../../ui';
import { failedStep } from '../assistant/activity';
import { ModelCalls } from '../assistant/ModelCalls';
import { retryParams } from '../assistant/retry';
import { useToolDisplayName } from '../assistant/toolDisplay';
import type { Step } from '../assistant/types';
import { fetchReportStep, fetchReportThinking, useStepPages, type Report } from './api';
import { formatSpan } from './format';
import './investigation-process.css';

const ProcessTurns = lazyRetry(async () => ({ default: (await import('./ProcessTurns')).ProcessTurns }));

type Pages = ReturnType<typeof useStepPages>;

interface ProcessProps {
  report: Report;
  actionHost?: HTMLElement | null;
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
        <Suspense fallback={loading}>
          <ProcessTurns steps={steps} active={live} retrying={!!report.retry}
            loadStep={id => fetchReportStep(report.id, id)}
            loadThinking={live ? undefined : id => fetchReportThinking(report.id, id)} />
        </Suspense>
      )}
    </div>
  );
}

function ProcessRun({ report, actionHost, onStepsChange }: ProcessProps) {
  const { t } = useTranslation('investigate');
  const live = report.status === 'investigating';
  const purged = report.process_purged_at != null;
  const [open, setOpen] = useState(false);
  const cacheRate = !live && report.input_tokens && report.cache_read_tokens != null
    ? t('runCacheHitRate', { rate: formatPercent(report.cache_read_tokens / report.input_tokens) }) : undefined;
  const pages = useStepPages(report.id, report.run_id, (live || open) && !purged, live);
  const steps = purged ? undefined : pages.data?.steps;
  useEffect(() => { onStepsChange?.(steps); }, [onStepsChange, steps]);
  useEffect(() => () => onStepsChange?.(undefined), [onStepsChange]);

  return (
    <Dialog open={open} onOpenChange={setOpen}>
      {actionHost && !purged && createPortal(
        <Button size="sm" variant="primary" aria-haspopup="dialog" onClick={() => setOpen(true)}>
          <Sparkles size={14} aria-hidden />{t('viewProcess')}
        </Button>, actionHost,
      )}
      <button type="button" aria-haspopup="dialog" aria-description={cacheRate}
        title={[t('viewProcess'), cacheRate].filter(Boolean).join(' · ')} className="process-summary"
        data-live={live} data-retrying={live && !!report.retry} onClick={() => setOpen(true)}>
        {purged ? t('processPurged') : live ? <LiveProgress report={report} pages={pages} /> : <RunFacts report={report} />}
        <span className="process-toggle">
          {purged ? t('panel.usageEvidence') : t('panel.process')}
          <ChevronRight size={13} aria-hidden />
        </span>
      </button>
      <DialogContent size="xl" className="investigation-dialog investigation-process" title={t('panel.process')}>
        <div className="investigation-dialog-body ui-scroll">
          {live && !purged ? <LiveProgress report={report} pages={pages} /> : (
            <>
              <div className="process-facts"><RunFacts detailed report={report} /></div>
              <Usage report={report} pages={pages} cacheRate={cacheRate} />
            </>
          )}
          {purged
            ? <p className="m-0 text-xs text-muted">{t('processPurged')}</p>
            : <Timeline report={report} pages={pages} live={live} />}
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
