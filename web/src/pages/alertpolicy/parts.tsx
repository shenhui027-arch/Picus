import { Plus, X } from 'lucide-react';
import { useTranslation } from 'react-i18next';
import { Button, IconButton, Input, Select, SelectContent, SelectItem, SelectTrigger, SelectValue, ToggleChips, Tooltip } from '../../ui';
import { cx } from '../../ui/cx';
import type { ChannelList, Matcher, MatchOp } from './api';

export const ops: MatchOp[] = ['=', '!=', '=~', '!~'];
const opSign: Record<MatchOp, string> = { '=': '=', '!=': '≠', '=~': '=~', '!~': '!~' };

/** Whether a value is a regular expression Alertmanager would accept (anchored on both ends). */
export function validRegex(value: string): boolean {
  try {
    new RegExp(`^(?:${value})$`);
    return true;
  } catch {
    return false;
  }
}

/** Whether a set of labels satisfies one condition, the way Alertmanager reads it: a missing label is "". */
export function matcherHolds(m: Matcher, labels: Record<string, string>): boolean | null {
  const v = labels[m.label] ?? '';
  if (m.op === '=' || m.op === '!=') return (v === m.value) === (m.op === '=');
  if (!validRegex(m.value)) return null;
  return new RegExp(`^(?:${m.value})$`).test(v) === (m.op === '=~');
}

export function matcherIssue(m: Matcher): 'label' | 'regex' | null {
  if (!/^[A-Za-z_][A-Za-z0-9_]*$/.test(m.label.trim())) return 'label';
  if ((m.op === '=~' || m.op === '!~') && !validRegex(m.value)) return 'regex';
  return null;
}

/** One condition as people read it: `severity = critical`, `env ≠ test`, `service =~ order-.*`. */
export function MatcherChip({ matcher, hit }: { matcher: Matcher; hit?: boolean | null }) {
  const negative = matcher.op === '!=' || matcher.op === '!~';
  return (
    <Tooltip content={`${matcher.label} ${opSign[matcher.op]} ${matcher.value}`}>
      <span
        className={cx('motion-base inline-flex max-w-full items-center truncate rounded px-1.5 font-mono text-[11.5px] leading-5 transition-colors',
          hit === true ? 'bg-accent-soft text-accent-text' : hit === false ? 'bg-panel-2/50 text-dim line-through decoration-dim/60' : 'bg-panel-2 text-code-fg')}>
        {matcher.label}<span className={cx('px-0.5', negative ? 'text-warn' : 'text-dim')}>{opSign[matcher.op]}</span>{matcher.value === '' ? '""' : matcher.value}
      </span>
    </Tooltip>
  );
}

