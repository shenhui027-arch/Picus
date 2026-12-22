import { ChevronDown, ChevronUp } from 'lucide-react';
import { useState } from 'react';
import { useTranslation } from 'react-i18next';
import { Badge, IconButton, Tooltip } from '../../ui';
import { useTimezone } from '../../lib/session';
import { tracePoint, useTraceSelection } from './traceSelection';
import { formatDuration } from './common';
import { durationPercentiles, durationScale, TraceScatter } from './TraceScatter';
import type { TraceSummary } from './tracesApi';

/**
 * What the listed traces look like together: how many, how many failed, the slowest, and each one's
 * duration over time. `truncated` says the search returned a part of what the time range holds: the
 * figures then describe that sample only, and say so. `traces` and `truncated` must come from the
 * same search result, so a result kept on screen while the next one loads keeps its own note.
 */
export function TraceOverview({ traces, truncated, dimmed, activeId, onActive, onSelect, onBrush, chartHeight, first }: {
  traces: TraceSummary[];
  truncated: boolean;
  dimmed?: boolean;
  activeId?: string | null;
  onActive?: (id: string | null) => void;
  onSelect: (id: string) => void;
  onBrush?: (start: number, end: number) => void;
  chartHeight?: number;
  /** The 1-based place of the first listed trace when the search has more than one page. */
  first?: number;
}) {
  const { t } = useTranslation('telemetry');
  const [collapsed, setCollapsed] = useState(false);
  const failed = traces.filter(trace => trace.error_count > 0).length;
  const pick = useTraceSelection();
  const timezone = useTimezone();
  const slowest = traces.reduce<TraceSummary | undefined>((best, trace) =>
    !best || trace.duration_ms > best.duration_ms ? trace : best, undefined);
  const selected = pick.items.some(item => item.key === slowest?.trace_id);
  const label = t(truncated ? 'traces.overview.slowestInSample' : 'traces.overview.slowest');
  const duration = slowest && <>{label} <b className="font-semibold tabular-nums text-fg">{formatDuration(slowest.duration_ms)}</b></>;
  const pct = durationPercentiles(traces);
  return (
    <section aria-label={t('traces.overview.chart')} className={`motion-base ui-reveal transition-opacity ${dimmed ? 'opacity-60' : ''}`}>
      <div className={`flex flex-wrap items-center gap-x-4 gap-y-1 px-4 py-2 text-[13px] text-muted ${collapsed ? '' : 'border-b border-panel-2'}`}>
        {truncated ? (
          <Tooltip content={t('traces.overview.sampleHint')} side="bottom">
            <span tabIndex={0} role="note" className="inline-flex cursor-default items-center gap-1.5 rounded text-warn outline-none focus-visible:ring-2 focus-visible:ring-accent">
              <span aria-hidden className="size-1.5 rounded-full bg-warn" />
              {t('traces.overview.sampleOnly', { count: traces.length })}
            </span>
          </Tooltip>
        ) : (
          first !== undefined && traces.length > 0 ? (
            <span><b className="font-semibold tabular-nums text-fg">{t('traces.overview.window', { from: first, to: first + traces.length - 1 })}</b> {t('traces.overview.traces')}</span>
          ) : (
            <span><b className="font-semibold tabular-nums text-fg">{traces.length}</b> {t('traces.overview.traces')}</span>
          )
        )}
        {failed > 0 && <Badge tone="bad">{t(truncated ? 'traces.overview.failedInSample' : 'traces.overview.failed', { count: failed })}</Badge>}
        {slowest && (pick.enabled && slowest.trace_id ? (
          <Tooltip content={t('traces.overview.pickSlowest', { trace: slowest.trace_id })}>
            <button type="button" aria-pressed={selected} disabled={dimmed}
              className="motion-fast -mx-1 rounded px-1 py-0.5 transition-colors hover:bg-panel-2 aria-pressed:bg-accent-soft aria-pressed:text-accent-fg"
              onClick={event => pick.select(tracePoint(slowest, label, timezone), event.shiftKey || selected)}
              onKeyDown={event => {
                if (event.key === 'Escape' && selected) { event.stopPropagation(); pick.clear(); }
              }}
              onContextMenu={event => {
                if (event.altKey && selected) {
                  event.preventDefault();
                  pick.select(tracePoint(slowest, label, timezone), true);
                }
              }}>
              {duration}
            </button>
          </Tooltip>
        ) : <span>{duration}</span>)}
        <span className="ml-auto flex flex-wrap items-center gap-3 text-xs text-dim">
          {!collapsed && durationScale(traces) === 'log' && <span className="ui-reveal">{t('traces.overview.logScale')}</span>}
          {!collapsed && pct && (
            <>
              <span className="inline-flex items-center gap-1.5 tabular-nums"><span aria-hidden className="h-0 w-3 border-t border-dashed border-warn" />{t('traces.overview.p95')} {formatDuration(pct.p95)}</span>
              <span className="inline-flex items-center gap-1.5 tabular-nums"><span aria-hidden className="h-0 w-3 border-t border-dashed border-bad" />{t('traces.overview.p99')} {formatDuration(pct.p99)}</span>
            </>
          )}
          {!collapsed && (
            <>
              <span className="inline-flex items-center gap-1.5"><span aria-hidden className="size-2 rounded-full bg-accent-fg/70" />{t('traces.filters.ok')}</span>
              <span className="inline-flex items-center gap-1.5"><span aria-hidden className="size-2 rounded-full bg-bad" />{t('traces.filters.error')}</span>
            </>
          )}
          <IconButton
            size="sm"
            label={t(collapsed ? 'traces.waterfall.expand' : 'traces.waterfall.collapse')}
            aria-expanded={!collapsed}
            onClick={() => setCollapsed(v => !v)}
          >
            {collapsed ? <ChevronDown size={14} aria-hidden /> : <ChevronUp size={14} aria-hidden />}
          </IconButton>
        </span>
      </div>
      {!collapsed && (
        <div inert={dimmed} className={`px-2 ${chartHeight !== undefined && chartHeight < 200 ? 'pb-1 pt-1.5' : 'pb-2 pt-3'}`}>
          <TraceScatter traces={traces} height={chartHeight} activeId={activeId} onActive={onActive} onSelect={onSelect} onBrush={onBrush} />
        </div>
      )}
    </section>
  );
}
