import PptxGenJS from 'pptxgenjs';
import { copyComputedStylesRecursive, svgToPngBlob } from './exportPanel';
import type { OfficeChart } from './exportPlan';
import { REPORT_PALETTE } from './layoutTokens';
import { buildVersionExportDoc, type ReportFigure } from './reportDoc';
import { box, face, monoFace, type Box, type TablePart } from './pptxLayout';
import { planPptx } from './pptxPlan';
import { BRAND, INK_100, INK_70, LINE_STRONG, LINE_WEAK, SURFACE_SUB, WARN } from './wordStyles';
import type { VersionExport } from './types';

type Slide = ReturnType<PptxGenJS['addSlide']>;
const inches = (n: number) => n / 96;
const position = ({ x, y, w, h }: Box) => box(inches(x), inches(y), inches(w), inches(h));

function defineMasters(deck: PptxGenJS) {
  deck.theme = { headFontFace: face, bodyFontFace: face };
  const bar = (y: number, color: string, w = 1184, h = 1) => ({
    rect: { ...position(box(48, y, w, h)), fill: { color }, line: { transparency: 100 } },
  });
  for (const title of ['Cover', 'Briefing', 'Evidence', 'Chapter']) {
    const dark = title === 'Cover' || title === 'Chapter';
    deck.defineSlideMaster({
      title, margin: 0, background: { color: dark ? INK_100 : 'FFFFFF' },
      objects: [
        { text: { text: 'PICUS', options: {
          ...position(box(48, dark ? 29 : 12, 95, 40)), margin: 0, fontFace: face, fontSize: dark ? 16 : 13,
          bold: true, charSpacing: 2, color: dark ? 'FFFFFF' : title === 'Evidence' ? INK_70 : BRAND,
        } } },
        ...(title === 'Cover' ? [bar(147, BRAND, 95, 6), bar(564, '485163')] :
          title === 'Chapter' ? [bar(664, '485163')] : [bar(64, LINE_STRONG), bar(664, LINE_STRONG)]),
      ],
    });
  }
}

export function addOfficeChart(deck: PptxGenJS, slide: Slide, chart: OfficeChart, pos: Box) {
  const small = pos.w < 7;
  const count = chart.data[0].values.length;
  const tickLimit = chart.kind === 'line' ? Math.max(2, Math.floor(pos.w / 1.65)) : chart.horizontal ? 18 : 12;
  slide.addChart(chart.kind === 'line' ? deck.ChartType.line : deck.ChartType.bar, chart.data, {
    ...pos, chartColors: chart.data.length === 1 ? [BRAND] : REPORT_PALETTE.series.map(c => c.slice(1)),
    barDir: chart.horizontal ? 'bar' : 'col', barGapWidthPct: 60,
    lineDataSymbol: count <= 12 ? 'circle' : 'none', lineDataSymbolSize: 5, lineSize: small ? 2.25 : 2.75,
    showLegend: chart.data.length > 1, legendPos: 'b', legendFontFace: face, legendFontSize: 11, legendColor: INK_70,
    catAxisLabelFontSize: small ? 9 : 11, catAxisLabelFontFace: face, catAxisLabelColor: INK_70,
    catAxisLabelFrequency: String(Math.ceil(count / tickLimit)), catAxisLabelPos: 'low',
    catAxisLineColor: LINE_STRONG, catAxisMajorTickMark: 'none', catGridLine: { style: 'none' },
    valAxisLabelFontSize: small ? 9 : 11, valAxisLabelFontFace: face, valAxisLabelColor: INK_70,
    valAxisLineShow: false, valAxisMajorTickMark: 'none', valGridLine: { color: LINE_WEAK, size: 0.7, style: 'solid' },
    showValAxisTitle: !!chart.unit, valAxisTitle: chart.unit, valAxisTitleFontSize: 11, valAxisTitleFontFace: face,
    valAxisTitleColor: INK_70, showValue: chart.kind === 'bar' && count <= (small ? 5 : 10),
    dataLabelPosition: 'outEnd', dataLabelFormatCode: 'General', dataLabelColor: INK_100, dataLabelFontBold: true,
  });
}

function addTable(slide: Slide, part: TablePart) {
  const none = { type: 'none' as const, pt: 0, color: 'FFFFFF' };
  slide.addTable(part.rows.map((row, i) => row.map((cell, j) => ({
    text: cell.text,
    options: {
      fontFace: cell.mono ? monoFace : face,
      bold: !i || !!cell.bold,
      align: part.right[j] ? 'right' : 'left',
      fill: { color: !i ? INK_100 : i % 2 ? 'FFFFFF' : SURFACE_SUB },
      color: !i ? 'FFFFFF' : cell.color || INK_100,
    },
  }))), {
    ...position(part.pos), autoPage: false, margin: [0.035, 0.1, 0.035, 0.1], valign: 'middle',
    fontSize: part.size * 0.75, fontFace: face, colW: part.widths.map(inches), rowH: part.heights.map(inches),
    border: [none, none, { type: 'solid', pt: 0.6, color: LINE_WEAK }, none],
  });
}

