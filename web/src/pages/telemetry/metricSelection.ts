import { capturePageSelection, type PageSubject } from '../../lib/assistantDock';
import { rangeToIso, type TimeRange } from './common';
import { withSelector } from './links';
import { rangeQuery, seriesName, type MetricPanel, type RangeReading } from './metricsApi';

export type PanelHost = { name: string; selector: string };

/** Keep the raw range cache shared. The observer projects a whole chart for this panel alone. */
export function metricPanelQuery(panel: MetricPanel, host: PanelHost | undefined, range: TimeRange, refreshSeq: number) {
  const query = host ? withSelector(panel.query, host.selector) : panel.query;
  return {
    query,
    options: {
      ...rangeQuery(query, range, refreshSeq),
      select: (reading: RangeReading) => ({
        ...metricSelection(panel.id, panel.unit, reading, host),
        series: reading.items.map(item => ({ name: seriesName(panel.legend, item.labels), points: item.points })),
      }),
    },
  };
}

/** Only this result supplies the chart window, attachment and the identity of its highlighted ranges. */
export function metricSelection(panel: string, unit: string, reading: RangeReading, host?: PanelHost, upper?: RangeReading) {
  const { query, range, source, version, step } = reading;
  const subject: PageSubject = {
    kind: 'metric_query', id: host ? `{${host.selector}}` : query,
    name: host?.name ?? query, range: rangeToIso(range),
  };
  const filters: Record<string, string> = {
    query, data_source: source, sample_version: version, step_seconds: String(step),
    // The optional page subject can be dismissed or too long. Preserve the full query window separately from the brush.
    query_start_ms: String(range.start * 1000), query_end_ms: String(range.end * 1000),
  };
  if (upper) {
    filters.upper_query = upper.query;
    filters.upper_data_source = upper.source;
    filters.upper_sample_version = upper.version;
    filters.upper_step_seconds = String(upper.step);
  }
  return {
    range, unit, subject: host?.name,
    selection: {
      source: `series:metrics:${panel}:${unit}:${version}${upper ? ':' + upper.version : ''}`,
      filters, capture: () => capturePageSelection(subject),
    },
  };
}
