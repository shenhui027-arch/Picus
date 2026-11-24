import { Fragment, useMemo, useState } from 'react';
import { Tooltip } from '../../ui';
import { cx } from '../../ui/cx';

// Literal class names so Tailwind can see them; services cycle through the six series colors.
const seriesBackgrounds = [
  'bg-series-1',
  'bg-series-2',
  'bg-series-3',
  'bg-series-4',
  'bg-series-5',
  'bg-series-6',
];

const MAX_ROWS = 500;
const MAX_VISUAL_DEPTH = 10;

export interface TraceWaterfallSpan {
  key?: string;
  span_id: string;
  parent_id?: string;
  service: string;
  name: string;
  kind?: string;
  start: number;
  duration_ms: number;
  status: string;
  status_message?: string;
  attributes?: Record<string, unknown>;
  highlight?: boolean;
}

export interface OrderedWaterfallRow<T extends TraceWaterfallSpan> {
  key: string;
  span: T;
  depth: number;
}

/**
 * Orders spans depth-first by parent/child links, siblings by start time. Handles shared Zipkin
 * `span_id`s (attaching children to the first span with that id), self-references, parent cycles,
 * and arbitrarily deep chains via an explicit stack so malformed traces never drop spans or
 * overflow the call stack.
 */
export function waterfallRows<T extends TraceWaterfallSpan>(spans: T[]): OrderedWaterfallRow<T>[] {
  const firstById = new Map<string, number>();
  for (let i = 0; i < spans.length; i += 1) {
    if (spans[i].span_id && !firstById.has(spans[i].span_id)) firstById.set(spans[i].span_id, i);
  }

  const children = new Map<number, number[]>();
  const roots: number[] = [];
  for (let i = 0; i < spans.length; i += 1) {
    const parentId = spans[i].parent_id;
    const parentIdx = parentId ? firstById.get(parentId) : undefined;
    if (parentIdx !== undefined && parentIdx !== i) {
      const siblings = children.get(parentIdx);
      if (siblings) siblings.push(i);
      else children.set(parentIdx, [i]);
    } else {
      roots.push(i);
    }
  }

  const byStart = (a: number, b: number) => spans[a].start - spans[b].start || a - b;
  const visited = new Uint8Array(spans.length);
  const rows: OrderedWaterfallRow<T>[] = [];
  const stack: { idx: number; depth: number }[] = [];

  const traverse = (startIndices: number[]) => {
    const sorted = [...startIndices].sort(byStart);
    for (let i = sorted.length - 1; i >= 0; i -= 1) {
      stack.push({ idx: sorted[i], depth: 0 });
    }
    while (stack.length > 0) {
      const { idx, depth } = stack.pop()!;
      if (visited[idx]) continue;
      visited[idx] = 1;
      const span = spans[idx];
      rows.push({ key: span.key ?? `${idx}-${span.span_id}`, span, depth });
      const kids = children.get(idx);
      if (kids && kids.length > 0) {
        kids.sort(byStart);
        for (let i = kids.length - 1; i >= 0; i -= 1) {
          if (!visited[kids[i]]) stack.push({ idx: kids[i], depth: depth + 1 });
        }
      }
    }
  };

  traverse(roots);
  const remaining: number[] = [];
  for (let i = 0; i < spans.length; i += 1) {
    if (!visited[i]) remaining.push(i);
  }
  remaining.sort(byStart);
  for (const idx of remaining) {
    if (!visited[idx]) traverse([idx]);
  }
  return rows;
}

/** Where to write a bar's duration so it stays readable: inside a wide bar, else on the side with room. */
function durationLabelPosition(left: number, width: number): { className: string; style: { left?: string; right?: string } } {
  if (width > 50) return { className: 'font-semibold text-bg', style: { left: `${left + 1}%` } };
  if (left + width > 78) return { className: 'text-muted', style: { right: `${100 - left + 0.8}%` } };
  return { className: 'text-muted', style: { left: `${left + width + 0.8}%` } };
}

export interface TraceWaterfallProps {
  spans: TraceWaterfallSpan[];
  startTime: number;
  totalDurationMs: number;
  flat?: boolean;
  operationHeader: string;
  formatSpanDuration: (ms: number) => string;
  truncatedMessage?: string;
  emptyDetailsLabel?: string;
  compact?: boolean;
  /** Render ticks `[0, 0.25, 0.5, 0.75, 1]` when true, `[0, 0.5, 1]` otherwise. */
  detailedTicks?: boolean;
  maxAttributes?: number;
}

