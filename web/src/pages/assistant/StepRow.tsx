import { Ban, ChevronRight, CircleCheck, CircleX, CornerDownRight, LoaderCircle, RotateCcw } from 'lucide-react';
import { useQuery } from '@tanstack/react-query';
import { memo, useRef, useState, type ReactNode } from 'react';
import { useTranslation } from 'react-i18next';
import { formatNumber } from '../../lib/format';
import { MarkdownBlocks } from './MarkdownBlocks';
import type { Step } from './types';

/** Fetches one step in full: only called for a step opened without its result. */
export type LoadStep = (id: number) => Promise<Step>;

const finalIcon: Record<string, ReactNode> = {
  ok: <CircleCheck size={14} className="text-ok" aria-hidden />,
  error: <CircleX size={14} className="text-bad" aria-hidden />,
  denied: <Ban size={14} className="text-dim" aria-hidden />,
};

/** The spinner while a step runs; when it ends the spinner fades and the outcome pops in (only then, not on load). */
function StatusIcon({ status }: { status: string }) {
  const { t } = useTranslation('assistant');
  const wasRunning = useRef(status === 'running');
  if (status === 'running') wasRunning.current = true;
  const running = status === 'running';
  const known = status in finalIcon ? status : 'error';
  return (
    <span role="img" aria-label={t(`steps.${running ? 'running' : known}`)} className="grid size-4 shrink-0 place-items-center [&>*]:col-start-1 [&>*]:row-start-1">
      <span className={`grid place-items-center motion-base transition-[opacity,scale] ${running ? 'opacity-100' : 'scale-50 opacity-0'}`}>
        <LoaderCircle size={14} className="animate-spin text-accent-fg" aria-hidden />
      </span>
      {!running && (
        <span key={known} className={`grid place-items-center ${wasRunning.current ? 'chat-pop' : ''}`}>
          {finalIcon[known]}
        </span>
      )}
    </span>
  );
}

function Block({ title, children }: { title: string; children: string }) {
  return (
    <div className="flex flex-col gap-1">
      <span className="text-xs text-dim">{title}</span>
      <pre className="m-0 max-h-60 overflow-auto whitespace-pre-wrap break-all rounded-lg border border-line bg-code-bg px-3 py-2 font-mono text-xs leading-[18px] text-code-fg">{children}</pre>
    </div>
  );
}

function prettyArguments(value: unknown): string {
  if (value === null || value === undefined) return '';
  try {
    return JSON.stringify(value, null, 2);
  } catch {
    return String(value);
  }
}

/** The result of a finished step: the step's own, or the one `loadStep` fetches (once; the cache keeps it). */
function StepResult({ step, loadStep, title, empty }: { step: Step; loadStep: LoadStep | undefined; title: string; empty?: string }) {
  const { t } = useTranslation('assistant');
  // A list of steps leaves out the detail of a concluded call, as it does the result of a long one.
  const needsLoad = (step.result === '' || (step.concluded === true && !step.full_result)) && loadStep !== undefined;
  const loaded = useQuery({ queryKey: ['assistant', 'step', step.id], queryFn: () => loadStep!(step.id), enabled: needsLoad, staleTime: Infinity, retry: false });
  if (needsLoad && loaded.isPending) return <p role="status" className="m-0 text-[13px] text-dim">{t('steps.loadingResult')}</p>;
  if (needsLoad && loaded.isError) {
    return (
      <p role="alert" className="m-0 flex flex-wrap items-center gap-2 text-[13px] text-bad">
        {t('steps.resultFailed', { error: loaded.error.message })}
        <button type="button" onClick={() => void loaded.refetch()} className="rounded border border-line-strong px-2 text-xs text-fg motion-fast transition-colors hover:bg-panel-2">
          {t('steps.retry')}
        </button>
      </p>
    );
  }
  const result = step.result || loaded.data?.result || '';
  const concluded = step.concluded || loaded.data?.concluded;
  const detail = concluded ? step.full_result || loaded.data?.full_result || '' : '';
  if (result && detail) {
    // The model read only the tool's conclusion; people see the detail beneath it.
    return (
      <>
        <Block title={t('steps.conclusion')}>{result}</Block>
        <Block title={t('steps.detail')}>{detail}</Block>
      </>
    );
  }
  if (result) return <Block title={concluded ? t('steps.conclusion') : title}>{result}</Block>;
  return empty ? <p className="m-0 text-[13px] text-dim">{empty}</p> : null;
}

