import { CheckCircle2, Circle, Plus, Sparkles, Trash2 } from 'lucide-react';
import { useState, type ReactNode } from 'react';
import { useTranslation } from 'react-i18next';
import { Link } from 'react-router';
import { formatDateTime, formatDuration } from '../../lib/format';
import {
  Badge,
  Button,
  IconButton,
  Input,
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
  Textarea,
  useLeaving,
  type Tone,
} from '../../ui';
import { cx } from '../../ui/cx';
import { StatusBadge, useActionName } from '../actions/parts';
import type { RequestStatus } from '../actions/api';
import { formatTime } from '../incidents/time';
import { isActionItemOverdue } from '../reports/blocks/postmortemTables';
import { RunStatusBadge } from '../workflows/parts';
import type { RunStatus } from '../workflows/api';
import {
  ACTION_ITEM_TYPES,
  TIMELINE_PHASES,
  type ActionItem,
  type ActionItemType,
  type PostmortemStatus,
  type PostmortemView,
  type TimelineItem,
  type TimelinePhase,
} from './api';
import { fromFieldValue, toFieldValue } from './zone';

/** Draft or confirmed. `named` says it is the postmortem's state, for places outside the postmortem (the incident list). */
export function PostmortemBadge({ status, named }: { status: PostmortemStatus; named?: boolean }) {
  const { t } = useTranslation('postmortem');
  return <Badge tone={status === 'confirmed' ? 'ok' : 'neutral'}>{t(named ? `mark.${status}` : `status.${status}`)}</Badge>;
}

/** Text that came from AI and is waiting for a person. */
export function AiMark() {
  const { t } = useTranslation('postmortem');
  return (
    <span className="chat-pop inline-flex">
      <Badge tone="accent"><Sparkles size={11} aria-hidden className="-mt-px mr-1 inline" />{t('aiMark')}</Badge>
    </span>
  );
}

/** One part of the document: a heading with its marks and actions, then the content. */
export function Section({ title, extra, children, className }: { title: string; extra?: ReactNode; children: ReactNode; className?: string }) {
  return (
    <section className={cx('flex flex-col gap-2 border-t border-panel-2 px-5 py-4 first:border-t-0', className)}>
      <div className="flex min-h-6 flex-wrap items-center gap-2">
        <h3 className="text-[13px] font-semibold text-muted">{title}</h3>
        {extra}
      </div>
      {children}
    </section>
  );
}

/** A paragraph as written, or the dash every page uses for a value that is not there. */
export function ReadText({ text }: { text: string }) {
  if (!text.trim()) return <p className="m-0 text-[13px] text-dim">—</p>;
  return <p className="m-0 whitespace-pre-wrap break-words text-sm leading-6">{text}</p>;
}

/** A long-text field that grows with its content. */
export function LongText({ value, onChange, label, maxLength, disabled }: { value: string; onChange: (value: string) => void; label: string; maxLength: number; disabled?: boolean }) {
  return (
    <Textarea
      aria-label={label} value={value} maxLength={maxLength} disabled={disabled} rows={3}
      onChange={event => onChange(event.target.value)}
      className="min-h-[76px] resize-y text-sm leading-6 [field-sizing:content]"
    />
  );
}

export type Keyed<T> = T & { key: number };

const NONE = '__none__';

const PHASE_TONE: Record<TimelinePhase, Tone> = {
  onset: 'warn',
  detect: 'bad',
  diagnose: 'accent',
  mitigate: 'info',
  recover: 'ok',
  review: 'neutral',
};

const byTime = (a: { at: string }, b: { at: string }) => new Date(a.at).getTime() - new Date(b.at).getTime();

