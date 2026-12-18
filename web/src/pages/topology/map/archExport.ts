import { createElement } from 'react';
import { renderToStaticMarkup } from 'react-dom/server';
import type { MapStatus } from './api';
import { layoutArch, type ArchBlock, type ArchLayout, type ArchModel, type ArchRow } from './archModel';
import {
  ARCH_FONT_SANS,
  ARCH_LABEL_COL_W,
  ARCH_SYS_HEAD_H,
  ArchLabelsContext,
  archPalette,
  archRowTierTone,
  type ArchThemePalette,
  bandSummaryLabel,
  layoutBandItems,
  layoutFoldedChips,
  pickExportLabels,
} from './archTheme';
import { ArchSvg } from './ArchView';
import { estimateTextWidth, statusDotShape } from './visual';

/** Export panel choices (§5.5 导出). */
export interface ArchExportOptions {
  format: 'svg' | 'png' | 'drawio';
  theme: 'light' | 'dark';
  ratio: '16:9' | '4:3' | 'content';
  showStatus: boolean;
  expandMembers: boolean;
  showProtocols: boolean;
  /** Title, scope ("全部" or a system), data time and source line printed on the picture. */
  title: string;
  scope: string;
  dataTime: string;
  source: string;
}

const LINKED_ROWS: readonly ArchRow[] = ['users', 'access', 'app', 'middleware', 'data'];

function exportSourceLine(arch: ArchLayout, options: ArchExportOptions, orphanLabel: (count: number) => string) {
  return [
    options.dataTime.trim(),
    options.source.trim(),
    arch.model.orphanCount > 0 ? orphanLabel(arch.model.orphanCount) : '',
  ].filter(Boolean).join(' · ');
}

/** Use the page's full host band, including hosts folded into an overflow chip. */
function hostLegendRows(arch: ArchLayout, width: number): string[] {
  const band = arch.model.bands.find(b => b.row === 'infra');
  if (!band || !arch.model.hosts) return [];
  const ids = new Set(band.items.flatMap(item => item.hostIds ?? []));
  const hosts = arch.model.hosts.filter(h => h.code && ids.has(h.id)).sort((a, b) => (a.code ?? '').localeCompare(b.code ?? '', 'en', { numeric: true }));
  const rows: string[] = [];
  let row = '';
  for (const host of hosts) {
    const entry = `${host.code} → ${host.name}`;
    const next = row ? `${row}   ·   ${entry}` : entry;
    if (estimateTextWidth(next, 12) <= width) {
      row = next;
      continue;
    }
    if (row) rows.push(row);
    row = '';
    for (const ch of entry) {
      if (estimateTextWidth(row + ch, 12) > width) {
        rows.push(row);
        row = '';
      }
      row += ch;
    }
  }
  if (row) rows.push(row);
  return rows;
}

function escapeXml(raw: string): string {
  return raw
    .replaceAll('&', '&amp;')
    .replaceAll('<', '&lt;')
    .replaceAll('>', '&gt;')
    .replaceAll('"', '&quot;')
    .replaceAll("'", '&#39;');
}

function stripOuterSvg(markup: string): string {
  const start = markup.indexOf('>');
  const end = markup.lastIndexOf('</svg>');
  if (start < 0 || end <= start) return markup;
  return markup.slice(start + 1, end);
}

/**
 * Serialises the same ArchSvg markup the screen draws, with light or dark tokens inlined:
 * text stays text, styles inline, no external references (fonts, images, CSS).
 */