function seconds(ms: number): string {
  return formatNumber(ms / 1000, { style: 'unit', unit: 'second', unitDisplay: 'narrow', maximumFractionDigits: ms < 10_000 ? 1 : 0 });
}

/**
 * One tool call or delegation: status, name, a one-line summary; click to see what was sent and
 * returned. The detail is mounted the first time the row opens (that is when a result is fetched)
 * and stays mounted, so closing and opening again both glide.
 */
const ToolRow = memo(function ToolRow({ step, steps, loadStep }: { step: Step; steps: Step[]; loadStep: LoadStep | undefined }) {
  const { t } = useTranslation('assistant');
  const delegate = step.kind === 'delegate';
  // A specialist's work is the interesting part while it runs, so its row starts open.
  const [open, setOpen] = useState(delegate && step.status === 'running');
  const [mounted, setMounted] = useState(open);
  const failed = step.status === 'error' || step.status === 'denied';
  const line = failed ? step.error || step.summary : step.summary;
  const args = prettyArguments(step.arguments);
  return (
    <div className="flex flex-col">
      <button
        type="button"
        aria-expanded={open}
        onClick={() => {
          setMounted(true);
          setOpen(value => !value);
        }}
        className={`group flex h-9 w-full items-center gap-2.5 px-3 text-left motion-fast transition-colors hover:bg-panel-2 ${step.status === 'error' ? 'bg-bad-soft/60' : ''}`}
      >
        <StatusIcon status={step.status} />
        <span className={`shrink-0 leading-5 ${delegate ? 'text-[13px] font-medium' : 'font-mono text-[12.5px] text-fg'}`}>{step.name}</span>
        <span className={`min-w-0 flex-1 truncate text-[13px] ${step.status === 'error' ? 'text-bad-text' : 'text-muted'}`}>{line}</span>
        {step.truncated && <span className="shrink-0 rounded bg-warn-soft px-1.5 text-xs leading-5 text-warn">{t('steps.truncated')}</span>}
        {step.concluded && <span className="shrink-0 rounded bg-panel-2 px-1.5 text-xs leading-5 text-dim">{t('steps.concluded')}</span>}
        {(step.redacted ?? 0) > 0 && <span className="shrink-0 rounded bg-panel-2 px-1.5 text-xs leading-5 text-dim" title={t('steps.redactedHint')}>{t('steps.redacted', { count: step.redacted })}</span>}
        {step.status !== 'running' && step.duration_ms >= 100 && <span className="shrink-0 text-xs tabular-nums text-dim">{seconds(step.duration_ms)}</span>}
        <ChevronRight size={14} aria-hidden className={`shrink-0 text-dim motion-base transition-transform group-hover:text-muted ${open ? 'rotate-90' : ''}`} />
      </button>
      <div className="chat-fold" data-open={open} inert={!open}>
        <div>
          {mounted && (
            <div className="flex flex-col gap-2.5 px-3 pb-3 pt-1 pl-[38px]">
              {delegate ? (
                <>
                  <Steps steps={steps} parent={step.id} loadStep={loadStep} />
                  {step.status === 'running' && !steps.some(child => child.parent_step_id === step.id) && <p className="m-0 text-[13px] text-dim">{t('steps.expertWorking')}</p>}
                  {step.status !== 'running' && <StepResult step={step} loadStep={loadStep} title={t('steps.delegateResult')} />}
                </>
              ) : (
                <>
                  {args && <Block title={t('steps.arguments')}>{args}</Block>}
                  {step.status === 'running' ? <p className="m-0 text-[13px] text-dim">{t('steps.waiting')}</p> : <StepResult step={step} loadStep={loadStep} title={t('steps.result')} empty={t('steps.empty')} />}
                </>
              )}
            </div>
          )}
        </div>
      </div>
    </div>
  );
});

// A plain call row has no children; a stable empty list keeps its memo intact while the answer streams.
const noSteps: Step[] = [];

/** A finished piece of text renders once; only the one being written re-renders as it grows. */
const TextSegment = memo(function TextSegment({ text, quiet, writing }: { text: string; quiet: boolean; writing: boolean }) {
  return (
    <div className={`${quiet ? 'text-muted' : ''} ${writing ? 'chat-caret' : ''}`}>
      <MarkdownBlocks body={text} />
    </div>
  );
});

