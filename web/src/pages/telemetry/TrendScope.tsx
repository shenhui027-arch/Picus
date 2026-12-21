import type { TFunction } from 'i18next';
import { createContext, useContext, type ReactNode } from 'react';
import { useTranslation } from 'react-i18next';
import { useChartPick } from '../../ui/chart/useChartPick';
import { formatDateTime } from '../../lib/format';
import { useTimezone } from '../../lib/session';
import type { EChartProps } from '../../ui/chart/EChart';
import { formatTime, formatUnit } from './common';

type Point = [number, number | null];
interface TrendState { title: string; nodeId?: number }
const Context = createContext<TrendState | null>(null);

/** Selections are local to the current object until the reader explicitly opens the drawer. */
export function TrendScope({ title, nodeId, children }: { title: string; nodeId?: number; children: ReactNode }) {
  return <Context.Provider value={{ title, nodeId }}>{children}</Context.Provider>;
}

export function useTrendBrush(metric: string, name: string, points: Point[], format: (v: number) => string,
  failures?: Point[], unit?: string, sampleScale = 1): EChartProps['timeSelection'] {
  const scope = useContext(Context);
  const { t } = useTranslation('telemetry');
  const zone = useTimezone();
  const pick = useChartPick(JSON.stringify(['metric', scope?.nodeId ?? scope?.title, metric]));
  if (!pick.enabled || !scope || !points.length) return;
  const { nodeId, title } = scope;
  const times = points.map(([at]) => at);
  const ranges = pick.items.flatMap(({ range }) => range && range[1] >= times[0] && range[0] <= times[times.length - 1]
    ? [[...range] as [number, number]] : []);
  return {
    categories: times,
    range: ranges.at(-1),
    ranges,
    onClear: pick.clear,
    onSelect(from, to, append) {
      const present = ([at, value]: Point) => at >= from && at <= to && value != null && Number.isFinite(value);
      if (!points.some(present) && !failures?.some(present)) return;
      const range: [number, number] = [from, to];
      const key = JSON.stringify([nodeId ?? 'overview', metric, from, to]);
      // Capture the displayed measurements now. Polling must not change an existing attachment.
      const caption = from === to ? formatTime(from, zone) : `${formatTime(from, zone, 'minute')} – ${formatTime(to, zone, 'minute')}`;
      const label = `${title} · ${name} · ${caption}`;
      const detail = [
        nodeId != null ? `#${nodeId}` : undefined,
        formatDateTime(from, zone) + (to === from ? '' : ' – ' + formatDateTime(to, zone)) + ' ' + (zone || Intl.DateTimeFormat().resolvedOptions().timeZone),
        summarizeTrend(points, from, to, format, t),
        failures && `${t('traffic.failures')} · ${summarizeTrend(failures, from, to, v => formatUnit(v, 'rps'), t)}`,
      ].filter(Boolean).join('\n');
      const samples = (values: Point[], series: string, scale = 1, sampleUnit?: string) => values
        .filter(([at]) => at >= from && at <= to)
        .map(([at, value]) => ({ at, value: value == null ? null : value * scale, series, unit: sampleUnit }));
      pick.select({
        key, range, label, detail, axis: 'time', timezone: zone,
        filters: nodeId == null ? undefined : { node_id: String(nodeId) },
        unit, samples: [...samples(points, metric, sampleScale), ...samples(failures ?? [], 'failures', 1, 'rps')],
      }, append);
    },
  };
}

export function summarizeTrend(series: Point[], from: number, to: number, formatter: (v: number) => string, t: TFunction<'telemetry'>) {
  const window = series.filter(([time]) => time >= from && time <= to);
  const values = window.flatMap(([, v]) => v == null ? [] : [v]);
  if (!values.length) return t('traffic.empty');
  const last = window.at(-1)?.[1];
  return t('traffic.summary', { valid: values.length, count: window.length,
    low: formatter(Math.min(...values)), high: formatter(Math.max(...values)),
    last: last == null ? '—' : formatter(last) });
}