export function archToSvg(arch: ArchLayout, options: ArchExportOptions): string {
  const pal = archPalette(options.theme);
  const labels = pickExportLabels(`${options.title} ${options.scope} ${options.source}`);

  const innerSvg = renderToStaticMarkup(
    createElement(
      ArchLabelsContext.Provider,
      { value: labels },
      createElement(ArchSvg, {
        arch,
        theme: options.theme,
        showStatus: options.showStatus,
        showProtocols: options.showProtocols,
      }),
    ),
  );
  const innerBody = stripOuterSvg(innerSvg);

  const diagramW = Math.max(arch.width, 1);
  const diagramH = Math.max(arch.height, 1);
  const headerH = 54;
  const minW = Math.max(diagramW, 760);
  const hostRows = hostLegendRows(arch, minW - 48);
  const footerH = 62 + hostRows.length * 20;
  const minH = headerH + diagramH + footerH;

  let outerW = minW;
  let outerH = minH;
  if (options.ratio === '16:9' || options.ratio === '4:3') {
    const targetRatio = options.ratio === '16:9' ? 16 / 9 : 4 / 3;
    if (minW / minH < targetRatio) {
      outerH = minH;
      outerW = Math.ceil(minH * targetRatio);
    } else {
      outerW = minW;
      outerH = Math.ceil(minW / targetRatio);
    }
  }

  const offsetX = Math.round((outerW - diagramW) / 2);
  const middleH = outerH - headerH - footerH;
  const offsetY = headerH + Math.max(0, Math.round((middleH - diagramH) / 2));

  const titleText = options.title.trim() || 'Architecture';
  const scopeText = options.scope.trim();
  const titleW = estimateTextWidth(titleText, 16);

  const footerY = outerH - footerH;
  const row1Y = footerY + 18;
  const row2Y = footerY + 44;

  // Build inline vector legend items for footer (row 1: edges, instances, status shapes; row 2: tier colors + meta).
  const legendItems: string[] = [];
  let lx = 24;
  const addLineLegend = (label: string, stroke: string, dash?: string, hollow?: boolean) => {
    legendItems.push(
      `<line x1="${lx}" y1="${row1Y}" x2="${lx + 20}" y2="${row1Y}" stroke="${stroke}" stroke-width="${hollow ? 1.25 : 1.5}"${dash ? ` stroke-dasharray="${dash}"` : ''} stroke-linecap="round"/>`,
      `<path d="M${lx + 24},${row1Y}L${lx + 19},${row1Y - 3}L${lx + 19},${row1Y + 3}Z" fill="${hollow ? pal.bg : stroke}"${hollow ? ` stroke="${stroke}" stroke-width="1.2"` : ''}/>`,
      `<text x="${lx + 29}" y="${row1Y}" dominant-baseline="central" font-size="11" fill="${pal.muted}">${escapeXml(label)}</text>`,
    );
    lx += 34 + estimateTextWidth(label, 11) + 12;
  };

  addLineLegend(labels.legendSync, pal.edge);
  addLineLegend(labels.legendAsync, pal.edge, '8 4');
  addLineLegend(labels.legendTcp, pal.edgeWeak, '2 4', true);
  legendItems.push(
    `<text x="${lx}" y="${row1Y}" dominant-baseline="central" font-size="11" font-weight="600" font-family="${escapeXml(pal.fontMono)}" fill="${pal.muted}">×N</text>`,
    `<text x="${lx + 20}" y="${row1Y}" dominant-baseline="central" font-size="11" fill="${pal.muted}">${escapeXml(labels.legendInstances.replace(/^×N\s*/, ''))}</text>`,
  );
  lx += 24 + estimateTextWidth(labels.legendInstances, 11) + 10;

  if (options.showStatus) {
    const statusLegends: { status: MapStatus; label: string }[] = [
      { status: 'ok', label: labels.legendOk },
      { status: 'warn', label: labels.legendWarn },
      { status: 'bad', label: labels.legendBad },
      { status: 'unknown', label: labels.legendUnknown },
    ];
    for (const s of statusLegends) {
      const shape = statusDotShape(s.status);
      const cx = lx + 5;
      if (shape === 'circle') {
        legendItems.push(
          `<circle cx="${cx}" cy="${row1Y}" r="5.5" fill="${pal.ok}" opacity="0.16"/>`,
          `<circle cx="${cx}" cy="${row1Y}" r="3.5" fill="${pal.ok}"/>`,
        );
      } else if (shape === 'triangle') {
        legendItems.push(
          `<polygon points="${cx},${row1Y - 4.5} ${cx + 4.5},${row1Y + 4} ${cx - 4.5},${row1Y + 4}" fill="${pal.warn}"/>`,
        );
      } else if (shape === 'square') {
        legendItems.push(
          `<rect x="${cx - 6}" y="${row1Y - 6}" width="12" height="12" rx="3" fill="${pal.bad}" opacity="0.22"/>`,
          `<rect x="${cx - 4}" y="${row1Y - 4}" width="8" height="8" rx="2" fill="${pal.bad}"/>`,
        );
      } else {
        legendItems.push(
          `<circle cx="${cx}" cy="${row1Y}" r="3.5" fill="none" stroke="${pal.sub}" stroke-width="1.5"/>`,
        );
      }
      legendItems.push(
        `<text x="${lx + 14}" y="${row1Y}" dominant-baseline="central" font-size="11" fill="${pal.muted}">${escapeXml(s.label)}</text>`,
      );
      lx += 18 + estimateTextWidth(s.label, 11) + 10;
    }
  }

  let tx = 24;
  for (const row of ['access', 'app', 'middleware', 'data'] as const) {
    const tier = pal.tiers[archRowTierTone(row)];
    const label = labels.rows[row];
    legendItems.push(
      `<rect x="${tx}" y="${row2Y - 5}" width="10" height="10" rx="2.5" fill="${tier.soft}" stroke="${tier.fg}" stroke-width="1.4"/>`,
      `<text x="${tx + 15}" y="${row2Y}" dominant-baseline="central" font-size="11" fill="${pal.muted}">${escapeXml(label)}</text>`,
    );
    tx += 20 + estimateTextWidth(label, 11) + 12;
  }

  const metaRight = exportSourceLine(arch, options, labels.orphanCount);

  return [
    `<?xml version="1.0" encoding="UTF-8"?>`,
    `<svg xmlns="http://www.w3.org/2000/svg" width="${outerW}" height="${outerH}" viewBox="0 0 ${outerW} ${outerH}" font-family="${escapeXml(ARCH_FONT_SANS)}">`,
    `<rect x="0" y="0" width="${outerW}" height="${outerH}" fill="${pal.bg}"/>`,
    `<text x="24" y="29" font-size="16" font-weight="600" fill="${pal.fg}">${escapeXml(titleText)}</text>`,
    scopeText
      ? `<text x="${36 + titleW}" y="29" font-size="12" font-weight="500" fill="${pal.dim}">${escapeXml(scopeText)}</text>`
      : '',
    `<line x1="24" y1="${headerH - 1}" x2="${outerW - 24}" y2="${headerH - 1}" stroke="${pal.bandLine}" stroke-width="1"/>`,
    `<g transform="translate(${offsetX},${offsetY})">${innerBody}</g>`,
    `<line x1="24" y1="${footerY}" x2="${outerW - 24}" y2="${footerY}" stroke="${pal.bandLine}" stroke-width="1"/>`,
    ...legendItems,
    ...hostRows.map((row, i) =>
      `<text x="24" y="${row2Y + 20 * (i + 1)}" dominant-baseline="central" font-size="11" fill="${pal.fg}">${escapeXml(row)}</text>`,
    ),
    metaRight
      ? `<text x="${outerW - 24}" y="${row2Y}" text-anchor="end" dominant-baseline="central" font-size="11" fill="${pal.dim}">${escapeXml(metaRight)}</text>`
      : '',
    `</svg>`,
  ].join('');
}

