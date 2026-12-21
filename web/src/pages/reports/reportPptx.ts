import PptxGenJS from 'pptxgenjs';
import { copyComputedStylesRecursive, svgToPngBlob } from './exportPanel';
import { editableChart, type OfficeChart } from './exportPlan';
import { BRAND, INK_100, INK_70, LINE_WEAK, OK, WARN, BAD, SURFACE_SUB } from './wordStyles';
import { DECK_WIDTH, DECK_HEIGHT } from './reportDeck';
import type { VersionExport } from './types';

type Slide = ReturnType<PptxGenJS['addSlide']>;
type Box = { x: number; y: number; w: number; h: number };
const fontFace = 'Microsoft YaHei';
const dpi = 96;

export function addOfficeChart(deck: PptxGenJS, slide: Slide, chart: OfficeChart, pos: Box) {
  slide.addChart(chart.kind === 'line' ? deck.ChartType.line : deck.ChartType.bar, chart.data, {
    ...pos, chartColors: [BRAND, OK, WARN, BAD, INK_70], barDir: chart.horizontal ? 'bar' : 'col',
    showLegend: chart.data.length > 1, legendPos: 'b', legendFontSize: 10,
    catAxisLabelFontSize: 9, valAxisLabelFontSize: 9, lineDataSymbol: 'none', lineSize: 2,
    catAxisLabelFrequency: String(Math.ceil(chart.data[0].values.length / 6)),
    showValAxisTitle: !!chart.unit, valAxisTitle: chart.unit, valAxisTitleFontSize: 10,
  });
}

