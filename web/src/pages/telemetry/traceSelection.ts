import { useChartPick } from '../../ui/chart/useChartPick';
import { formatDuration } from './common';
import type { TraceSummary } from './tracesApi';

export function durationSample(trace: TraceSummary) {
  return { series: trace.root_service || 'duration', key: trace.trace_id, at: Math.round(trace.start), value: trace.duration_ms };
}

/** The scatter mark addresses a single request, even when two requests share a start time. */
export function tracePoint(trace: TraceSummary, title: string, timezone?: string) {
  const sample = durationSample(trace);
  return {
    key: trace.trace_id, pointKeys: [trace.trace_id],
    // The replay chip keeps the label even when the private sample is unavailable.
    label: [title, trace.root_service, /^[0-9a-f]{32}$/.test(trace.trace_id) && trace.trace_id].filter(Boolean).join(' · '),
    detail: [trace.root_name, formatDuration(trace.duration_ms), trace.trace_id].filter(Boolean).join(' · '),
    axis: 'time' as const, unit: 'ms', timezone, range: [sample.at, sample.at] as const,
    filters: { trace_id: trace.trace_id, error_count: String(trace.error_count), span_count: String(trace.span_count),
      ...(trace.root_name && { root_name: trace.root_name }), ...(trace.root_service && { root_service: trace.root_service }) },
    samples: [sample],
  };
}

export function useTraceSelection() {
  return useChartPick('traces:request');
}
