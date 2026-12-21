import { chartWindow, formatExportInstant, formatMetricValue, referenceTopologyLabel } from './format';
import { displayTable, renderFrozenFigure } from './exportFigure';
import { blockQuality } from './exportPlan';
import { extractEvidenceRefText } from './labels';
import { buildSourceLine, type buildReportSources } from './reportSources';
import { type SectionSpec, TEMPLATE_SECTIONS, type createTranslator, formatDocMetric, formatPeriodPair } from './reportDocLocalization';
import type { ReportFigure, ReportMeta, ReportPoint, ReportSection, ReportSectionItem, ReportTable } from './reportDoc';
import type { CalloutBlockData, ChartBlockData, RankingBlockData, ResolvedBlock, TopologyBlockData } from './types';

// A matching heading says nothing about the other points or their citations.
export function remainingCallout(block: ResolvedBlock, shown: ReportPoint[], t: ReturnType<typeof createTranslator>) {
  if (block.state === 'missing') return block;
  const repeated = (text: string) => {
    const point = extractEvidenceRefText(text.trim());
    return shown.some(other => other.text.trim() === point.text &&
      (!point.refs || point.refs.every(ref => other.refs?.includes(ref))));
  };
  const data = (block.data ?? {}) as CalloutBlockData;
  const points = (data.points ?? []).filter(text => text.trim() && !repeated(text));
  const title = block.title?.trim() ?? '';
  const generic = t.tr('blocks.defaultTitle.callout');
  const keepTitle = title && title !== generic && title !== t.tr('pages.conclusion.title') && !repeated(title);
  const takeaway = block.takeaway && !repeated(block.takeaway) ? block.takeaway : undefined;
  if (!keepTitle && !points.length && !takeaway) return;
  // Interpolation offsets refer to the original strings and indices.
  const heading = keepTitle ? title : generic;
  const changed = heading !== block.title || points.length !== (data.points?.length ?? 0) || takeaway !== block.takeaway;
  return { ...block, title: heading, data: { tone: data.tone, points }, takeaway,
    interpolations: changed ? undefined : block.interpolations };
}

// Use the document locale, and the same precision for chart captions and rails.
export function captionMetric(value: number, unit: string | undefined, t: { isEn: boolean; isTraditional: boolean }) {
  const seconds = unit === 's' ? value : unit === 'ms' ? value / 1000 : unit === 'min' ? value * 60 : 0;
  if (Math.abs(seconds) >= 60) return formatDocMetric(Math.round(seconds), 's', t.isEn, '—', t.isTraditional);
  const compact = formatMetricValue(value, unit);
  if (unit === 'pp' || unit === 'min' || (value !== 0 && compact === formatMetricValue(0, unit)) ||
      (Math.abs(value) < 0.1 && value !== 0)) {
    return formatDocMetric(Number(value.toPrecision(5)), unit, t.isEn, '—', t.isTraditional);
  }
  return compact;
}

// Use a single statistical definition for the caption and interpretation.
// A stack compares complete totals, a grouped plot compares named cells.
export function categoryExtremes(chart: ChartBlockData) {
  const rows = chart.categories;
  if (!rows?.length || chart.coverage?.partial || rows.some(r => !r.label || !Number.isFinite(r.value))) return;
  const unit = rows[0].unit || chart.unit;
  if (rows.some(r => (r.unit || chart.unit) !== unit)) return;
  const stacked = chart.kind === 'stacked_bar' || chart.stack;
  const groups = new Map<string, Map<string, number>>();
  const names = new Set<string>();
  for (const row of rows) {
    const label = row.label, name = row.series || '';
    let cells = groups.get(label);
    if (!cells) groups.set(label, cells = new Map());
    if (cells.has(name)) return;
    cells.set(name, row.value);
    names.add(name);
  }
  if (names.size > 1 && (names.has('') || [...groups.values()].some(cells => cells.size !== names.size))) return;
  if (stacked && rows.some(row => row.value < 0)) return;
  const values = stacked ? [...groups].map(([label, cells]) =>
    ({ label, value: [...cells.values()].reduce((n, v) => n + v, 0) }))
    : rows.map(row => ({ label: [row.label, row.series].filter(Boolean).join(' · '), value: row.value }));
  if (values.some(s => !Number.isFinite(s.value))) return;
  const high = values.reduce((a, b) => b.value > a.value ? b : a);
  const low = values.reduce((a, b) => b.value < a.value ? b : a);
  const scope = { count: groups.size, unit, stacked: !!stacked && names.size > 1 };
  return { high: { ...high, ...scope }, low: { ...low, ...scope } };
}

export function categoryLeader(chart: ChartBlockData) {
  return categoryExtremes(chart)?.high;
}

function stripTrailingPunct(text: string): string {
  return text.replace(/[。.;；!！]+$/g, '').trim();
}

