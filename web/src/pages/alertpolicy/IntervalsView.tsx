import { AlertTriangle, CalendarClock, Play, Plus, Sparkles, Trash2, X } from 'lucide-react';
import { useEffect, useMemo, useRef, useState } from 'react';
import { useTranslation } from 'react-i18next';
import { formatDateTime } from '../../lib/format';
import { issueAt, patchOver, unclaimedIssues, type CatalogEntry } from '../../lib/catalog';
import { useTimezone } from '../../lib/session';
import { Badge, Button, Drawer, EmptyState, Field, IconButton, Input, Select, SelectContent, SelectItem, SelectTrigger, SelectValue, Switch, TagInput, ToggleChips, Tooltip } from '../../ui';
import { EntryMenu, IssueList, SourceBadge, TryPanel, useCanEditCatalog, useEntrySave, type FieldSpec } from '../../ui/catalog';
import { cx } from '../../ui/cx';
import { useAllEntries, useOnChange } from '../fusion/useEntries';
import { intervalDir, tryIntervals, type IntervalEntry, type IntervalTryResult, type TimeRange, type TimeRule } from './api';
import { PolicyAiDrawer } from './PolicyAiDrawer';
import { normalizeIntervalCandidate } from './PolicySimulationCard';
import { formatWeekdays, minutesOf, parseWeekdays, sameValue } from './parts';

type Entry = CatalogEntry<IntervalEntry>;
const validName = (s: string) => /^[\p{L}\p{N}_][\p{L}\p{N}_.-]{0,62}$/u.test(s);
const zones = ['Asia/Shanghai', 'UTC', 'Asia/Hong_Kong', 'Asia/Tokyo', 'Asia/Singapore', 'Europe/London', 'Europe/Berlin', 'America/New_York', 'America/Los_Angeles'];
const monthNames = ['january', 'february', 'march', 'april', 'may', 'june', 'july', 'august', 'september', 'october', 'november', 'december'];

/** The minutes of each weekday a window covers, from its weekday and time rules (date rules aside). */
function weekSpans(rules: TimeRule[]): [number, number][][] {
  const days: [number, number][][] = [[], [], [], [], [], [], []];
  for (const rule of rules) {
    const ranges = rule.times?.length ? rule.times.map(r => [minutesOf(r.start_time), minutesOf(r.end_time)] as [number, number]) : [[0, 1440] as [number, number]];
    for (const d of parseWeekdays(rule.weekdays)) days[d].push(...ranges);
  }
  return days;
}

const hasDates = (rules: TimeRule[]) => rules.some(r => r.days_of_month?.length || r.months?.length || r.years?.length);

/** A week, Monday first, one row a day: the hours the window covers filled in. */
function WeekGrid({ rules, large }: { rules: TimeRule[]; large?: boolean }) {
  const { t } = useTranslation('alertpolicy');
  const spans = useMemo(() => weekSpans(rules), [rules]);
  const clock = (m: number) => `${String(Math.floor(m / 60)).padStart(2, '0')}:${String(m % 60).padStart(2, '0')}`;
  return (
    <div className={cx('grid grid-cols-[auto_minmax(0,1fr)] items-center gap-x-2', large ? 'gap-y-1.5' : 'gap-y-1')}>
      {spans.map((day, d) => (
        <div key={d} className="contents">
          <span className={cx('text-right tabular-nums text-dim', large ? 'text-xs' : 'text-[10.5px]')}>{t(`weekday.short.${d}`)}</span>
          <div className={cx('relative overflow-hidden rounded bg-panel-2 ring-1 ring-inset ring-line', large ? 'h-4' : 'h-2')}>
            {[6, 12, 18].map(h => <span key={h} aria-hidden className="absolute inset-y-0 w-px bg-line" style={{ left: `${(h / 24) * 100}%` }} />)}
            {day.map(([a, b], i) => (
              <span key={i} title={`${clock(a)}–${clock(b)}`} className="motion-base absolute inset-y-0 rounded-sm bg-accent/80 transition-[left,width]"
                style={{ left: `${(a / 1440) * 100}%`, width: `${(Math.max(0, b - a) / 1440) * 100}%` }} />
            ))}
          </div>
        </div>
      ))}
      <span />
      <div className="flex justify-between text-[11px] tabular-nums text-dim">
        {[0, 6, 12, 18, 24].map(h => <span key={h}>{String(h).padStart(2, '0')}</span>)}
      </div>
      {!large && <span className="col-span-2 flex flex-wrap gap-x-3 text-xs tabular-nums text-muted">
        {[...new Set(spans.flat().map(([a, b]) => `${clock(a)}–${clock(b)}`))].map(range => <span key={range}>{range}</span>)}
      </span>}
    </div>
  );
}