function parseSvgSize(svg: string): { width: number; height: number } {
  const wMatch = /\bwidth="(\d+(?:\.\d+)?)"/.exec(svg);
  const hMatch = /\bheight="(\d+(?:\.\d+)?)"/.exec(svg);
  if (wMatch && hMatch) return { width: Number(wMatch[1]), height: Number(hMatch[1]) };
  return { width: 1600, height: 900 };
}

/** Rasterises archToSvg: padded to the ratio and centred, long edge ≥ 3200 px. */
export async function archToPng(arch: ArchLayout, options: ArchExportOptions): Promise<Blob> {
  const svg = archToSvg(arch, options);
  const pal = archPalette(options.theme);
  const { width, height } = parseSvgSize(svg);
  const longEdge = Math.max(width, height, 1);
  const scale = Math.min(8192 / longEdge, Math.max(2, 3200 / longEdge));

  const svgBlob = new Blob([svg], { type: 'image/svg+xml;charset=utf-8' });
  const url = URL.createObjectURL(svgBlob);

  try {
    const img = await new Promise<HTMLImageElement>((resolve, reject) => {
      const image = new Image();
      image.onload = () => resolve(image);
      image.onerror = () => reject(new Error('Failed to render SVG into image'));
      image.src = url;
    });

    const canvas = document.createElement('canvas');
    canvas.width = Math.max(1, Math.round(width * scale));
    canvas.height = Math.max(1, Math.round(height * scale));
    const ctx = canvas.getContext('2d');
    if (!ctx) throw new Error('Canvas 2D context unavailable');

    ctx.fillStyle = pal.bg;
    ctx.fillRect(0, 0, canvas.width, canvas.height);
    ctx.scale(scale, scale);
    ctx.drawImage(img, 0, 0, width, height);

    return await new Promise<Blob>((resolve, reject) => {
      canvas.toBlob(blob => {
        if (blob) resolve(blob);
        else reject(new Error('Failed to encode PNG'));
      }, 'image/png');
    });
  } finally {
    URL.revokeObjectURL(url);
  }
}

