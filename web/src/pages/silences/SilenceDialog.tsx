import { Plus, X } from 'lucide-react';
import { useEffect, useId, useMemo, useState } from 'react';
import { useTranslation } from 'react-i18next';
import { Button, Dialog, DialogContent, DialogFooter, Field, IconButton, Input, Select, SelectContent, SelectItem, SelectTrigger, SelectValue, Spinner, StatusPill, Textarea, ToggleChips, Tooltip } from '../../ui';
import { cx } from '../../ui/cx';
import { formatDateTime } from '../../lib/format';
import { durationSeconds } from '../alertpolicy/parts';
import type { SilenceDraftPayload } from '../alertpolicy/PolicySimulationCard';
import { silencePreviewState, useCreateSilence, useSilenceLabels, useSilencePreview, type Matcher, type PreviewConfirmation } from './api';

/** What a silence starts from: the labels of the object it is opened on, and which of them are ticked. */
export interface SilenceSeed {
  labels: Record<string, string>;
  picked: string[];
}

interface Condition {
  key: string;
  name: string;
  value: string;
  is_equal: boolean;
  is_regex?: boolean;
  on: boolean;
  /** Seeded from the object: its name and value stay; added ones can be edited. */
  fixed: boolean;
}

const durations = ['1h', '2h', '4h', '1d', '3d', '7d', 'custom'] as const;
type Duration = (typeof durations)[number];
const hours: Record<Exclude<Duration, 'custom'>, number> = { '1h': 1, '2h': 2, '4h': 4, '1d': 24, '3d': 72, '7d': 168 };
const labelName = /^[a-zA-Z_][a-zA-Z0-9_]*$/;
/** Labels that identify one alert rather than a kind of them; a silence on them would outlive nothing useful. */
const hidden = new Set(['picus_key', 'picus_incident']);

function draftConditions(draft: SilenceDraftPayload): Condition[] {
  return draft.matchers.map((m, i) => ({
    key: `draft:${i}:${m.name}`,
    name: m.name,
    value: m.value,
    is_equal: m.is_equal,
    is_regex: m.is_regex,
    on: true,
    fixed: false,
  }));
}

interface Timing {
  duration: Duration;
  startsAt?: string;
  /** A fixed RFC3339 instant or a relative duration in milliseconds. */
  customEnd: string | number;
}

/** Durations are whole milliseconds. Keep any finer RFC3339 precision on the anchor. */
function shiftInstant(anchor: string, ms: number): string {
  const shifted = new Date(Date.parse(anchor) + ms);
  if (Number.isNaN(shifted.getTime())) return '';
  const remainder = anchor.match(/\.\d{3}(\d+)/)?.[1] ?? '';
  return shifted.toISOString().replace('Z', `${remainder}Z`);
}

function draftTiming(draft?: SilenceDraftPayload | null): Timing {
  if (!draft) {
    const end = new Date(Date.now() + 2 * 3600_000);
    end.setSeconds(0, 0);
    return { duration: '2h', customEnd: end.toISOString() };
  }
  const { starts_at, ends_at, duration } = draft;
  const span = Math.round((durationSeconds(duration ?? '') ?? 0) * 1000);
  // Mirror silences.ParseWindow. An anchored duration never moves with the review time.
  if (starts_at || ends_at) {
    const startsAt = starts_at ?? (ends_at && span ? shiftInstant(ends_at, -span) : undefined);
    return { duration: 'custom', startsAt, customEnd: ends_at ?? (span || '') };
  }
  const preset = durations.find(value => value === duration);
  return { duration: preset ?? 'custom', customEnd: span || '' };
}

function resolveEnd({ duration, startsAt, customEnd }: Timing, now: number): string {
  const end = duration === 'custom' ? customEnd : hours[duration] * 3600_000;
  if (typeof end === 'string') return end;
  return startsAt == null ? new Date(now + end).toISOString() : shiftInstant(startsAt, end);
}

function seedConditions(seed: SilenceSeed | undefined): Condition[] {
  if (!seed) return [];
  return Object.entries(seed.labels)
    .filter(([name, value]) => value !== '' && !hidden.has(name) && !name.startsWith('__'))
    .sort(([a], [b]) => Number(seed.picked.includes(b)) - Number(seed.picked.includes(a)) || a.localeCompare(b))
    .map(([name, value]) => ({ key: `seed:${name}`, name, value, is_equal: true, on: seed.picked.includes(name), fixed: true }));
}

/** A value for an `<input type="datetime-local">`, in the browser's zone. */
function localInput(date: Date): string {
  if (Number.isNaN(date.getTime())) return '';
  return new Date(date.getTime() - date.getTimezoneOffset() * 60_000).toISOString().slice(0, -1).replace(/(:00)?\.000$/, '');
}

