import { useTranslation } from 'react-i18next';
import { useMe } from '../../lib/session';
import { Badge, Tooltip } from '../../ui';
import type { Finding, Skill } from './api';

/** Only admins change skills; everyone else reads. */
export function useIsAdmin(): boolean {
  const role = useMe().data?.role;
  return role === 'admin';
}

export function SourceTag({ source }: { source: Skill['source'] }) {
  const { t } = useTranslation('skills', { keyPrefix: 'source' });
  return <Badge tone={source === 'builtin' ? 'neutral' : 'accent'}>{t(source)}</Badge>;
}

export function FromChangeBadge({ revision }: { revision?: number }) {
  const { t } = useTranslation('skills', { keyPrefix: 'source' });
  if (!revision || revision <= 0) return null;
  return (
    <Tooltip content={t('fromChangeHint')}>
      <span tabIndex={0} className="relative z-10 inline-flex rounded">
        <Badge tone="info">{t('fromChange')}</Badge>
      </span>
    </Tooltip>
  );
}

/** Translates known built-in category names; custom categories show as written. */
export function useCategoryLabel(): (category: string) => string {
  const { t } = useTranslation('skills');
  return category => (category ? t(`categories.${category}`, { defaultValue: category }) : '');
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
        <li className="relative z-10 font-sans text-dim">
          <Tooltip content={hidden.join(', ')}><span tabIndex={0} className="rounded px-1">+{hidden.length}</span></Tooltip>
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

/** Validation errors and warnings, errors first, in the console's language with file/field/line and rule ID. */
export function FindingList({ findings, className = '' }: { findings: Finding[]; className?: string }) {
  const { t, i18n } = useTranslation('skills');
  if (findings.length === 0) return null;
  const hasError = findings.some(item => item.level === 'error');
  const sorted = [...findings].sort((a, b) => (a.level === b.level ? 0 : a.level === 'error' ? -1 : 1));
  const lang = i18n.resolvedLanguage || i18n.language;
  const messageOf = (item: Finding) => {
    if (lang.startsWith('en')) return item.message?.en || item.message?.['zh-CN'] || '';
    if (lang === 'zh-TW') return item.message?.['zh-TW'] || item.message?.['zh-CN'] || '';
    return item.message?.['zh-CN'] || item.message?.en || '';
  };
  return (
    <ul
      role={hasError ? 'alert' : 'status'}
      className={`ui-reveal m-0 flex list-none flex-col divide-y divide-panel-2 rounded-lg border bg-bg/40 p-0 ${
        hasError ? 'border-bad-line/70' : 'border-warn/35'
      } ${className}`}
    >
      {sorted.map((item, index) => {
        const location = item.file ? (item.line ? `${item.file}:${item.line}` : item.file) : item.line ? `L${item.line}` : '';
        const meta = [location, item.field, item.rule].filter(Boolean).join(' · ');
        return (
          <li key={`${item.rule}-${item.file}-${item.field ?? ''}-${item.line ?? ''}-${index}`} className="flex items-start gap-2.5 px-3 py-2">
            <Badge tone={item.level === 'error' ? 'bad' : 'warn'}>{t(`finding.${item.level}`)}</Badge>
            <div className="min-w-0 flex-1">
              <p className="m-0 break-words text-[13px] leading-5 text-fg">{messageOf(item)}</p>
              {meta && <p className="m-0 mt-0.5 break-all font-mono text-[11px] leading-4 text-dim">{meta}</p>}
            </div>
          </li>
        );
      })}
    </ul>
  );
}
