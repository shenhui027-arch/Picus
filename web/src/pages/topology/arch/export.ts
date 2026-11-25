import type { ArchComponent, ArchTierKey, ArchView } from './api';
import {
  ARCH_LABEL_W,
  estimateTextWidth,
  formatArchHosts,
  formatArchRps,
  type ArchBox,
  type ArchLayout,
} from './layout';

/**
 * Exports of the architecture diagram. All of them use the light export palette (the one the report
 * exports use) whatever the console theme, so a diagram pastes into documents and slides as is.
 */

export interface ArchExportOptions {
  title: string;
  showStatus: boolean;
  tierLabels?: Partial<Record<ArchTierKey, string>>;
  formatHosts?: (hosts: string[]) => string;
  formatTierCalls?: (count: number) => string;
}

const DEFAULT_TIER_LABELS: Record<ArchTierKey, string> = {
  entry: '入口',
  access: '接入层',
  app: '应用服务',
  middleware: '中间件',
  data: '数据',
  observability: '可观测',
  infra: '基础设施',
};

const LIGHT = {
  bg: '#ffffff',
  fg: '#0f172a',
  muted: '#475569',
  dim: '#64748b',
  line: '#e2e8f0',
  lineStrong: '#cbd5e1',
  groupBg: '#f8fafc',
  cardBg: '#ffffff',
  cardLine: '#cbd5e1',
  countBg: '#f1f5f9',
  countFg: '#475569',
  link: '#64748b',
  pillBg: '#ffffff',
  pillLine: '#cbd5e1',
  pillFg: '#334155',
  warnStroke: '#d97706',
  warnBg: '#fffbeb',
  badStroke: '#dc2626',
  badBg: '#fef2f2',
} as const;

const TIER_PALETTE: Record<
  ArchTierKey,
  { bandBg: string; bandLine: string; bar: string; iconBg: string; iconStroke: string; label: string }
> = {
  entry: {
    bandBg: '#fff7ed',
    bandLine: '#fed7aa',
    bar: '#ea580c',
    iconBg: '#ffedd5',
    iconStroke: '#c2410c',
    label: '#9a3412',
  },
  access: {
    bandBg: '#eff6ff',
    bandLine: '#bfdbfe',
    bar: '#2563eb',
    iconBg: '#dbeafe',
    iconStroke: '#1d4ed8',
    label: '#1e40af',
  },
  app: {
    bandBg: '#eef2ff',
    bandLine: '#c7d2fe',
    bar: '#4f46e5',
    iconBg: '#e0e7ff',
    iconStroke: '#4338ca',
    label: '#3730a3',
  },
  middleware: {
    bandBg: '#ecfdf5',
    bandLine: '#a7f3d0',
    bar: '#059669',
    iconBg: '#d1fae5',
    iconStroke: '#047857',
    label: '#065f46',
  },
  data: {
    bandBg: '#ecfeff',
    bandLine: '#a5f3fc',
    bar: '#0891b2',
    iconBg: '#cffafe',
    iconStroke: '#0e7490',
    label: '#155e75',
  },
  observability: {
    bandBg: '#f5f3ff',
    bandLine: '#ddd6fe',
    bar: '#7c3aed',
    iconBg: '#ede9fe',
    iconStroke: '#6d28d9',
    label: '#5b21b6',
  },
  infra: {
    bandBg: '#f8fafc',
    bandLine: '#cbd5e1',
    bar: '#64748b',
    iconBg: '#f1f5f9',
    iconStroke: '#475569',
    label: '#334155',
  },
};

const FONT_FAMILY = "'Segoe UI', -apple-system, BlinkMacSystemFont, 'PingFang SC', 'Microsoft YaHei', sans-serif";

function escapeXml(raw: string): string {
  return raw
    .replaceAll('&', '&amp;')
    .replaceAll('<', '&lt;')
    .replaceAll('>', '&gt;')
    .replaceAll('"', '&quot;')
    .replaceAll("'", '&#39;');
}