function drawioStatusCell(
  id: string,
  parentId: string,
  status: MapStatus,
  cx: number,
  cy: number,
  pal: ArchThemePalette,
): string {
  const shape = statusDotShape(status);
  let w = 7;
  let h = 7;
  let style = '';
  if (shape === 'circle') {
    style = `ellipse;html=0;fillColor=${pal.ok};strokeColor=none;editable=0;movable=0;resizable=0;connectable=0;`;
  } else if (shape === 'triangle') {
    w = 9;
    h = 8;
    style = `triangle;direction=north;html=0;fillColor=${pal.warn};strokeColor=none;editable=0;movable=0;resizable=0;connectable=0;`;
  } else if (shape === 'square') {
    w = 8;
    h = 8;
    style = `rounded=1;arcSize=25;html=0;fillColor=${pal.bad};strokeColor=none;editable=0;movable=0;resizable=0;connectable=0;`;
  } else {
    style = `ellipse;html=0;fillColor=none;strokeColor=${pal.sub};strokeWidth=1.5;editable=0;movable=0;resizable=0;connectable=0;`;
  }
  const x = Math.round((cx - w / 2) * 10) / 10;
  const y = Math.round((cy - h / 2) * 10) / 10;
  return `<mxCell id="${id}" value="" style="${style}" vertex="1" parent="${parentId}"><mxGeometry x="${x}" y="${y}" width="${w}" height="${h}" as="geometry" /></mxCell>`;
}