/** Conditions as rows: label, is / is not / matches / does not match, value. Regexes are checked as they are typed. */
export function MatcherRows({ value, onChange, disabled, idPrefix, labelHints = [] }: {
  value: Matcher[];
  onChange: (value: Matcher[]) => void;
  disabled?: boolean;
  idPrefix?: string;
  labelHints?: string[];
}) {
  const { t } = useTranslation('alertpolicy');
  const set = (i: number, next: Partial<Matcher>) => onChange(value.map((m, n) => (n === i ? { ...m, ...next } : m)));
  const listId = idPrefix ? `${idPrefix}-labels` : undefined;
  return (
    <div className="flex flex-col gap-1.5">
      {listId && <datalist id={listId}>{labelHints.map(l => <option key={l} value={l} />)}</datalist>}
      {value.map((m, i) => {
        const issue = m.label.trim() === '' ? null : matcherIssue(m);
        return (
          <div key={i} className="ui-reveal flex flex-col gap-1">
            <div className="flex items-center gap-1.5">
              <div className="min-w-0 flex-[1_1_0]">
                <Input id={idPrefix && i === 0 ? idPrefix : undefined} list={listId} value={m.label} disabled={disabled} spellCheck={false}
                  aria-label={t('matcher.label')} placeholder={t('matcher.label')} aria-invalid={issue === 'label' || undefined}
                  onChange={e => set(i, { label: e.target.value })} className="font-mono text-xs" />
              </div>
              <div className="w-[118px] shrink-0">
                <Select value={m.op} disabled={disabled} onValueChange={op => set(i, { op: op as MatchOp })}>
                  <SelectTrigger aria-label={t('matcher.op')} className="h-8 text-xs"><SelectValue /></SelectTrigger>
                  <SelectContent>{ops.map(op => <SelectItem key={op} value={op}>{t(`op.${op}`)}</SelectItem>)}</SelectContent>
                </Select>
              </div>
              <div className="min-w-0 flex-[1.3_1_0]">
                <Input value={m.value} disabled={disabled} spellCheck={false} aria-label={t('matcher.value')} placeholder={m.op.includes('~') ? t('matcher.regex') : t('matcher.value')}
                  aria-invalid={issue === 'regex' || undefined}
                  onChange={e => set(i, { value: e.target.value })} className="font-mono text-xs" />
              </div>
              <IconButton label={t('matcher.remove')} disabled={disabled} onClick={() => onChange(value.filter((_, n) => n !== i))}><X size={14} aria-hidden /></IconButton>
            </div>
            {issue && <p className="ui-reveal m-0 text-xs text-bad">{t(`matcher.invalid.${issue}`)}</p>}
          </div>
        );
      })}
      <div>
        <Button size="sm" variant="ghost" disabled={disabled} onClick={() => onChange([...value, { label: '', op: '=', value: '' }])}>
          <Plus size={13} aria-hidden />{t('matcher.add')}
        </Button>
      </div>
    </div>
  );
}

// ---- durations ----

type Unit = 's' | 'm' | 'h' | 'd';
const unitSeconds: Record<Unit, number> = { s: 1, m: 60, h: 3600, d: 86400 };
const units: Unit[] = ['m', 'h', 'd'];

/** Seconds in an Alertmanager duration ("4h", "1h30m", "90s"); null when it is not one. */
export function durationSeconds(value: string): number | null {
  const re = /(\d+)(ms|y|w|d|h|m|s)/g;
  let total = 0;
  let consumed = 0;
  for (const m of value.matchAll(re)) {
    const n = Number(m[1]);
    total += m[2] === 'ms' ? n / 1000 : m[2] === 'y' ? n * 365 * 86400 : m[2] === 'w' ? n * 7 * 86400 : n * unitSeconds[m[2] as Unit];
    consumed += m[0].length;
  }
  return consumed === value.length && consumed > 0 ? total : null;
}

/** The largest whole unit for a number of seconds: 14400 → [4, 'h']. */
function split(seconds: number): [number, Unit] {
  for (const u of ['d', 'h', 'm'] as Unit[]) if (seconds >= unitSeconds[u] && seconds % unitSeconds[u] === 0) return [seconds / unitSeconds[u], u];
  return [Math.max(1, Math.round(seconds / 60)), 'm'];
}

export function useDurationText() {
  const { t } = useTranslation('alertpolicy');
  return (value: string | undefined) => {
    const s = value ? durationSeconds(value) : null;
    if (s == null) return value ?? '';
    const [n, u] = split(s);
    return t(`unit.${u}`, { count: n });
  };
}