/** Inline 24x24 Lucide-style stroke paths keyed by catalog icon or node kind (zero external refs). */
const ICON_PATHS: Record<string, string> = {
  database:
    '<ellipse cx="12" cy="5" rx="8" ry="3"/><path d="M4 5v14c0 1.66 3.58 3 8 3s8-1.34 8-3V5"/><path d="M4 12c0 1.66 3.58 3 8 3s8-1.34 8-3"/>',
  cache:
    '<ellipse cx="12" cy="5" rx="8" ry="3"/><path d="M4 5v14c0 1.66 3.58 3 8 3"/><path d="M20 5v5"/><path d="M16 14l-2 4h4l-2 4"/>',
  'document-db':
    '<path d="M11 20A7 7 0 0 1 9.8 6.1C15.5 5 17 4.48 19 2c1 2 2 4.18 2 8 0 5.5-4.78 10-10 10Z"/><path d="M2 21c0-3 1.85-5.36 5.08-6C9.5 14.52 12 13 13 12"/>',
  queue:
    '<path d="M14 9a2 2 0 0 1-2 2H6l-4 4V4c0-1.1.9-2 2-2h8a2 2 0 0 1 2 2Z"/><path d="M18 9h2a2 2 0 0 1 2 2v11l-4-4h-6a2 2 0 0 1-2-2v-1"/>',
  coordination:
    '<circle cx="12" cy="12" r="3"/><path d="M12 2v4"/><path d="M12 18v4"/><path d="M4.93 4.93l2.83 2.83"/><path d="M16.24 16.24l2.83 2.83"/><path d="M2 12h4"/><path d="M18 12h4"/>',
  proxy:
    '<path d="M16 3h5v5"/><path d="M8 3H3v5"/><path d="M12 22v-8.3a4 4 0 0 0-1.17-2.83L3 3"/><path d="m15 9 6-6"/>',
  search:
    '<circle cx="11" cy="11" r="7"/><path d="m21 21-4.3-4.3"/>',
  storage:
    '<rect x="3" y="4" width="18" height="7" rx="2"/><rect x="3" y="13" width="18" height="7" rx="2"/><path d="M7 16.5h.01"/><path d="M7 7.5h.01"/>',
  workflow:
    '<rect x="3" y="3" width="6" height="6" rx="1"/><rect x="15" y="15" width="6" height="6" rx="1"/><path d="M9 6h6a2 2 0 0 1 2 2v7"/>',
  monitoring:
    '<path d="M22 12h-4l-3 7-6-14-3 7H2"/>',
  sentinel:
    '<path d="M12 22s8-4 8-10V5l-8-3-8 3v7c0 6 8 10 8 10Z"/><path d="m9 12 2 2 4-4"/>',
  application:
    '<rect x="3" y="4" width="18" height="16" rx="2"/><path d="M3 9h18"/><path d="M7 6.5h.01"/><path d="M10 6.5h.01"/>',
  service:
    '<path d="M12 2 20 7v10l-8 5-8-5V7Z"/>',
  process:
    '<rect x="5" y="5" width="14" height="14" rx="2"/><rect x="9" y="9" width="6" height="6"/><path d="M9 2v3"/><path d="M15 2v3"/><path d="M9 19v3"/><path d="M15 19v3"/>',
  workload:
    '<path d="m12 3 9 4.5-9 4.5-9-4.5Z"/><path d="m3 12 9 4.5 9-4.5"/><path d="m3 16.5 9 4.5 9-4.5"/>',
  container:
    '<path d="M21 8a2 2 0 0 0-1-1.73l-7-4a2 2 0 0 0-2 0l-7 4A2 2 0 0 0 3 8v8a2 2 0 0 0 1 1.73l7 4a2 2 0 0 0 2 0l7-4A2 2 0 0 0 21 16Z"/><path d="m3.3 7 8.7 5 8.7-5"/><path d="M12 22V12"/>',
  host:
    '<rect x="2" y="3" width="20" height="8" rx="2"/><rect x="2" y="13" width="20" height="8" rx="2"/><path d="M6 7h.01"/><path d="M6 17h.01"/>',
  cluster:
    '<rect x="3" y="3" width="7" height="7" rx="1"/><rect x="14" y="3" width="7" height="7" rx="1"/><rect x="8.5" y="14" width="7" height="7" rx="1"/>',
  network_device:
    '<rect x="3" y="13" width="18" height="7" rx="2"/><path d="M6 16.5h.01"/><path d="M10 16.5h.01"/><path d="M8 13V6"/><path d="M16 13V8"/>',
  external:
    '<circle cx="12" cy="12" r="9"/><path d="M3 12h18"/><path d="M12 3a14 14 0 0 1 0 18"/><path d="M12 3a14 14 0 0 0 0 18"/>',
};

