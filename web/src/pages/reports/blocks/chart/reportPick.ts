import type { useChartPick } from '../../../../ui/chart/useChartPick';
import type { EChartProps } from '../../../../ui/chart/EChart';
import { formatDateTime } from '../../../../lib/format';
import { sampleRange } from '../../../../ui/chart/sampleRange';
import { cleanSeriesLabel, formatMetricValue } from '../../format';
import type { ChartBlockData } from '../../types';
import type { CompiledChartOption, LineSeriesVisual } from '../../../../ui/chart/buildOption';

type ReportPick = Pick<ReturnType<typeof useChartPick>, 'items' | 'select' | 'clear'>;

export function reportTitle(host: HTMLElement | null, fallback: string, object?: string) {
  const heading = host?.closest('[data-block-key]')?.getAttribute('aria-label')?.trim();
  return join(object, heading || fallback);
}

interface Options {
  origin?: { id: number; version: number; key: string };
  title: () => string;
  timezone?: string;
  resolveSliceLabel: (key?: string, label?: string) => string;
  compiled?: Pick<CompiledChartOption, 'sourceRows' | 'timeCategories'>;
  visuals?: LineSeriesVisual[];
  hidden?: Set<string>;
}

const join = (...parts: (string | undefined)[]) => parts.filter(Boolean).join(' · ');

function summary(values: string[]) {
  return values.length > 6 ? values.slice(0, 6).join(' / ') + ' / … (6/' + values.length + ')' : values.join(' / ');
}