/** A number and a unit (minutes, hours, days), written back as "30m", "4h", "1d". */
export function DurationInput({ value, onChange, disabled, id, invalid }: { value: string; onChange: (value: string) => void; disabled?: boolean; id?: string; invalid?: boolean }) {
  const { t } = useTranslation('alertpolicy');
  const seconds = durationSeconds(value) ?? 4 * 3600;
  const [n, u] = split(seconds);
  return (
    <div className="flex items-center gap-1.5">
      <div className="w-20">
        <Input id={id} type="number" min={1} value={n} disabled={disabled} aria-invalid={invalid || undefined}
          onChange={e => { const v = Math.max(1, Math.floor(Number(e.target.value) || 1)); onChange(`${v}${u}`); }}
          className="text-right tabular-nums" />
      </div>
      <div className="w-24">
        <Select value={u} disabled={disabled} onValueChange={next => onChange(`${n}${next}`)}>
          <SelectTrigger aria-label={t('unit.label')} className="h-8 text-xs"><SelectValue /></SelectTrigger>
          <SelectContent>{units.map(x => <SelectItem key={x} value={x}>{t(`unit.name.${x}`)}</SelectItem>)}</SelectContent>
        </Select>
      </div>
    </div>
  );
}

// ---- channels ----

export type ChannelMode = 'inherit' | 'pick' | 'none';

/** Which channels a policy sends to: as above, these (or every enabled one), or none. */
export function ChannelPicker({ mode, value, onMode, onChange, channels, inheritable, inheritedText, disabled }: {
  mode: ChannelMode;
  value: string[];
  onMode: (mode: ChannelMode) => void;
  onChange: (value: string[]) => void;
  channels: ChannelList;
  inheritable: boolean;
  inheritedText?: string;
  disabled?: boolean;
}) {
  const { t, i18n } = useTranslation('alertpolicy');
  const sep = i18n.language.startsWith('en') ? ', ' : '、';
  const modes: ChannelMode[] = inheritable ? ['inherit', 'pick', 'none'] : ['pick', 'none'];
  const all = value.includes('*');
  const list = typeof channels === 'object' ? channels : undefined;
  const unlisted = value.filter(v => v !== '*' && !list?.items.some(c => c.name === v));
  return (
    <div className="flex flex-col gap-2">
      <ToggleChips single disabled={disabled} aria-label={t('policy.channels')} value={[mode]} onChange={([m]) => onMode(m)}
        options={modes.map(m => ({ value: m, label: t(`channelMode.${m}`) }))} />
      {mode === 'inherit' && inheritedText && <p className="ui-reveal m-0 text-xs text-dim">{inheritedText}</p>}
      {mode === 'pick' && (
        <div className="ui-reveal flex flex-col gap-1.5 rounded-lg border border-line bg-panel/50 p-2.5">
          <ToggleChips disabled={disabled} aria-label={t('policy.channels')} value={all ? ['*'] : value}
            onChange={next => onChange(next.includes('*') && !all ? ['*'] : next.filter(v => v !== '*'))}
            options={[{ value: '*', label: t('channels.all') }, ...(list?.items ?? []).map(c => ({
              value: c.name,
              label: <span className={cx(!c.enabled && 'text-dim')}>{c.name}{!c.enabled && <> · {t('channels.disabled')}</>}</span>,
            })), ...unlisted.map(name => ({ value: name, label: <span className={list?.complete ? 'text-bad' : 'text-warn'}>{name}</span> }))]} />
          {channels === 'pending' && <p className="m-0 text-xs text-muted">{t('load.loading')}</p>}
          {channels === 'error' && <p className="m-0 text-xs text-warn">{t('channels.status.unknown')}</p>}
          {list && !list.complete && <p className="m-0 text-xs text-warn">{t('channels.incomplete')}</p>}
          {list?.complete && unlisted.length > 0 && <p className="m-0 text-xs text-bad">{t('channels.missing', { names: unlisted.join(sep) })}</p>}
          {list?.complete && list.items.length === 0 && <p className="m-0 text-xs text-dim">{t('channels.empty')}</p>}
        </div>
      )}
    </div>
  );
}