export function IntervalsView() {
  const { t } = useTranslation('alertpolicy');
  const all = useAllEntries<IntervalEntry>(intervalDir);
  const canEdit = useCanEditCatalog(intervalDir);
  const fields = useIntervalFields();
  const siteZone = useTimezone();
  const [editing, setEditing] = useState<{ key: string | null; seed?: IntervalEntry; nonce?: number } | null>(null);
  const [status, setStatus] = useState<IntervalTryResult | null>();
  const [aiState, setAiState] = useState<{ open: boolean; mode: 'ai' | 'simulate'; candidate?: Record<string, unknown> | null }>({ open: false, mode: 'ai' });
  const entries = useMemo(() => [...(all.data ?? [])].sort((a, b) => a.key.localeCompare(b.key)), [all.data]);
  const statusKey = entries.map(e => `${e.key}:${e.version}`).join('|');
  useEffect(() => {
    const first = entries.find(e => e.effective)?.effective;
    setStatus(undefined);
    if (!first) return;
    let current = true;
    tryIntervals(first, { days: 7 }).then(
      result => { if (current) setStatus(result); },
      () => { if (current) setStatus(null); },
    );
    return () => { current = false; };
  }, [statusKey]); // eslint-disable-line react-hooks/exhaustive-deps

  if (all.error) return <EmptyState icon={<AlertTriangle size={20} />} tone="bad" title={t('load.failed')} action={<Button size="sm" onClick={all.refetch}>{t('load.retry')}</Button>}>{all.error.message}</EmptyState>;
  if (!all.data) return <div role="status" aria-label={t('load.loading')} className="grid gap-3 md:grid-cols-2">{[0, 1].map(i => <div key={i} className="ui-skeleton h-36 rounded-xl" />)}</div>;
  const state = new Map(status?.intervals.map(i => [i.name, i]) ?? []);

  const applyAiCandidate = (raw: Record<string, unknown>) => {
    const normalized = normalizeIntervalCandidate(raw, siteZone ?? 'UTC');
    const existing = entries.find(e => e.key === normalized.name);
    setEditing({ key: existing ? existing.key : null, seed: normalized, nonce: Date.now() });
  };

  return (
    <div className="flex flex-col gap-3">
      <div className="flex flex-wrap items-center justify-end gap-2">
        <Button size="sm" variant="secondary" onClick={() => setAiState({ open: true, mode: 'ai', candidate: null })}>
          <Sparkles size={14} aria-hidden className="text-accent-fg" />{t('ai.trigger')}
        </Button>
        <Tooltip content={t('readOnly')} disabled={canEdit}>
          <span tabIndex={canEdit ? -1 : 0} className="inline-flex rounded-lg [&>button:disabled]:pointer-events-none">
            <Button size="sm" variant="primary" disabled={!canEdit} onClick={() => setEditing({ key: null })}><Plus size={14} aria-hidden />{t('interval.new')}</Button>
          </span>
        </Tooltip>
      </div>
      {entries.length === 0 && <EmptyState icon={<CalendarClock size={20} />} title={t('interval.empty')} />}
      <ul className="m-0 grid list-none gap-3 p-0 md:grid-cols-2 xl:grid-cols-3">
        {entries.map((e, i) => {
          const v = e.effective;
          if (!v) return null;
          const s = state.get(e.key);
          return (
            <li key={e.key} className="ui-reveal motion-base group flex flex-col gap-3 rounded-xl border border-line bg-bg/50 p-3.5 transition-colors hover:border-line-strong" style={{ animationDelay: `${Math.min(i, 4) * 20}ms` }}>
              <div className="flex items-start gap-2">
                <button type="button" onClick={() => setEditing({ key: e.key })} className="flex min-w-0 flex-1 flex-col items-start gap-1 text-left outline-offset-4">
                  <span className="flex flex-wrap items-center gap-2">
                    <span className="truncate text-sm font-semibold">{e.key}</span>
                    <SourceBadge source={e.source} />
                    {s?.active && <Badge tone="accent">{t('interval.activeNow')}</Badge>}
                  </span>
                  <span className="text-xs text-dim">{v.location ?? 'UTC'}</span>
                </button>
                <EntryMenu dir={intervalDir} entry={e} title={e.key} fields={fields} />
              </div>
              <button type="button" onClick={() => setEditing({ key: e.key })} className="text-left" aria-label={t('interval.edit', { name: e.key })}>
                <WeekGrid rules={v.times} />
              </button>
              <div className="flex flex-wrap items-center gap-2 text-xs text-muted">
                <CalendarClock size={12} aria-hidden className="text-dim" />
                {s?.upcoming[0] ? <span>{t(s.active ? 'interval.until' : 'interval.nextLabel')} <NextWindow range={s.upcoming[0]} zone={v.location ?? 'UTC'} /></span> : <span className="text-dim">{t(status === undefined ? 'load.loading' : s ? 'interval.noneSoon' : 'load.failed')}</span>}
                {hasDates(v.times) && <span className="text-dim">{t('interval.hasDates')}</span>}
              </div>
            </li>
          );
        })}
      </ul>
      <IntervalEditor key={editing ? `${editing.key ?? 'new'}:${editing.nonce ?? 0}` : 'closed'} open={editing !== null} entry={editing?.key ? entries.find(e => e.key === editing.key) : undefined} seed={editing?.seed} entries={entries} canEdit={canEdit}
        onSimulateDraft={cand => setAiState({ open: true, mode: 'simulate', candidate: cand as unknown as Record<string, unknown> })}
        onClose={() => setEditing(null)} />
      <PolicyAiDrawer
        open={aiState.open}
        onClose={() => setAiState(s => ({ ...s, open: false }))}
        kind="interval"
        initialMode={aiState.mode}
        initialCandidate={aiState.candidate}
        canDraft={canEdit}
        canApply={canEdit}
        onApply={applyAiCandidate}
      />
    </div>
  );
}