// Only a complex plot may use its local preview. Never walk the page's text,
// metadata, hidden DOM or links. Pick the largest rendering when also in summary.
function previewFigure(stage: HTMLElement | null, key: string): ReportFigure['svg'] {
  if (!stage) return;
  let best: SVGSVGElement | undefined;
  let width = 0, height = 0;
  for (const host of stage.querySelectorAll<HTMLElement>('[data-figure-key]')) {
    if (host.dataset.figureKey !== key || host.closest('[data-export-hide]')) continue;
    for (const svg of host.querySelectorAll('svg')) {
      const rect = svg.getBoundingClientRect();
      if (rect.width < 64 || rect.height < 24 || rect.width * rect.height <= width * height) continue;
      best = svg;
      width = rect.width;
      height = rect.height;
    }
  }
  if (!best) return;
  const clone = best.cloneNode(true) as SVGSVGElement;
  copyComputedStylesRecursive(best, clone);
  clone.style.width = '100%';
  clone.style.height = '100%';
  if (!clone.hasAttribute('viewBox')) {
    const w = best.clientWidth || width, h = best.clientHeight || height;
    clone.setAttribute('viewBox', '0 0 ' + w + ' ' + h);
  }
  return { svg: new XMLSerializer().serializeToString(clone), width, height };
}

async function addSnapshot(slide: Slide, stage: HTMLElement | null, fig: ReportFigure, pos: Box) {
  const plot = fig.svg || previewFigure(stage, fig.block.key);
  if (!plot?.width || !plot.height) return false;
  const scale = Math.min(pos.w / plot.width, (pos.h - 30) / plot.height);
  const w = plot.width * scale, h = plot.height * scale;
  const blob = await svgToPngBlob(plot.svg, Math.ceil(w), Math.ceil(h), 2);
  const bytes = new Uint8Array(await blob.arrayBuffer());
  let binary = '';
  for (let i = 0; i < bytes.length; i += 8192) binary += String.fromCharCode(...bytes.subarray(i, i + 8192));
  const area = box(pos.x + (pos.w - w) / 2, pos.y + (pos.h - h - 30) / 2, w, h);
  slide.addImage({ ...position(area), data: 'data:image/png;base64,' + btoa(binary) });
  return true;
}

export async function buildPptx(stage: HTMLElement | null, version: VersionExport, zone: string, language = version.language || 'zh-CN') {
  const doc = buildVersionExportDoc(version, language, undefined, zone, 'pptx');
  const { pages, t } = planPptx(doc, language, zone);
  const deck = new PptxGenJS();
  deck.layout = 'LAYOUT_WIDE';
  deck.author = deck.company = 'Picus';
  deck.title = doc.cover.fullTitle || doc.cover.title;
  defineMasters(deck);
  let native = 0, images = 0, unavailable = 0;
  for (const page of pages) {
    const slide = deck.addSlide({ masterName: page.master });
    for (const item of page.items) {
      const pos = position(item.pos);
      if (item.kind === 'text') {
        slide.addText(item.text, {
          ...pos, fontFace: item.mono ? monoFace : face, fontSize: item.size * 0.75,
          bold: item.bold, color: item.color, align: item.align || 'left', margin: 0, valign: 'middle',
          wrap: false, paraSpaceBefore: 0, paraSpaceAfter: 0, fit: 'shrink', lang: language,
        });
      } else if (item.kind === 'rule' || item.kind === 'event') {
        slide.addShape(item.kind === 'rule' ? deck.ShapeType.rect : deck.ShapeType.ellipse, {
          ...pos, fill: { color: item.color }, line: { transparency: 100 },
        });
      } else if (item.kind === 'table') {
        addTable(slide, item);
      } else if (item.chart) {
        addOfficeChart(deck, slide, item.chart, pos);
        native++;
      } else {
        const rendered = await addSnapshot(slide, stage, item.figure, item.pos).catch(() => false);
        if (rendered) images++;
        else unavailable++;
        const note = t.tr(rendered ? 'deck.figureSnapshot' : 'deck.figureUnavailable');
        const label = rendered ? { ...pos, y: pos.y + pos.h - inches(28), h: inches(28) } : pos;
        slide.addText(note, { ...label, fontFace: face, color: rendered ? INK_70 : WARN,
          fontSize: rendered ? 10 : 14, align: rendered ? 'right' : 'center', margin: 0, valign: 'middle' });
        page.notes.push(note);
      }
    }
    slide.addNotes(page.notes.join('\n'));
  }
  return { blob: await deck.write({ outputType: 'blob', compression: true }) as Blob, native, images, unavailable };
}