/** Builds a single `<diagram>` element for draw.io, also reusable for multi-page export. */
export function buildDrawioDiagramXml(
  arch: ArchLayout,
  options: ArchExportOptions,
  diagramId = 'arch-diagram',
  diagramName?: string,
): string {
  const pal = archPalette(options.theme);
  const labels = pickExportLabels(`${options.title} ${options.scope} ${options.source}`);

  let nextId = 2;
  const cells: string[] = [
    '<mxCell id="0" />',
    '<mxCell id="1" parent="0" />',
  ];

  const bandCellId = new Map<ArchRow, string>();
  const blockCellId = new Map<string, string>();
  const bandBoxMap = new Map<ArchRow, { x: number; y: number; w: number; h: number }>();

  const activeRows: ArchRow[] = [
    ...LINKED_ROWS.filter(r => arch.layout.groups.has(`band:${r}`)),
    ...arch.model.bands.map(b => b.row),
  ];

  // 1. Tier & bottom band swimlane containers (native draw.io containers with tier wash & line).
  for (const row of activeRows) {
    const box = arch.layout.groups.get(`band:${row}`);
    if (!box) continue;
    bandBoxMap.set(row, box);
    const id = String(nextId++);
    bandCellId.set(row, id);
    const tier = pal.tiers[archRowTierTone(row)];
    const style = `swimlane;horizontal=0;startSize=${ARCH_LABEL_COL_W};rounded=1;arcSize=8;fillColor=${tier.wash};strokeColor=${tier.line};fontColor=${tier.fg};fontStyle=1;fontSize=12;`;
    cells.push(
      `<mxCell id="${id}" value="${escapeXml(labels.rows[row])}" style="${style}" vertex="1" parent="1"><mxGeometry x="${box.x}" y="${box.y}" width="${box.w}" height="${box.h}" as="geometry" /></mxCell>`,
    );
  }

  // 2. System boxes (both folded and expanded are native containers inside band:app).
  const systemBoxes = new Map<string, { x: number; y: number; w: number; h: number }>();

  for (const block of arch.model.blocks) {
    if (block.kind !== 'system') continue;
    const isExpanded = Boolean(block.members && block.members.length > 0);
    const box = isExpanded ? arch.layout.groups.get(block.key) : arch.layout.nodes.get(block.key);
    if (!box) continue;
    systemBoxes.set(block.key, box);

    const parentBand = bandBoxMap.get(block.row);
    const parentId = bandCellId.get(block.row) ?? '1';
    const relX = parentBand ? box.x - parentBand.x : box.x;
    const relY = parentBand ? box.y - parentBand.y : box.y;

    const id = String(nextId++);
    blockCellId.set(block.key, id);
    const stroke =
      options.showStatus && block.status === 'bad'
        ? pal.bad
        : options.showStatus && block.status === 'warn'
          ? pal.warn
          : pal.frameLine;
    const title = `${block.label} · ${block.instances ?? block.members?.length ?? block.chips?.length ?? 0}`;
    const style = `swimlane;startSize=${ARCH_SYS_HEAD_H};rounded=1;arcSize=10;fillColor=${pal.frame};strokeColor=${stroke};fontColor=${pal.fg};fontStyle=1;fontSize=12;`;
    cells.push(
      `<mxCell id="${id}" value="${escapeXml(title)}" style="${style}" vertex="1" parent="${parentId}"><mxGeometry x="${relX}" y="${relY}" width="${box.w}" height="${box.h}" as="geometry" /></mxCell>`,
    );
    if (options.showStatus) {
      cells.push(drawioStatusCell(String(nextId++), id, block.status, box.w - 14, ARCH_SYS_HEAD_H / 2 + 1, pal));
    }

    if (!isExpanded) {
      const chips = layoutFoldedChips(block, box);
      for (const chip of chips) {
        const chipId = String(nextId++);
        const chipFill =
          options.showStatus && chip.status === 'bad'
            ? pal.badSoft
            : options.showStatus && chip.status === 'warn'
              ? pal.warnSoft
              : pal.chipBg;
        const chipStroke =
          options.showStatus && chip.status === 'bad'
            ? pal.bad
            : options.showStatus && chip.status === 'warn'
              ? pal.warn
              : pal.chipLine;
        const chipStyle = `rounded=1;whiteSpace=wrap;html=0;arcSize=18;fillColor=${chipFill};strokeColor=${chipStroke};fontColor=${pal.fg};fontSize=11;align=center;verticalAlign=middle;`;
        cells.push(
          `<mxCell id="${chipId}" value="${escapeXml(chip.label)}" style="${chipStyle}" vertex="1" parent="${id}"><mxGeometry x="${chip.x - box.x}" y="${chip.y - box.y}" width="${chip.w}" height="${chip.h}" as="geometry" /></mxCell>`,
        );
      }
    }
  }

  // 3. Unit cards and users capsules (parented inside expanded system box or tier band).
  const expandedParentOf = new Map<string, string>();
  for (const block of arch.model.blocks) {
    if (block.kind === 'system' && block.members) {
      for (const mk of block.members) expandedParentOf.set(mk, block.key);
    }
  }

  for (const block of arch.model.blocks) {
    if (block.kind === 'system') continue;
    const box = arch.layout.nodes.get(block.key);
    if (!box) continue;

    const parentSysKey = expandedParentOf.get(block.key);
    const parentSysBox = parentSysKey ? systemBoxes.get(parentSysKey) : undefined;
    const parentBand = bandBoxMap.get(block.row);
    const parentId = (parentSysKey && blockCellId.get(parentSysKey)) ?? bandCellId.get(block.row) ?? '1';
    const refBox = parentSysBox ?? parentBand;
    const relX = refBox ? box.x - refBox.x : box.x;
    const relY = refBox ? box.y - refBox.y : box.y;

    const id = String(nextId++);
    blockCellId.set(block.key, id);

    if (block.kind === 'users') {
      const style = `rounded=1;arcSize=50;dashed=1;fillColor=${pal.pillBg};strokeColor=${pal.frameLine};fontColor=${pal.muted};fontSize=12;align=center;verticalAlign=middle;`;
      cells.push(
        `<mxCell id="${id}" value="${escapeXml(labels.usersLabel)}" style="${style}" vertex="1" parent="${parentId}"><mxGeometry x="${relX}" y="${relY}" width="${box.w}" height="${box.h}" as="geometry" /></mxCell>`,
      );
      continue;
    }

    const fill =
      options.showStatus && block.status === 'bad'
        ? pal.badSoft
        : options.showStatus && block.status === 'warn'
          ? pal.warnSoft
          : pal.card;
    const stroke =
      options.showStatus && block.status === 'bad'
        ? pal.bad
        : options.showStatus && block.status === 'warn'
          ? pal.warn
          : pal.cardLine;
    const strokeW = options.showStatus && (block.status === 'bad' || block.status === 'warn') ? 2 : 1;

    const topoText =
      block.topology && block.topology !== 'single'
        ? (labels.topology[block.topology] ?? block.topology)
        : '';
    const subParts = [
      !block.more && block.instances && block.instances > 1 ? `×${block.instances}` : '',
      topoText,
    ].filter(Boolean);
    const primary = block.more && block.more > 0 ? labels.moreUnits(block.more) : block.label;
    const value = subParts.length > 0 ? `${primary}\n${subParts.join(' · ')}` : primary;

    const style = `rounded=1;whiteSpace=wrap;html=0;arcSize=16;fillColor=${fill};strokeColor=${stroke};strokeWidth=${strokeW};fontColor=${pal.fg};fontSize=12;fontStyle=1;align=center;verticalAlign=middle;`;
    cells.push(
      `<mxCell id="${id}" value="${escapeXml(value)}" style="${style}" vertex="1" parent="${parentId}"><mxGeometry x="${relX}" y="${relY}" width="${box.w}" height="${box.h}" as="geometry" /></mxCell>`,
    );
    if (options.showStatus && !(block.more && block.more > 0)) {
      cells.push(drawioStatusCell(String(nextId++), id, block.status, box.w - 13, box.h / 2, pal));
    }
  }

  // 4. Bottom band items (observability and infrastructure).
  for (const band of arch.model.bands) {
    const bandBox = bandBoxMap.get(band.row);
    const parentId = bandCellId.get(band.row);
    if (!bandBox || !parentId) continue;
    const items = layoutBandItems(band, bandBox);
    for (const item of items) {
      const id = String(nextId++);
      const text =
        item.summary
          ? bandSummaryLabel(item, labels)
          : item.count !== undefined
          ? (band.row === 'infra' ? `${item.label} (${item.count})` : `${item.label} ×${item.count}`)
          : item.label;
      const style = `rounded=1;whiteSpace=wrap;html=0;arcSize=14;fillColor=${pal.card};strokeColor=${pal.cardLine};fontColor=${pal.fg};fontSize=11;align=center;verticalAlign=middle;`;
      cells.push(
        `<mxCell id="${id}" value="${escapeXml(text)}" style="${style}" vertex="1" parent="${parentId}"><mxGeometry x="${item.x - bandBox.x}" y="${item.y - bandBox.y}" width="${item.w}" height="${item.h}" as="geometry" /></mxCell>`,
      );
    }
  }

  // 5. Edges bound to source and target cell IDs with §4.4 line styles and arrows.
  for (const link of arch.model.links) {
    const sourceId = blockCellId.get(link.from);
    const targetId = blockCellId.get(link.to);
    if (!sourceId || !targetId) continue;
    const id = String(nextId++);

    const isTcp = link.evidence === 'tcp' && link.mode !== 'async';
    const isAsync = link.mode === 'async';
    const isManual = link.evidence === 'manual';

    const stroke =
      options.showStatus && link.status === 'bad'
        ? pal.bad
        : options.showStatus && link.status === 'warn'
          ? pal.warn
          : isTcp
            ? pal.edgeWeak
            : pal.edge;
    const strokeWidth = isTcp ? 1.25 : 1.5;

    const dashStyle = isManual
      ? 'dashed=1;dashPattern=7 3 1.5 3;'
      : isAsync
        ? 'dashed=1;dashPattern=8 4;'
        : isTcp
          ? 'dashed=1;dashPattern=2 4;'
          : '';
    const endFill = isTcp ? 0 : 1;

    const agg = link.via.length > 1 ? `×${link.via.length}` : '';
    const value = options.showProtocols && link.protocol
      ? (agg ? `${link.protocol} ${agg}` : link.protocol)
      : agg;

    const style = `edgeStyle=orthogonalEdgeStyle;rounded=1;orthogonalLoop=1;jettySize=auto;html=0;${dashStyle}endArrow=classic;endFill=${endFill};strokeColor=${stroke};strokeWidth=${strokeWidth};fontColor=${pal.muted};fontSize=10;labelBackgroundColor=${pal.pillBg};`;
    cells.push(
      `<mxCell id="${id}" value="${escapeXml(value)}" style="${style}" edge="1" parent="1" source="${sourceId}" target="${targetId}"><mxGeometry relative="1" as="geometry" /></mxCell>`,
    );
  }

  const pageWidth = Math.max(850, arch.width);
  const hostRows = hostLegendRows(arch, pageWidth - 48);
  hostRows.forEach((row, i) => {
    const style = `text;html=0;align=left;verticalAlign=middle;fontSize=11;fontColor=${pal.fg};`;
    cells.push(
      `<mxCell id="${nextId++}" value="${escapeXml(row)}" style="${style}" vertex="1" parent="1"><mxGeometry x="24" y="${arch.height + i * 20}" width="${pageWidth - 48}" height="20" as="geometry" /></mxCell>`,
    );
  });
  const sourceY = arch.height + hostRows.length * 20;
  const sourceLine = exportSourceLine(arch, options, labels.orphanCount);
  if (sourceLine) {
    const style = `text;html=0;align=right;verticalAlign=middle;fontSize=11;fontColor=${pal.dim};`;
    cells.push(
      `<mxCell id="${nextId++}" value="${escapeXml(sourceLine)}" style="${style}" vertex="1" parent="1"><mxGeometry x="24" y="${sourceY}" width="${pageWidth - 48}" height="24" as="geometry" /></mxCell>`,
    );
  }
  const pageName = diagramName?.trim() || options.title.trim() || 'Architecture';
  return [
    `<diagram id="${escapeXml(diagramId)}" name="${escapeXml(pageName)}">`,
    `<mxGraphModel dx="1280" dy="800" grid="1" gridSize="8" guides="1" tooltips="1" connect="1" arrows="1" fold="1" page="1" pageScale="1" pageWidth="${pageWidth}" pageHeight="${Math.max(640, sourceY + (sourceLine ? 24 : 0))}" math="0" shadow="0">`,
    `<root>`,
    ...cells,
    `</root>`,
    `</mxGraphModel>`,
    `</diagram>`,
  ].join('');
}