function NextWindow({ range, zone }: { range: { start: string; end: string }; zone?: string }) {
  const { t } = useTranslation('alertpolicy');
  const opts = { weekday: 'short', month: 'numeric', day: 'numeric', hour: '2-digit', minute: '2-digit', hourCycle: 'h23' } as const;
  const clock = { hour: '2-digit', minute: '2-digit', hourCycle: 'h23' } as const;
  const dayFmt = { year: 'numeric', month: 'numeric', day: 'numeric' } as const;
  const sameDay = formatDateTime(range.start, zone, dayFmt) === formatDateTime(range.end, zone, dayFmt);
  return (
    <span className="tabular-nums">
      {t('interval.range', {
        start: formatDateTime(range.start, zone, opts),
        end: formatDateTime(range.end, zone, sameDay ? clock : opts),
      })}
    </span>
  );
}

function useIntervalFields(): FieldSpec[] {
  const { t } = useTranslation('alertpolicy');
  return [
    { path: 'name', hidden: true },
    { path: 'samples', hidden: true },
    { path: 'location', label: t('interval.zone') },
    { path: 'times', label: t('interval.rules'), format: v => (Array.isArray(v) ? t('interval.ruleCount', { count: v.length }) : '') },
  ];
}

interface RuleForm {
  days: number[];
  allDay: boolean;
  ranges: TimeRange[];
  daysOfMonth: string[];
  months: string[];
  years: string[];
}

