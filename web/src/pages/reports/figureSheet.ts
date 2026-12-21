import { gaugeReading } from '../../ui/chart/gauge';
import { resolveChartKind } from './blocks/coverBlocks';
import { chartSliceLabel } from './deckChartData';
import { cleanSeriesLabel, formatExportInstant } from './format';
import { formatDocMetric, type createReportTranslator } from './reportDoc';
import { topologyDirectory } from './topologyDirectory';
import type { ChartBlockData, ResolvedBlock, TopologyBlockData } from './types';

type Translator = ReturnType<typeof createReportTranslator>;

// The document and presentation table uses only the visible dimensions of the projected chart.
// Never flatten an arbitrary payload or expose lookup keys, tag maps or URLs.
export function figureSheet(block: ResolvedBlock, t: Translator, zone: string) {
  const { tr, lookup, isEn, isTraditional } = t;
  const missing = tr('blocks.missingShort');
  const text = (v: unknown) => typeof v === 'string' && v.trim() ? v : missing;
  const value = (v: unknown, unit?: string) => typeof v === 'number' && Number.isFinite(v)
    ? formatDocMetric(v, typeof unit === 'string' ? unit : undefined, isEn, missing, isTraditional) : missing;
  const seriesName = (name: unknown, unit: unknown, i: number) =>
    cleanSeriesLabel(typeof name === 'string' ? name : '', undefined, typeof unit === 'string' ? unit : undefined, i);
  const sheet = (headers: string[], rows: string[][], right: number[] = [headers.length - 1]) => ({
    headers, rows: rows.map(row => row.map(cell => ({ text: cell }))), rightAlignCols: new Set(right),
  });
  const metric = tr('chart.table.metric');
  const reading = tr('chart.table.value');
  const series = tr('chart.table.series');
  const category = tr('chart.table.category');
  const from = tr('chart.table.from');
  const to = tr('chart.table.to');
  if (!block.data || block.state === 'missing' || block.state === 'hidden') return;
  if (block.type === 'topology') return topologyDirectory(block.data as TopologyBlockData, t);
  if (block.type !== 'chart' && block.type !== 'sparkline') return;
  const chart = block.data as ChartBlockData;
  const time = chart.time_x === false ? '#' : tr('chart.table.time') + ' (' + zone + ')';
  // Use source rows directly. A grouped PowerPoint worksheet pivots them
  // by series, which would drop the series label or reorder Word evidence.
  switch (resolveChartKind(block, chart)) {
    case 'line':
    case 'area':
      return sheet([series, time, reading], (chart.series ?? []).flatMap((s, i) => {
        const unit = s.unit || chart.axis_units?.[s.axis ?? 0] || chart.unit;
        const name = seriesName(s.label, unit, i);
        return s.points.map(([at, v]) => [
          name, chart.time_x === false ? String(at + 1) : formatExportInstant(at, zone) || missing, value(v, unit),
        ]);
      }));
    case 'bar':
    case 'stacked_bar': {
      const rows = chart.categories ?? [];
      const split = rows.some(c => c.series);
      return sheet([category, ...(split ? [series] : []), reading], rows.map(c =>
        [text(c.label), ...(split ? [text(c.series)] : []), value(c.value, c.unit || chart.unit)]));
    }
    case 'pie':
    case 'donut':
      return sheet([category, reading], (chart.slices ?? []).map(s =>
        [chartSliceLabel(lookup, s.key, text(s.label)), value(s.value, s.unit || chart.unit)]));
    case 'sankey':
      return sheet([from, to, reading], (chart.links ?? []).map(link =>
        [text(link.from), text(link.to), value(link.value, chart.unit)]));
    case 'scatter':
    case 'heatmap': {
      const points = chart.points ?? [];
      const split = points.some(p => p.series), named = points.some(p => p.label), measured = points.some(p => p.value != null);
      const horizontal = chart.time_x === true ? time : 'X';
      return sheet([...(split ? [series] : []), ...(named ? [category] : []), horizontal, 'Y', ...(measured ? [reading] : [])],
        points.map(p => [
          ...(split ? [text(p.series)] : []), ...(named ? [text(p.label)] : []),
          typeof p.x === 'number' ? chart.time_x === true ? formatExportInstant(p.x, zone) || missing : value(p.x) : text(p.x),
          typeof p.y === 'number' ? value(p.y, chart.kind === 'scatter' ? chart.unit : undefined) : text(p.y),
          ...(measured ? [value(p.value, chart.kind === 'heatmap' ? chart.unit : undefined)] : []),
        ]));
    }
    case 'gauge':
    case 'progress': {
      const { label, marks } = gaugeReading(chart);
      const rows = [[tr('chart.table.current'), label ?? missing]];
      const threshold = tr('chart.threshold', { value: '' }).trim();
      for (const mark of marks) rows.push([threshold, mark.label]);
      return sheet([metric, reading], rows);
    }
  }
}
