import { useQuery } from '@tanstack/react-query';
import { useTranslation } from 'react-i18next';
import { StateTimeline, TrendLine, type StateChange } from '../../../packages/ui/src/history.js';
import { formatPercent } from '../../lib/format';
import { useTimezone } from '../../lib/session';
import { BlockError, ChartSkeleton, InfoTip } from '../../ui';
import { fetchApmLatency, type ApmLatencyResult, type ApmServiceSelector } from '../telemetry/apmApi';
import { errorMessage, formatDuration, formatTime, formatUnit, type TimeRange } from '../telemetry/common';
import { Missing } from './blocks';

type ErrorBand = 'noSamples' | 'noTraffic' | 'noRate' | 'high' | 'elevated' | 'low';
const tones = { noSamples: 'neutral', noTraffic: 'neutral', noRate: 'neutral', high: 'bad', elevated: 'warn', low: 'ok' } as const;

/** APM buckets end at the right edge of the window. An omitted bucket is not a zero. */
export function instanceChanges({ series, step, window: [start, end] }: ApmLatencyResult) {
  const changes: { at: number; band: ErrorBand; rate: number | null }[] = [];
  if (!Number.isFinite(step) || step <= 0) return { changes, first: start };
  const requests = new Map(series.requests ?? []);
  const rates = new Map(series.error_rate ?? []);
  const interval = step * 1000;
  const first = end - (Math.max(1, Math.floor((end - start) / interval)) - 1) * interval;
  for (let at = first; at <= end; at += interval) {
    const count = requests.get(at);
    const rate = rates.get(at);
    const band = count == null ? 'noSamples' : count === 0 ? 'noTraffic' : rate == null ? 'noRate'
      : rate >= 0.05 ? 'high' : rate >= 0.01 ? 'elevated' : 'low';
    if (changes.at(-1)?.band !== band) changes.push({ at, band, rate: count && rate != null ? rate : null });
  }
  return { changes: changes.reverse(), first };
}

export function InstanceHistory({ selector, range }: { selector: ApmServiceSelector & { instance: string }; range: TimeRange }) {
  const { t } = useTranslation('devices');
  const timezone = useTimezone();
  const query = useQuery({
    queryKey: ['telemetry', 'apm', 'latency', 'instance', selector.service, selector.namespace ?? '', selector.environment ?? '', selector.instance, range.start, range.end],
    queryFn: () => fetchApmLatency({ kind: 'service', selector }, range, { summary: false }),
    staleTime: 20_000,
    retry: false,
  });
  if (query.isError) return <BlockError message={errorMessage(query.error)} onRetry={() => void query.refetch()} />;
  if (!query.data) return <ChartSkeleton height={140} />;
  const data = query.data;
  const { requests, error_rate, p99_ms } = data.series;
  if (!Number.isFinite(data.step) || data.step <= 0 || ![requests, error_rate, p99_ms].some(points => points?.some(([, v]) => v !== null))) {
    return <Missing>{t('service.apm.noChartData')}</Missing>;
  }
  const { changes, first } = instanceChanges(data);
  const formatAt = (at: number) => formatTime(at, timezone, range.end - range.start >= 86400 ? 'date' : 'time');
  const common = {
    subject: [selector.service, selector.namespace, selector.environment, selector.instance].filter(Boolean).join(' · '),
    describeTime: (at: number) => new Date(at).toISOString(),
    range: [first, data.window[1]] as const, step: data.step * 1000, formatTime: formatAt,
    gapLabel: t('history.gap'), missing: t('history.noSamples'),
  };
  const entries: StateChange[] = changes.map(({ at, band, rate }) => ({
    key: String(at), time: <time dateTime={new Date(at).toISOString()}>{formatAt(at)}</time>,
    status: t(`history.${band}`), tone: tones[band], detail: rate === null ? undefined : formatPercent(rate),
  }));
  return (
    <section className="space-y-3 border-t border-line pt-4">
      <h3 className="text-sm font-semibold">{t('history.title')}</h3>
      {!!data.warnings?.length && <p className="text-xs text-warn">{t('history.partial')}</p>}
      <TrendLine {...common} label={t('service.apm.cols.rps')}
        points={(requests ?? []).map(([at, count]) => [at, count === null ? null : count / data.step])}
        formatValue={value => formatUnit(value, 'rps')} />
      <TrendLine {...common} label={t('service.figures.errorRate')} points={error_rate ?? []} formatValue={formatPercent} />
      <TrendLine {...common} label={t('service.figures.p99')} points={p99_ms ?? []} formatValue={formatDuration} />
      <h3 className="flex items-center gap-2 pt-1 text-sm font-semibold">
        {t('history.changes')}<InfoTip>{t('history.changeHint', { step: data.step })}</InfoTip>
      </h3>
      <StateTimeline label={t('history.changes')} items={entries} />
    </section>
  );
}
