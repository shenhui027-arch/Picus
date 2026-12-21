import { resolveChartKind } from './blocks/coverBlocks';
import { blockQuality, editableChart } from './exportPlan';
import { cleanSeriesLabel, formatExportInstant } from './format';
import { formatDocMetric, type createReportTranslator } from './reportDoc';
import type { ChartBlockData, ResolvedBlock, TopologyBlockData } from './types';
import { buildStyledTable, type DocxFileChild, type DocxModule, INK_70 } from './wordStyles';

type Translator = ReturnType<typeof createReportTranslator>;

export function wordSliceLabel(lookup: Translator['lookup'], key?: string, label?: string) {
  const inspection = key && ['pass', 'warn', 'fail', 'nodata'].includes(key) ? lookup('pages.inspection.' + key) : undefined;
  return inspection || (key && lookup('table.values.' + key)) || label || '—';
}

// The Word table uses only the visible dimensions of the projected chart.
// Never flatten an arbitrary payload or expose lookup keys, tag maps or URLs.
function chartTable(block: ResolvedBlock, t: Translator, zone: string) {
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
  if (block.type === 'topology') {
    const topology = block.data as TopologyBlockData;
    const names = new Map(topology.nodes?.map(node => [String(node.id), text(node.name)]));
    const edges = (topology.edges ?? []).filter(edge => names.has(edge.from) && names.has(edge.to));
    const rows = edges.map(edge => [names.get(edge.from)!, names.get(edge.to)!]);
    const linked = new Set(edges.flatMap(edge => [edge.from, edge.to]));
    for (const [id, name] of names) if (!linked.has(id)) rows.push([name, '—']);
    return sheet([from, to], rows, []);
  }
  if (block.type !== 'chart' && block.type !== 'sparkline') return;
  const chart = block.data as ChartBlockData;
  const time = chart.time_x === false ? '#' : tr('chart.table.time') + ' (' + zone + ')';
  const office = editableChart(block, zone);
  if (office) {
    const bar = office.kind === 'bar';
    return sheet(bar ? [category, reading] : [series, time, reading], office.data.flatMap((s, i) =>
      s.values.map((v, j) => [
        ...(bar ? [] : [seriesName(s.name, office.unit, i)]),
        text(s.labels[j]), value(v, office.unit),
      ])));
  }

  // Uneven timestamps, gaps, mixed axes and ordinal sparklines cannot be
  // represented by an Office worksheet. Keep each original point in order.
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
        [wordSliceLabel(lookup, s.key, text(s.label)), value(s.value, s.unit || chart.unit)]));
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
      const rows = [[tr('chart.table.current'), chart.field?.state === 'ok' ? value(chart.field.value, chart.field.unit || chart.unit) : missing]];
      if (chart.threshold?.state === 'ok') rows.push([
        tr('chart.threshold', { value: '' }).trim(), value(chart.threshold.value, chart.threshold.unit || chart.unit),
      ]);
      return sheet([metric, reading], rows);
    }
  }
}

export function wordFigureFallback(docx: DocxModule, block: ResolvedBlock, t: Translator, zone: string, contentWidthTwips: number) {
  const { tr } = t;
  // A frozen diagram or operations view is already followed by its numbered table.
  const table = chartTable(block, t, zone);
  const notes = [tr('export.imageMissing')];
  if (block.type !== 'table') {
    const quality = blockQuality(block);
    if (!table?.rows.length) notes.push(tr('blocks.missingData'));
    if (quality.partial) notes.push(tr('export.partialData'));
    if (quality.truncated) notes.push(tr('blocks.truncated'));
  }
  const result: DocxFileChild[] = [new docx.Paragraph({
    keepNext: true, spacing: { after: 60 },
    children: [new docx.TextRun({ text: notes.join(' · '), size: 18, color: INK_70 })],
  })];
  if (table?.rows.length) result.push(buildStyledTable(docx, { ...table, contentWidthTwips }));
  return result;
}