function isFigureBlock(block: ResolvedBlock): boolean {
  return block.type === 'chart' || block.type === 'sparkline' || block.type === 'topology';
}

function isTableBlock(block: ResolvedBlock): boolean {
  if (block.type === 'table' || block.type === 'comparison') return true;
  if (block.type === 'ranking') {
    const items = ((block.data ?? {}) as RankingBlockData).items ?? [];
    return items.length > 0;
  }
  return false;
}

function deriveFigureCaption(
  block: ResolvedBlock,
  t: ReturnType<typeof createTranslator>,
  tz: string,
): string {
  if (block.takeaway) return stripTrailingPunct(block.takeaway);
  const quality = blockQuality(block);
  if (quality.state === 'missing') return t.tr('blocks.missingData');
  if (quality.partial || quality.truncated) {
    // Missing intervals cannot establish a flat trend, the peak of the whole
    // window, or continuous zero. Describe only an observed value and its scope.
    if (block.type === 'chart' || block.type === 'sparkline') {
      const chart = (block.data ?? {}) as ChartBlockData;
      for (const series of chart.series ?? []) {
        const samples = (series.points ?? []).flatMap(([at, v]) =>
          Number.isFinite(at) && typeof v === 'number' && Number.isFinite(v) ? [v] : []);
        if (!samples.length) continue;
        const max = samples.reduce((a, b) => Math.max(a, b));
        return t.tr('doc.figure.observedCaption', {
          name: series.label || block.subject?.metric || block.title || t.tr('doc.figure.defaultCaption'),
          count: samples.length, value: captionMetric(max, series.unit || chart.unit, t),
        });
      }
    }
    return block.title || t.tr('doc.figure.defaultCaption');
  }

  if (block.type === 'topology') {
    const topo = (block.data ?? {}) as TopologyBlockData;
    const count = topo.nodes?.length ?? 0;
    if (count > 0) return t.tr('doc.figure.topologyCaption', { count });
  }

  if (block.type === 'chart' || block.type === 'sparkline') {
    const chart = (block.data ?? {}) as ChartBlockData;
    if (chart.field && chart.field.state !== 'missing' && typeof chart.field.value === 'number') {
      return t.tr('doc.figure.gaugeCaption', {
        value: captionMetric(chart.field.value, chart.field.unit || chart.unit, t),
      });
    }
    if (chart.categories?.length) {
      const best = categoryLeader(chart);
      if (!best) return block.title || t.tr('doc.figure.defaultCaption');
      return t.tr(best.stacked ? 'deck.stackCaption' : 'doc.figure.topCategoryCaption', {
        name: best.label, value: captionMetric(best.value, best.unit, t),
      });
    }
    if (chart.series && chart.series.length > 0) {
      const s0 = chart.series.find(series => series.points.some(([, value]) => Number.isFinite(value)));
      if (!s0) return block.title || t.tr('blocks.missingData');
      const valid = s0.points.filter(
        (pt): pt is [number, number] => typeof pt[0] === 'number' && typeof pt[1] === 'number' && Number.isFinite(pt[1]),
      );
      const name = s0.label || block.subject?.metric || block.title || t.tr('doc.figure.defaultCaption');
      const unit = s0.unit || chart.unit;
      if (valid.length > 0) {
        let minPt = valid[0];
        let maxPt = valid[0];
        for (const pt of valid) {
          if (pt[1] < minPt[1]) minPt = pt;
          if (pt[1] > maxPt[1]) maxPt = pt;
        }
        if (valid.every(([, v]) => v === 0)) {
          return t.tr('doc.figure.zeroCaption', { name });
        }
        const denom = Math.max(Math.abs(maxPt[1]), Math.abs(minPt[1]));
        if (denom > 0 && (maxPt[1] - minPt[1]) / denom < 0.05) {
          const low = captionMetric(minPt[1], unit, t);
          const high = captionMetric(maxPt[1], unit, t);
          const range = low === high ? low : `${low}–${high}`;
          return t.tr('doc.figure.flatCaption', { name, range });
        }
        const valText = captionMetric(maxPt[1], unit, t);
        const timeText = chart.time_x === false ? '' : formatExportInstant(maxPt[0], tz);
        return timeText
          ? t.tr('doc.figure.peakAtCaption', { name, value: valText, time: timeText })
          : t.tr('doc.figure.peakCaption', { name, value: valText });
      }
    }
  }

  return block.title || t.tr('doc.figure.defaultCaption');
}

