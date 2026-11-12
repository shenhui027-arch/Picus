import { useMe } from '../../lib/session';
import { Drawer } from '../../ui/Drawer';
import type { ReactNode } from 'react';
import type { Skill } from './api';
import { strings as s } from './strings';

export { inputClass } from '../mcp/parts';

/** Operators and admins may change skills; viewers only read. */
export function useCanOperate(): boolean {
  const role = useMe().data?.role;
  return role === 'admin' || role === 'operator';
}

export function SourceTag({ builtin }: { builtin: boolean }) {
  return (
    <span className={`shrink-0 rounded px-1.5 text-[11px] font-semibold leading-[18px] ${builtin ? 'bg-panel-2 text-muted' : 'bg-accent-soft text-accent-text'}`}>
      {builtin ? s.builtin : s.custom}
    </span>
  );
}

/**
 * Tool names as small code tags. With `max`, at most that many show and only as many as fit one line of a
 * card (by a character budget); the rest fold into a "+N" whose hint lists them.
 */
export function ToolTags({ tools, max }: { tools: string[]; max?: number }) {
  if (tools.length === 0) return null;
  let visible = tools;
  if (max !== undefined) {
    let used = 0;
    visible = tools.slice(0, max).filter((tool, index) => (used += tool.length + 3) <= 40 || index === 0);
  }
  const hidden = tools.slice(visible.length);
  return (
    <ul className={`flex gap-1.5 font-mono text-[11px] leading-5 ${max === undefined ? 'flex-wrap' : 'min-w-0 flex-nowrap overflow-hidden'}`}>
      {visible.map(tool => <li key={tool} className="max-w-full truncate rounded bg-panel-2 px-1.5 text-code-fg">{tool}</li>)}
      {hidden.length > 0 && <li title={s.moreToolsLabel(hidden)} className="rounded px-1 font-sans text-dim">{s.moreTools(hidden.length)}</li>}
    </ul>
  );
}

export function StateText({ skill }: { skill: Skill }) {
  return (
    <span className={`inline-flex items-center gap-1.5 font-medium ${skill.enabled ? 'text-ok' : 'text-dim'}`}>
      <span aria-hidden className={`size-1.5 rounded-full ${skill.enabled ? 'bg-ok' : 'bg-dim'}`} />
      {skill.enabled ? s.enabled : s.disabled}
    </span>
  );
}

/** A centered dialog on the shared drawer. */
export function Dialog({ open, title, onClose, footer, children }: { open: boolean; title: string; onClose: () => void; footer?: ReactNode; children: ReactNode }) {
  return <Drawer placement="center" open={open} title={title} onClose={onClose} closeLabel={s.close} footer={footer} width="w-[520px]">{children}</Drawer>;
}