function resolveIconMarkup(comp: ArchComponent): string {
  const key = comp.icon || comp.kind || 'service';
  return ICON_PATHS[key] ?? ICON_PATHS.service;
}

interface LookupMaps {
  compByKey: Map<string, ArchComponent>;
  compTier: Map<string, ArchTierKey>;
  groupTitleByBoxKey: Map<string, string>;
  tierByBoxKey: Map<string, ArchTierKey>;
}

function buildLookups(view: ArchView): LookupMaps {
  const compByKey = new Map<string, ArchComponent>();
  const compTier = new Map<string, ArchTierKey>();
  const groupTitleByBoxKey = new Map<string, string>();
  const tierByBoxKey = new Map<string, ArchTierKey>();
  for (const tier of view.tiers) {
    tierByBoxKey.set(`tier:${tier.key}`, tier.key);
    for (const group of tier.groups) {
      groupTitleByBoxKey.set(`group:${group.key}`, group.title);
      for (const comp of group.components) {
        compByKey.set(comp.key, comp);
        compTier.set(comp.key, tier.key);
      }
    }
  }
  return { compByKey, compTier, groupTitleByBoxKey, tierByBoxKey };
}

/** A standalone SVG document of the diagram: inline styles, no external fonts or scripts. */
export function exportSvg(
  view: ArchView,
  layout: ArchLayout,
  options: ArchExportOptions,
): string {
  const titleText = options.title.trim();
  const titleH = titleText ? 44 : 0;
  const totalW = Math.max(layout.width, 640);
  const totalH = Math.max(layout.height + titleH, 120);
  const { compByKey, compTier, groupTitleByBoxKey, tierByBoxKey } = buildLookups(view);
  const tierLabelOf = (key: ArchTierKey) => options.tierLabels?.[key] ?? DEFAULT_TIER_LABELS[key] ?? key;

  const chunks: string[] = [];
  chunks.push(
    `<?xml version="1.0" encoding="UTF-8"?>`,
    `<svg xmlns="http://www.w3.org/2000/svg" width="${totalW}" height="${totalH}" viewBox="0 0 ${totalW} ${totalH}" font-family="${escapeXml(FONT_FAMILY)}">`,
    `<rect x="0" y="0" width="${totalW}" height="${totalH}" fill="${LIGHT.bg}"/>`,
  );

  if (titleText) {
    chunks.push(
      `<text x="24" y="29" font-size="16" font-weight="600" fill="${LIGHT.fg}">${escapeXml(titleText)}</text>`,
      `<line x1="24" y1="43" x2="${totalW - 24}" y2="43" stroke="${LIGHT.line}" stroke-width="1"/>`,
    );
  }

  chunks.push(`<g transform="translate(0,${titleH})">`);

  // 1. Tier bands
  for (const box of layout.boxes) {
    if (box.kind !== 'tier') continue;
    const tierKey = tierByBoxKey.get(box.key) ?? 'middleware';
    const pal = TIER_PALETTE[tierKey];
    const label = tierLabelOf(tierKey);
    chunks.push(
      `<rect x="${box.x}" y="${box.y}" width="${box.w}" height="${box.h}" rx="12" fill="${pal.bandBg}" stroke="${pal.bandLine}" stroke-width="1"/>`,
      `<rect x="${box.x}" y="${box.y}" width="4" height="${box.h}" rx="2" fill="${pal.bar}"/>`,
      `<text x="${box.x + 18}" y="${box.y + box.h / 2 + 4}" font-size="13" font-weight="600" fill="${pal.label}">${escapeXml(label)}</text>`,
      `<line x1="${box.x + ARCH_LABEL_W}" y1="${box.y + 10}" x2="${box.x + ARCH_LABEL_W}" y2="${box.y + box.h - 10}" stroke="${pal.bandLine}" stroke-width="1"/>`,
    );
  }

  // 2. Group frames
  for (const box of layout.boxes) {
    if (box.kind !== 'group') continue;
    const title = groupTitleByBoxKey.get(box.key) ?? '';
    chunks.push(
      `<rect x="${box.x}" y="${box.y}" width="${box.w}" height="${box.h}" rx="10" fill="${LIGHT.groupBg}" stroke="${LIGHT.lineStrong}" stroke-width="1" stroke-dasharray="4 3"/>`,
    );
    if (title) {
      chunks.push(
        `<text x="${box.x + 12}" y="${box.y + 19}" font-size="12" font-weight="600" fill="${LIGHT.muted}">${escapeXml(title)}</text>`,
      );
    }
  }

  // 3. Links (component routes when included, otherwise aggregated tier summary arrows)
  if (layout.routes.length > 0) {
    for (const route of layout.routes) {
      const status = options.showStatus ? route.link.status : 'ok';
      const stroke =
        status === 'bad' ? LIGHT.badStroke : status === 'warn' ? LIGHT.warnStroke : LIGHT.link;
      const strokeW = status === 'bad' ? 2 : 1.5;
      chunks.push(
        `<path d="${route.path}" fill="none" stroke="${stroke}" stroke-width="${strokeW}" stroke-linecap="round" stroke-linejoin="round"/>`,
        `<path d="${route.arrow}" fill="${stroke}"/>`,
      );
      if (route.label && route.link.rps !== undefined) {
        const rpsText = formatArchRps(route.link.rps);
        const pillW = Math.max(36, estimateTextWidth(rpsText, 10) + 10);
        const pillH = 18;
        const px = Math.round(route.label.x - pillW / 2);
        const py = Math.round(route.label.y - pillH / 2);
        const pillStroke = status === 'bad' ? LIGHT.badStroke : status === 'warn' ? LIGHT.warnStroke : LIGHT.pillLine;
        chunks.push(
          `<rect x="${px}" y="${py}" width="${pillW}" height="${pillH}" rx="9" fill="${LIGHT.pillBg}" stroke="${pillStroke}" stroke-width="1"/>`,
          `<text x="${route.label.x}" y="${route.label.y + 3.5}" text-anchor="middle" font-size="10" font-weight="600" fill="${LIGHT.pillFg}">${escapeXml(rpsText)}</text>`,
        );
      }
    }
  } else {
    for (const tr of layout.tierRoutes) {
      const status = options.showStatus ? tr.status : 'ok';
      const stroke =
        status === 'bad' ? LIGHT.badStroke : status === 'warn' ? LIGHT.warnStroke : LIGHT.link;
      const strokeW = status === 'bad' ? 2 : 1.5;
      const callsText = options.formatTierCalls ? options.formatTierCalls(tr.count) : `${tr.count} 条调用`;
      const pillW = Math.max(54, estimateTextWidth(callsText, 10.5) + 12);
      const pillH = 20;
      const px = Math.round(tr.label.x - pillW / 2);
      const py = Math.round(tr.label.y - pillH / 2);
      const pillStroke = status === 'bad' ? LIGHT.badStroke : status === 'warn' ? LIGHT.warnStroke : LIGHT.pillLine;
      chunks.push(
        `<circle cx="${tr.origin.x}" cy="${tr.origin.y}" r="3" fill="${stroke}"/>`,
        `<path d="${tr.path}" fill="none" stroke="${stroke}" stroke-width="${strokeW}" stroke-linecap="round" stroke-linejoin="round"/>`,
        `<path d="${tr.arrow}" fill="${stroke}"/>`,
        `<rect x="${px}" y="${py}" width="${pillW}" height="${pillH}" rx="10" fill="${LIGHT.pillBg}" stroke="${pillStroke}" stroke-width="1"/>`,
        `<text x="${tr.label.x}" y="${tr.label.y + 3.5}" text-anchor="middle" font-size="10.5" font-weight="600" fill="${LIGHT.pillFg}">${escapeXml(callsText)}</text>`,
      );
    }
  }

  // 4. Component cards
  for (const box of layout.boxes) {
    if (box.kind !== 'component') continue;
    const comp = compByKey.get(box.key);
    if (!comp) continue;
    const tierKey = compTier.get(box.key) ?? 'middleware';
    const pal = TIER_PALETTE[tierKey];
    const status = options.showStatus ? comp.status : 'ok';
    const cardFill =
      status === 'bad' ? LIGHT.badBg : status === 'warn' ? LIGHT.warnBg : LIGHT.cardBg;
    const cardStroke =
      status === 'bad' ? LIGHT.badStroke : status === 'warn' ? LIGHT.warnStroke : LIGHT.cardLine;
    const strokeW = status === 'bad' || status === 'warn' ? 1.8 : 1;

    const hostsLine = options.formatHosts
      ? options.formatHosts(comp.hosts)
      : formatArchHosts(comp.hosts);
    const hasHosts = hostsLine.length > 0;
    const iconY = hasHosts ? box.y + 10 : box.y + Math.round((box.h - 28) / 2);
    const iconX = box.x + 11;
    const textX = iconX + 28 + 10;
    const titleY = hasHosts ? box.y + 23 : box.y + Math.round(box.h / 2) + 4.5;

    chunks.push(
      `<rect x="${box.x}" y="${box.y}" width="${box.w}" height="${box.h}" rx="9" fill="${cardFill}" stroke="${cardStroke}" stroke-width="${strokeW}"/>`,
      `<rect x="${iconX}" y="${iconY}" width="28" height="28" rx="7" fill="${pal.iconBg}"/>`,
      `<g transform="translate(${iconX + 6},${iconY + 6}) scale(0.6667)" fill="none" stroke="${pal.iconStroke}" stroke-width="2" stroke-linecap="round" stroke-linejoin="round">${resolveIconMarkup(comp)}</g>`,
      `<text x="${textX}" y="${titleY}" font-size="13" font-weight="600" fill="${LIGHT.fg}">${escapeXml(comp.name)}</text>`,
    );

    if (comp.instances > 1) {
      const badgeText = `×${comp.instances}`;
      const badgeW = Math.max(26, estimateTextWidth(badgeText, 11) + 8);
      const badgeX = box.x + box.w - 10 - badgeW;
      const badgeY = titleY - 12;
      chunks.push(
        `<rect x="${badgeX}" y="${badgeY}" width="${badgeW}" height="17" rx="8.5" fill="${LIGHT.countBg}"/>`,
        `<text x="${badgeX + badgeW / 2}" y="${badgeY + 12}" text-anchor="middle" font-size="11" font-weight="600" fill="${LIGHT.countFg}">${escapeXml(badgeText)}</text>`,
      );
    }

    if (hasHosts) {
      chunks.push(
        `<text x="${textX}" y="${box.y + 42}" font-size="11" fill="${LIGHT.dim}">${escapeXml(hostsLine)}</text>`,
      );
    }
  }

  chunks.push(`</g>`, `</svg>`);
  return chunks.join('');
}