/** The timeline, oldest first: each line's text and phase can be changed or the line removed, and new lines added with their time. */
export function TimelineEditor({ items, onChange, editable, timezone, fresh, newKey }: {
  items: Keyed<TimelineItem>[];
  /** Takes a change to apply to the latest rows, so a removal that lands after its animation does not undo other edits. */
  onChange: (update: (items: Keyed<TimelineItem>[]) => Keyed<TimelineItem>[]) => void;
  editable: boolean;
  timezone: string | undefined;
  /** Rows added since the page opened: only those animate in. */
  fresh: Set<number>;
  newKey: () => number;
}) {
  const { t } = useTranslation('postmortem');
  const zone = timezone ?? Intl.DateTimeFormat().resolvedOptions().timeZone;
  const leaving = useLeaving();
  const [when, setWhen] = useState(() => toFieldValue(Date.now(), zone));
  const [phase, setPhase] = useState<TimelinePhase | ''>('');
  const [text, setText] = useState('');
  const sorted = [...items].sort(byTime).filter(item => !leaving.isHidden(item.key));
  const at = fromFieldValue(when, zone);
  const add = () => {
    if (!at || !text.trim()) return;
    const key = newKey();
    fresh.add(key);
    onChange(current => [...current, { key, at, text: text.trim(), ...(phase ? { phase } : {}) }]);
    setText('');
    setPhase('');
  };
  const patch = (key: number, change: Partial<TimelineItem>) =>
    onChange(current => current.map(item => (item.key === key ? { ...item, ...change } : item)));
  const times = sorted.map(item => formatTime(item.at, timezone));
  const timeWidth = times.some(time => time.length > 5) ? 'w-[84px]' : 'w-11';

  return (
    <div className="flex flex-col">
      {sorted.length === 0 && !editable && <p className="m-0 text-[13px] text-dim">{t('timeline.empty')}</p>}
      <ol className="m-0 flex list-none flex-col p-0 text-[13px] leading-5">
        {sorted.map((item, index) => {
          const row = leaving.rowProps(item.key);
          return (
            <li
              key={item.key} {...row}
              className={cx('group flex items-start gap-2.5 border-t border-panel-2 py-1.5 first:border-t-0', fresh.has(item.key) && 'ui-reveal', row.className)}
            >
              <time dateTime={item.at} title={formatDateTime(item.at, timezone)} className={`${timeWidth} shrink-0 pt-1.5 tabular-nums text-dim`}>{times[index]}</time>
              {item.omitted ? (
                <span className="min-w-0 flex-1 pt-1.5 text-dim">{t('timeline.omitted', { count: item.omitted })}</span>
              ) : editable ? (
                <>
                  <Select
                    value={item.phase || NONE}
                    onValueChange={val => patch(item.key, { phase: val === NONE ? '' : (val as TimelinePhase) })}
                  >
                    <SelectTrigger
                      aria-label={t('timeline.phase')}
                      className="h-7 w-[92px] shrink-0 border-transparent bg-transparent px-2 text-xs hover:border-line-strong"
                    >
                      <SelectValue />
                    </SelectTrigger>
                    <SelectContent>
                      <SelectItem value={NONE}>{t('phases.none')}</SelectItem>
                      {TIMELINE_PHASES.map(p => (
                        <SelectItem key={p} value={p}>{t(`phases.${p}`)}</SelectItem>
                      ))}
                    </SelectContent>
                  </Select>
                  {item.actor && <span className="shrink-0 pt-1.5 text-muted">{item.actor}</span>}
                  <Input
                    value={item.text} maxLength={500} aria-label={t('timeline.textOf', { time: times[index] })} aria-invalid={item.text.trim() ? undefined : true}
                    onChange={event => patch(item.key, { text: event.target.value })}
                    className="flex-1 border-transparent bg-transparent hover:border-line-strong"
                  />
                  <IconButton
                    label={t('timeline.remove')} tone="danger"
                    className="mt-0.5 opacity-0 group-focus-within:opacity-100 group-hover:opacity-100"
                    onClick={() => leaving.leave(item.key, () => onChange(current => current.filter(other => other.key !== item.key)))}
                  >
                    <Trash2 size={14} aria-hidden />
                  </IconButton>
                </>
              ) : (
                <span className="min-w-0 flex-1 whitespace-pre-wrap break-words pt-1.5">
                  {item.phase && (
                    <span className="mr-1.5 inline-flex align-middle">
                      <Badge tone={PHASE_TONE[item.phase as TimelinePhase] ?? 'neutral'}>{t(`phases.${item.phase}`)}</Badge>
                    </span>
                  )}
                  {item.actor && <span className="mr-1.5 text-muted">{item.actor}</span>}
                  {item.text}
                  {item.truncated && <span className="ml-1 text-dim">{t('timeline.truncated')}</span>}
                </span>
              )}
            </li>
          );
        })}
      </ol>
      {editable && (
        <form
          className="mt-2 flex flex-wrap items-center gap-2"
          onSubmit={event => { event.preventDefault(); add(); }}
        >
          <Input type="datetime-local" aria-label={t('timeline.newTime')} value={when} onChange={event => setWhen(event.target.value)} aria-invalid={at ? undefined : true} className="flex-none basis-[196px] tabular-nums" />
          <Select value={phase || NONE} onValueChange={val => setPhase(val === NONE ? '' : (val as TimelinePhase))}>
            <SelectTrigger aria-label={t('timeline.phase')} className="w-[100px] flex-none">
              <SelectValue />
            </SelectTrigger>
            <SelectContent>
              <SelectItem value={NONE}>{t('phases.none')}</SelectItem>
              {TIMELINE_PHASES.map(p => (
                <SelectItem key={p} value={p}>{t(`phases.${p}`)}</SelectItem>
              ))}
            </SelectContent>
          </Select>
          <Input aria-label={t('timeline.newText')} placeholder={t('timeline.newText')} value={text} maxLength={500} onChange={event => setText(event.target.value)} className="min-w-[180px] flex-1" />
          <Button type="submit" size="sm" disabled={!at || !text.trim()}><Plus size={14} aria-hidden />{t('timeline.add')}</Button>
        </form>
      )}
      <p className="m-0 mt-1.5 text-xs text-dim">{t('timeline.onsetHint')}</p>
    </div>
  );
}

