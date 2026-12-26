import { RotateCcw } from 'lucide-react';
import { createContext, useContext, useMemo, type ReactNode } from 'react';
import { useTranslation } from 'react-i18next';
import { formatClock } from '../../lib/format';
import { useTimezone } from '../../lib/session';
import { Tooltip } from '../../ui';
import { cx } from '../../ui/cx';
import { useRestartSummary, type RestartRecord } from './api';
import { reasonText } from './RestartsPanel';

/** What a mark says: how many restarts, whether one was abnormal, and the newest. */
export interface MarkData {
  count: number;
  abnormal: boolean;
  last: RestartRecord;
}

/** The marks of a list of records, newest first; null when there are none. A record stands for itself and the restarts it missed, as in the summary. */
export function markOf(records: RestartRecord[] | undefined): MarkData | null {
  if (!records || records.length === 0) return null;
  const count = records.reduce((sum, record) => sum + 1 + record.missed, 0);
  return { count, abnormal: records.some(record => record.abnormal), last: records[0] };
}

/** The one line that says how the last restart went: why, and when it went down and came back. */
function lastLine(record: RestartRecord, t: ReturnType<typeof useTranslation>['t'], timezone: string | undefined): string {
  const down = record.down_at ? formatClock(record.down_at, timezone, true) : t('row.downUnknown');
  const up = record.up_at ? formatClock(record.up_at, timezone, true) : t(record.gave_up ? 'row.notUp' : 'row.stillDown');
  return t('mark.last', { reason: reasonText(record, t), down, up });
}

/**
 * A quiet sign that something restarted lately: a small turn arrow and the count, amber when one
 * of them was abnormal. Hover tells the last one.
 */
export function RestartMark({ mark, days, className, variant = 'badge' }: {
  mark: MarkData | null;
  /** The window the mark covers; the last 24 hours when not given. */
  days?: number;
  className?: string;
  /** Canvas buttons own their hover and focus. They show the details in their existing tooltip. */
  variant?: 'badge' | 'inline' | 'details';
}) {
  // Marks sit inside pages that do not load this namespace: wait for it here rather than suspend the page.
  const { t, ready } = useTranslation('restarts', { useSuspense: false });
  const timezone = useTimezone();
  if (!mark || !ready) return null;
  const label = days ? t('mark.labelDays', { count: mark.count, days }) : t('mark.label', { count: mark.count });
  const last = lastLine(mark.last, t, timezone);
  const details = <><span className="block font-medium">{label}</span><span className="block text-muted">{last}</span></>;
  if (variant === 'details') return <span className="text-xs">{details}</span>;
  const inline = variant === 'inline';
  const badge = (
    <span
      tabIndex={inline ? undefined : 0}
      role="img"
      aria-label={`${label} · ${last}`}
      className={cx(
        'inline-flex shrink-0 items-center gap-0.5 font-semibold leading-none tabular-nums',
        inline ? 'text-[11px]' : 'ui-reveal h-4 rounded-full border px-1 text-[10px] outline-offset-2',
        mark.abnormal ? 'text-warn' : 'text-muted',
        !inline && (mark.abnormal ? 'border-warn/40 bg-warn-soft' : 'border-line-strong bg-panel-2'),
        className,
      )}
    >
      <RotateCcw size={9} strokeWidth={2.5} aria-hidden />
      {inline ? compactRestartCount(mark.count) : mark.count}
    </span>
  );
  return inline ? badge : <Tooltip content={details}>{badge}</Tooltip>;
}

/** Fixed-height nodes keep the exact count in the tooltip and the accessible name. */
export const compactRestartCount = (count: number) => count > 999 ? '999+' : String(count);

/** When a record last moved, in ms; 0 when neither time is known. */
const lastAt = (record: RestartRecord) => Date.parse(record.up_at ?? record.down_at ?? '') || 0;

/** The topology's marks by node id; empty outside the topology page. */
export const NodeMarks = createContext<ReadonlyMap<number, MarkData>>(new Map());

function combine(seen: MarkData | undefined, next: MarkData): MarkData {
  if (!seen) return next;
  return {
    count: seen.count + next.count,
    abnormal: seen.abnormal || next.abnormal,
    last: lastAt(next.last) > lastAt(seen.last) ? next.last : seen.last,
  };
}

/** Components can represent several nodes. Each node contributes once, regardless of its label. */
export function nodeMark(marks: ReadonlyMap<number, MarkData>, ids: readonly number[]): MarkData | null {
  if (!marks.size || !ids.length) return null;
  if (ids.length === 1) return marks.get(ids[0]) ?? null;
  let combined: MarkData | undefined;
  for (const id of new Set(ids)) {
    const mark = marks.get(id);
    if (mark) combined = combine(combined, mark);
  }
  return combined ?? null;
}

export function NodeRestartMark({ ids, variant }: { ids: readonly number[]; variant?: 'inline' | 'details' }) {
  const mark = nodeMark(useContext(NodeMarks), ids);
  return mark && <RestartMark mark={mark} variant={variant} />;
}

/** The last 24 hours' restarts folded onto the nodes they are linked to. */
function useNodeMarks(): Map<number, MarkData> {
  const query = useRestartSummary(24);
  const summary = query.isError ? undefined : query.data;
  return useMemo(() => {
    const marks = new Map<number, MarkData>();
    for (const object of summary?.objects ?? []) {
      if (object.node_id === null || object.count <= 0) continue;
      marks.set(object.node_id, combine(marks.get(object.node_id), {
        count: object.count,
        abnormal: object.abnormal > 0,
        last: object.last,
      }));
    }
    return marks;
  }, [summary]);
}

/** Hands the canvas below the restart marks of its nodes. */
export function RestartMarks({ children }: { children: ReactNode }) {
  return <NodeMarks.Provider value={useNodeMarks()}>{children}</NodeMarks.Provider>;
}
