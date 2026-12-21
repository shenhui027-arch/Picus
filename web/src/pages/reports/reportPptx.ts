import PptxGenJS from 'pptxgenjs';
import { copyComputedStylesRecursive, svgToPngBlob } from './exportPanel';
import { addOfficeChart } from './deckCharts';
import { masterDesign, vectorData } from './deckArtwork';
import { tablePaint, type Master, type Template, type TemplateChoice } from './deckTemplates';
import { buildVersionExportDoc, type ReportFigure } from './reportDoc';
import { box, face, monoFace, type Box, type TablePart } from './pptxLayout';
import { planPptx } from './pptxPlan';
import { INK_70, WARN } from './wordStyles';
import type { VersionExport } from './types';

type Slide = ReturnType<PptxGenJS['addSlide']>;
const inches = (n: number) => n / 96;
const position = ({ x, y, w, h }: Box) => box(inches(x), inches(y), inches(w), inches(h));

function defineMasters(deck: PptxGenJS, template: Template) {
  deck.theme = { headFontFace: face, bodyFontFace: face };
  for (const title of Object.keys(template.sheets) as Master[]) {
    const { stock, bars, wordmark, artwork } = masterDesign(template, title);
    deck.defineSlideMaster({
      title, margin: 0, background: { color: stock.background },
      objects: [
        ...bars.map(({ area, color }) => ({
          rect: { ...position(area), fill: { color }, line: { transparency: 100 } },
        })),
        ...artwork.map(({ svg, area }) => ({ image: { ...position(area), data: vectorData(svg), altText: 'Picus' } })),
        { text: { text: 'Picus', options: {
          ...position(wordmark.area), margin: 0, fontFace: face, fontSize: wordmark.size * 0.75,
          bold: true, color: wordmark.color, valign: 'middle', align: 'left',
        } } },
      ],
    });
  }
}

function addTable(slide: Slide, part: TablePart, template: Template) {
  const none = { type: 'none' as const, pt: 0, color: 'FFFFFF' };
  const rows = part.rows.map((row, i) => {
    const { fill, ink } = tablePaint(template, i);
    return row.map((cell, j) => ({
      text: cell.text,
      options: {
        fontFace: cell.mono ? monoFace : face,
        bold: !i || !!cell.bold,
        align: (part.right[j] ? 'right' : 'left') as 'right' | 'left',
        fill: { color: fill },
        color: i && cell.color ? template.interior.semanticInk(cell.color) : ink,
      },
    }));
  });
  slide.addTable(rows, {
    ...position(part.pos), autoPage: false, margin: [inches(3), inches(10), inches(3), inches(10)], valign: 'middle',
    fontSize: part.size * 0.75, fontFace: face, colW: part.widths.map(inches), rowH: part.heights.map(inches),
    border: [none, none, { type: 'solid', pt: 0.6, color: template.interior.line }, none],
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
  const blob = await svgToPngBlob(plot.svg, Math.ceil(w), Math.ceil(h), 2, (fig.svg && fig.block.type !== 'topology') || fig.block.type === 'sparkline' ? '#ffffff' : '');
  const bytes = new Uint8Array(await blob.arrayBuffer());
  let binary = '';
  for (let i = 0; i < bytes.length; i += 8192) binary += String.fromCharCode(...bytes.subarray(i, i + 8192));
  const area = box(pos.x + (pos.w - w) / 2, pos.y + (pos.h - h - 30) / 2, w, h);
  slide.addImage({ ...position(area), data: 'data:image/png;base64,' + btoa(binary) });
  return true;
}

export async function buildPptx(stage: HTMLElement | null, version: VersionExport, zone: string, language = version.language || 'zh-CN', choice?: TemplateChoice) {
  const doc = buildVersionExportDoc(version, language, undefined, zone, 'pptx');
  const { pages, t, template } = planPptx(doc, language, zone, choice);
  const deck = new PptxGenJS();
  deck.layout = 'LAYOUT_WIDE';
  deck.author = deck.company = 'Picus';
  deck.title = doc.cover.fullTitle || doc.cover.title;
  defineMasters(deck, template);
  let native = 0, images = 0, unavailable = 0;
  const drawings = pages.reduce((sum, page) => sum + (page.drawings?.length ?? 0), 0);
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
      } else if (item.kind === 'band') {
        const top = inches(item.left), end = inches(item.right), depth = inches(item.thickness);
        const w = pos.w, mid = w / 2;
        // PptxGenJS implements custGeom but omits its name in SHAPE_NAME.
        // Both curves share the preview's relative coordinates and opacity.
        slide.addShape('custGeom' as PptxGenJS.SHAPE_NAME, {
          ...pos, fill: { color: item.color, transparency: 44 }, line: { transparency: 100 },
          points: [
            { x: 0, y: top },
            { x: w, y: end, curve: { type: 'cubic', x1: mid, y1: top, x2: mid, y2: end } },
            { x: w, y: end + depth },
            { x: 0, y: top + depth, curve: { type: 'cubic', x1: mid, y1: end + depth, x2: mid, y2: top + depth } },
            { close: true },
          ],
        });
      } else if (item.kind === 'rule' || item.kind === 'event') {
        slide.addShape(item.kind === 'rule' ? deck.ShapeType.rect : deck.ShapeType.ellipse, {
          ...pos, fill: { color: item.color }, line: { transparency: 100 },
        });
      } else if (item.kind === 'table') {
        addTable(slide, item, template);
      } else if (item.chart) {
        addOfficeChart(deck, slide, item.chart, pos, template.interior.series, template.interior.scheme);
        native++;
      } else {
        const rendered = await addSnapshot(slide, stage, item.figure, item.pos).catch(() => false);
        if (rendered) images++;
        else unavailable++;
        const note = t.tr(rendered ? 'deck.figureSnapshot' : 'deck.figureUnavailable');
        const label = rendered ? { ...pos, y: pos.y + pos.h - inches(28), h: inches(28) } : pos;
        slide.addText(note, { ...label, fontFace: face, color: rendered ? template.interior.semanticInk(INK_70) : WARN,
          fontSize: rendered ? 10 : 14, align: rendered ? 'right' : 'center', margin: 0, valign: 'middle' });
        page.notes.push(note);
      }
    }
    slide.addNotes(page.notes.join('\n'));
  }
  return { pages: pages.length, template: template.id, blob: await deck.write({ outputType: 'blob', compression: true }) as Blob, native, drawings, images, unavailable };
}
