import { useMemo, useState } from 'react';
import { useQuery } from '@tanstack/react-query';
import { useTranslation } from 'react-i18next';
import { Link } from 'react-router';
import { Panel, StatusPill, Tooltip } from '../../ui';
import { formatDuration, GrafanaLink, Skeleton, SourceErrorState, type TimeRange } from './common';
import { fetchTrace, type Span, type TraceDetail } from './tracesApi';

// Literal class names so Tailwind can see them; services cycle through the six series colors.
const seriesBackgrounds = ['bg-series-1', 'bg-series-2', 'bg-series-3', 'bg-series-4', 'bg-series-5', 'bg-series-6'];

const maxRows = 500;
const maxVisualDepth = 10;

interface Row {
  key: string;
  span: Span;
  depth: number;
}

/**
 * Orders spans depth-first by parent/child links, siblings by start time. Handles shared Zipkin
 * `span_id`s (attaching children to the first span with that id), self-references, parent cycles,
 * and arbitrarily deep chains via an explicit stack so malformed traces never drop spans or
 * overflow the call stack.
 */
function waterfallRows(spans: Span[]): Row[] {
  const firstById = new Map<string, number>();
  for (let i = 0; i < spans.length; i += 1) {
    if (!firstById.has(spans[i].span_id)) firstById.set(spans[i].span_id, i);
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
  const rows: Row[] = [];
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
      rows.push({ key: `${idx}-${spans[idx].span_id}`, span: spans[idx], depth });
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
  // Any remaining unvisited spans belong to closed parent cycles; emit them in start-time order.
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

/** Failing spans with no failing child: where the error originated rather than where it propagated. */
function deepestErrors(spans: Span[]): Span[] {
  const errored = spans.filter(span => span.status === 'error');
  const parentsOfErrors = new Set(errored.filter(span => span.parent_id && span.parent_id !== span.span_id).map(span => span.parent_id));
  return errored.filter(span => !parentsOfErrors.has(span.span_id)).slice(0, 3);
}

/** Where to write a bar's duration so it stays readable: inside a wide bar, else on the side with room. */
function durationLabelPosition(left: number, width: number): { className: string; style: { left?: string; right?: string } } {
  if (width > 50) return { className: 'font-semibold text-bg', style: { left: `${left + 1}%` } };
  if (left + width > 80) return { className: 'text-muted', style: { right: `${100 - left + 0.6}%` } };
  return { className: 'text-muted', style: { left: `${left + width + 0.6}%` } };
}

export function TraceDetailPanel({ traceId }: { traceId: string }) {
  const { t } = useTranslation('telemetry');
  const trace = useQuery({ queryKey: ['telemetry', 'trace', traceId], queryFn: () => fetchTrace(traceId), enabled: traceId !== '', staleTime: 30_000, retry: false });

  if (trace.isPending) {
    return (
      <Panel>
        <section aria-label={t('traces.detail.label')}>
          <div className="p-4"><Skeleton height={160} /></div>
        </section>
      </Panel>
    );
  }
  if (trace.isError) {
    return (
      <Panel>
        <section aria-label={t('traces.detail.label')}>
          <SourceErrorState error={trace.error} onRetry={() => void trace.refetch()} />
        </section>
      </Panel>
    );
  }
  return <TraceBody key={trace.data.trace_id} trace={trace.data} />;
}

function TraceBody({ trace }: { trace: TraceDetail }) {
  const { t } = useTranslation('telemetry');
  const [expanded, setExpanded] = useState<ReadonlySet<string>>(new Set());
  const rows = useMemo(() => waterfallRows(trace.spans), [trace.spans]);
  const failures = useMemo(() => deepestErrors(trace.spans), [trace.spans]);
  const serviceColors = useMemo(() => {
    const colors = new Map<string, string>();
    for (const { span } of rows) {
      if (!colors.has(span.service)) colors.set(span.service, seriesBackgrounds[colors.size % seriesBackgrounds.length]);
    }
    return colors;
  }, [rows]);

  // A trace can have tens of thousands of spans; one button row per span would freeze the page.
  const shownRows = useMemo(() => rows.slice(0, maxRows), [rows]);

  const root = rows[0]?.span;
  const total = Math.max(trace.duration_ms, 1);
  const failed = trace.error_count > 0;
  // A minute of margin on each side catches log lines written just before the first and after the last span, and centers Grafana on this trace.
  const traceRange = useMemo<TimeRange>(
    () => ({
      start: Math.floor(trace.start / 1000) - 60,
      end: Math.ceil((trace.start + trace.duration_ms) / 1000) + 60,
    }),
    [trace.start, trace.duration_ms],
  );
  const logsParams = new URLSearchParams({
    q: `{service_name=~".+"} | trace_id="${trace.trace_id}"`,
    from: String(traceRange.start),
    to: String(traceRange.end),
  });

  function toggle(rowKey: string) {
    setExpanded(current => {
      const next = new Set(current);
      if (!next.delete(rowKey)) next.add(rowKey);
      return next;
    });
  }

  return (
    <Panel>
      <section aria-label={t('traces.detail.label')}>
        <div className="flex flex-wrap items-center gap-x-3.5 gap-y-2 border-b border-panel-2 px-4 py-3">
          <h2 className="font-mono text-sm font-semibold leading-[22px]">{root?.name ?? trace.trace_id}</h2>
          <StatusPill tone={failed ? 'bad' : 'ok'}>{failed ? t('traces.filters.error') : t('traces.filters.ok')}</StatusPill>
          {trace.environment === 'demo' && <StatusPill tone="info">{t('common.demo')}</StatusPill>}
          <span className="text-[13px] text-muted">
            {t('traces.detail.summary', {
              duration: formatDuration(trace.duration_ms),
              spans: t('traces.detail.spans', { count: trace.span_count }),
              services: t('traces.detail.services', { count: trace.service_count }),
            })}
          </span>
          <span className="ml-auto flex items-center gap-2">
            <Link to={`/explore?tab=logs&${logsParams.toString()}`} className="inline-flex h-7 items-center rounded-md border border-line-strong px-2.5 text-[13px] font-medium motion-fast transition-colors hover:bg-panel-2">
              {t('traces.detail.viewLogs')}
            </Link>
            <GrafanaLink source="tempo" query={trace.trace_id} range={traceRange} size="sm" />
          </span>
        </div>
        {trace.partial && <p className="px-4 pt-2 text-xs text-warn">{t('traces.detail.partial')}</p>}

        <div className="overflow-x-auto px-4 pb-3.5 pt-2.5">
          {rows.length > maxRows && (
            <p className="pb-2 text-xs text-warn">{t('traces.detail.truncated', { total: rows.length, shown: maxRows })}</p>
          )}
          <div className="min-w-[640px]">
            <div className="grid grid-cols-[260px_minmax(0,1fr)] gap-x-3 text-[11px] tabular-nums text-dim" aria-hidden="true">
              <span>{t('traces.detail.operation')}</span>
              <span className="flex justify-between">
                {[0, 0.25, 0.5, 0.75, 1].map(fraction => (
                  <span key={fraction}>{fraction === 0 ? '0' : formatDuration(trace.duration_ms * fraction)}</span>
                ))}
              </span>
            </div>
            {shownRows.map(({ key, span, depth }) => {
              const left = Math.min(100, Math.max(0, ((span.start - trace.start) / total) * 100));
              const width = Math.min(100 - left, Math.max(0.4, (span.duration_ms / total) * 100));
              const isError = span.status === 'error';
              const isOpen = expanded.has(key);
              const label = durationLabelPosition(left, width);
              const entries = Object.entries(span.attributes ?? {});
              return (
                <div key={key} className="border-t border-panel-2">
                  <button
                    type="button"
                    aria-expanded={isOpen}
                    onClick={() => toggle(key)}
                    className="grid min-h-[30px] w-full grid-cols-[260px_minmax(0,1fr)] items-center gap-x-3 text-left motion-fast transition-colors hover:bg-panel-2"
                  >
                    <Tooltip content={`${span.service} · ${span.name}`}>
                      <span className={`flex items-center gap-1.5 overflow-hidden text-ellipsis whitespace-nowrap font-mono text-xs leading-5 ${isError ? 'text-bad' : 'text-fg'}`} style={{ paddingLeft: Math.min(depth, maxVisualDepth) * 14 }}>
                        <span aria-hidden="true" className={`h-2 w-2 shrink-0 rounded-sm ${serviceColors.get(span.service)}`} />
                        <span className="overflow-hidden text-ellipsis">{span.service} · {span.name}</span>
                      </span>
                    </Tooltip>
                    <span className="relative h-4">
                      <span className={`absolute top-[3px] h-2.5 rounded-[3px] ${isError ? 'bg-bad' : serviceColors.get(span.service)}`} style={{ left: `${left}%`, width: `${width}%` }} />
                      <span className={`absolute top-0 whitespace-nowrap text-[11px] leading-4 ${label.className}`} style={label.style}>{formatDuration(span.duration_ms)}</span>
                    </span>
                  </button>
                  {isOpen && (
                    <dl className="mb-2 ml-2 grid grid-cols-[max-content_minmax(0,1fr)] gap-x-4 gap-y-0.5 rounded-lg bg-panel-2 px-3 py-2 font-mono text-xs leading-5">
                      <dt className="text-dim">kind</dt>
                      <dd>{span.kind}</dd>
                      <dt className="text-dim">status</dt>
                      <dd className={isError ? 'text-bad' : ''}>{span.status}{span.status_message ? `: ${span.status_message}` : ''}</dd>
                      {entries.map(([attrKey, value]) => (
                        <div key={attrKey} className="contents">
                          <dt className="text-dim">{attrKey}</dt>
                          <dd className="break-all">{value}</dd>
                        </div>
                      ))}
                    </dl>
                  )}
                </div>
              );
            })}
          </div>
          {failures.length > 0 && (
            <div className="mt-2.5 rounded-lg border border-bad-line bg-bad-soft px-3 py-2.5 text-[13px] leading-5 text-bad-text" role="note">
              {failures.map((span, index) => (
                <p key={`${span.span_id}-${index}`}>
                  {t('traces.detail.failure', { service: span.service, name: span.name, message: span.status_message || t('traces.detail.defaultFailure'), duration: formatDuration(span.duration_ms) })}
                </p>
              ))}
            </div>
          )}
        </div>
      </section>
    </Panel>
  );
}
