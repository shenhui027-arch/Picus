import { useMemo, type MouseEvent } from 'react';
import { GitCompareArrows } from 'lucide-react';
import { useTranslation } from 'react-i18next';
import { Badge, Tooltip } from '../../ui';
import { formatDuration, formatTime } from './common';
import { tracePoint, useTraceSelection } from './traceSelection';
import type { TraceSummary } from './tracesApi';

/** The list's columns, one row a trace: start, entry with its failures, the services it called, spans, the duration bar, the duration, the compare button. */
const wideCols = 'grid-cols-[minmax(0,1fr)_auto] md:grid-cols-[64px_minmax(0,1.3fr)_minmax(0,1fr)_48px_minmax(100px,200px)_76px_24px]';

export function TraceListHeader() {
  const { t } = useTranslation('telemetry');
  return (
    <div aria-hidden className={`hidden gap-x-4 border-b border-panel-2 px-4 py-1.5 text-[11px] font-medium text-dim md:grid ${wideCols}`}>
      <span>{t('traces.list.startTime')}</span>
      <span>{t('traces.list.entry')}</span>
      <span>{t('traces.list.calls')}</span>
      <span className="text-right">{t('traces.list.spans')}</span>
      <span />
      <span className="text-right">{t('traces.list.duration')}</span>
      <span />
    </div>
  );
}

/** Rows shaped like the list's own, standing in for it on first load. */
export function TraceListSkeleton() {
  const { t } = useTranslation();
  return (
    <div role="status" aria-label={t('loading')} className="divide-y divide-panel-2">
      {Array.from({ length: 12 }, (_, n) => (
        <div key={n} className={`grid min-h-9 items-center gap-x-4 px-4 py-1.5 ${wideCols}`}>
          <span className="ui-skeleton hidden h-3 w-12 rounded md:block" />
          <span className="ui-skeleton h-3.5 rounded" style={{ width: `${42 + ((n * 19) % 40)}%` }} />
          <span className="ui-skeleton hidden h-3 rounded md:block" style={{ width: `${30 + ((n * 23) % 50)}%` }} />
          <span className="ui-skeleton hidden h-3 w-6 justify-self-end rounded md:block" />
          <span className="ui-skeleton hidden h-1.5 rounded-full md:block" style={{ width: `${24 + ((n * 37) % 60)}%` }} />
          <span className="ui-skeleton h-3.5 w-12 justify-self-end rounded" />
          <span className="hidden md:block" />
        </div>
      ))}
    </div>
  );
}

interface TraceListRowsProps {
  traces: TraceSummary[];
  currentId: string | null;
  hoveredId: string | null;
  compareBaseline: TraceSummary | null;
  refreshing: boolean;
  timeZone?: string;
  onHover: (id: string | null) => void;
  onSelect: (id: string) => void;
  onStartCompare: (trace: TraceSummary) => void;
}