export function TraceWaterfall({
  spans,
  startTime,
  totalDurationMs,
  flat = false,
  operationHeader,
  formatSpanDuration,
  truncatedMessage,
  emptyDetailsLabel,
  compact = false,
  detailedTicks = false,
  maxAttributes,
}: TraceWaterfallProps) {
  const [expanded, setExpanded] = useState<ReadonlySet<string>>(new Set());

  const rows = useMemo(
    () =>
      flat
        ? spans.map((span, idx) => ({ key: span.key ?? `${idx}-${span.span_id}`, span, depth: 0 }))
        : waterfallRows(spans),
    [flat, spans],
  );

  const serviceColors = useMemo(() => {
    const colors = new Map<string, string>();
    for (const { span } of rows) {
      const svc = span.service || 'default';
      if (!colors.has(svc)) colors.set(svc, seriesBackgrounds[colors.size % seriesBackgrounds.length]);
    }
    return colors;
  }, [rows]);

  const shownRows = useMemo(() => rows.slice(0, MAX_ROWS), [rows]);
  const total = Math.max(totalDurationMs, 1);
  const ticks = detailedTicks ? [0, 0.25, 0.5, 0.75, 1] : [0, 0.5, 1];
  const gridCols = compact
    ? 'grid-cols-[175px_minmax(0,1fr)] sm:grid-cols-[190px_minmax(0,1fr)]'
    : 'grid-cols-[200px_minmax(0,1fr)] sm:grid-cols-[260px_minmax(0,1fr)]';

  function toggle(rowKey: string) {
    setExpanded((current) => {
      const next = new Set(current);
      if (!next.delete(rowKey)) next.add(rowKey);
      return next;
    });
  }

  return (
    <div>
      {rows.length > MAX_ROWS && truncatedMessage && (
        <p className="pb-2 text-xs text-warn">{truncatedMessage}</p>
      )}
      <div className={compact ? 'min-w-[460px]' : 'min-w-[580px]'}>
        <div
          className={cx('grid gap-x-3 pb-1 text-[11px] font-mono tabular-nums text-dim', gridCols)}
          aria-hidden="true"
        >
          <span>{operationHeader}</span>
          <span className="flex justify-between">
            {ticks.map((fraction) => (
              <span key={fraction}>{fraction === 0 ? '0' : formatSpanDuration(totalDurationMs * fraction)}</span>
            ))}
          </span>
        </div>

        {shownRows.map(({ key, span, depth }) => {
          const left = Math.min(100, Math.max(0, ((span.start - startTime) / total) * 100));
          const width = Math.min(100 - left, Math.max(0.6, (span.duration_ms / total) * 100));
          const isError = span.status === 'error' || span.status === 'bad';
          const isOpen = expanded.has(key);
          const label = durationLabelPosition(left, width);
          const colorClass = serviceColors.get(span.service || 'default') ?? seriesBackgrounds[0];
          const entries = Object.entries(span.attributes ?? {});
          const shownEntries = maxAttributes ? entries.slice(0, maxAttributes) : entries;
          const displayTitle = span.service && span.name && span.name !== span.service
            ? `${span.service} · ${span.name}`
            : span.name || span.service;

          return (
            <div key={key} className="border-t border-panel-2">
              <button
                type="button"
                aria-expanded={isOpen}
                onClick={() => toggle(key)}
                className={cx(
                  'motion-fast grid min-h-[29px] w-full items-center gap-x-3 rounded px-1 text-left transition-colors hover:bg-panel-2/70',
                  gridCols,
                  span.highlight && 'bg-accent-soft/40',
                )}
              >
                <Tooltip content={displayTitle}>
                  <span
                    className={cx(
                      'flex items-center gap-1.5 overflow-hidden text-ellipsis whitespace-nowrap font-mono text-xs leading-5',
                      isError ? 'text-bad' : 'text-fg',
                    )}
                    style={{ paddingLeft: Math.min(depth, MAX_VISUAL_DEPTH) * 12 }}
                  >
                    <span
                      aria-hidden="true"
                      className={cx('h-2 w-2 shrink-0 rounded-sm', isError ? 'bg-bad' : colorClass)}
                    />
                    <span className="truncate">{displayTitle}</span>
                  </span>
                </Tooltip>
                <span className="relative h-4">
                  <span
                    className={cx(
                      'absolute top-[3px] h-2.5 rounded-[3px]',
                      isError ? 'bg-bad' : colorClass,
                      span.highlight && 'ring-1 ring-accent-fg',
                    )}
                    style={{ left: `${left}%`, width: `${width}%` }}
                  />
                  <span
                    className={cx('absolute top-0 whitespace-nowrap font-mono text-[11px] tabular-nums leading-4', label.className)}
                    style={label.style}
                  >
                    {formatSpanDuration(span.duration_ms)}
                  </span>
                </span>
              </button>

              {isOpen && (
                <dl className="mb-2 ml-2 grid grid-cols-[max-content_minmax(0,1fr)] gap-x-4 gap-y-0.5 rounded-lg bg-panel-2 px-3 py-2 font-mono text-xs leading-5">
                  {span.kind && (
                    <Fragment>
                      <dt className="text-dim">kind</dt>
                      <dd>{span.kind}</dd>
                    </Fragment>
                  )}
                  {(span.status || span.status_message) && (
                    <Fragment>
                      <dt className="text-dim">status</dt>
                      <dd className={isError ? 'text-bad' : ''}>
                        {span.status}
                        {span.status_message ? `: ${span.status_message}` : ''}
                      </dd>
                    </Fragment>
                  )}
                  {shownEntries.map(([attrKey, value]) => (
                    <div key={attrKey} className="contents">
                      <dt className="text-dim">{attrKey}</dt>
                      <dd className="break-all">{typeof value === 'string' ? value : JSON.stringify(value)}</dd>
                    </div>
                  ))}
                  {!span.kind && !span.status && !span.status_message && shownEntries.length === 0 && emptyDetailsLabel && (
                    <span className="col-span-2 text-dim">{emptyDetailsLabel}</span>
                  )}
                </dl>
              )}
            </div>
          );
        })}
      </div>
    </div>
  );
}