/** What a person added while the run was going, where the run took it in; `system` marks what the platform passed on (a related alert), which is data, not anyone's words. */
function SteerNote({ text, system }: { text: string; system: boolean }) {
  const { t } = useTranslation('assistant');
  return (
    <div className={`ui-reveal flex items-start gap-2 rounded-xl border px-3 py-2 text-[13px] leading-5 ${system ? 'self-start border-dashed border-line-strong' : 'self-end border-line bg-panel-2'}`}>
      <CornerDownRight size={14} className="mt-0.5 shrink-0 text-dim" aria-hidden />
      <span className="min-w-0">
        <span className="text-dim">{t(system ? 'steps.systemSteered' : 'steps.steered')}</span>
        <span className="whitespace-pre-wrap break-words text-fg">{text}</span>
      </span>
    </div>
  );
}

/** A model turn that went through only after being sent again says how many times, before what it wrote. */
function Retried({ count }: { count: number }) {
  const { t } = useTranslation('assistant');
  return (
    <p className="m-0 flex items-center gap-1.5 text-xs leading-5 text-dim">
      <RotateCcw size={12} className="shrink-0" aria-hidden />
      {t('steps.retried', { count })}
    </p>
  );
}

/**
 * The steps that ran directly under `parent` (null: the coordinator itself), in order: text as
 * Markdown, and each run of consecutive calls as one compact list. `writing` puts the caret after
 * the last text while the answer is still coming.
 * A step that carries its `result` shows it as it is; with `loadStep`, one without is fetched when its row is opened.
 */
export function Steps({ steps, parent, loadStep, writing = false, turnErrors = false }: { steps: Step[]; parent: number | null; loadStep?: LoadStep; writing?: boolean; turnErrors?: boolean }) {
  // `turnErrors`: a model turn that failed says why under its text, for a page where nothing else says it.
  const failedTurn = (step: Step) => turnErrors && step.kind === 'model' && step.status === 'error' && step.error !== '';
  // A failed turn's error already says what its retries came to.
  const retried = (step: Step) => step.kind === 'model' && step.status === 'ok' && (step.retries ?? 0) > 0;
  const level = steps.filter(step => (step.parent_step_id ?? null) === parent && !(step.kind === 'model' && step.text.trim() === '' && !failedTurn(step) && !retried(step)));
  const groups: Step[][] = [];
  for (const step of level) {
    const last = groups[groups.length - 1];
    const alone = (kind: string) => kind === 'model' || kind === 'steer';
    if (last && !alone(step.kind) && !alone(last[0].kind)) last.push(step);
    else groups.push([step]);
  }
  return (
    <>
      {groups.map((group, index) =>
        group[0].kind === 'steer' ? (
          <SteerNote key={group[0].id} text={group[0].text} system={group[0].name === 'system'} />
        ) : group[0].kind === 'model' ? (
          failedTurn(group[0]) ? (
            <div key={group[0].id} className="flex flex-col gap-1.5">
              {group[0].text.trim() !== '' && <TextSegment text={group[0].text} quiet={parent !== null} writing={false} />}
              <p role="alert" className="m-0 flex items-center gap-1.5 text-[13px] leading-5 text-bad-text">
                <CircleX size={14} className="shrink-0 text-bad" aria-hidden />
                {group[0].error}
              </p>
            </div>
          ) : retried(group[0]) ? (
            <div key={group[0].id} className="flex flex-col gap-1.5">
              <Retried count={group[0].retries ?? 0} />
              {group[0].text.trim() !== '' && <TextSegment text={group[0].text} quiet={parent !== null} writing={writing && index === groups.length - 1} />}
            </div>
          ) : (
            <TextSegment key={group[0].id} text={group[0].text} quiet={parent !== null} writing={writing && index === groups.length - 1} />
          )
        ) : (
          <div key={group[0].id} className="flex flex-col divide-y divide-line overflow-hidden rounded-xl border border-line bg-panel">
            {group.map(step => (
              <ToolRow key={step.id} step={step} steps={step.kind === 'delegate' ? steps : noSteps} loadStep={loadStep} />
            ))}
          </div>
        ),
      )}
    </>
  );
}