export function TraceListRows({
  traces, currentId, hoveredId, compareBaseline, refreshing, timeZone, onHover, onSelect, onStartCompare,
}: TraceListRowsProps) {
  const { t } = useTranslation('telemetry');
  const pick = useTraceSelection();
  const picked = useMemo(() => new Set(pick.items.map(item => item.key)), [pick.items]);
  const maxItemDuration = useMemo(() => Math.max(1, ...traces.map(trace => trace.duration_ms)), [traces]);

  return traces.map(trace => {
    const selected = trace.trace_id === currentId;
    const err = trace.error_count > 0;
    const pct = Math.min(100, Math.max(4, (trace.duration_ms / maxItemDuration) * 100));
    const isBase = compareBaseline?.trace_id === trace.trace_id;
    const called = (trace.services ?? []).filter(name => name !== trace.root_service);
    const root = trace.root_service || trace.root_name ? `${trace.root_service} · ${trace.root_name}` : t('traces.list.rootPending');
    const canPick = pick.enabled && !!trace.trace_id;
    const checked = picked.has(trace.trace_id);
    const toggle = () => {
      if (!refreshing) pick.select(tracePoint(trace, t('traces.title'), timeZone), true);
    };
    const rowHandlers = {
      onClick: (event: MouseEvent) => {
        if (event.shiftKey && canPick) toggle();
        else onSelect(trace.trace_id);
      },
      onContextMenu: (event: MouseEvent) => {
        if (!event.altKey || !checked) return;
        event.preventDefault();
        toggle();
      },
      onMouseEnter: () => onHover(trace.trace_id),
      onMouseLeave: () => onHover(null),
    };
    const state = `${checked ? 'bg-accent-soft' : selected ? 'bg-selected' : hoveredId === trace.trace_id ? 'bg-panel-2/70' : ''} ${isBase ? 'ring-1 ring-inset ring-accent-fg' : ''}`;
    const compare = (
      <Tooltip content={compareBaseline ? t('traces.compare.withThis') : t('traces.compare.pickFirst')}>
        <button
          type="button"
          onClick={e => {
            e.stopPropagation();
            onStartCompare(trace);
          }}
          aria-label={t('traces.compare.action')}
          className={`-my-1 rounded p-1 transition-opacity hover:bg-panel-2 hover:text-fg ${
            isBase ? 'opacity-100 text-accent-fg' : 'opacity-0 group-hover:opacity-100 focus-visible:opacity-100'
          }`}
        >
          <GitCompareArrows size={12} aria-hidden />
        </button>
      </Tooltip>
    );
    const bar = <div className={`h-full rounded-full ${err ? 'bg-bad' : 'bg-accent-fg/70'}`} style={{ width: `${pct}%` }} />;
    const calledCell = called.length > 0 ? (
      <Tooltip content={called.join(', ')}>
        <span className="hidden min-w-0 truncate font-mono text-[11px] text-dim md:block">
          {called.join(', ')}
        </span>
      </Tooltip>
    ) : (
      <span className="hidden min-w-0 truncate font-mono text-[11px] text-dim md:block">—</span>
    );
    return (
      <li key={trace.trace_id} aria-selected={selected}>
        <div {...rowHandlers} className={`motion-fast group relative grid min-h-9 cursor-pointer items-center gap-x-4 px-4 py-1.5 transition-colors hover:bg-panel-2/70 ${wideCols} ${state}`}>
          <span className="hidden text-[11px] tabular-nums text-dim md:block">{formatTime(trace.start, timeZone, 'time')}</span>
          <span className="flex min-w-0 items-center gap-2">
            {canPick && <label className="-m-1 flex size-6 shrink-0 cursor-pointer items-center justify-center" onClick={event => event.stopPropagation()}>
              <input type="checkbox" checked={checked} disabled={refreshing} onChange={toggle}
                aria-label={`${t('traces.title')} · ${trace.trace_id}`}
                className="size-4 cursor-pointer accent-accent-fg disabled:cursor-default" />
            </label>}
            <Tooltip content={canPick ? <>{root}<br />{t('traces.overview.pickPoint')}</> : root}>
              <button
                type="button"
                aria-keyshortcuts={canPick ? 'Shift+Enter Shift+Space' : undefined}
                onKeyDown={event => {
                  if (!canPick || !event.shiftKey || (event.key !== 'Enter' && event.key !== ' ')) return;
                  event.preventDefault();
                  if (!event.repeat) toggle();
                }}
                className="min-w-0 truncate text-left font-mono text-xs font-semibold text-fg transition-colors hover:text-accent-fg"
              >
                {root}
              </button>
            </Tooltip>
            {err && <Badge tone="bad">{t('traces.list.failures', { count: trace.error_count })}</Badge>}
          </span>
          {calledCell}
          <span className="hidden text-right text-[11px] tabular-nums text-dim md:block">{trace.span_count}</span>
          <div aria-hidden className="hidden h-1.5 overflow-hidden rounded-full bg-panel-2 md:block">{bar}</div>
          <span className={`text-right font-mono text-xs font-semibold tabular-nums ${err ? 'text-bad' : 'text-fg'}`}>{formatDuration(trace.duration_ms)}</span>
          <span className="hidden justify-end md:flex">{compare}</span>
        </div>
      </li>
    );
  });
}
