import { Ban, ChevronRight, CircleCheck, CircleX, Loader } from 'lucide-react';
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

/** One tool call or delegation: a status icon, the name, a one-line summary; click to see what was sent and returned. */
function ToolRow({ step, steps }: { step: Step; steps: Step[] }) {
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
              <Steps steps={steps} parent={step.id} />
              {step.status === 'running' && !steps.some(child => child.parent_step_id === step.id) && <p className="m-0 text-[13px] text-dim">专家正在工作…</p>}
              {step.status !== 'running' && step.result && <Block title="专家交回的结果">{step.result}</Block>}
            </>
          ) : (
            <>
              {args && <Block title="参数">{args}</Block>}
              {step.status === 'running' ? <p className="m-0 text-[13px] text-dim">等待结果…</p> : step.result ? <Block title="结果（模型看到的内容）">{step.result}</Block> : <p className="m-0 text-[13px] text-dim">没有返回内容。</p>}
            </>
          )}
        </div>
      )}
    </div>
  );
}

/** The steps that ran directly under `parent` (null: the coordinator itself), in order; text as Markdown, calls as rows. */
export function Steps({ steps, parent }: { steps: Step[]; parent: number | null }) {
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
          <ToolRow key={step.id} step={step} steps={steps} />
        ),
      )}
    </>
  );
}