const ruleForm = (r: TimeRule): RuleForm => ({
  days: parseWeekdays(r.weekdays),
  allDay: !r.times?.length,
  ranges: r.times?.length ? r.times : [{ start_time: '09:00', end_time: '18:00' }],
  daysOfMonth: r.days_of_month ?? [],
  months: r.months ?? [],
  years: r.years ?? [],
});

function ruleOf(f: RuleForm): TimeRule {
  const out: TimeRule = {};
  const weekdays = formatWeekdays(f.days);
  if (weekdays) out.weekdays = weekdays;
  if (!f.allDay) out.times = f.ranges;
  if (f.daysOfMonth.length) out.days_of_month = f.daysOfMonth;
  if (f.months.length) out.months = f.months;
  if (f.years.length) out.years = f.years;
  return out;
}

function IntervalEditor({ open, entry, seed, entries, canEdit, onSimulateDraft, onClose }: { open: boolean; entry: Entry | undefined; seed?: IntervalEntry; entries: Entry[]; canEdit: boolean; onSimulateDraft: (cand: IntervalEntry) => void; onClose: () => void }) {
  const { t } = useTranslation('alertpolicy');
  const fields = useIntervalFields();
  const isNew = !entry;
  const saved = entry?.effective ?? null;
  const siteZone = useTimezone();
  const initialSource = seed ?? saved;
  const init = () => ({
    name: initialSource?.name ?? '',
    zone: initialSource ? initialSource.location ?? 'UTC' : siteZone ?? 'UTC',
    rules: (initialSource?.times.length ? initialSource.times : [{ weekdays: ['saturday', 'sunday'] }]).map(ruleForm),
  });
  const [form, setForm] = useState(init);
  useOnChange(`${entry?.key}:${entry?.version}`, () => { if (!seed) setForm(init()); });
  const saver = useEntrySave({ dir: intervalDir, fields, title: t(isNew ? 'interval.createTitle' : 'interval.saveTitle'), onSaved: onClose });

  const value: IntervalEntry = {
    name: form.name.trim(), location: form.zone, times: form.rules.map(ruleOf), ...(saved?.samples ? { samples: saved.samples } : {}),
  };
  const nameTaken = isNew && entries.some(e => e.key === value.name);
  const nameBad = isNew && value.name !== '' && !validName(value.name);
  const badRange = form.rules.some(r => !r.allDay && r.ranges.some(x => minutesOf(x.end_time) <= minutesOf(x.start_time)));
  const noDays = form.rules.some(r => r.days.length === 0);
  const valid = value.name !== '' && !nameTaken && !nameBad && !badRange && !noDays && form.rules.length > 0;
  const dirty = !sameValue(value, saved && { ...saved, location: saved.location ?? 'UTC' });
  const setRule = (i: number, patch: Partial<RuleForm>) => setForm(f => ({ ...f, rules: f.rules.map((r, n) => (n === i ? { ...r, ...patch } : r)) }));

  const save = () => {
    const layer = entry ? patchOver(entry.below_value as Record<string, unknown> | null, value as unknown as Record<string, unknown>, 'name') ?? { name: value.name } : value;
    saver.request({ key: value.name, value: layer, base_version: entry?.version ?? 0, before: saved, after: value });
  };

  return (
    <Drawer open={open} onClose={onClose} width="w-[min(600px,100vw)]" title={isNew ? t('interval.new') : entry!.key}
      meta={entry && <SourceBadge source={entry.source} />}
      footer={(
        <div className="flex w-full flex-wrap items-center justify-between gap-2">
          <Button size="sm" variant="ghost" disabled={!valid} onClick={() => onSimulateDraft(value)}>
            <Play size={13} aria-hidden />{t('ai.simulateDraft')}
          </Button>
          <div className="flex items-center gap-2">
            <Button variant="ghost" onClick={onClose}>{t('cancel')}</Button>
            <Tooltip content={t('readOnly')} disabled={canEdit}>
              <span tabIndex={canEdit ? -1 : 0} className="inline-flex rounded-lg [&>button:disabled]:pointer-events-none"><Button variant="primary" disabled={!canEdit || !valid || !dirty || saver.saving} onClick={save}>{isNew ? t('interval.create') : t('save')}</Button></span>
            </Tooltip>
          </div>
        </div>
      )}>
      <div className="flex flex-col gap-5 px-5 py-4">
        <div className="rounded-lg border border-line bg-panel/50 p-3">
          <WeekGrid rules={value.times} large />
          {hasDates(value.times) && <p className="m-0 pt-2 text-xs text-dim">{t('interval.hasDatesLong')}</p>}
        </div>
        <div className="grid gap-3 sm:grid-cols-2">
          {isNew && (
            <Field label={t('interval.name')} error={nameTaken ? t('policy.nameTaken') : nameBad ? t('policy.nameInvalid') : issueAt(saver.issues, 'name')}>
              {c => <Input {...c} autoFocus value={form.name} spellCheck={false} disabled={!canEdit} placeholder={t('interval.namePlaceholder')} onChange={e => setForm(f => ({ ...f, name: e.target.value }))} />}
            </Field>
          )}
          <Field label={t('interval.zone')} error={issueAt(saver.issues, 'location')}>
            {c => (
              <Select value={form.zone} disabled={!canEdit} onValueChange={zone => setForm(f => ({ ...f, zone }))}>
                <SelectTrigger id={c.id}><SelectValue /></SelectTrigger>
                <SelectContent>{[...new Set([form.zone, ...zones])].map(z => <SelectItem key={z} value={z}>{z}</SelectItem>)}</SelectContent>
              </Select>
            )}
          </Field>
        </div>
        <section className="flex flex-col gap-2.5">
          <h3 className="m-0 flex items-baseline gap-2 text-[13px] font-medium">{t('interval.rules')}<span className="text-xs font-normal text-dim">{t('interval.rulesHint')}</span></h3>
          {form.rules.map((r, i) => (
            <RuleCard key={i} rule={r} index={i} canEdit={canEdit} removable={form.rules.length > 1}
              onChange={patch => setRule(i, patch)} onRemove={() => setForm(f => ({ ...f, rules: f.rules.filter((_, n) => n !== i) }))} />
          ))}
          <div>
            <Button size="sm" variant="ghost" disabled={!canEdit} onClick={() => setForm(f => ({ ...f, rules: [...f.rules, ruleForm({ weekdays: ['monday:friday'], times: [{ start_time: '22:00', end_time: '24:00' }] })] }))}>
              <Plus size={13} aria-hidden />{t('interval.addRule')}
            </Button>
          </div>
        </section>
        <IssueList issues={unclaimedIssues(saver.issues, ['name', 'location'])} />
        <IntervalTry candidate={value} enabled={valid} />
      </div>
      {saver.dialog}
    </Drawer>
  );
}

