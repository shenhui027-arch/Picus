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
export function RestartMark({ mark, days, className }: { mark: MarkData | null; /** The window the mark covers; the last 24 hours when not given. */ days?: number; className?: string }) {
  // Marks sit inside pages that do not load this namespace: wait for it here rather than suspend the page.
  const { t, ready } = useTranslation('restarts', { useSuspense: false });
  const timezone = useTimezone();
  if (!mark || !ready) return null;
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

/** When a record last moved, in ms; 0 when neither time is known. */
const lastAt = (record: RestartRecord) => Date.parse(record.up_at ?? record.down_at ?? '') || 0;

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
      const newer = !seen || lastAt(object.last) > lastAt(seen.last);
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
