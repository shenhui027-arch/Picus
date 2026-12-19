import { ChevronDown, ChevronRight } from 'lucide-react';
import { Fragment, useEffect, useMemo, useRef, useState } from 'react';
import { useTranslation } from 'react-i18next';
import { Tooltip } from '../../ui';
import { cx } from '../../ui/cx';

// Literal class names so Tailwind can see them; services cycle through the six series colors.
export const seriesBackgrounds = [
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
  hasChildren?: boolean;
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
      const kids = children.get(idx);
      rows.push({
        key: span.key ?? `${idx}-${span.span_id}`,
        span,
        depth,
        hasChildren: Boolean(kids && kids.length > 0),
      });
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

/** Computes each span's exclusive (self) time in milliseconds, subtracting overlapped child intervals. */
export function computeSelfTimes<T extends TraceWaterfallSpan>(spans: T[]): Map<string, number> {
  const byParent = new Map<string, T[]>();
  for (const s of spans) {
    if (!s.parent_id || s.parent_id === s.span_id) continue;
    const list = byParent.get(s.parent_id);
    if (list) list.push(s);
    else byParent.set(s.parent_id, [s]);
  }
  const out = new Map<string, number>();
  for (const s of spans) {
    const kids = byParent.get(s.span_id);
    if (!kids || kids.length === 0) {
      out.set(s.span_id, Math.max(0, s.duration_ms));
      continue;
    }
    const pStart = s.start;
    const pEnd = s.start + Math.max(0, s.duration_ms);
    const intervals = kids
      .map(c => [Math.max(pStart, c.start), Math.min(pEnd, c.start + Math.max(0, c.duration_ms))] as const)
      .filter(([a, b]) => b > a)
      .sort((a, b) => a[0] - b[0]);
    let covered = 0;
    let curA = -Infinity;
    let curB = -Infinity;
    for (const [a, b] of intervals) {
      if (a > curB) {
        if (curB > curA) covered += curB - curA;
        curA = a;
        curB = b;
      } else {
        curB = Math.max(curB, b);
      }
    }
    if (curB > curA) covered += curB - curA;
    out.set(s.span_id, Math.max(0, s.duration_ms - covered));
  }
  return out;
}

/** Identifies the span IDs along the critical path (the longest end-time chain driving trace latency). */
export function computeCriticalPath<T extends TraceWaterfallSpan>(spans: T[]): Set<string> {
  if (spans.length === 0) return new Set();
  const byId = new Map<string, T>();
  const kids = new Map<string, T[]>();
  for (const s of spans) {
    if (!byId.has(s.span_id)) byId.set(s.span_id, s);
    if (s.parent_id && s.parent_id !== s.span_id) {
      const list = kids.get(s.parent_id);
      if (list) list.push(s);
      else kids.set(s.parent_id, [s]);
    }
  }
  // Walk backwards from the root span via the child whose execution finishes last at each step.
  let root = spans[0];
  for (const s of spans) {
    if (!s.parent_id || !byId.has(s.parent_id)) {
      if (s.duration_ms >= root.duration_ms) root = s;
    }
  }
  const critical = new Set<string>();
  const walk = (node: T, depth: number) => {
    if (depth > 128 || critical.has(node.span_id)) return;
    critical.add(node.span_id);
    const children = (kids.get(node.span_id) ?? []).filter(c => c.start <= node.start + node.duration_ms + 5);
    if (children.length === 0) return;
    let bottleneck = children[0];
    let bestEnd = bottleneck.start + bottleneck.duration_ms;
    for (const c of children) {
      const end = c.start + c.duration_ms;
      if (end > bestEnd) {
        bestEnd = end;
        bottleneck = c;
      }
    }
    walk(bottleneck, depth + 1);
  };
  walk(root, 0);
  return critical;
}

/** Places duration label inside wide bars (>= 26%) with crisp contrast, left near right edge, or right otherwise. */
function durationLabelPosition(left: number, width: number): { className: string; style: { left?: string; right?: string; maxWidth?: string } } {
  if (width >= 26) {
    return {
      className: 'font-semibold text-fg rounded-sm bg-panel/95 truncate px-1.5',
      style: { left: `${left}%`, maxWidth: `${width}%` },
    };
  }
  if (left + width > 78) return { className: 'text-muted', style: { right: `${100 - left + 0.8}%` } };
  return { className: 'text-muted', style: { left: `${left + width + 0.8}%` } };
}

export interface TraceWaterfallProps<T extends TraceWaterfallSpan = TraceWaterfallSpan> {
  spans: T[];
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
  /** Highlights matching service spans and fades others when specified. */
  highlightedService?: string | null;
  /** Emphasizes spans on the critical path when enabled. */
  criticalPathIds?: ReadonlySet<string> | null;
  /** Spans a search matched: the rest fade. Null when nothing is being searched. */
  matchIds?: ReadonlySet<string> | null;
  /** The match being looked at: its row is marked, scrolled to, and any collapsed caller above it opens. */
  activeMatchId?: string | null;
  /** Names the count of calls hidden under a collapsed span. */
  hiddenLabel?: (count: number) => string;
  /** Currently selected span ID (when external Span Drawer is active). */
  selectedSpanId?: string | null;
  /** External selection handler; when provided, clicking a span row opens it instead of inline expand. */
  onSelectSpan?: (span: T) => void;
  /** Optional shared service->color class map so legend matches bars. */
  serviceColorMap?: ReadonlyMap<string, string>;
}

export function TraceWaterfall<T extends TraceWaterfallSpan = TraceWaterfallSpan>({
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
  highlightedService = null,
  criticalPathIds = null,
  matchIds = null,
  activeMatchId = null,
  hiddenLabel,
  selectedSpanId = null,
  onSelectSpan,
  serviceColorMap,
}: TraceWaterfallProps<T>) {
  const { t } = useTranslation('telemetry');
  const [expanded, setExpanded] = useState<ReadonlySet<string>>(new Set());
  const [collapsedIds, setCollapsedIds] = useState<ReadonlySet<string>>(new Set());

  const rows = useMemo(
    () =>
      flat
        ? spans.map((span, idx) => ({ key: span.key ?? `${idx}-${span.span_id}`, span, depth: 0, hasChildren: false }))
        : waterfallRows(spans),
    [flat, spans],
  );

  // Filter out descendants of collapsed parent spans.
  const visibleRows = useMemo(() => {
    if (flat || collapsedIds.size === 0) return rows;
    const out: OrderedWaterfallRow<T>[] = [];
    let skipDepth: number | null = null;
    for (const row of rows) {
      if (skipDepth !== null) {
        if (row.depth > skipDepth) continue;
        skipDepth = null;
      }
      out.push(row);
      if (row.hasChildren && collapsedIds.has(row.span.span_id)) {
        skipDepth = row.depth;
      }
    }
    return out;
  }, [rows, collapsedIds, flat]);

  // How many calls sit under each span: what a collapsed one hides.
  const descendants = useMemo(() => {
    const out = new Map<string, number>();
    const open: { id: string; depth: number; index: number }[] = [];
    const close = (end: number) => {
      const top = open.pop()!;
      out.set(top.id, end - top.index - 1);
    };
    rows.forEach((row, index) => {
      while (open.length > 0 && open[open.length - 1].depth >= row.depth) close(index);
      open.push({ id: row.span.span_id, depth: row.depth, index });
    });
    while (open.length > 0) close(rows.length);
    return out;
  }, [rows]);

  const host = useRef<HTMLDivElement>(null);
  useEffect(() => {
    if (!activeMatchId) return;
    const at = rows.findIndex(row => row.span.span_id === activeMatchId);
    if (at < 0) return;
    // Open every collapsed caller above the match, then bring its row into view.
    const callers: string[] = [];
    let depth = rows[at].depth;
    for (let i = at - 1; i >= 0 && depth > 0; i -= 1) {
      if (rows[i].depth < depth) {
        callers.push(rows[i].span.span_id);
        depth = rows[i].depth;
      }
    }
    setCollapsedIds(current => (callers.some(id => current.has(id)) ? new Set([...current].filter(id => !callers.includes(id))) : current));
    const frame = requestAnimationFrame(() =>
      host.current?.querySelector(`[data-span-id="${CSS.escape(activeMatchId)}"]`)?.scrollIntoView({ block: 'nearest' }),
    );
    return () => cancelAnimationFrame(frame);
  }, [activeMatchId, rows]);

  const serviceColors = useMemo(() => {
    if (serviceColorMap) return serviceColorMap;
    const colors = new Map<string, string>();
    for (const { span } of rows) {
      const svc = span.service || 'default';
      if (!colors.has(svc)) colors.set(svc, seriesBackgrounds[colors.size % seriesBackgrounds.length]);
    }
    return colors;
  }, [rows, serviceColorMap]);

  const shownRows = useMemo(() => visibleRows.slice(0, MAX_ROWS), [visibleRows]);
  const total = totalDurationMs > 0 ? totalDurationMs : 1;

  const ticks = useMemo(() => {
    const out = [{ fraction: 0, label: '0' }];
    if (totalDurationMs <= 0) return out;
    const endLabel = formatSpanDuration(totalDurationMs);
    const fractions = detailedTicks ? [0.25, 0.5, 0.75] : [0.5];
    const seen = new Set(['0', endLabel]);
    for (const f of fractions) {
      const label = formatSpanDuration(totalDurationMs * f);
      if (!seen.has(label)) {
        seen.add(label);
        out.push({ fraction: f, label });
      }
    }
    if (endLabel !== '0') out.push({ fraction: 1, label: endLabel });
    return out;
  }, [totalDurationMs, detailedTicks, formatSpanDuration]);

  const rowGrid = cx(
    'grid gap-x-3 px-1',
    compact
      ? 'grid-cols-[minmax(185px,42%)_minmax(0,1fr)] sm:grid-cols-[minmax(220px,38%)_minmax(0,1fr)]'
      : 'grid-cols-[220px_minmax(0,1fr)] sm:grid-cols-[300px_minmax(0,1fr)]',
  );

  function toggleInline(rowKey: string) {
    setExpanded((current) => {
      const next = new Set(current);
      if (!next.delete(rowKey)) next.add(rowKey);
      return next;
    });
  }

  function toggleCollapse(spanId: string) {
    setCollapsedIds((current) => {
      const next = new Set(current);
      if (!next.delete(spanId)) next.add(spanId);
      return next;
    });
  }

  return (
    <div ref={host}>
      {visibleRows.length > MAX_ROWS && truncatedMessage && (
        <p className="pb-2 text-xs text-warn">{truncatedMessage}</p>
      )}
      <div className={compact ? 'min-w-[460px]' : 'min-w-[600px]'}>
        <div
          className={cx(rowGrid, 'sticky top-0 z-10 bg-panel pb-1.5 text-[11px] font-mono tabular-nums text-dim')}
          aria-hidden="true"
        >
          <span>{operationHeader}</span>
          <span className="relative h-5 border-b border-line">
            {ticks.map(({ fraction, label }) => (
              <span
                key={fraction}
                className={cx('absolute top-0 whitespace-nowrap', fraction === 1 ? '-translate-x-full' : fraction > 0 && '-translate-x-1/2')}
                style={{ left: `${fraction * 100}%` }}
              >
                {label}
              </span>
            ))}
          </span>
        </div>

        {shownRows.map(({ key, span, depth, hasChildren }) => {
          const left = totalDurationMs > 0 ? Math.min(100, Math.max(0, ((span.start - startTime) / total) * 100)) : 0;
          const width = totalDurationMs > 0 ? Math.min(100 - left, Math.max(0.8, (span.duration_ms / total) * 100)) : 0.8;
          const isError = span.status === 'error' || span.status === 'bad';
          const isOpen = expanded.has(key);
          const isCollapsed = collapsedIds.has(span.span_id);
          const isSelected = selectedSpanId === span.span_id;
          const dimmedByService = Boolean(highlightedService && span.service !== highlightedService);
          const dimmedByCritical = Boolean(criticalPathIds && !criticalPathIds.has(span.span_id));
          const dimmedBySearch = Boolean(matchIds && !matchIds.has(span.span_id));
          const isActiveMatch = activeMatchId === span.span_id;
          const hidden = isCollapsed ? descendants.get(span.span_id) ?? 0 : 0;
          const label = durationLabelPosition(left, width);
          const colorClass = serviceColors.get(span.service || 'default') ?? seriesBackgrounds[0];
          const entries = Object.entries(span.attributes ?? {});
          const shownEntries = maxAttributes ? entries.slice(0, maxAttributes) : entries;
          const displayTitle = span.service && span.name && span.name !== span.service
            ? `${span.service} · ${span.name}`
            : span.name || span.service;

          return (
            <div key={key} data-span-id={span.span_id} className={cx('border-t border-panel-2', (dimmedByService || dimmedByCritical || dimmedBySearch) && 'opacity-35 transition-opacity')}>
              <div
                className={cx(
                  rowGrid,
                  'motion-fast min-h-[30px] w-full items-center rounded transition-colors hover:bg-panel-2/70',
                  span.highlight && 'bg-accent-soft/40',
                  isSelected && 'bg-selected',
                  isActiveMatch && 'bg-accent-soft shadow-[inset_2px_0_0_var(--color-accent-fg)]',
                )}
              >
                <div
                  className="flex min-w-0 items-center gap-1"
                  style={{ paddingLeft: Math.min(depth, MAX_VISUAL_DEPTH) * 12 }}
                >
                  {!flat && hasChildren ? (
                    <button
                      type="button"
                      onClick={e => {
                        e.stopPropagation();
                        toggleCollapse(span.span_id);
                      }}
                      aria-label={isCollapsed ? t('traces.waterfall.expand') : t('traces.waterfall.collapse')}
                      className="grid size-4 shrink-0 place-items-center rounded text-dim hover:bg-panel-2 hover:text-fg"
                    >
                      {isCollapsed ? <ChevronRight size={12} aria-hidden /> : <ChevronDown size={12} aria-hidden />}
                    </button>
                  ) : !flat ? (
                    <span aria-hidden className="w-4 shrink-0" />
                  ) : null}
                  <button
                    type="button"
                    aria-expanded={onSelectSpan ? isSelected : isOpen}
                    onClick={() => (onSelectSpan ? onSelectSpan(span) : toggleInline(key))}
                    className="flex min-w-0 flex-1 items-center gap-1.5 py-1 text-left"
                  >
                    <Tooltip content={displayTitle}>
                      <span
                        className={cx(
                          'flex min-w-0 items-center gap-1.5 overflow-hidden font-mono text-xs leading-5',
                          isError ? 'text-bad' : 'text-fg',
                        )}
                      >
                        <span
                          aria-hidden="true"
                          className={cx('h-2 w-2 shrink-0 rounded-sm', isError ? 'bg-bad' : colorClass)}
                        />
                        <span className="truncate">{displayTitle}</span>
                      </span>
                    </Tooltip>
                    {hidden > 0 && (
                      <span aria-label={hiddenLabel?.(hidden)} className="ui-reveal shrink-0 rounded bg-panel-2 px-1 font-mono text-[10px] leading-4 tabular-nums text-muted">
                        +{hidden}
                      </span>
                    )}
                  </button>
                </div>
                <button
                  type="button"
                  onClick={() => (onSelectSpan ? onSelectSpan(span) : toggleInline(key))}
                  aria-label={`${displayTitle} ${formatSpanDuration(span.duration_ms)}`}
                  className="relative h-6 w-full text-left"
                >
                  <span
                    className={cx(
                      'absolute top-[3px] h-[18px] rounded-[3px]',
                      isError ? 'bg-bad' : colorClass,
                      span.highlight && 'ring-1 ring-accent-fg',
                      criticalPathIds?.has(span.span_id) && 'ring-1 ring-warn',
                    )}
                    style={{ left: `${left}%`, width: `${width}%` }}
                  />
                  <span
                    className={cx(
                      'pointer-events-none absolute top-[3px] flex h-[18px] items-center whitespace-nowrap font-mono text-[11px] tabular-nums',
                      label.className,
                    )}
                    style={label.style}
                  >
                    {formatSpanDuration(span.duration_ms)}
                  </span>
                </button>
              </div>

              {!onSelectSpan && isOpen && (
                <dl className="mb-2 ml-2 grid grid-cols-[max-content_minmax(0,1fr)] gap-x-4 gap-y-0.5 rounded-lg bg-panel-2 px-3 py-2 font-mono text-xs leading-5">
                  {span.kind && (
                    <Fragment>
                      <dt className="text-dim">{t('traces.table.kind')}</dt>
                      <dd>{span.kind}</dd>
                    </Fragment>
                  )}
                  {(span.status || span.status_message) && (
                    <Fragment>
                      <dt className="text-dim">{t('traces.list.status')}</dt>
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