function RuleCard({ rule, index, canEdit, removable, onChange, onRemove }: {
  rule: RuleForm;
  index: number;
  canEdit: boolean;
  removable: boolean;
  onChange: (patch: Partial<RuleForm>) => void;
  onRemove: () => void;
}) {
  const { t } = useTranslation('alertpolicy');
  const [dates, setDates] = useState(() => rule.daysOfMonth.length + rule.months.length + rule.years.length > 0);
  const presets: { key: string; days: number[] }[] = [
    { key: 'everyday', days: [0, 1, 2, 3, 4, 5, 6] }, { key: 'workdays', days: [0, 1, 2, 3, 4] }, { key: 'weekend', days: [5, 6] },
  ];
  const setRange = (i: number, patch: Partial<TimeRange>) => onChange({ ranges: rule.ranges.map((r, n) => (n === i ? { ...r, ...patch } : r)) });
  return (
    <div className="ui-reveal flex flex-col gap-3 rounded-lg border border-line bg-panel/40 p-3">
      <div className="flex items-center gap-2">
        <span className="text-xs font-medium text-muted">{t('interval.rule', { n: index + 1 })}</span>
        <span className="ml-auto flex items-center gap-1">
          {presets.map(p => {
            const active = JSON.stringify(rule.days) === JSON.stringify(p.days);
            return (
              <button key={p.key} type="button" aria-pressed={active} disabled={!canEdit} onClick={() => onChange({ days: p.days })}
                className={cx('motion-fast h-6 rounded px-1.5 text-[11.5px] transition-colors disabled:opacity-60',
                  active ? 'bg-accent-soft text-accent-text' : 'text-dim hover:bg-panel-2 hover:text-fg')}>
                {t(`interval.preset.${p.key}`)}
              </button>
            );
          })}
          {removable && <IconButton tone="danger" label={t('interval.removeRule')} disabled={!canEdit} onClick={onRemove}><Trash2 size={13} aria-hidden /></IconButton>}
        </span>
      </div>
      <ToggleChips aria-label={t('interval.weekdays')} disabled={!canEdit} invalid={rule.days.length === 0}
        value={rule.days.map(String)} onChange={v => onChange({ days: v.map(Number).sort() })}
        options={[0, 1, 2, 3, 4, 5, 6].map(d => ({ value: String(d), label: t(`weekday.short.${d}`) }))} />
      {rule.days.length === 0 && <p className="m-0 text-xs text-bad">{t('interval.noDays')}</p>}
      <div className="flex flex-col gap-1.5">
        <label className="flex items-center gap-2 text-[13px]">
          <Switch checked={rule.allDay} disabled={!canEdit} onCheckedChange={allDay => onChange({ allDay })} aria-label={t('interval.allDay')} />{t('interval.allDay')}
        </label>
        {!rule.allDay && rule.ranges.map((r, i) => {
          const bad = minutesOf(r.end_time) <= minutesOf(r.start_time);
          return (
            <div key={i} className="ui-reveal flex items-center gap-1.5">
              <div className="w-28"><Input type="time" value={r.start_time} disabled={!canEdit} aria-label={t('interval.start')} aria-invalid={bad || undefined}
                onChange={e => setRange(i, { start_time: e.target.value })} className="tabular-nums" /></div>
              <span className="text-dim" aria-hidden>–</span>
              <div className="w-28"><Input type="time" value={r.end_time === '24:00' ? '23:59' : r.end_time} disabled={!canEdit} aria-label={t('interval.end')} aria-invalid={bad || undefined}
                onChange={e => setRange(i, { end_time: e.target.value === '23:59' ? '24:00' : e.target.value })} className="tabular-nums" /></div>
              {rule.ranges.length > 1 && <IconButton label={t('interval.removeRange')} disabled={!canEdit} onClick={() => onChange({ ranges: rule.ranges.filter((_, n) => n !== i) })}><X size={13} aria-hidden /></IconButton>}
              {bad && <span className="text-xs text-bad">{t('interval.badRange')}</span>}
            </div>
          );
        })}
        {!rule.allDay && (
          <div>
            <Button size="sm" variant="ghost" disabled={!canEdit} onClick={() => onChange({ ranges: [...rule.ranges, { start_time: '12:00', end_time: '13:00' }] })}>
              <Plus size={13} aria-hidden />{t('interval.addRange')}
            </Button>
          </div>
        )}
      </div>
      <button type="button" onClick={() => setDates(d => !d)} aria-expanded={dates} className="motion-fast flex items-center gap-1.5 self-start text-xs text-muted transition-colors hover:text-fg">
        <span className={cx('motion-fast inline-block transition-transform', dates && 'rotate-90')} aria-hidden>›</span>{t('interval.dates')}
      </button>
      {dates && (
        <div className="ui-reveal flex flex-col gap-2.5">
          <div className="flex flex-col gap-1">
            <span className="text-xs text-dim">{t('interval.months')}</span>
            <ToggleChips aria-label={t('interval.months')} disabled={!canEdit} value={rule.months} onChange={months => onChange({ months })}
              options={monthNames.map((m, i) => ({ value: m, label: t('interval.month', { n: i + 1 }) }))} />
          </div>
          <div className="grid gap-2.5 sm:grid-cols-2">
            <div className="flex flex-col gap-1">
              <span className="text-xs text-dim">{t('interval.daysOfMonth')}</span>
              <TagInput value={rule.daysOfMonth} onChange={daysOfMonth => onChange({ daysOfMonth })} disabled={!canEdit} mono aria-label={t('interval.daysOfMonth')}
                placeholder={t('interval.daysOfMonthPlaceholder')} accept={w => /^-?\d{1,2}(:-?\d{1,2})?$/.test(w)} />
            </div>
            <div className="flex flex-col gap-1">
              <span className="text-xs text-dim">{t('interval.years')}</span>
              <TagInput value={rule.years} onChange={years => onChange({ years })} disabled={!canEdit} mono aria-label={t('interval.years')}
                placeholder={t('interval.yearsPlaceholder')} accept={w => /^\d{4}(:\d{4})?$/.test(w)} />
            </div>
          </div>
        </div>
      )}
    </div>
  );
}

