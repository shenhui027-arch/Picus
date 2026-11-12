import { useEffect, useId, useRef, type ReactNode } from 'react';
import { useMe } from '../../lib/session';
import type { Skill } from './api';
import { strings as s } from './strings';

/** Operators and admins may change skills; viewers only read. */
export function useCanOperate(): boolean {
  const role = useMe().data?.role;
  return role === 'admin' || role === 'operator';
}

export const inputClass = 'h-8 w-full rounded-lg border border-line-strong bg-bg px-2.5 text-[13px] text-fg placeholder:text-dim disabled:opacity-60';

export function SourceTag({ builtin }: { builtin: boolean }) {
  return (
    <span className={`shrink-0 rounded px-1.5 text-[11px] font-semibold leading-[18px] ${builtin ? 'bg-panel-2 text-muted' : 'bg-accent-soft text-accent-text'}`}>
      {builtin ? s.builtin : s.custom}
    </span>
  );
}

export function ToolTags({ tools }: { tools: string[] }) {
  if (tools.length === 0) return null;
  return (
    <ul className="flex flex-wrap gap-1.5 font-mono text-[11px] leading-5">
      {tools.map(tool => <li key={tool} className="break-all rounded bg-panel-2 px-1.5 text-code-fg">{tool}</li>)}
    </ul>
  );
}

export function StateText({ skill }: { skill: Skill }) {
  return <span className={`font-semibold ${skill.enabled ? 'text-ok' : 'text-dim'}`}>{skill.enabled ? s.enabled : s.disabled}</span>;
}

/** A modal dialog on the native element, which brings the focus trap, Escape and the backdrop. */
export function Dialog({ title, onClose, children }: { title: string; onClose: () => void; children: ReactNode }) {
  const ref = useRef<HTMLDialogElement>(null);
  const titleId = useId();
  useEffect(() => {
    const dialog = ref.current;
    if (dialog && !dialog.open) dialog.showModal();
  }, []);
  return (
    <dialog
      ref={ref} aria-labelledby={titleId} onClose={onClose}
      className="m-auto w-[min(560px,calc(100vw-32px))] rounded-[10px] border border-line bg-panel p-0 text-fg backdrop:bg-black/60"
    >
      <h2 id={titleId} className="border-b border-panel-2 px-4 py-3 text-sm font-semibold">{title}</h2>
      {children}
    </dialog>
  );
}