/** Resolve only the rows represented by the painted marks, never ordinal neighbours. */
export function reportSelection(data: ChartBlockData, pick: ReportPick, options: Options):
  Pick<EChartProps, 'timeSelection' | 'scatterSelection' | 'onMark'> {
  const { title, timezone, resolveSliceLabel, compiled, visuals, hidden } = options;
  const kind = data.kind ?? 'line';
  const points = data.points ?? [];
  const dated = kind === 'heatmap' ? !!compiled?.timeCategories :
    kind === 'scatter' && points.every(p => typeof p.x === 'number' && Number.isFinite(p.x)) && points.some(p => Number(p.x) > 1e11);
  const clock = (n: number) => data.time_x === false && !dated ? String(n) : formatDateTime(n, timezone);
  const metric = (v: number, unit?: string) => formatMetricValue(v, unit || data.unit);
  const rowText = (i: number) => {
    if (kind === 'bar' || kind === 'stacked_bar') {
      const c = data.categories?.[i];
      if (c && Number.isFinite(c.value)) return join(c.label, c.series, c.at != null ? clock(c.at) : '', metric(c.value, c.unit));
    } else if (kind === 'pie' || kind === 'donut') {
      const s = data.slices?.[i];
      if (s && Number.isFinite(s.value)) return join(resolveSliceLabel(s.key, s.label), metric(s.value, s.unit));
    } else if (kind === 'sankey') {
      const link = data.links?.[i];
      if (link && Number.isFinite(link.value)) return join(link.from + ' → ' + link.to, metric(link.value));
    } else {
      const p = points[i];
      if (!p || (kind === 'heatmap' && !Number.isFinite(p.value))) return;
      const x = dated ? clock(Number(p.x)) : String(p.x);
      const y = kind === 'scatter' && typeof p.y === 'number' ? metric(p.y) : String(p.y);
      return join(p.series, p.label, '(' + x + ', ' + y + ')',
        p.value != null && Number.isFinite(p.value) ? (kind === 'heatmap' ? metric(p.value) : String(p.value)) : '');
    }
  };
  const sampleRow = (i: number): { key: string; series: string; value: number | null; unit?: string }[] => {
    const key = String(i);
    const category = data.categories?.[i], slice = data.slices?.[i], link = data.links?.[i];
    if ((kind === 'bar' || kind === 'stacked_bar') && category) {
      return [{ key, series: join(category.series, category.label) || title(), value: category.value, unit: category.unit }];
    }
    if ((kind === 'donut' || kind === 'pie') && slice) {
      return [{ key, series: resolveSliceLabel(slice.key, slice.label) || title(), value: slice.value, unit: slice.unit }];
    }
    if (kind === 'sankey' && link) return [{ key, series: join(link.from, link.to), value: link.value }];
    const p = points[i];
    if (!p) return [];
    const series = join(p.series, p.label) || title();
    if (kind === 'scatter' && typeof p.y === 'number') {
      return [{ key, series: join(series, 'x'), value: typeof p.x === 'number' ? p.x : null },
        { key, series: join(series, 'y'), value: p.y }];
    }
    return p.value == null ? [] : [{ key, series: join(series, String(p.x), String(p.y)), value: p.value }];
  };
  const selectRows = (rows: number[], append: boolean) => {
    const indices = [...new Set(rows)].sort((a, b) => a - b);
    const detail = summary(indices.map(rowText).filter((s): s is string => !!s));
    if (detail) pick.select({
      ...(options.origin && { origin: options.origin, slice: { field: 'marks' as const, rows: indices } }),
      key: 'rows:' + indices.join(','), pointKeys: indices.map(String), samples: indices.flatMap(sampleRow),
      unit: data.unit, label: title(), detail,
    }, append);
  };
  if (kind !== 'line' && kind !== 'area' && !dated) {
    const field = data.field;
    if (kind === 'gauge' || kind === 'progress') {
      if (field?.state !== 'ok' || typeof field.value !== 'number' || !Number.isFinite(field.value)) return {};
      const value = field.value;
      const detail = join(field.label, metric(value, field.unit));
      return { onMark: (_s, _i, _type, shift) => pick.select({ ...(options.origin && { origin: options.origin }), key: 'field', label: title(), detail, unit: field.unit, samples: [{ series: field.label || title(), value }] }, shift) };
    }
    return {
      onMark: (series, index, type, shift) => selectRows(compiled?.sourceRows?.(series, index, type) ?? [], shift),
      scatterSelection: kind === 'scatter' ? {
        points,
        indices: [...new Set(pick.items.flatMap(item => item.key.startsWith('rows:') ? item.key.slice(5).split(',').map(Number) : []))]
          .filter(i => !!points[i]),
        onSelect: selectRows,
      } : undefined,
    };
  }

  const ranges = pick.items.flatMap(({ range }) => range ? [[...range] as [number, number]] : []);
  return { timeSelection: {
    ranges, range: ranges.at(-1), categories: compiled?.timeCategories, onClear: pick.clear,
    onSelect(from, to, append) {
      const series = (data.series ?? []).map((s, i) => ({
        ...s, index: i, name: visuals?.[i]?.name ?? cleanSeriesLabel(s.label, s.labels, s.unit || data.unit, i),
      })).filter(s => !hidden?.has(s.name));
      const times = dated ? points.flatMap(p => kind === 'heatmap' && !Number.isFinite(p.value) ? [] : [Number(p.x)]) :
        series.flatMap(s => s.points.flatMap(([x, v]) => Number.isFinite(v) ? [x] : []));
      // A dated cell has an exact column, even when every value in that column is missing.
      if (kind === 'heatmap' && from === to && !times.includes(from)) return;
      const span = sampleRange(times.filter(Number.isFinite).sort((a, b) => a - b), from, to);
      if (!span) return;
      const [start, end] = span;
      const inside = (x: number) => x >= start && x <= end;
      const values = dated
        ? points.flatMap((p, i) => inside(Number(p.x)) ? [rowText(i)] : []).filter((s): s is string => !!s)
        : series.flatMap(s => {
            let min = Infinity, max = -Infinity, count = 0;
            for (const [x, v] of s.points) {
              if (!inside(x) || v == null || !Number.isFinite(v)) continue;
              min = Math.min(min, v);
              max = Math.max(max, v);
              count++;
            }
            if (!count) return [];
            const range = min === max ? metric(min, s.unit) : metric(min, s.unit) + ' – ' + metric(max, s.unit);
            return [join(s.name, range, 'n=' + count)];
          });
      if (!values.length) return;
      const range = start === end ? clock(start) : clock(start) + ' – ' + clock(end);
      pick.select({
        ...(options.origin && data.time_x !== false && {
          origin: options.origin,
          slice: dated
            ? { field: 'marks' as const, rows: points.flatMap((p, i) => inside(Number(p.x)) && rowText(i) ? [i] : []) }
            : { field: 'series' as const, rows: series.map(s => s.index) },
        }),
        key: 'span:' + span.join(','), range: span, label: title(), unit: data.unit, timezone,
        axis: data.time_x !== false || dated ? 'time' : 'category',
        samples: dated ? points.flatMap((p, i) => inside(Number(p.x)) && rowText(i) ? sampleRow(i) : [])
          : series.flatMap(s => s.points.filter(([x]) => inside(x)).map(([x, value]) => ({
            ...(data.time_x === false ? { key: String(x) } : { at: Math.round(x) }),
            value, series: s.name, unit: s.unit,
          }))),
        detail: join(range, data.time_x !== false || dated ? timezone : '', summary(values)),
      }, append);
    },
  } };
}