function buildFigureSubcaption(block: ResolvedBlock, tz: string): string | undefined {
  const parts: string[] = [];
  if (block.subject) {
    if (block.subject.metric) parts.push(block.subject.metric);
    if (block.subject.object) parts.push(block.subject.object);
    const [start, end] = block.subject.window?.split(' – ') ?? [];
    const window = formatPeriodPair(start, end, tz);
    if (window) parts.push(`${window.start}–${window.end}`);
  } else if (block.type === 'chart' || block.type === 'sparkline') {
    const window = chartWindow((block.data as ChartBlockData | undefined)?.window);
    if (window) {
      const p = formatPeriodPair(new Date(window[0]).toISOString(), new Date(window[1]).toISOString(), tz);
      if (p) parts.push(`${p.start}–${p.end}`);
    }
  }
  return parts.length > 0 ? parts.join(' · ') : undefined;
}

export function buildDocSections(
  bodyBlocks: ResolvedBlock[],
  resolvedKey: string,
  sourceRefToEntry: ReturnType<typeof buildReportSources>['sourceRefToEntry'],
  t: ReturnType<typeof createTranslator>,
  tz: string,
) {
  const specs = TEMPLATE_SECTIONS[resolvedKey] ?? TEMPLATE_SECTIONS['general-analysis'];
  const blockByKey = new Map<string, ResolvedBlock>();
  for (const b of bodyBlocks) {
    blockByKey.set(b.key, b);
  }

  const usedKeys = new Set<string>();
  const sectionGroups: { spec: SectionSpec; blocks: ResolvedBlock[] }[] = [];
  for (const spec of specs) {
    const matched: ResolvedBlock[] = [];
    for (const k of spec.blockKeys) {
      const b = blockByKey.get(k);
      if (b && !usedKeys.has(b.key)) {
        usedKeys.add(b.key);
        matched.push(b);
      }
    }
    if (matched.length > 0) {
      sectionGroups.push({ spec, blocks: matched });
    }
  }

  const leftover = bodyBlocks.filter(b => !usedKeys.has(b.key));
  if (leftover.length > 0) {
    sectionGroups.push({
      spec: {
        number: String(sectionGroups.length + 1),
        titleKey: sectionGroups.length === 0 ? 'doc.sections.keyFindings' : 'doc.sections.additionalContext',
        blockKeys: leftover.map(b => b.key),
      },
      blocks: leftover,
    });
  }

  let figSeq = 0;
  let tblSeq = 0;
  const metaFigures: ReportMeta['figures'] = [];
  const metaTables: ReportMeta['tables'] = [];

  const sections: ReportSection[] = sectionGroups.map((group, idx) => {
    const number = String(idx + 1);
    const figures: ReportFigure[] = [];
    const tables: ReportTable[] = [];
    const otherBlocks: ResolvedBlock[] = [];
    const items: ReportSectionItem[] = [];
    const lead: string[] = [];

    for (const block of group.blocks) {
      const frozen = renderFrozenFigure(block, tz);
      if (isFigureBlock(block) || frozen) {
        figSeq += 1;
        const reference = referenceTopologyLabel(block, ref => sourceRefToEntry.get(ref)?.src.meta, t.tr, tz);
        const caption = reference?.title ?? deriveFigureCaption(block, t, tz);
        const subcaption = frozen?.note ?? reference?.note ?? buildFigureSubcaption(block, tz);
        const source = buildSourceLine(block.refs, sourceRefToEntry, t, tz);
        const figure: ReportFigure = { number: figSeq, caption, subcaption, source, block, ...(frozen && { svg: frozen.image }) };
        figures.push(figure);
        items.push({ kind: 'figure', figure });
        metaFigures.push({ number: figSeq, caption });
        if (!frozen) continue;
      }
      if (isTableBlock(block)) {
        tblSeq += 1;
        const caption = block.takeaway
          ? stripTrailingPunct(block.takeaway)
          : block.title || t.tr('doc.table.defaultCaption');
        const source = (block.refs?.length ?? 0) > 0 ? buildSourceLine(block.refs, sourceRefToEntry, t, tz) : undefined;
        const table: ReportTable = { number: tblSeq, caption, source, block: displayTable(block, tz) };
        tables.push(table);
        items.push({ kind: 'table', table });
        metaTables.push({ number: tblSeq, caption });
      } else {
        otherBlocks.push(block);
        items.push({ kind: 'block', block });
      }
    }

    const takeawayTitle = group.blocks.find(b => b.takeaway)?.takeaway;
    const title = takeawayTitle
      ? stripTrailingPunct(takeawayTitle)
      : t.tr(group.spec.titleKey);

    if (figures.length > 0 && figures[0].subcaption) {
      // Keep lead concise (<= 3 sentences) when section contains narrative or multi-block context.
      if (group.blocks.some(b => b.type === 'timeline') && figures.length > 0) {
        lead.push(figures[0].caption);
      }
    }

    return {
      number,
      title,
      navigationTitle: t.tr(group.spec.titleKey),
      lead: lead.slice(0, 3),
      figures,
      tables,
      blocks: otherBlocks,
      items,
    };
  });
  return { sections, metaFigures, metaTables };
}