function IntervalTry({ candidate, enabled }: { candidate: IntervalEntry; enabled: boolean }) {
  const { t } = useTranslation('alertpolicy');
  const [result, setResult] = useState<IntervalTryResult['intervals'][number] | null>(null);
  const [error, setError] = useState('');
  const [running, setRunning] = useState(false);
  const seq = useRef(0);
  const run = () => {
    if (!enabled) return;
    const n = ++seq.current;
    setRunning(true);
    setError('');
    tryIntervals(candidate, { days: 7 }).then(
      r => { if (n === seq.current) { setResult(r.intervals.find(i => i.name === candidate.name) ?? null); setRunning(false); } },
      (e: Error) => { if (n === seq.current) { setError(e.message); setResult(null); setRunning(false); } },
    );
  };
  const key = JSON.stringify(candidate);
  useEffect(() => { if (!enabled) return; const timer = setTimeout(run, result ? 350 : 0); return () => clearTimeout(timer); }, [key, enabled]); // eslint-disable-line react-hooks/exhaustive-deps
  return (
    <TryPanel running={running} onRun={run} error={error}
      inputs={<p className="m-0 text-xs text-dim">{t('interval.tryHint')}</p>}
      result={result && (
        <div className="flex flex-col gap-1.5 rounded-lg border border-line bg-panel/60 p-3 text-[13px]">
          <span className={cx('flex items-center gap-2', result.active ? 'text-accent-text' : 'text-muted')}>
            <span className={cx('size-2 rounded-full', result.active ? 'bg-accent' : 'bg-dim')} aria-hidden />{t(result.active ? 'interval.activeNow' : 'interval.inactiveNow')}
          </span>
          {result.upcoming.length === 0 && <span className="text-xs text-dim">{t('interval.noneSoon')}</span>}
          <ul className="m-0 flex list-none flex-col gap-0.5 p-0 text-xs text-muted">
            {result.upcoming.slice(0, 8).map((r, i) => <li key={i} className="ui-reveal" style={{ animationDelay: `${Math.min(i, 4) * 20}ms` }}><NextWindow range={r} zone={candidate.location ?? 'UTC'} /></li>)}
          </ul>
        </div>
      )} />
  );
}
