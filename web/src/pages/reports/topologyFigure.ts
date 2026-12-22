import { escapeXml } from '../../lib/format';
import { getExportChartTheme } from '../../ui/chart/exportTheme';
import { topologyFocus, topologyLinkPath, topologyShape, topologyStatus } from './blocks/dashLayout';
import type { Translator } from './pptxContent';
import type { TopologyBlockData, TopologyNodeCard } from './types';

// The diagram and the following editable directory share snapshot ordinals.
// A short suffix often distinguishes instances of the same service.
function abbreviated(value: string, budget: number) {
  const chars = Array.from(value);
  const width = (c: string) => c.codePointAt(0)! > 255 ? 2 : 1;
  if (chars.reduce((n, c) => n + width(c), 0) <= budget) return value;
  const tail = chars.slice(-4);
  let room = budget - tail.reduce((n, c) => n + width(c), 0) - 2;
  let head = '';
  for (const c of chars) {
    room -= width(c);
    if (room < 0) break;
    head += c;
  }
  return head + '…' + tail.join('');
}

export function numberedTopology(data: TopologyBlockData) {
  const focus = topologyFocus(data);
  return {
    ...data, center: focus ? String(focus.id) : undefined,
    nodes: data.nodes?.map((n, i) => ({ ...n, name: 'N' + (i + 1) + '  ' + abbreviated(n.name || '—', 17) })),
  };
}

// Word and the fixed-layout presentation fallback both own a complete SVG.
// No browser-only legend, untrusted markup, global IDs or live lookups.
export function renderTopologyToSvg(data: TopologyBlockData, requested: number, { tr }: Translator, scheme: 'light' | 'dark' = 'light') {
  const nodes = data.nodes ?? [];
  if (!nodes.length || nodes.some(n => n.id == null || !String(n.id).trim() || !n.name?.trim()) ||
      new Set(nodes.map(n => String(n.id))).size !== nodes.length) return null;
  const palette = getExportChartTheme(scheme);
  const { hops, byHop, maxRows } = topologyShape(data);
  const focus = topologyFocus(data);
  const ordinals = new Map(nodes.map((node, i) => [node, 'N' + (i + 1)]));
  const width = Math.max(requested, 520, hops.length * 234);
  const rowH = 66;
  const graphH = Math.max(120, 32 + maxRows * rowH);
  const height = graphH + 38;
  const colW = width / hops.length;
  const w = Math.min(282, colW - 46), h = 44;
  type Port = { x: number; y: number; w: number; h: number; rank: number; node: TopologyNodeCard };
  const pos = new Map<string, Port>();
  hops.forEach((hop, rank) => {
    const list = byHop.get(hop)!;
    list.forEach((node, row) => {
      const x = rank * colW + (colW - w) / 2;
      const y = (graphH - h) / 2 + (row - (list.length - 1) / 2) * rowH;
      pos.set(String(node.id), { x, y, w, h, rank, node });
    });
  });
  const ink = { ok: palette.ok, warn: palette.warn, bad: palette.danger, unknown: palette.muted };
  const parts = [
    '<svg xmlns="http://www.w3.org/2000/svg" width="' + width + '" height="' + height + '" viewBox="0 0 ' + width + ' ' + height + '">',
    '<g font-family="Segoe UI, Microsoft YaHei, sans-serif" font-size="14">',
  ];
  for (const edge of data.edges ?? []) {
    const a = pos.get(edge.from), b = pos.get(edge.to);
    if (!a || !b || a === b) continue;
    const color = edge.state ? ink[topologyStatus(edge.state)] : palette.muted;
    const d = topologyLinkPath(a, b, false, graphH);
    const right = b.rank > a.rank;
    const x = b.x + (right ? 0 : w), y = b.y + h / 2;
    const back = right ? -8 : 8;
    parts.push('<path d="' + d + '" fill="none" stroke="' + color + '" stroke-width="2"/>',
      '<path d="M' + x + ',' + y + 'l' + back + ',-5v10Z" fill="' + color + '"/>');
  }
  for (const { x, y, node } of pos.values()) {
    const selected = node === focus;
    const color = ink[topologyStatus(node.status)];
    const label = abbreviated(node.name, Math.floor((w - 68) / 9));
    parts.push('<g transform="translate(' + x + ' ' + y + ')">',
      '<rect width="' + w + '" height="' + h + '" rx="6" fill="' + palette.panel + '" stroke="' +
        (selected ? palette.accent : palette.lineStrong) + '" stroke-width="' + (selected ? 3 : 1.25) + '"/>',
      '<circle cx="14" cy="22" r="4" fill="' + color + '"/>',
      '<text x="26" y="27" fill="' + palette.muted + '" font-size="12">' + ordinals.get(node) + '</text>',
      '<text x="58" y="27" fill="' + palette.text + '" font-weight="' + (selected || node.highlight ? 700 : 500) + '">' +
        escapeXml(label) + '</text></g>');
  }
  const labels = { ok: tr('deck.topologyLegendNormal'), warn: tr('deck.topologyLegendWarn'),
    bad: tr('deck.topologyLegendBad'), unknown: tr('table.values.unknown'), focus: tr('deck.topologyLegendCenter') };
  const states = new Set(nodes.map(n => topologyStatus(n.status)));
  const keys = (['ok', 'warn', 'bad', 'unknown', 'focus'] as const).filter(k => k === 'focus' ? !!focus : states.has(k));
  keys.forEach((key, i) => {
    const x = width / 2 + (i - keys.length / 2) * 102 + 10;
    const mark = key === 'focus' ? '<rect x="-5" y="-5" width="10" height="10" fill="none" stroke="' + palette.accent + '" stroke-width="2"/>'
      : '<circle r="4" fill="' + ink[key] + '"/>';
    parts.push('<g transform="translate(' + x + ' ' + (height - 20) + ')">' + mark,
      '<text x="13" y="5" font-size="13" fill="' + palette.muted + '">' + escapeXml(labels[key]) + '</text></g>');
  });
  parts.push('</g></svg>');
  return { svg: parts.join(''), width, height };
}