/** The channels a list names, with `*` spelled out. */
export function ChannelChips({ names, channels, dim }: { names: string[]; channels: ChannelList; dim?: boolean }) {
  const { t } = useTranslation('alertpolicy');
  if (names.length === 0) return <span className="text-xs text-dim">{t('channels.none')}</span>;
  const list = typeof channels === 'object' ? channels : undefined;
  return (
    <span className="inline-flex min-w-0 flex-wrap items-center gap-1">
      {names.map(n => {
        const channel = list?.items.find(c => c.name === n);
        const unlisted = list && n !== '*' && !channel;
        const missing = unlisted && list?.complete;
        return (
          <span key={n} className={cx('min-h-[22px] rounded-md border px-1.5 text-[11.5px] leading-5 [overflow-wrap:anywhere]',
            missing ? 'border-bad-line text-bad-text' : unlisted || channel?.enabled === false ? 'border-warn/40 text-warn' : dim ? 'border-line text-muted' : 'border-line-strong text-fg')}>
            {n === '*' ? t('channels.all') : n}
            {unlisted && <> · {t(missing ? 'channels.notFound' : 'ai.sample.unknown')}</>}
            {channel?.enabled === false && <> · {t('channels.disabled')}</>}
          </span>
        );
      })}
      {channels === 'pending' && <span className="text-xs text-muted">{t('load.loading')}</span>}
      {channels === 'error' && <span className="text-xs text-warn">{t('channels.status.unknown')}</span>}
      {list && names.includes('*') && (!list.complete || !list.items.some(c => c.enabled)) && (
        <span className="text-xs text-warn">{t(!list.complete ? 'channels.incomplete' : list.items.length ? 'channels.status.disabled' : 'channels.status.empty')}</span>
      )}
    </span>
  );
}

// ---- weekdays ----

export const weekdayNames = ['monday', 'tuesday', 'wednesday', 'thursday', 'friday', 'saturday', 'sunday'] as const;

/** Day indexes (0 Monday … 6 Sunday) in Alertmanager weekday specs ("monday", "monday:friday"). */
export function parseWeekdays(specs: string[] | undefined): number[] {
  if (!specs) return [0, 1, 2, 3, 4, 5, 6];
  const out = new Set<number>();
  const idx = (s: string) => weekdayNames.indexOf(s.trim().toLowerCase() as (typeof weekdayNames)[number]);
  for (const spec of specs) {
    const [a, b] = spec.split(':');
    const from = idx(a);
    const to = b === undefined ? from : idx(b);
    if (from < 0 || to < 0) continue;
    for (let d = from; ; d = (d + 1) % 7) { out.add(d); if (d === to) break; }
  }
  return [...out].sort();
}

/** Day indexes back to specs, runs of three or more as ranges: [0..4] → ["monday:friday"]. */
export function formatWeekdays(days: number[]): string[] | undefined {
  const sorted = [...new Set(days)].sort();
  if (sorted.length === 7) return undefined;
  const out: string[] = [];
  for (let i = 0; i < sorted.length;) {
    let j = i;
    while (j + 1 < sorted.length && sorted[j + 1] === sorted[j] + 1) j++;
    if (j - i >= 2) out.push(`${weekdayNames[sorted[i]]}:${weekdayNames[sorted[j]]}`);
    else for (let k = i; k <= j; k++) out.push(weekdayNames[sorted[k]]);
    i = j + 1;
  }
  return out;
}

/** Minutes since midnight of "HH:MM" ("24:00" is 1440). */
export function minutesOf(hhmm: string): number {
  const [h, m] = hhmm.split(':').map(Number);
  return (h || 0) * 60 + (m || 0);
}

/** Whether two values are equal regardless of key order (form values against what the server sent). */
export function sameValue(a: unknown, b: unknown): boolean {
  const norm = (v: unknown): unknown => {
    if (Array.isArray(v)) return v.map(norm);
    if (v && typeof v === 'object') return Object.fromEntries(Object.entries(v).filter(([, x]) => x !== undefined).sort(([x], [y]) => x.localeCompare(y)).map(([k, x]) => [k, norm(x)]));
    return v;
  };
  return JSON.stringify(norm(a)) === JSON.stringify(norm(b));
}
