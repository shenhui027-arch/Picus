import { useTranslation } from 'react-i18next';
import { useMe } from '../../lib/session';
import { Badge, Tooltip } from '../../ui';
import type { Skill } from './api';

/** Operators and admins may change skills; viewers only read. */
export function useCanOperate(): boolean {
  const role = useMe().data?.role;
  return role === 'admin' || role === 'operator';
}

export function SourceTag({ builtin }: { builtin: boolean }) {
  const { t } = useTranslation('skills', { keyPrefix: 'source' });
  return <Badge tone={builtin ? 'neutral' : 'accent'}>{builtin ? t('builtin') : t('custom')}</Badge>;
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
      {hidden.length > 0 && (
        <li className="relative z-10 rounded px-1 font-sans text-dim">
          <Tooltip content={hidden.join(', ')}><span>+{hidden.length}</span></Tooltip>
        </li>
      )}
    </ul>
  );
}

export function StateText({ skill }: { skill: Skill }) {
  const { t } = useTranslation('skills', { keyPrefix: 'state' });
  return (
    <span className={`inline-flex items-center gap-1.5 font-medium ${skill.enabled ? 'text-ok' : 'text-dim'}`}>
      <span aria-hidden className={`size-1.5 rounded-full ${skill.enabled ? 'bg-ok' : 'bg-dim'}`} />
      {skill.enabled ? t('enabled') : t('disabled')}
    </span>
  );
}