/** Follow-up work: a line, type, who owns it, due date, and whether it is done. */
export function ActionItemsEditor({ items, onChange, editable, timezone, fresh, newKey }: {
  items: Keyed<ActionItem>[];
  onChange: (update: (items: Keyed<ActionItem>[]) => Keyed<ActionItem>[]) => void;
  editable: boolean;
  timezone?: string;
  fresh: Set<number>;
  newKey: () => number;
}) {
  const { t } = useTranslation('postmortem');
  const leaving = useLeaving();
  const shown = items.filter(item => !leaving.isHidden(item.key));
  const set = (key: number, change: Partial<ActionItem>) => onChange(current => current.map(item => (item.key === key ? { ...item, ...change } : item)));
  const add = () => {
    const key = newKey();
    fresh.add(key);
    onChange(current => [...current, { key, text: '', type: '', owner: '', due: '', status: 'open' }]);
    // The new row's text box takes the focus once it is on screen.
    requestAnimationFrame(() => document.querySelector<HTMLInputElement>(`[data-item="${key}"]`)?.focus());
  };

  if (!editable && shown.length === 0) return <p className="m-0 text-[13px] text-dim">{t('items.empty')}</p>;
  return (
    <div className="flex flex-col gap-1">
      <ul className="m-0 flex list-none flex-col p-0">
        {shown.map(item => {
          const done = item.status === 'done';
          const overdue = isActionItemOverdue(item.due, item.status, timezone);
          const row = leaving.rowProps(item.key);
          const missingText = !item.text.trim() && Boolean(item.owner.trim() || item.type || item.due?.trim());
          const toggle = (
            <button
              type="button" aria-pressed={done} disabled={!editable} aria-label={done ? t('items.reopen') : t('items.markDone')}
              onClick={() => set(item.key, { status: done ? 'open' : 'done' })}
              className={cx('motion-fast grid size-7 shrink-0 place-items-center rounded-md transition-[color,transform] active:scale-90 disabled:cursor-default', done ? 'text-ok' : 'text-dim hover:text-fg')}
            >
              {done ? <CheckCircle2 key="done" size={16} aria-hidden className="chat-pop" /> : <Circle size={16} aria-hidden />}
            </button>
          );
          return (
            <li key={item.key} {...row} className={cx('group flex flex-wrap items-center gap-2 py-1', fresh.has(item.key) && 'ui-reveal', row.className)}>
              {toggle}
              {editable ? (
                <>
                  <Select
                    value={item.type || NONE}
                    onValueChange={val => set(item.key, { type: val === NONE ? '' : (val as ActionItemType) })}
                  >
                    <SelectTrigger
                      aria-label={t('items.type')}
                      className="h-8 w-[108px] flex-none border-transparent bg-transparent px-2 text-xs hover:border-line-strong"
                    >
                      <SelectValue />
                    </SelectTrigger>
                    <SelectContent>
                      <SelectItem value={NONE}>{t('items.noType')}</SelectItem>
                      {ACTION_ITEM_TYPES.map(tp => (
                        <SelectItem key={tp} value={tp}>{t(`items.types.${tp}`)}</SelectItem>
                      ))}
                    </SelectContent>
                  </Select>
                  <Input
                    data-item={item.key} value={item.text} maxLength={500} aria-label={t('items.text')} placeholder={t('items.text')}
                    aria-invalid={missingText ? true : undefined}
                    onChange={event => set(item.key, { text: event.target.value })}
                    className={cx('min-w-[180px] flex-1 border-transparent bg-transparent hover:border-line-strong', done && 'text-muted line-through')}
                  />
                  <Input
                    value={item.owner} maxLength={100} aria-label={t('items.owner')} placeholder={t('items.owner')}
                    onChange={event => set(item.key, { owner: event.target.value })}
                    className="w-28 flex-none border-transparent bg-transparent hover:border-line-strong"
                  />
                  <Input
                    type="date"
                    value={item.due ?? ''}
                    aria-label={t('items.due')}
                    onChange={event => set(item.key, { due: event.target.value })}
                    className="w-[138px] flex-none border-transparent bg-transparent tabular-nums hover:border-line-strong"
                  />
                  {overdue && <Badge tone="bad">{t('items.overdue')}</Badge>}
                  <IconButton
                    label={t('items.remove')} tone="danger" className="opacity-0 group-focus-within:opacity-100 group-hover:opacity-100"
                    onClick={() => leaving.leave(item.key, () => onChange(current => current.filter(other => other.key !== item.key)))}
                  >
                    <Trash2 size={14} aria-hidden />
                  </IconButton>
                </>
              ) : (
                <>
                  <Badge tone="neutral">{item.type ? t(`items.types.${item.type}`) : t('items.noType')}</Badge>
                  <span className={cx('min-w-0 flex-1 break-words text-[13px]', done && 'text-muted line-through')}>{item.text}</span>
                  {item.owner && <span className="shrink-0 text-xs text-muted">{item.owner}</span>}
                  {item.due && <span className="shrink-0 text-xs tabular-nums text-dim">{item.due}</span>}
                  {overdue && <Badge tone="bad">{t('items.overdue')}</Badge>}
                </>
              )}
            </li>
          );
        })}
      </ul>
      {editable && (
        <Button variant="ghost" size="sm" className="self-start" onClick={add}><Plus size={14} aria-hidden />{t('items.add')}</Button>
      )}
    </div>
  );
}