function hex(css: string, fallback: string) {
  const rgb = css.match(/^rgba?\((\d+), (\d+), (\d+)/);
  return rgb ? rgb.slice(1).map(v => Number(v).toString(16).padStart(2, '0')).join('') : fallback;
}

function addTable(slide: Slide, table: HTMLTableElement, pos: Box) {
  const rows = [...table.rows].filter(r => r.getBoundingClientRect().height > 0);
  if (!rows.length || !rows[0].cells.length || rows.some(r => r.cells.length !== rows[0].cells.length ||
    [...r.cells].some(c => c.colSpan !== 1 || c.rowSpan !== 1))) return false;
  const rect = table.getBoundingClientRect();
  slide.addTable(rows.map(row => [...row.cells].map(c => ({
    text: c.innerText,
    options: {
      bold: c.tagName === 'TH', fill: { color: c.tagName === 'TH' ? SURFACE_SUB : 'FFFFFF' },
      color: hex(getComputedStyle(c).color, INK_100),
      fontSize: Math.max(7, parseFloat(getComputedStyle(c).fontSize) * 0.67),
    },
  }))), {
    ...pos, autoPage: false, margin: 0.03, fontFace, valign: 'middle',
    border: { type: 'solid', pt: 0.4, color: LINE_WEAK },
    colW: [...rows[0].cells].map(c => c.getBoundingClientRect().width / rect.width * pos.w),
    rowH: rows.map(r => r.getBoundingClientRect().height / rect.height * pos.h),
  });
  return true;
}

async function paintSvg(slide: Slide, svg: SVGSVGElement, pos: Box) {
  const clone = svg.cloneNode(true) as SVGSVGElement;
  copyComputedStylesRecursive(svg, clone);
  const w = Math.ceil(pos.w * dpi), h = Math.ceil(pos.h * dpi);
  clone.style.width = w + 'px';
  clone.style.height = h + 'px';
  const blob = await svgToPngBlob(new XMLSerializer().serializeToString(clone), w, h, 2);
  const bytes = new Uint8Array(await blob.arrayBuffer());
  let binary = '';
  for (let i = 0; i < bytes.length; i += 8192) binary += String.fromCharCode(...bytes.subarray(i, i + 8192));
  slide.addImage({ ...pos, data: 'data:image/png;base64,' + btoa(binary) });
}

// Capture exactly the fixed 16:9 print stage. Transform client coordinates back
// to slide inches, including when the responsive preview is scaled down.
export async function buildPptx(stage: HTMLElement, version: VersionExport, zone: string) {
  const deck = new PptxGenJS();
  deck.layout = 'LAYOUT_WIDE';
  deck.author = deck.company = 'Picus';
  const source = 'Picus #' + version.id + ' · v' + version.version + ' · ' + zone;
  deck.title = source;
  const blocks = new Map(version.snapshot.blocks.map(b => [b.key, b]));
  const pages = stage.querySelectorAll<HTMLElement>('.report-deck-slide');
  if (!pages.length) throw new Error('Missing slide preview');
  let native = 0, images = 0;
  for (const page of pages) {
    const slide = deck.addSlide();
    const bounds = page.getBoundingClientRect();
    if (!bounds.width || !bounds.height) throw new Error('Missing slide layout');
    const sx = DECK_WIDTH / bounds.width / dpi, sy = DECK_HEIGHT / bounds.height / dpi;
    const place = (r: DOMRect) => ({ x: (r.x - bounds.x) * sx, y: (r.y - bounds.y) * sy, w: r.width * sx, h: r.height * sy });
    const notes = [source];
    slide.background = { color: hex(getComputedStyle(page).backgroundColor, page.classList.contains('report-deck-slide-dark') ? INK_100 : 'FFFFFF') };
    const range = document.createRange();
    const raster: Promise<void>[] = [];
    function visit(el: Element) {
      const style = getComputedStyle(el);
      if (style.display === 'none' || style.visibility === 'hidden' || style.opacity === '0' || el.hasAttribute('data-export-hide')) return;
      const pos = place(el.getBoundingClientRect());
      const figure = el.getAttribute('data-figure-key');
      if (figure) {
        const block = blocks.get(figure);
        if (!block) throw new Error('Missing chart source');
        const nativeChart = editableChart(block, zone);
        notes.push([figure, ...(block.refs ?? [])].join(' · '));
        if (nativeChart && pos.w > 0 && pos.h > 0) {
          addOfficeChart(deck, slide, nativeChart, pos);
          native++;
          return;
        }
        if (el.querySelector('svg')) images++;
      }
      if (el instanceof SVGSVGElement) {
        if (pos.w > 0 && pos.h > 0) raster.push(paintSvg(slide, el, pos));
        return;
      }
      if (el instanceof HTMLTableElement && addTable(slide, el, pos)) return;
      if (el !== page && pos.w && pos.h && /^rgb\(/.test(style.backgroundColor)) {
        slide.addShape(deck.ShapeType.rect, { ...pos, fill: { color: hex(style.backgroundColor, 'FFFFFF') }, line: { transparency: 100 } });
      }
      for (const child of el.childNodes) {
        if (child instanceof Element) { visit(child); continue; }
        if (!(child instanceof Text) || !child.data.trim()) continue;
        range.selectNodeContents(child);
        const box = place(range.getBoundingClientRect());
        const singleLine = range.getClientRects().length === 1;
        if (singleLine) {
          const available = Math.max(0, DECK_WIDTH / dpi - box.x - box.w - 0.05);
          box.w += Math.min(available, 0.08 + box.w * 0.05);
        }
        if (!box.w || !box.h) continue;
        slide.addText(child.data.trim(), {
          ...box, fontFace, fontSize: parseFloat(style.fontSize) * 0.72, bold: Number(style.fontWeight) >= 600,
          color: hex(style.color, INK_100), align: style.textAlign === 'center' ? 'center' : 'left',
          margin: 0, wrap: !singleLine, paraSpaceAfter: 0, breakLine: false, fit: 'shrink', valign: 'middle',
        });
      }
    }
    visit(page);
    await Promise.all(raster);
    slide.addNotes(notes.join('\n'));
  }
  return { blob: await deck.write({ outputType: 'blob' }) as Blob, native, images };
}
