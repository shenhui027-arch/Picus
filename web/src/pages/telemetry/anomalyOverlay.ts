import type { RangeSeries } from './metricsApi';
import type { ChartSeries } from './TimeSeriesChart';

/** Formats the object identity labels of a series (stripping `__name__`) into a stable key and readable legend prefix. */
function objectIdentity(labels: Record<string, string>): { key: string; label: string } {
  const entries = Object.entries(labels)
    .filter(([k]) => k !== '__name__')
    .sort(([a], [b]) => a.localeCompare(b));
  if (entries.length === 0) return { key: '', label: '' };
  const key = JSON.stringify(entries);
  const label = entries.length === 1 ? entries[0][1] : entries.map(([k, v]) => `${k}=${v}`).join(', ');
  return { key, label };
}

/**
 * Pairs current-value (`value`) and upper-bound (`upper`) recording-rule series into one overlay
 * chart dataset. Single-object charts pair a solid filled primary line with a dashed warn upper
 * bound; multi-object charts share each object's series color between its solid and dashed lines.
 */
export function buildOverlaySeries(
  valueItems: RangeSeries[],
  upperItems: RangeSeries[],
  labels: { current: string; upper: string },
): ChartSeries[] {
  const upperByKey = new Map<string, RangeSeries>();
  const upperMeta = new Map<string, string>();
  for (const item of upperItems) {
    const id = objectIdentity(item.labels);
    upperByKey.set(id.key, item);
    upperMeta.set(id.key, id.label);
  }

  const orderedKeys: { key: string; label: string; value?: RangeSeries; upper?: RangeSeries }[] = [];
  const seen = new Set<string>();
  for (const item of valueItems) {
    const id = objectIdentity(item.labels);
    seen.add(id.key);
    orderedKeys.push({ key: id.key, label: id.label, value: item, upper: upperByKey.get(id.key) });
  }
  for (const item of upperItems) {
    const id = objectIdentity(item.labels);
    if (seen.has(id.key)) continue;
    seen.add(id.key);
    orderedKeys.push({ key: id.key, label: upperMeta.get(id.key) ?? id.label, upper: item });
  }

  const singleObject = orderedKeys.length === 1;
  const out: ChartSeries[] = [];
  orderedKeys.forEach((entry, index) => {
    const prefix = entry.label ? `${entry.label} · ` : '';
    const colorVar = singleObject ? '--color-series-1' : `--color-series-${(index % 6) + 1}`;
    if (entry.value) {
      out.push({
        name: `${prefix}${labels.current}`,
        points: entry.value.points,
        colorVar,
        fill: singleObject,
      });
    }
    if (entry.upper) {
      out.push({
        name: `${prefix}${labels.upper}`,
        points: entry.upper.points,
        colorVar: singleObject ? '--color-warn' : colorVar,
        dash: [5, 4],
      });
    }
  });
  return out;
}
