import { Ban, ChevronRight, CircleCheck, CircleX, Loader } from 'lucide-react';
import { useQuery } from '@tanstack/react-query';
import { useState, type ReactNode } from 'react';
import { MarkdownView } from '../knowledge/MarkdownView';
import type { Step } from './types';

const statusIcon: Record<string, { label: string; icon: ReactNode }> = {
  running: { label: '进行中', icon: <Loader size={16} className="animate-spin text-accent-fg" aria-hidden /> },
  ok: { label: '成功', icon: <CircleCheck size={16} className="text-ok" aria-hidden /> },
  error: { label: '失败', icon: <CircleX size={16} className="text-bad" aria-hidden /> },
  denied: { label: '被拒绝', icon: <Ban size={16} className="text-dim" aria-hidden /> },
};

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

/** Fetches one step in full: only called for a step opened without its result. */
export type LoadStep = (id: number) => Promise<Step>;

/** The result of a finished step: the step's own, or the one `loadStep` fetches (once; the cache keeps it). */
function StepResult({ step, loadStep, title, empty }: { step: Step; loadStep: LoadStep | undefined; title: string; empty?: string }) {
  const needsLoad = step.result === '' && loadStep !== undefined;
  const loaded = useQuery({ queryKey: ['assistant', 'step', step.id], queryFn: () => loadStep!(step.id), enabled: needsLoad, staleTime: Infinity, retry: false });
  if (needsLoad && loaded.isPending) return <p role="status" className="m-0 text-[13px] text-dim">正在读取结果…</p>;
  if (needsLoad && loaded.isError) {
    return (
      <p role="alert" className="m-0 flex flex-wrap items-center gap-2 text-[13px] text-bad">
        读取结果失败：{loaded.error.message}
        <button type="button" onClick={() => void loaded.refetch()} className="rounded border border-line-strong px-2 text-xs text-fg hover:bg-panel-2">重试</button>
      </p>
    );
  }
  const result = step.result || loaded.data?.result || '';
  if (result) return <Block title={title}>{result}</Block>;
  return empty ? <p className="m-0 text-[13px] text-dim">{empty}</p> : null;
}

/** One tool call or delegation: a status icon, the name, a one-line summary; click to see what was sent and returned. */
function ToolRow({ step, steps, loadStep }: { step: Step; steps: Step[]; loadStep: LoadStep | undefined }) {
  const delegate = step.kind === 'delegate';
  // A specialist's work is the interesting part while it runs, so its row starts open.
  const [open, setOpen] = useState(delegate && step.status === 'running');
  const status = statusIcon[step.status] ?? statusIcon.error;
  const failed = step.status === 'error' || step.status === 'denied';
  const line = failed ? step.error || step.summary : step.summary;
  const args = prettyArguments(step.arguments);
  return (
    <div className="flex flex-col gap-1.5">
      <button
        type="button"
        aria-expanded={open}
        onClick={() => setOpen(value => !value)}
        className="flex min-h-10 w-full items-center gap-2.5 rounded-lg border border-line bg-panel px-3 text-left hover:bg-panel-2"
      >
        <span role="img" aria-label={status.label} className="grid shrink-0 place-items-center">{status.icon}</span>
        <span className={`shrink-0 text-[13px] font-medium leading-5 ${delegate ? '' : 'font-mono'}`}>{step.name}</span>
        <span className={`min-w-0 flex-1 truncate text-[13px] ${step.status === 'error' ? 'text-bad-text' : 'text-muted'}`}>{line}</span>
        {step.truncated && <span className="shrink-0 rounded bg-warn-soft px-1.5 text-xs leading-5 text-warn">结果已截断</span>}
        <ChevronRight size={14} aria-hidden className={`shrink-0 text-dim transition-transform ${open ? 'rotate-90' : ''}`} />
      </button>
      {open && (
        <div className="ml-4 flex flex-col gap-2 border-l border-line pl-3">
          {delegate ? (
            <>
              <Steps steps={steps} parent={step.id} loadStep={loadStep} />
              {step.status === 'running' && !steps.some(child => child.parent_step_id === step.id) && <p className="m-0 text-[13px] text-dim">专家正在工作…</p>}
              {step.status !== 'running' && <StepResult step={step} loadStep={loadStep} title="专家交回的结果" />}
            </>
          ) : (
            <>
              {args && <Block title="参数">{args}</Block>}
              {step.status === 'running' ? <p className="m-0 text-[13px] text-dim">等待结果…</p> : <StepResult step={step} loadStep={loadStep} title="结果（模型看到的内容）" empty="没有返回内容。" />}
            </>
          )}
        </div>
      )}
    </div>
  );
}

/**
 * The steps that ran directly under `parent` (null: the coordinator itself), in order; text as Markdown, calls as rows.
 * A step that carries its `result` shows it as it is; with `loadStep`, one without is fetched when its row is opened.
 */
export function Steps({ steps, parent, loadStep }: { steps: Step[]; parent: number | null; loadStep?: LoadStep }) {
  const level = steps.filter(step => (step.parent_step_id ?? null) === parent);
  return (
    <>
      {level.map(step =>
        step.kind === 'model' ? (
          step.text.trim() === '' ? null : (
            <div key={step.id} className={parent === null ? '' : 'text-muted'}>
              <MarkdownView body={step.text} />
            </div>
          )
        ) : (
          <ToolRow key={step.id} step={step} steps={steps} loadStep={loadStep} />
        ),
      )}
    </>
  );
}
