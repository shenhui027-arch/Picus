import { RotateCcw } from 'lucide-react';
import { createContext, useMemo, type ReactNode } from 'react';
import { useTranslation } from 'react-i18next';
import { formatClock } from '../../lib/format';
import { Tooltip } from '../../ui';
import { cx } from '../../ui/cx';
import { useTimezone } from '../incidents/time';
import { useRestartSummary, type RestartRecord } from './api';
import { reasonText } from './RestartsPanel';

/** What a mark says: how many restarts, whether one was abnormal, and the newest. */
export interface MarkData {
  count: number;
  abnormal: boolean;
  last: RestartRecord;
}

/** The marks of a list of records, newest first; null when there are none. */
export function markOf(records: RestartRecord[] | undefined): MarkData | null {
  if (!records || records.length === 0) return null;
  return { count: records.length, abnormal: records.some(record => record.abnormal), last: records[0] };
}

/** The one line that says how the last restart went: why, and when it went down and came back. */
function lastLine(record: RestartRecord, t: ReturnType<typeof useTranslation>['t'], timezone: string | undefined): string {
  const time = (value: string | null) => (value ? formatClock(value, timezone, true) : '?');
  return t('mark.last', { reason: reasonText(record, t), down: time(record.down_at), up: record.up_at ? time(record.up_at) : t('row.notUp') });
}

/**
 * A quiet sign that something restarted lately: a small turn arrow and the count, amber when one
 * of them was abnormal. Hover tells the last one.
 */
export function RestartMark({ mark, days, className }: { mark: MarkData | null; /** The window the mark covers; the last 24 hours when not given. */ days?: number; className?: string }) {
  const { t } = useTranslation('restarts');
  const timezone = useTimezone();
  if (!mark) return null;
  const label = days ? t('mark.labelDays', { count: mark.count, days }) : t('mark.label', { count: mark.count });
  const last = lastLine(mark.last, t, timezone);
  return (
    <Tooltip content={<><span className="block font-medium">{label}</span><span className="block text-muted">{last}</span></>}>
      <span
        tabIndex={0}
        aria-label={`${label} · ${last}`}
        className={cx(
          'ui-reveal inline-flex h-4 shrink-0 items-center gap-0.5 rounded-full border px-1 text-[10px] font-semibold leading-none tabular-nums outline-offset-2',
          mark.abnormal ? 'border-warn/40 bg-warn-soft text-warn' : 'border-line-strong bg-panel-2 text-muted',
          className,
        )}
      >
        <RotateCcw size={9} strokeWidth={2.5} aria-hidden />
        {mark.count}
      </span>
    </Tooltip>
  );
}

/** The topology's marks by node id; empty outside the topology page. */
export const NodeMarks = createContext<Map<number, MarkData>>(new Map());

/** The last 24 hours' restarts folded onto the nodes they are linked to. */
export function useNodeMarks(): Map<number, MarkData> {
  const summary = useRestartSummary(24).data;
  return useMemo(() => {
    const marks = new Map<number, MarkData>();
    for (const object of summary?.objects ?? []) {
      if (object.node_id === null) continue;
      const seen = marks.get(object.node_id);
      const newer = !seen || (object.last.up_at ?? object.last.down_at ?? '') > (seen.last.up_at ?? seen.last.down_at ?? '');
      marks.set(object.node_id, {
        count: (seen?.count ?? 0) + object.count,
        abnormal: (seen?.abnormal ?? false) || object.abnormal > 0,
        last: newer ? object.last : seen.last,
      });
    }
    return marks;
  }, [summary]);
}

/** Hands the canvas below the restart marks of its nodes. */
export function RestartMarks({ children }: { children: ReactNode }) {
  return <NodeMarks.Provider value={useNodeMarks()}>{children}</NodeMarks.Provider>;
}