/** Start, end and event-scoped durations (total duration, time to detect, time to recover). */
export function ImpactFacts({
  impact,
  durations,
  timezone,
}: {
  impact: PostmortemView['impact'];
  durations?: PostmortemView['durations'];
  timezone: string | undefined;
}) {
  const { t } = useTranslation('postmortem');
  const when = (iso: string | null) =>
    iso ? (
      <time dateTime={iso}>{formatDateTime(iso, timezone, { dateStyle: 'medium', timeStyle: 'short' })}</time>
    ) : (
      <span className="text-dim">—</span>
    );
  const totalSeconds = durations ? durations.duration_seconds : impact.duration_seconds;
  const detectSeconds = durations ? durations.detect_seconds : null;
  const recoverSeconds = durations ? durations.recover_seconds : null;
  const durationOrigin =
    durations?.duration_from === 'onset'
      ? t('durations.fromOnset')
      : durations?.duration_from === 'detected'
        ? t('durations.fromDetected')
        : '';

  return (
    <dl className="m-0 grid grid-cols-[max-content_minmax(0,1fr)] gap-x-5 gap-y-1.5 text-[13px]">
      <dt className="text-muted">{t('impact.started')}</dt>
      <dd className="m-0 tabular-nums">{when(impact.started_at || null)}</dd>
      <dt className="text-muted">{t('impact.ended')}</dt>
      <dd className="m-0 tabular-nums">{when(impact.ended_at)}</dd>
      <dt className="text-muted">{t('durations.duration')}</dt>
      <dd className="m-0 tabular-nums">
        {totalSeconds === null ? (
          <span className="text-dim">{t('durations.unavailable')}</span>
        ) : (
          <span>
            {formatDuration(totalSeconds * 1000)}
            {durationOrigin && <span className="ml-1.5 text-xs text-dim">{durationOrigin}</span>}
          </span>
        )}
      </dd>
      <dt className="text-muted">{t('durations.detect')}</dt>
      <dd className="m-0 tabular-nums">
        {detectSeconds === null ? (
          <span className="text-dim">{t('durations.unavailable')}</span>
        ) : (
          formatDuration(detectSeconds * 1000)
        )}
      </dd>
      <dt className="text-muted">{t('durations.recover')}</dt>
      <dd className="m-0 tabular-nums">
        {recoverSeconds === null ? (
          <span className="text-dim">{t('durations.unavailable')}</span>
        ) : (
          formatDuration(recoverSeconds * 1000)
        )}
      </dd>
    </dl>
  );
}