function parseSvgDimensions(svg: string): { width: number; height: number } {
  const wMatch = /\bwidth="(\d+(?:\.\d+)?)"/.exec(svg);
  const hMatch = /\bheight="(\d+(?:\.\d+)?)"/.exec(svg);
  if (wMatch && hMatch) {
    return { width: Number(wMatch[1]), height: Number(hMatch[1]) };
  }
  const vbMatch = /\bviewBox="0\s+0\s+(\d+(?:\.\d+)?)\s+(\d+(?:\.\d+)?)"/.exec(svg);
  if (vbMatch) {
    return { width: Number(vbMatch[1]), height: Number(vbMatch[2]) };
  }
  return { width: 1200, height: 800 };
}

/** A PNG of exportSvg at scale (2 by default), rendered through an offscreen canvas. */
export async function exportPng(svg: string, scale = 2): Promise<Blob> {
  const { width, height } = parseSvgDimensions(svg);
  const safeScale = Number.isFinite(scale) && scale > 0 ? scale : 2;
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
    canvas.width = Math.max(1, Math.round(width * safeScale));
    canvas.height = Math.max(1, Math.round(height * safeScale));
    const ctx = canvas.getContext('2d');
    if (!ctx) throw new Error('Canvas 2D context unavailable');

    ctx.fillStyle = LIGHT.bg;
    ctx.fillRect(0, 0, canvas.width, canvas.height);
    ctx.scale(safeScale, safeScale);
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

/**
 * A draw.io (diagrams.net) file: an mxfile with one diagram whose cells are the tier and group frames
 * (containers), the component boxes and the links as orthogonal edges, at the layout's coordinates,
 * so the diagram opens editable. Plain uncompressed XML.
 */
export function exportDrawio(
  view: ArchView,
  layout: ArchLayout,
  options: ArchExportOptions,
): string {
  const { compByKey, compTier, groupTitleByBoxKey, tierByBoxKey } = buildLookups(view);
  const tierLabelOf = (key: ArchTierKey) => options.tierLabels?.[key] ?? DEFAULT_TIER_LABELS[key] ?? key;

  // Assign deterministic draw.io mxCell IDs starting from 2 (0 and 1 are root cells).
  let nextId = 2;
  const cellIdByBox = new Map<ArchBox, string>();
  const cellIdByCompKey = new Map<string, string[]>();

  // Parent lookup: groups sit inside their tier; components sit inside their group (if framed) or tier.
  const boxParentTier = new Map<ArchBox, ArchBox>();
  const boxParentGroup = new Map<ArchBox, ArchBox>();

  const tierBoxes = layout.boxes.filter(b => b.kind === 'tier');
  const groupBoxes = layout.boxes.filter(b => b.kind === 'group');
  const compBoxes = layout.boxes.filter(b => b.kind === 'component');

  const contains = (outer: ArchBox, inner: ArchBox) =>
    inner.x >= outer.x &&
    inner.y >= outer.y &&
    inner.x + inner.w <= outer.x + outer.w &&
    inner.y + inner.h <= outer.y + outer.h;

  for (const g of groupBoxes) {
    const parentTier = tierBoxes.find(t => contains(t, g));
    if (parentTier) boxParentTier.set(g, parentTier);
  }
  for (const c of compBoxes) {
    const parentGroup = groupBoxes.find(g => contains(g, c));
    if (parentGroup) boxParentGroup.set(c, parentGroup);
    const parentTier = tierBoxes.find(t => contains(t, c));
    if (parentTier) boxParentTier.set(c, parentTier);
  }

  const cells: string[] = [
    '<mxCell id="0" />',
    '<mxCell id="1" parent="0" />',
  ];

  const cellIdByTierKey = new Map<ArchTierKey, string>();

  for (const box of layout.boxes) {
    const id = String(nextId++);
    cellIdByBox.set(box, id);

    if (box.kind === 'tier') {
      const tierKey = tierByBoxKey.get(box.key) ?? 'middleware';
      cellIdByTierKey.set(tierKey, id);
      const pal = TIER_PALETTE[tierKey];
      const label = tierLabelOf(tierKey);
      const style = `swimlane;horizontal=0;startSize=${ARCH_LABEL_W};rounded=1;arcSize=8;fillColor=${pal.bandBg};strokeColor=${pal.bandLine};fontColor=${pal.label};fontStyle=1;fontSize=13;`;
      cells.push(
        `<mxCell id="${id}" value="${escapeXml(label)}" style="${style}" vertex="1" parent="1"><mxGeometry x="${box.x}" y="${box.y}" width="${box.w}" height="${box.h}" as="geometry" /></mxCell>`,
      );
      continue;
    }

    if (box.kind === 'group') {
      const parentTier = boxParentTier.get(box);
      const parentId = (parentTier && cellIdByBox.get(parentTier)) ?? '1';
      const relX = parentTier ? box.x - parentTier.x : box.x;
      const relY = parentTier ? box.y - parentTier.y : box.y;
      const title = groupTitleByBoxKey.get(box.key) ?? '';
      const style = `swimlane;startSize=28;rounded=1;arcSize=8;dashed=1;fillColor=${LIGHT.groupBg};strokeColor=${LIGHT.lineStrong};fontColor=${LIGHT.muted};fontStyle=1;fontSize=12;`;
      cells.push(
        `<mxCell id="${id}" value="${escapeXml(title)}" style="${style}" vertex="1" parent="${parentId}"><mxGeometry x="${relX}" y="${relY}" width="${box.w}" height="${box.h}" as="geometry" /></mxCell>`,
      );
      continue;
    }

    // Component vertex
    const comp = compByKey.get(box.key);
    const list = cellIdByCompKey.get(box.key) ?? [];
    list.push(id);
    cellIdByCompKey.set(box.key, list);

    const parentBox = boxParentGroup.get(box) ?? boxParentTier.get(box);
    const parentId = (parentBox && cellIdByBox.get(parentBox)) ?? '1';
    const relX = parentBox ? box.x - parentBox.x : box.x;
    const relY = parentBox ? box.y - parentBox.y : box.y;

    const status = options.showStatus ? comp?.status ?? 'ok' : 'ok';
    const tierKey = compTier.get(box.key) ?? 'middleware';
    const pal = TIER_PALETTE[tierKey];
    const fillColor =
      status === 'bad' ? LIGHT.badBg : status === 'warn' ? LIGHT.warnBg : LIGHT.cardBg;
    const strokeColor =
      status === 'bad'
        ? LIGHT.badStroke
        : status === 'warn'
          ? LIGHT.warnStroke
          : pal.bandLine;
    const strokeWidth = status === 'bad' || status === 'warn' ? 2 : 1;

    const hostsLine = comp
      ? options.formatHosts
        ? options.formatHosts(comp.hosts)
        : formatArchHosts(comp.hosts)
      : '';
    const countPart = comp && comp.instances > 1 ? ` ×${comp.instances}` : '';
    const labelText = comp
      ? hostsLine
        ? `${comp.name}${countPart}\n${hostsLine}`
        : `${comp.name}${countPart}`
      : box.key;

    const style = `rounded=1;whiteSpace=wrap;html=0;arcSize=12;fillColor=${fillColor};strokeColor=${strokeColor};strokeWidth=${strokeWidth};fontColor=${LIGHT.fg};fontSize=12;fontStyle=1;align=center;verticalAlign=middle;`;
    cells.push(
      `<mxCell id="${id}" value="${escapeXml(labelText)}" style="${style}" vertex="1" parent="${parentId}"><mxGeometry x="${relX}" y="${relY}" width="${box.w}" height="${box.h}" as="geometry" /></mxCell>`,
    );
  }

  // Edges: component edges when included, otherwise aggregated tier-to-tier summary edges.
  if (layout.routes.length > 0) {
    for (const route of layout.routes) {
      const id = String(nextId++);
      const sourceId = cellIdByCompKey.get(route.link.from)?.[0] ?? '';
      const targetId = cellIdByCompKey.get(route.link.to)?.[0] ?? '';
      const status = options.showStatus ? route.link.status : 'ok';
      const strokeColor =
        status === 'bad' ? LIGHT.badStroke : status === 'warn' ? LIGHT.warnStroke : LIGHT.link;
      const strokeWidth = status === 'bad' ? 2 : 1.5;
      const value = route.link.rps !== undefined ? formatArchRps(route.link.rps) : '';
      const style = `edgeStyle=orthogonalEdgeStyle;rounded=1;orthogonalLoop=1;jettySize=auto;html=0;endArrow=classic;strokeColor=${strokeColor};strokeWidth=${strokeWidth};fontColor=${LIGHT.pillFg};fontSize=10;labelBackgroundColor=${LIGHT.pillBg};`;
      cells.push(
        `<mxCell id="${id}" value="${escapeXml(value)}" style="${style}" edge="1" parent="1" source="${sourceId}" target="${targetId}"><mxGeometry relative="1" as="geometry" /></mxCell>`,
      );
    }
  } else {
    for (const tr of layout.tierRoutes) {
      const id = String(nextId++);
      const sourceId = cellIdByTierKey.get(tr.fromTier) ?? '';
      const targetId = cellIdByTierKey.get(tr.toTier) ?? '';
      const status = options.showStatus ? tr.status : 'ok';
      const strokeColor =
        status === 'bad' ? LIGHT.badStroke : status === 'warn' ? LIGHT.warnStroke : LIGHT.link;
      const strokeWidth = status === 'bad' ? 2 : 1.5;
      const value = options.formatTierCalls ? options.formatTierCalls(tr.count) : `${tr.count} 条调用`;
      const style = `edgeStyle=orthogonalEdgeStyle;rounded=1;orthogonalLoop=1;jettySize=auto;html=0;endArrow=classic;strokeColor=${strokeColor};strokeWidth=${strokeWidth};fontColor=${LIGHT.pillFg};fontSize=10;labelBackgroundColor=${LIGHT.pillBg};`;
      cells.push(
        `<mxCell id="${id}" value="${escapeXml(value)}" style="${style}" edge="1" parent="1" source="${sourceId}" target="${targetId}"><mxGeometry relative="1" as="geometry" /></mxCell>`,
      );
    }
  }

  const pageName = options.title.trim() || 'Architecture';
  return [
    `<?xml version="1.0" encoding="UTF-8"?>`,
    `<mxfile host="Picus" type="device">`,
    `<diagram id="arch-diagram" name="${escapeXml(pageName)}">`,
    `<mxGraphModel dx="1280" dy="800" grid="1" gridSize="10" guides="1" tooltips="1" connect="1" arrows="1" fold="1" page="1" pageScale="1" pageWidth="${Math.max(850, layout.width)}" pageHeight="${Math.max(640, layout.height)}" math="0" shadow="0">`,
    `<root>`,
    ...cells,
    `</root>`,
    `</mxGraphModel>`,
    `</diagram>`,
    `</mxfile>`,
  ].join('');
}

export function buildArchFilename(
  prefix: string,
  scope: string,
  ext: 'svg' | 'png' | 'drawio',
  date = new Date(),
): string {
  const yyyy = date.getFullYear();
  const mm = String(date.getMonth() + 1).padStart(2, '0');
  const dd = String(date.getDate()).padStart(2, '0');
  const cleanScope = scope
    .replace(/[\\/:*?"<>|\u0000-\u001f]+/g, '-')
    .replace(/\s+/g, '-')
    .replace(/-+/g, '-')
    .replace(/^-|-$/g, '')
    .slice(0, 48);
  return `${prefix}-${cleanScope || 'global'}-${yyyy}-${mm}-${dd}.${ext}`;
}

export function triggerDownload(blob: Blob, filename: string): void {
  const url = URL.createObjectURL(blob);
  const link = document.createElement('a');
  link.href = url;
  link.download = filename;
  document.body.appendChild(link);
  link.click();
  link.remove();
  window.setTimeout(() => URL.revokeObjectURL(url), 1000);
}
