import { useMemo } from 'react';
import { useQuery } from '@tanstack/react-query';
import { useTranslation } from 'react-i18next';
import { Link } from 'react-router';
import { Panel, StatusPill } from '../../ui';
import { formatDuration, GrafanaLink, Skeleton, SourceErrorState, type TimeRange } from './common';
import { fetchTrace, type Span, type TraceDetail } from './tracesApi';
import { TraceWaterfall, waterfallRows } from './TraceWaterfall';

const maxRows = 500;

/** Failing spans with no failing child: where the error originated rather than where it propagated. */
function deepestErrors(spans: Span[]): Span[] {
  const errored = spans.filter(span => span.status === 'error');
  const parentsOfErrors = new Set(
    errored.filter(span => span.parent_id && span.parent_id !== span.span_id).map(span => span.parent_id),
  );
  return errored.filter(span => !parentsOfErrors.has(span.span_id)).slice(0, 3);
}

export function TraceDetailPanel({ traceId }: { traceId: string }) {
  const { t } = useTranslation('telemetry');
  const trace = useQuery({
    queryKey: ['telemetry', 'trace', traceId],
    queryFn: () => fetchTrace(traceId),
    enabled: traceId !== '',
    staleTime: 30_000,
    retry: false,
  });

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
  const rows = useMemo(() => waterfallRows(trace.spans), [trace.spans]);
  const failures = useMemo(() => deepestErrors(trace.spans), [trace.spans]);

  const root = rows[0]?.span;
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

  return (
    <Panel>
      <section aria-label={t('traces.detail.label')}>
        <div className="flex flex-wrap items-center gap-x-3.5 gap-y-2 border-b border-panel-2 px-4 py-3">
          <h2 className="font-mono text-sm font-semibold leading-[22px]">{root?.name ?? trace.trace_id}</h2>
          <StatusPill tone={failed ? 'bad' : 'ok'}>
            {failed ? t('traces.filters.error') : t('traces.filters.ok')}
          </StatusPill>
          {trace.environment === 'demo' && <StatusPill tone="info">{t('common.demo')}</StatusPill>}
          <span className="text-[13px] text-muted">
            {t('traces.detail.summary', {
              duration: formatDuration(trace.duration_ms),
              spans: t('traces.detail.spans', { count: trace.span_count }),
              services: t('traces.detail.services', { count: trace.service_count }),
            })}
          </span>
          <span className="ml-auto flex items-center gap-2">
            <Link
              to={`/explore?tab=logs&${logsParams.toString()}`}
              className="inline-flex h-7 items-center rounded-md border border-line-strong px-2.5 text-[13px] font-medium motion-fast transition-colors hover:bg-panel-2"
            >
              {t('traces.detail.viewLogs')}
            </Link>
            <GrafanaLink source="tempo" query={trace.trace_id} range={traceRange} size="sm" />
          </span>
        </div>
        {trace.partial && <p className="px-4 pt-2 text-xs text-warn">{t('traces.detail.partial')}</p>}

        <div className="overflow-x-auto px-4 pb-3.5 pt-2.5">
          <TraceWaterfall
            spans={trace.spans}
            startTime={trace.start}
            totalDurationMs={trace.duration_ms}
            operationHeader={t('traces.detail.operation')}
            formatSpanDuration={formatDuration}
            truncatedMessage={
              rows.length > maxRows
                ? t('traces.detail.truncated', { total: rows.length, shown: maxRows })
                : undefined
            }
            detailedTicks
          />
          {failures.length > 0 && (
            <div className="mt-2.5 rounded-lg border border-bad-line bg-bad-soft px-3 py-2.5 text-[13px] leading-5 text-bad-text" role="note">
              {failures.map((span, index) => (
                <p key={`${span.span_id}-${index}`}>
                  {t('traces.detail.failure', {
                    service: span.service,
                    name: span.name,
                    message: span.status_message || t('traces.detail.defaultFailure'),
                    duration: formatDuration(span.duration_ms),
                  })}
                </p>
              ))}
            </div>
          )}
        </div>
      </section>
    </Panel>
  );
}