const rowLink = 'motion-fast -mx-2 flex items-center gap-2.5 rounded-md px-2 py-1.5 text-[13px] transition-colors hover:bg-panel-2';

/** What was done about the incident: approval requests and workflow runs, each opening its own page. */
export function Disposal({ disposal, timezone }: { disposal: PostmortemView['disposal']; timezone: string | undefined }) {
  const { t } = useTranslation('postmortem');
  const actionName = useActionName();
  const actions = disposal.actions ?? [];
  const runs = disposal.workflow_runs ?? [];
  if (actions.length === 0 && runs.length === 0) return <p className="m-0 text-[13px] text-dim">{t('disposal.empty')}</p>;
  return (
    <ul className="m-0 flex list-none flex-col p-0">
      {actions.map(action => (
        <li key={`a${action.id}`}>
          <Link to={`/approvals?scope=all&id=${action.id}`} className={rowLink}>
            <StatusBadge status={action.status as RequestStatus} action={action.action} />
            <span className="min-w-0 flex-1 truncate">{actionName(action.action)}{action.device_name && <span className="text-muted"> · {action.device_name}</span>}</span>
            <time dateTime={action.created_at} className="shrink-0 text-xs tabular-nums text-dim">{formatTime(action.created_at, timezone)}</time>
          </Link>
        </li>
      ))}
      {runs.map(run => (
        <li key={`r${run.id}`}>
          <Link to={`/workflows/${run.workflow_id}/runs/${run.id}`} className={rowLink}>
            <RunStatusBadge status={run.status as RunStatus} />
            <span className="min-w-0 flex-1 truncate">{run.workflow_name || t('disposal.run', { id: run.id })}</span>
            <time dateTime={run.created_at} className="shrink-0 text-xs tabular-nums text-dim">{formatTime(run.created_at, timezone)}</time>
          </Link>
        </li>
      ))}
    </ul>
  );
}