/**
 * diagrams.net XML (mxGraphModel): system boxes and tier bands are native containers (parent ids),
 * blocks are vertices inside them, links are edges bound to source and target with the §4.4 line
 * styles and arrows, so a box can be dragged and its lines follow.
 */
export function archToDrawio(arch: ArchLayout, options: ArchExportOptions): string {
  const diagram = buildDrawioDiagramXml(arch, options);
  return `<?xml version="1.0" encoding="UTF-8"?><mxfile host="Picus" type="device">${diagram}</mxfile>`;
}

function countRepresentedComponents(model: ArchModel): number {
  const expandedMembers = new Set<string>();
  for (const b of model.blocks) {
    if (b.kind === 'system' && b.members) {
      for (const mk of b.members) expandedMembers.add(mk);
    }
  }
  let count = 0;
  for (const b of model.blocks) {
    if (b.kind === 'users') continue;
    if (b.kind === 'system') {
      count += b.instances ?? b.members?.length ?? b.chips?.length ?? 1;
    } else if (!expandedMembers.has(b.key)) {
      count += b.more ?? 1;
    }
  }
  for (const band of model.bands) {
    if (band.row === 'observability') count += band.items.filter(item => !item.summary).length;
  }
  return count;
}

/** Above 60 components: one page per system plus a system-level overview (§5.5). */
export function archExportPages(arch: ArchLayout): { title: string; arch: ArchLayout }[] {
  const model = arch.sourceModel ?? arch.model;
  const systemBlocks = model.blocks.filter(b => b.kind === 'system');
  const totalComponents = countRepresentedComponents(model);

  if (totalComponents <= 60 || systemBlocks.length <= 1) {
    return [{ title: '总览', arch }];
  }

  // Page 1: System-level overview (all systems folded without member chips).
  const expandedMembers = new Set<string>();
  const memberToSys = new Map<string, string>();
  for (const s of systemBlocks) {
    for (const mk of s.members ?? []) {
      expandedMembers.add(mk);
      memberToSys.set(mk, s.key);
    }
  }

  const overviewBlocks: ArchBlock[] = model.blocks
    .filter(b => !expandedMembers.has(b.key))
    .map(b =>
      b.kind === 'system'
        ? {
            ...b,
            members: undefined,
            chips: undefined,
            more: b.instances ?? b.members?.length ?? b.chips?.length,
          }
        : b,
    );

  const ovLinksMap = new Map<string, ArchModel['links'][number]>();
  for (const l of model.links) {
    const f = memberToSys.get(l.from) ?? l.from;
    const t = memberToSys.get(l.to) ?? l.to;
    if (f === t) continue;
    const id = `${f}>${t}`;
    const prev = ovLinksMap.get(id);
    if (!prev) {
      ovLinksMap.set(id, { ...l, from: f, to: t, via: [...l.via] });
    } else {
      ovLinksMap.set(id, {
        ...prev,
        mode: prev.mode === 'async' || l.mode === 'async' ? 'async' : 'sync',
        via: [...prev.via, ...l.via],
      });
    }
  }

  const overviewLayout = layoutArch({ ...model, blocks: overviewBlocks, links: [...ovLinksMap.values()] });

  const pages: { title: string; arch: ArchLayout }[] = [
    { title: '系统总览', arch: overviewLayout },
  ];

  // Per-system pages: isolate each system and its reachable blocks & links.
  const blockByKey = new Map(model.blocks.map(b => [b.key, b]));
  for (const sys of systemBlocks) {
    const sysId = sys.key.startsWith('system:') ? sys.key.slice('system:'.length) : sys.key;
    const seedSet = new Set<string>([sys.key, ...(sys.members ?? []), `users:${sysId}`]);
    const keep = new Set<string>(seedSet);

    // 1-hop upstream/downstream and transitive middleware -> data.
    let changed = true;
    while (changed) {
      changed = false;
      for (const l of model.links) {
        if (keep.has(l.from) && !keep.has(l.to)) {
          const tb = blockByKey.get(l.to);
          if (tb && tb.kind !== 'system' && tb.row !== 'app') {
            keep.add(l.to);
            changed = true;
          }
        }
        if (keep.has(l.to) && !keep.has(l.from)) {
          const fb = blockByKey.get(l.from);
          if (fb && (fb.row === 'access' || fb.row === 'users')) {
            keep.add(l.from);
            changed = true;
          }
        }
      }
    }

    const pageBlocks = model.blocks.filter(b => keep.has(b.key));
    const pageLinks = model.links.filter(l => keep.has(l.from) && keep.has(l.to));
    const observability = model.bands.find(band => band.row === 'observability');
    const pageHosts = new Set([
      ...pageBlocks.flatMap(b => b.hostIds),
      ...(observability?.items.flatMap(item => item.hostIds ?? []) ?? []),
    ]);
    const pageBands = model.bands
      .map(band =>
        band.row === 'infra'
          ? { ...band, items: band.items.filter(it => it.hostIds?.some(id => pageHosts.has(id))) }
          : band,
      )
      .filter(band => band.items.length > 0);

    pages.push({
      title: sys.label,
      arch: layoutArch({ ...model, blocks: pageBlocks, links: pageLinks, bands: pageBands }),
    });
  }

  return pages;
}