/** The preview waits for typing to settle. */
function useSettled<T>(value: T, ms = 350): T {
  const [settled, setSettled] = useState(value);
  useEffect(() => {
    const timer = setTimeout(() => setSettled(value), ms);
    return () => clearTimeout(timer);
  }, [value, ms]);
  return settled;
}

/**
 * Silences alerts in Alertmanager: conditions picked from the object's labels (never a matcher typed
 * by hand), how long, and why; the current alerts it would hit are shown as the conditions change.
 */
export function SilenceDialog({ open, onOpenChange, seed, draft, subject }: {
  open: boolean;
  onOpenChange: (open: boolean) => void;
  seed?: SilenceSeed;
  /** Structured candidate handed over from AI Policy Simulation Drawer for human review. */
  draft?: SilenceDraftPayload | null;
  /** What it was opened on, for the title ("web-01"). */
  subject?: string;
}) {
  const { t } = useTranslation('silences');
  const [conditions, setConditions] = useState<Condition[]>(() => (draft ? draftConditions(draft) : seedConditions(seed)));
  const [timing, setTiming] = useState(() => draftTiming(draft));
  const [comment, setComment] = useState(() => draft?.comment ?? '');
  const [tried, setTried] = useState(false);
  const [confirmation, setConfirmation] = useState<PreviewConfirmation | null>(null);
  const create = useCreateSilence();
  const labels = useSilenceLabels(open);
  const listId = useId();

  // Opening again starts from the object or AI draft afresh.
  useEffect(() => {
    if (!open) return;
    setConditions(draft ? draftConditions(draft) : seedConditions(seed));
    setTiming(draftTiming(draft));
    setComment(draft?.comment ?? '');
    setTried(false);
    setConfirmation(null);
    create.reset();
  }, [open, draft]);

  const matchers = useMemo<Matcher[]>(() => conditions
    .filter(c => (c.on || !c.fixed) && labelName.test(c.name) && c.value.trim() !== '')
    .map(c => ({ name: c.name, value: c.value, is_equal: c.is_equal, is_regex: Boolean(c.is_regex) })), [conditions]);
  const settled = useSettled(matchers);
  const result = useSilencePreview(settled, open && settled === matchers);
  const preview = silencePreviewState(matchers, settled, result, confirmation);
  const noPositive = matchers.length > 0 && !matchers.some(m => m.is_equal);
  const badRow = conditions.some(c => !c.fixed && (!labelName.test(c.name) || c.value.trim() === ''));

  const { duration, startsAt } = timing;
  const now = Date.now();
  const endsAt = new Date(resolveEnd(timing, now));
  const endInvalid = !(endsAt.getTime() > (startsAt == null ? now : Math.max(now, Date.parse(startsAt))));
  const commentMissing = comment.trim() === '';
  const blocked = matchers.length === 0 || noPositive || badRow || endInvalid || commentMissing;

  const shown = conditions.filter(c => c.on || !c.fixed);
  const offered = conditions.filter(c => !c.on && c.fixed);
  const update = (key: string, change: Partial<Condition>) => setConditions(prev => prev.map(c => (c.key === key ? { ...c, ...change } : c)));
  const remove = (key: string) => setConditions(prev => prev.filter(c => c.key !== key));
  const add = () => setConditions(prev => [...prev, { key: `new:${Date.now()}`, name: '', value: '', is_equal: true, on: true, fixed: false }]);

  const knownNames = useMemo(() => {
    const names = new Set(Object.keys(labels.data?.labels ?? {}));
    for (const c of conditions) if (c.name) names.add(c.name);
    return [...names].filter(name => !hidden.has(name)).sort();
  }, [labels.data, conditions]);

  const submit = () => {
    setTried(true);
    if (blocked || !preview.canSubmit || create.isPending) return;
    const submittedAt = Date.now();
    const ends_at = resolveEnd(timing, submittedAt);
    if (Date.parse(ends_at) <= submittedAt) return;
    create.mutate({ matchers, ...(startsAt && { starts_at: startsAt }), ends_at, comment: comment.trim() }, { onSuccess: () => onOpenChange(false) });
  };

  const conditionError = matchers.length === 0 ? t('dialog.error.noCondition') : noPositive ? t('dialog.error.allNegative') : badRow ? t('dialog.error.badRow') : null;

  return (
    <Dialog open={open} onOpenChange={onOpenChange}>
      <DialogContent size="lg" align="top" title={subject ? t('dialog.titleFor', { subject }) : t('dialog.title')}>
        <section aria-labelledby={`${listId}-cond`} className="flex flex-col gap-2">
          <div className="flex items-baseline justify-between gap-3">
            <h3 id={`${listId}-cond`} className="text-[13px] font-medium">{t('dialog.conditions')}</h3>
            <span className="text-xs text-dim">{t('dialog.conditionsHint')}</span>
          </div>
          <ul className="flex flex-col overflow-hidden rounded-lg border border-line">
            {shown.length === 0 && <li className="px-3 py-2.5 text-[13px] text-muted">{t('dialog.noConditions')}</li>}
            {shown.map(c => (
              <li key={c.key} className="ui-reveal flex flex-wrap items-center gap-2 border-t border-panel-2 py-1.5 pl-3 pr-1.5 first:border-t-0">
                {c.fixed ? (
                  <Tooltip content={c.name}>
                    <span className="w-[110px] shrink-0 truncate font-mono text-[12.5px] text-code-fg sm:w-[150px]">{c.name}</span>
                  </Tooltip>
                ) : (
                  <div className="w-[110px] shrink-0 sm:w-[150px]">
                    <Select value={c.name || undefined} onValueChange={name => update(c.key, { name })}>
                      <SelectTrigger aria-label={t('dialog.label')} aria-invalid={tried && !labelName.test(c.name) ? true : undefined} className="h-8 font-mono text-[12.5px]"><SelectValue placeholder={t('dialog.pickLabel')} /></SelectTrigger>
                      <SelectContent>
                        {knownNames.map(name => <SelectItem key={name} value={name}><span className="font-mono">{name}</span></SelectItem>)}
                      </SelectContent>
                    </Select>
                  </div>
                )}
                <ToggleChips
                  single aria-label={t('dialog.operator')} value={[c.is_equal ? 'eq' : 'ne']}
                  onChange={([op]) => update(c.key, { is_equal: op === 'eq' })}
                  options={[{ value: 'eq', label: t('dialog.is') }, { value: 'ne', label: t('dialog.isNot') }]}
                  className="shrink-0 [&>button]:px-2 [&>button]:text-xs"
                />
                {c.is_regex && (
                  <span className="rounded bg-panel-2 px-1.5 py-0.5 font-mono text-[10.5px] text-dim">regex</span>
                )}
                {c.fixed ? (
                  <Tooltip content={c.value}>
                    <span className="min-w-[100px] flex-1 truncate font-mono text-[12.5px]">{c.value}</span>
                  </Tooltip>
                ) : (
                  <>
                    <Input
                      value={c.value} onChange={event => update(c.key, { value: event.target.value })} list={`${listId}-${c.key}`}
                      placeholder={t('dialog.value')} aria-label={t('dialog.value')} aria-invalid={tried && c.value.trim() === '' ? true : undefined}
                      className="min-w-[120px] flex-1 font-mono text-[12.5px]"
                    />
                    <datalist id={`${listId}-${c.key}`}>
                      {(labels.data?.labels[c.name] ?? []).map(value => <option key={value} value={value} />)}
                    </datalist>
                  </>
                )}
                <IconButton
                  label={t('dialog.remove')}
                  tone="danger"
                  onClick={() => (c.fixed ? update(c.key, { on: false }) : remove(c.key))}
                >
                  <X size={14} aria-hidden />
                </IconButton>
              </li>
            ))}
          </ul>
          {offered.length > 0 && (
            <div className="flex flex-wrap items-center gap-1.5">
              <span className="text-xs text-dim">{t('dialog.alsoMatch')}</span>
              {offered.map(c => (
                <Tooltip key={c.key} content={`${c.name}=${c.value}`}>
                  <button type="button" onClick={() => update(c.key, { on: true })}
                    className="motion-fast inline-flex max-w-[260px] items-center gap-1 truncate rounded-md border border-dashed border-line-strong px-1.5 font-mono text-[11.5px] leading-5 text-muted transition-colors hover:border-accent-fg hover:text-fg active:scale-[0.97]">
                    <Plus size={11} aria-hidden className="shrink-0" />{c.name}<span className="text-dim">=</span><span className="truncate">{c.value}</span>
                  </button>
                </Tooltip>
              ))}
            </div>
          )}
          <div className="flex items-center justify-between gap-3">
            <Button size="sm" variant="ghost" onClick={add}><Plus size={14} aria-hidden />{t('dialog.add')}</Button>
            {tried && conditionError && <p role="alert" className="text-xs text-bad">{conditionError}</p>}
          </div>
        </section>

        {matchers.length > 0 && (
          <Preview state={preview} onConfirm={checked => setConfirmation(checked ? { matchers, errorUpdateCount: result.errorUpdateCount } : null)} />
        )}

        <div className="flex flex-col gap-1.5">
          {startsAt && (
            <time dateTime={startsAt} className="text-[13px] font-medium tabular-nums">
              {t('list.startsIn', { at: formatDateTime(startsAt, undefined) })}
            </time>
          )}
          <span className="text-[13px] font-medium" id={`${listId}-dur`}>{t('dialog.duration')}</span>
          <ToggleChips single aria-labelledby={`${listId}-dur`} value={[duration]} onChange={([value]) => setTiming({ ...timing, duration: value })}
            options={durations.map(value => ({ value, label: t(`dialog.durations.${value}`) }))} />
          {duration === 'custom' && (
            <Input type="datetime-local" step="any" value={localInput(endsAt)} aria-label={t('dialog.endsAt')}
              onChange={event => {
                const value = event.target.value;
                setTiming({ ...timing, customEnd: value ? new Date(value).toISOString() : '' });
              }}
              aria-invalid={endInvalid ? true : undefined} className="ui-reveal w-full max-w-[300px]" />
          )}
          <p className={cx('text-xs', endInvalid ? 'text-bad' : 'text-dim')}>
            {endInvalid ? t(startsAt ? 'errors.time_invalid' : 'dialog.error.end') : t('dialog.until', { time: formatDateTime(endsAt, undefined, { dateStyle: 'medium', timeStyle: startsAt ? 'medium' : 'short' }) })}
          </p>
        </div>

        <Field label={t('dialog.comment')} error={tried && commentMissing ? t('dialog.error.comment') : undefined}>
          {control => <Textarea {...control} rows={2} maxLength={500} value={comment} onChange={event => setComment(event.target.value)} placeholder={t('dialog.commentPlaceholder')} />}
        </Field>

        {create.isError && <p role="alert" className="ui-reveal text-[13px] text-bad">{create.error.message}</p>}
        <DialogFooter>
          <Button onClick={() => onOpenChange(false)}>{t('dialog.cancel')}</Button>
          <Button variant="primary" disabled={create.isPending || !preview.canSubmit || endInvalid || (tried && blocked)} onClick={submit}>
            {create.isPending && <Spinner />}{t('dialog.create')}
          </Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}

/** Labels that say which alert a preview row is, in the order people look for them. */
const identifying = ['host', 'instance', 'service', 'pod', 'namespace', 'job'];

function Preview({ state, onConfirm }: { state: ReturnType<typeof silencePreviewState>; onConfirm: (checked: boolean) => void }) {
  const { t } = useTranslation('silences');
  const data = state.status === 'success' ? state.data : undefined;
  return (
    <section aria-live="polite" className="shrink-0 overflow-hidden rounded-lg border border-line bg-bg/40 [overflow-wrap:anywhere]">
      <header className="flex items-center gap-2 border-b border-panel-2 px-3 py-2 text-[13px]">
        {state.status === 'loading' && <Spinner />}
        {state.status === 'error' ? <span className="text-bad">{t('dialog.preview.unknown')}</span>
          : data ? (data.total > 0 ? <span><span className="font-semibold tabular-nums">{data.total}</span> {t('dialog.preview.hits', { count: data.total })}</span>
            : <span className="text-muted">{t('dialog.preview.none')}</span>)
          : <span className="text-muted">{t('dialog.preview.loading')}</span>}
      </header>
      {state.status === 'error' && (
        <label className="flex items-center gap-2 px-3 py-2 text-[13px]">
          <input type="checkbox" checked={state.canSubmit} onChange={event => onConfirm(event.target.checked)} />
          {t('dialog.preview.confirmUnknown')}
        </label>
      )}
      {data && data.alerts.length > 0 && (
        <ul className="max-h-44 overflow-y-auto">
          {data.alerts.map(alert => (
            <li key={alert.fingerprint} className="flex flex-wrap items-center gap-x-2 gap-y-1 border-t border-panel-2 px-3 py-1.5 text-[12.5px] first:border-t-0">
              <span className="font-medium">{alert.labels.alertname || '—'}</span>
              {identifying.filter(name => alert.labels[name]).slice(0, 3).map(name => (
                <span key={name} className="rounded bg-panel-2 px-1.5 font-mono text-[11.5px] leading-5 text-code-fg">{name}<span className="text-dim">=</span>{alert.labels[name]}</span>
              ))}
              {alert.state === 'suppressed' && <StatusPill tone="neutral">{t('dialog.preview.alreadySilenced')}</StatusPill>}
            </li>
          ))}
        </ul>
      )}
    </section>
  );
}

/** Labels that name what an alert is about, most specific first; a silence opened on an alert ticks the first one it carries. */
const objectLabels = ['pod', 'deployment', 'statefulset', 'daemonset', 'container', 'service', 'groupname', 'unit', 'host', 'hostname', 'nodename', 'node', 'instance', 'device'];

/** The seed of a silence on an alert or incident: its rule and its object ticked, with their scope; the other labels offered unticked. */
export function alertSeed(labels: Record<string, string>): SilenceSeed {
  const picked = ['alertname'];
  const object = objectLabels.find(name => labels[name]);
  if (object) picked.push(object);
  for (const scope of ['namespace', 'cluster']) if (object && labels[scope]) picked.push(scope);
  return { labels, picked: picked.filter(name => labels[name]) };
}
