import { copyToClipboard } from '../../lib/clipboard';
import { escapeXml, formatClock, formatDateTime } from '../../lib/format';
import { formatMetricValue, formatUnitLabel } from './format';
import { renderSingleChartSvg } from './blocks/chart/ssrChart';
import { REPORT_PALETTE } from './layoutTokens';
import type { ChartBlockData, PanelExportMeta, ResolvedBlock, TableBlockData } from './types';

export type PanelExportFormat = 'clipboard-png2x' | 'png-2x' | 'png-3x' | 'svg';

function safeFileBase(title: string): string {
  return (
    title
      .replace(/[\\/:*?"<>|\u0000-\u001f]+/g, '-')
      .replace(/\s+/g, '-')
      .replace(/-+/g, '-')
      .replace(/^-|-$/g, '')
      .slice(0, 56) || 'picus-panel'
  );
}

function truncateText(text: string, maxChars: number): string {
  return text.length > maxChars ? `${text.slice(0, maxChars - 1)}…` : text;
}

/**
 * Cuts `text` with an ellipsis until it measures within `maxWidth` in `font`. Without a 2D context it
 * falls back to `fallbackChars`, a cap at which full-width CJK glyphs still fit.
 */
function fitText(text: string, maxWidth: number, font: string, fallbackChars: number): string {
  const ctx = document.createElement('canvas').getContext('2d');
  if (!ctx) return truncateText(text, fallbackChars);
  ctx.font = font;
  const fits = (candidate: string) => {
    const metrics = ctx.measureText(candidate);
    return Math.max(metrics.width, metrics.actualBoundingBoxRight || 0) <= maxWidth;
  };
  if (fits(text)) return text;
  const characters = typeof Intl.Segmenter === 'function'
    ? Array.from(new Intl.Segmenter().segment(text), ({ segment }) => segment)
    : Array.from(text);
  do {
    characters.pop();
    text = `${characters.join('').trimEnd()}…`;
  } while (!fits(text) && characters.length > 0);
  return text;
}

function formatExportTimestamp(isoOrDate: Date, timezone?: string): string {
  return formatDateTime(isoOrDate, timezone, {
    year: 'numeric',
    month: '2-digit',
    day: '2-digit',
    hour: '2-digit',
    minute: '2-digit',
    hourCycle: 'h23',
  });
}

function buildAttributionText(meta: PanelExportMeta): { left: string; right: string } {
  const tz = meta.timezone || 'UTC';
  const leftParts = ['Picus'];
  if (meta.object) leftParts.push(meta.object);
  else if (meta.reportTitle) leftParts.push(truncateText(meta.reportTitle, 32));
  if (meta.version) leftParts.push(`v${meta.version}`);
  leftParts.push(tz);

  const stamp = formatExportTimestamp(new Date(), tz);
  const rightParts = [stamp];
  if (meta.sourceSummary) rightParts.push(meta.sourceSummary);
  return {
    left: leftParts.join(' · '),
    right: rightParts.join(' · '),
  };
}

function svgToDataUrl(svgMarkup: string): string {
  const bytes = new TextEncoder().encode(svgMarkup);
  let binary = '';
  const chunkSize = 0x8000;
  for (let i = 0; i < bytes.length; i += chunkSize) {
    binary += String.fromCharCode(...bytes.subarray(i, i + chunkSize));
  }
  return `data:image/svg+xml;base64,${btoa(binary)}`;
}

export async function svgToPngBlob(svgMarkup: string, width: number, height: number, scale = 2, background = '#ffffff'): Promise<Blob> {
  const dataUrl = svgToDataUrl(svgMarkup);
  const img = new Image();
  img.decoding = 'async';

  await new Promise<void>((resolve, reject) => {
    img.onload = () => resolve();
    img.onerror = () => reject(new Error('Failed to rasterize panel SVG'));
    img.src = dataUrl;
  });

  const canvas = document.createElement('canvas');
  canvas.width = Math.round(width * scale);
  canvas.height = Math.round(height * scale);
  const ctx = canvas.getContext('2d');
  if (!ctx) throw new Error('Canvas 2D context unavailable');
  if (background) {
    ctx.fillStyle = background;
    ctx.fillRect(0, 0, canvas.width, canvas.height);
  }
  ctx.drawImage(img, 0, 0, canvas.width, canvas.height);

  return new Promise<Blob>((resolve, reject) => {
    canvas.toBlob(
      blob => (blob ? resolve(blob) : reject(new Error('PNG encoding failed'))),
      'image/png',
    );
  });
}

async function deliverBlob(
  blob: Blob,
  filename: string,
  toClipboard: boolean,
): Promise<'copied' | 'downloaded'> {
  if (toClipboard && await copyToClipboard(blob)) return 'copied';
  const url = URL.createObjectURL(blob);
  const link = document.createElement('a');
  link.href = url;
  link.download = filename;
  document.body.appendChild(link);
  link.click();
  link.remove();
  window.setTimeout(() => URL.revokeObjectURL(url), 60_000);
  return 'downloaded';
}

function buildChartHighlightSubtitle(
  data: ChartBlockData,
  visuals: Awaited<ReturnType<typeof renderSingleChartSvg>> extends infer R
    ? R extends { visuals: infer V }
      ? V
      : never
    : never,
  legendLabels: { peak: string; last: string },
  timezone?: string,
): string {
  if (data.highlight?.text) return data.highlight.text;
  if (visuals.length === 0) return '';
  const lead = visuals.reduce((best, cur) => {
    if (cur.maxValue === null) return best;
    if (!best || best.maxValue === null || cur.maxValue > best.maxValue) return cur;
    return best;
  }, visuals[0]);
  if (!lead || lead.maxValue === null) return '';
  const maxText = formatMetricValue(lead.maxValue, lead.unit);
  const atText =
    data.time_x !== false && lead.maxAt !== null
      ? formatClock(new Date(lead.maxAt).toISOString(), timezone, false)
      : '';
  const lastText = lead.lastValue !== null ? formatMetricValue(lead.lastValue, lead.unit) : '';
  const parts = [`${lead.name}: ${legendLabels.peak} ${maxText}${atText ? ` @ ${atText}` : ''}`];
  if (lastText) parts.push(`${legendLabels.last} ${lastText}`);
  return parts.join(' · ');
}

async function buildChartCardSvg(
  chartData: ChartBlockData,
  title: string,
  meta: PanelExportMeta,
  resolveSliceLabel: (key?: string, fallback?: string) => string,
  legendLabels: { series: string; last: string; peak: string; avg: string },
  language?: string,
): Promise<{ svg: string; width: number; height: number }> {
  const W = 960;
  const H = 540;
  const padX = 34;
  const headerH = 74;
  const footerH = 38;
  const isTimeSeries = (chartData.kind ?? 'line') === 'line' || chartData.kind === 'area';

  // Reserve legend rows for time-series charts below the plot area.
  const preliminarySeriesCount = isTimeSeries ? Math.min(4, chartData.series?.length ?? 0) : 0;
  const legendH = preliminarySeriesCount > 0 ? 28 + preliminarySeriesCount * 22 : 0;
  const chartTop = headerH + 8;
  const chartH = Math.max(220, H - chartTop - legendH - footerH - 12);
  const chartW = W - padX * 2;

  const rendered = await renderSingleChartSvg(chartData, {
    theme: 'light',
    width: chartW,
    height: chartH,
    timezone: meta.timezone,
    language,
    resolveSliceLabel,
  });
  if (!rendered) {
    throw new Error('Chart has no renderable data');
  }

  const subtitle = buildChartHighlightSubtitle(chartData, rendered.visuals, legendLabels, meta.timezone);
  const footer = buildAttributionText(meta);
  // Canvas expects CSS font syntax. Only the serialized SVG needs XML entities.
  const family = REPORT_PALETTE.fontSans;
  const fontSans = escapeXml(family);
  const fontMono = escapeXml(REPORT_PALETTE.fontMono);
  const titleSize = 20;
  const titleWeight = 700;
  // 40 / 70 wide CJK glyphs at 20px / 12.5px still fit the chart width when canvas is unavailable.
  const fittedTitle = fitText(title, chartW, `${titleWeight} ${titleSize}px ${family}`, 40);
  const subtitleSize = 12.5;
  const fittedSubtitle = subtitle ? fitText(subtitle, chartW, `${subtitleSize}px ${family}`, 70) : '';
  const footerFont = `11px ${family}`;
  const footerLeft = fitText(footer.left, chartW * 0.4, footerFont, 52);
  const footerRight = fitText(footer.right, chartW * 0.58, footerFont, 80);

  // Extract inner SVG body and wrap inside a translated <svg> viewport.
  const innerChartSvg = rendered.svg.replace(/^<svg\b[^>]*>/, '').replace(/<\/svg>\s*$/, '');
  const legendTop = chartTop + chartH + 8;

  const legendRows = isTimeSeries
    ? rendered.visuals.slice(0, 4).map((vis, idx) => {
        const y = legendTop + 22 + idx * 22;
        const unitTag = chartData.axis_units ? formatUnitLabel(vis.unit) : '';
        const nameText = truncateText(unitTag ? `${vis.name} (${unitTag})` : vis.name, 42);
        const lastStr = vis.lastValue === null ? '—' : formatMetricValue(vis.lastValue, vis.unit);
        const peakStr = vis.maxValue === null ? '—' : formatMetricValue(vis.maxValue, vis.unit);
        const avgStr = vis.avgValue === null ? '—' : formatMetricValue(vis.avgValue, vis.unit);
        const dash = vis.dash === 'dashed' ? 'stroke-dasharray="4 3"' : vis.dash === 'dotted' ? 'stroke-dasharray="2 2"' : '';
        return `
          <line x1="${padX}" y1="${y - 4}" x2="${padX + 16}" y2="${y - 4}" stroke="${escapeXml(vis.color)}" stroke-width="2.5" ${dash} />
          <text x="${padX + 24}" y="${y}" fill="${REPORT_PALETTE.text}" font-size="12" font-weight="500" font-family="${fontSans}">${escapeXml(nameText)}</text>
          <text x="${W - padX - 220}" y="${y}" text-anchor="end" fill="${REPORT_PALETTE.text}" font-size="12" font-weight="600" font-family="${fontSans}">${escapeXml(lastStr)}</text>
          <text x="${W - padX - 110}" y="${y}" text-anchor="end" fill="${REPORT_PALETTE.muted}" font-size="12" font-family="${fontSans}">${escapeXml(peakStr)}</text>
          <text x="${W - padX}" y="${y}" text-anchor="end" fill="${REPORT_PALETTE.muted}" font-size="12" font-family="${fontSans}">${escapeXml(avgStr)}</text>
        `;
      }).join('')
    : '';

  const legendBlock =
    isTimeSeries && rendered.visuals.length > 0
      ? `
        <line x1="${padX}" y1="${legendTop - 2}" x2="${W - padX}" y2="${legendTop - 2}" stroke="${REPORT_PALETTE.line}" stroke-width="1" />
        <text x="${padX}" y="${legendTop + 12}" fill="${REPORT_PALETTE.dim}" font-size="10.5" font-weight="600" font-family="${fontSans}">${escapeXml(legendLabels.series)}</text>
        <text x="${W - padX - 220}" y="${legendTop + 12}" text-anchor="end" fill="${REPORT_PALETTE.dim}" font-size="10.5" font-weight="600" font-family="${fontSans}">${escapeXml(legendLabels.last)}</text>
        <text x="${W - padX - 110}" y="${legendTop + 12}" text-anchor="end" fill="${REPORT_PALETTE.dim}" font-size="10.5" font-weight="600" font-family="${fontSans}">${escapeXml(legendLabels.peak)}</text>
        <text x="${W - padX}" y="${legendTop + 12}" text-anchor="end" fill="${REPORT_PALETTE.dim}" font-size="10.5" font-weight="600" font-family="${fontSans}">${escapeXml(legendLabels.avg)}</text>
        ${legendRows}
      `
      : '';

  const tagText = meta.object ? `${meta.object}` : '';

  const svg = [
    `<svg xmlns="http://www.w3.org/2000/svg" width="${W}" height="${H}" viewBox="0 0 ${W} ${H}">`,
    `<rect x="0.5" y="0.5" width="${W - 1}" height="${H - 1}" rx="11.5" fill="#ffffff" stroke="${REPORT_PALETTE.line}" stroke-width="1" />`,
    `<text x="${padX}" y="30" fill="${REPORT_PALETTE.accent}" font-size="11" font-weight="700" letter-spacing="0.8" font-family="${fontMono}">PICUS</text>`,
    tagText
      ? `<text x="${padX + 52}" y="30" fill="${REPORT_PALETTE.dim}" font-size="11.5" font-family="${fontMono}">${escapeXml(truncateText(tagText, 40))}</text>`
      : '',
    `<text x="${padX}" y="54" fill="${REPORT_PALETTE.text}" font-size="${titleSize}" font-weight="${titleWeight}" font-family="${fontSans}">${escapeXml(fittedTitle)}</text>`,
    fittedSubtitle
      ? `<text x="${padX}" y="72" fill="${REPORT_PALETTE.muted}" font-size="${subtitleSize}" font-family="${fontSans}">${escapeXml(fittedSubtitle)}</text>`
      : '',
    `<line x1="${padX}" y1="${headerH + 4}" x2="${W - padX}" y2="${headerH + 4}" stroke="${REPORT_PALETTE.line}" stroke-width="1" />`,
    `<svg x="${padX}" y="${chartTop}" width="${chartW}" height="${chartH}" viewBox="0 0 ${chartW} ${chartH}">${innerChartSvg}</svg>`,
    legendBlock,
    `<line x1="${padX}" y1="${H - footerH}" x2="${W - padX}" y2="${H - footerH}" stroke="${REPORT_PALETTE.line}" stroke-width="1" />`,
    `<text x="${padX}" y="${H - 14}" fill="${REPORT_PALETTE.dim}" font-size="11" font-family="${fontSans}">${escapeXml(footerLeft)}</text>`,
    `<text x="${W - padX}" y="${H - 14}" text-anchor="end" fill="${REPORT_PALETTE.dim}" font-size="11" font-family="${fontSans}">${escapeXml(footerRight)}</text>`,
    `</svg>`,
  ].join('\n');

  return { svg, width: W, height: H };
}

const INLINED_PROPS = [
  'display',
  'position',
  'top',
  'right',
  'bottom',
  'left',
  'flex-direction',
  'flex-wrap',
  'align-items',
  'justify-content',
  'gap',
  'row-gap',
  'column-gap',
  'flex',
  'flex-grow',
  'flex-shrink',
  'grid-template-columns',
  'grid-column',
  'width',
  'min-width',
  'max-width',
  'height',
  'min-height',
  'max-height',
  'margin-top',
  'margin-right',
  'margin-bottom',
  'margin-left',
  'padding-top',
  'padding-right',
  'padding-bottom',
  'padding-left',
  'box-sizing',
  'overflow',
  'background-color',
  'background-image',
  'color',
  'font-family',
  'font-size',
  'font-weight',
  'font-variant-numeric',
  'line-height',
  'letter-spacing',
  'text-align',
  'white-space',
  'word-break',
  'border-top-width',
  'border-right-width',
  'border-bottom-width',
  'border-left-width',
  'border-top-style',
  'border-right-style',
  'border-bottom-style',
  'border-left-style',
  'border-top-color',
  'border-right-color',
  'border-bottom-color',
  'border-left-color',
  'border-radius',
  'border-collapse',
  'opacity',
  'fill',
  'stroke',
  'stroke-width',
  'stroke-dasharray',
  'stroke-linecap',
  'stroke-linejoin',
];

export function copyComputedStylesRecursive(live: Element, target: Element): void {
  const cs = window.getComputedStyle(live);
  if (target instanceof HTMLElement || target instanceof SVGElement) {
    for (const prop of INLINED_PROPS) {
      const val = cs.getPropertyValue(prop);
      if (val) target.style.setProperty(prop, val);
    }
  }
  const liveKids = live.children;
  const targetKids = target.children;
  const count = Math.min(liveKids.length, targetKids.length);
  for (let i = 0; i < count; i += 1) {
    copyComputedStylesRecursive(liveKids[i], targetKids[i]);
  }
}

async function buildDomCardSvg(
  panelEl: HTMLElement,
  title: string,
  meta: PanelExportMeta,
): Promise<{ svg: string; width: number; height: number }> {
  const W = 960;
  const host = document.createElement('div');
  host.style.cssText = 'position:fixed;left:-10000px;top:0;width:960px;z-index:-1;pointer-events:none;';

  // Use the existing scoped light theme. Injecting the offline document's
  // :root and body rules here would restyle the live console during capture.
  const card = document.createElement('div');
  card.className = 'report-static report-theme-light';
  card.style.cssText =
    'width:960px;background:#ffffff;color:var(--color-fg);border:1px solid var(--color-line);border-radius:12px;padding:22px 32px 18px;box-sizing:border-box;display:flex;flex-direction:column;gap:14px;';

  const header = document.createElement('div');
  header.style.cssText = 'display:flex;flex-direction:column;gap:4px;padding-bottom:12px;border-bottom:1px solid var(--color-line);';
  const metaLine = document.createElement('div');
  metaLine.style.cssText = 'display:flex;align-items:center;gap:10px;font-family:var(--font-mono);font-size:11px;color:var(--color-dim);';
  const brandSpan = document.createElement('span');
  brandSpan.textContent = 'PICUS';
  brandSpan.style.cssText = 'font-weight:700;letter-spacing:0.8px;color:var(--color-accent);';
  metaLine.appendChild(brandSpan);
  if (meta.object) {
    const objSpan = document.createElement('span');
    objSpan.textContent = meta.object;
    metaLine.appendChild(objSpan);
  }
  const hTitle = document.createElement('div');
  hTitle.textContent = title;
  hTitle.style.cssText = 'font-size:20px;font-weight:700;line-height:26px;color:var(--color-fg);';
  header.append(metaLine, hTitle);

  const bodyClone = panelEl.cloneNode(true) as HTMLElement;
  bodyClone.querySelectorAll('[data-export-hide], script, iframe').forEach(el => el.remove());
  for (const btn of Array.from(bodyClone.querySelectorAll('button'))) {
    const div = document.createElement('div');
    const cls = btn.getAttribute('class');
    const st = btn.getAttribute('style');
    if (cls) div.setAttribute('class', cls);
    if (st) div.setAttribute('style', st);
    while (btn.firstChild) div.appendChild(btn.firstChild);
    btn.replaceWith(div);
  }

  const footerMeta = buildAttributionText(meta);
  const footer = document.createElement('div');
  footer.style.cssText =
    'display:flex;align-items:center;justify-content:space-between;gap:12px;padding-top:10px;border-top:1px solid var(--color-line);font-family:var(--font-mono);font-size:11px;color:var(--color-dim);';
  const fLeft = document.createElement('span');
  fLeft.textContent = footerMeta.left;
  const fRight = document.createElement('span');
  fRight.textContent = footerMeta.right;
  footer.append(fLeft, fRight);

  card.append(header, bodyClone, footer);
  host.appendChild(card);
  document.body.appendChild(host);

  try {
    const rect = card.getBoundingClientRect();
    const height = Math.max(260, Math.ceil(rect.height));
    const snapshotNode = card.cloneNode(true) as HTMLElement;
    copyComputedStylesRecursive(card, snapshotNode);
    snapshotNode.setAttribute('xmlns', 'http://www.w3.org/1999/xhtml');
    const serialized = new XMLSerializer().serializeToString(snapshotNode);
    const svg = [
      `<svg xmlns="http://www.w3.org/2000/svg" width="${W}" height="${height}" viewBox="0 0 ${W} ${height}">`,
      `<rect width="${W}" height="${height}" rx="12" fill="#ffffff" />`,
      `<foreignObject x="0" y="0" width="${W}" height="${height}">${serialized}</foreignObject>`,
      `</svg>`,
    ].join('\n');
    return { svg, width: W, height };
  } finally {
    host.remove();
  }
}

/**
 * Exports any single report panel (ECharts SSR vector for charts, light presentation DOM capture
 * for KPIs/tables/topologies/waterfalls) as clipboard PNG, 2x/3x PNG download, or vector SVG.
 */
export async function exportPanel(
  block: ResolvedBlock,
  panelEl: HTMLElement | null,
  format: PanelExportFormat,
  meta: PanelExportMeta,
  opts: {
    title: string;
    language?: string;
    chartMode?: 'chart' | 'table';
    groupKeys?: string[];
    unavailable?: string;
    resolveSliceLabel: (key?: string, fallback?: string) => string;
    legendLabels: { series: string; last: string; peak: string; avg: string };
  },
): Promise<'copied' | 'downloaded'> {
  const unavailable = () => new Error(opts.unavailable ?? 'Panel unavailable for export');
  if (meta.reportId != null || meta.version != null) {
    if (!meta.reportId || !meta.version) throw unavailable();
    const { loadVersionPanel, renderPanelBody } = await import('./exportPanelSource');
    const fresh = await loadVersionPanel(meta.reportId, meta.version, block.key, block.type, opts.chartMode, opts.groupKeys);
    if (!fresh) throw unavailable();
    block = fresh.block;
    meta = fresh.meta;
    opts = { ...opts, title: fresh.title, ...fresh.chart };
    panelEl = fresh.body ? renderPanelBody(fresh.body) : null;
  } else if (block.refs?.some(ref => ref.startsWith('display:')) ||
    block.type === 'table' && (block.data as TableBlockData | undefined)?.figure) {
    // A frozen display must never fall back to a clone of the interactive UI.
    throw unavailable();
  }
  const { svg, width, height } =
    block.type === 'chart' && block.data
      ? await buildChartCardSvg(
          block.data as ChartBlockData,
          opts.title,
          meta,
          opts.resolveSliceLabel,
          opts.legendLabels,
          opts.language,
        )
      : panelEl
        ? await buildDomCardSvg(panelEl, opts.title, meta)
        : (() => {
            throw unavailable();
          })();

  const baseName = safeFileBase(`${meta.object ? `${meta.object}-` : ''}${opts.title}`);
  if (format === 'svg') {
    const blob = new Blob([svg], { type: 'image/svg+xml;charset=utf-8' });
    return deliverBlob(blob, `${baseName}.svg`, false);
  }

  const scale: 2 | 3 = format === 'png-3x' ? 3 : 2;
  const pngBlob = await svgToPngBlob(svg, width, height, scale);
  return deliverBlob(pngBlob, `${baseName}-${scale}x.png`, format === 'clipboard-png2x');
}
