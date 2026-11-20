import { Minus, Plus } from 'lucide-react';
import type { ReactNode } from 'react';
import { useTranslation } from 'react-i18next';
import type { FieldChange } from '../../lib/catalog';
import { cx } from '../cx';

/**
 * How a module names its fields for people. The version history, the save preview and the restore
 * preview all read changes through these, so nobody sees `params.used_pct`:
 *
 *   const fields: FieldSpec[] = [
 *     { path: 'enabled', label: t('fields.enabled'), format: v => (v ? t('on') : t('off')) },
 *     { path: 'params.*', label: ([name]) => t(`params.${name}`), format: v => `${v}%` },
 *     { path: 'disable', render: c => c.kind === 'added' ? t('disabled', { name: label(c.after) }) : t('enabled', { name: label(c.before) }) },
 *   ];
 *
 * `path` is a dotted path; `*` stands for one segment (a map key, or the value in `roles[name=*]`),
 * and the matched segments are passed to `label`. A spec also covers everything under its path.
 * The first matching spec wins, so list specific paths before general ones.
 */
export interface FieldSpec {
  path: string;
  /** The field's name in the reader's language. */
  label?: string | ((matched: string[]) => string);
  /** A value as it reads: "90%", "5 分钟", "严重". */
  format?: (value: unknown, matched: string[]) => string;
  /** A whole sentence instead of "label: before → after", e.g. "停用了内置规则「JWT 令牌」". */
  render?: (change: FieldChange, matched: string[]) => ReactNode;
  /** Changes under this path are not worth showing (bookkeeping fields). */
  hidden?: boolean;
}

function escape(s: string) {
  return s.replace(/[.*+?^${}()|[\]\\]/g, '\\$&');
}

const compiled = new Map<string, RegExp>();

function pattern(path: string): RegExp {
  let re = compiled.get(path);
  if (!re) {
    const body = path.split('*').map(escape).join('([^.\\[\\]=]+)');
    re = new RegExp(`^${body}(?:$|[.\\[])`);
    compiled.set(path, re);
  }
  return re;
}

export function matchSpec(fields: FieldSpec[], path: string): { spec: FieldSpec; matched: string[] } | null {
  for (const spec of fields) {
    const m = pattern(spec.path).exec(path);
    if (m) return { spec, matched: m.slice(1) };
  }
  return null;
}

/** A plain value, readable: booleans as on/off, lists joined, objects as "key: value". */
export function useFormatValue() {
  const { t } = useTranslation('catalog');
  const format = (v: unknown): string => {
    if (v === null || v === undefined || v === '') return t('value.none');
    if (typeof v === 'boolean') return v ? t('value.on') : t('value.off');
    if (Array.isArray(v)) return v.length ? v.map(format).join(t('value.separator')) : t('value.none');
    if (typeof v === 'object') return Object.entries(v as Record<string, unknown>).map(([k, x]) => `${k}: ${format(x)}`).join(t('value.separator'));
    return String(v);
  };
  return format;
}

function Value({ children, tone }: { children: ReactNode; tone?: 'before' | 'after' }) {
  return (
    <span className={cx('rounded px-1 py-px font-mono text-[12px] leading-5', tone === 'before' ? 'bg-panel-2 text-muted line-through decoration-dim/60' : 'bg-accent-soft text-accent-text')}>
      {children}
    </span>
  );
}

/** One change as a sentence. */
export function ChangeLine({ change, fields }: { change: FieldChange; fields: FieldSpec[] }) {
  const { t } = useTranslation('catalog');
  const formatPlain = useFormatValue();
  const hit = matchSpec(fields, change.path);
  if (hit?.spec.render) return <span className="text-[13px] text-fg">{hit.spec.render(change, hit.matched)}</span>;
  const label = hit?.spec.label
    ? typeof hit.spec.label === 'function' ? hit.spec.label(hit.matched) : hit.spec.label
    : change.path;
  const format = (v: unknown) => (hit?.spec.format ? hit.spec.format(v, hit.matched) : formatPlain(v));
  const name = <span className={cx('text-muted', !hit?.spec.label && 'font-mono text-[12px]')}>{label}</span>;
  const arrow = (from: ReactNode, to: ReactNode) => (
    <span className="inline-flex flex-wrap items-center gap-1.5 text-[13px]">
      {name}{from}<span aria-hidden className="text-dim">→</span><span className="sr-only">{t('change.to')}</span>{to}
    </span>
  );
  const inherited = <span className="text-[12px] text-dim">{t('value.inherited')}</span>;
  if (change.item) {
    const added = change.kind === 'added';
    return (
      <span className="inline-flex flex-wrap items-center gap-1.5 text-[13px]">
        {added ? <Plus size={13} aria-label={t('change.added')} className="shrink-0 text-ok" /> : <Minus size={13} aria-label={t('change.removed')} className="shrink-0 text-bad" />}
        {name}<Value tone={added ? 'after' : 'before'}>{format(added ? change.after : change.before)}</Value>
      </span>
    );
  }
  switch (change.kind) {
    case 'added':
      return arrow(inherited, <Value tone="after">{format(change.after)}</Value>);
    case 'removed':
      return arrow(<Value tone="before">{format(change.before)}</Value>, inherited);
    default:
      return arrow(<Value tone="before">{format(change.before)}</Value>, <Value tone="after">{format(change.after)}</Value>);
  }
}

/** The field-level changes of a version, a save or a restore, one per line. */
export function ChangeList({ changes, fields, limit, className }: { changes: FieldChange[]; fields: FieldSpec[]; limit?: number; className?: string }) {
  const { t } = useTranslation('catalog');
  const visible = changes.filter(c => !matchSpec(fields, c.path)?.spec.hidden);
  if (visible.length === 0) return <p className={cx('m-0 text-[13px] text-dim', className)}>{t('change.none')}</p>;
  const shown = limit ? visible.slice(0, limit) : visible;
  return (
    <ul className={cx('m-0 flex list-none flex-col gap-1.5 p-0', className)}>
      {shown.map((c, i) => <li key={`${c.path}-${c.kind}-${i}`}><ChangeLine change={c} fields={fields} /></li>)}
      {shown.length < visible.length && <li className="text-xs text-dim">{t('change.more', { count: visible.length - shown.length })}</li>}
    </ul>
  );
}
