import { REPORT_PALETTE } from './layoutTokens';
import { escapeXml } from '../../lib/format';
import { BAD, BRAND, INK_100, LINE_STRONG, OK, WARN } from './wordStyles';
import type { TopologyBlockData, TopologyNodeCard } from './types';

export function renderTopologyToSvg(
  data: TopologyBlockData,
  width: number,
): { svg: string; width: number; height: number } | null {
  const nodes = data.nodes ?? [];
  const edges = data.edges ?? [];
  if (nodes.length === 0) return null;

  const byHop = new Map<number, TopologyNodeCard[]>();
  for (const node of nodes) {
    const hop = node.hops ?? 0;
    const list = byHop.get(hop) ?? [];
    list.push(node);
    byHop.set(hop, list);
  }
  const hops = [...byHop.keys()].sort((a, b) => a - b);
  const maxRows = Math.max(1, ...hops.map(h => byHop.get(h)!.length));
  const rowH = 56;
  const padY = 20;
  const height = Math.max(160, padY * 2 + maxRows * rowH);
  const colW = width / Math.max(1, hops.length);
  const cardW = Math.min(200, Math.max(110, colW - 36));
  const cardH = 34;

  const pos = new Map<string, { x: number; y: number; w: number; h: number; node: TopologyNodeCard }>();
  hops.forEach((hop, colIdx) => {
    const list = byHop.get(hop)!;
    const totalH = list.length * rowH;
    const startY = (height - totalH) / 2 + (rowH - cardH) / 2;
    list.forEach((node, rowIdx) => {
      const x = colIdx * colW + (colW - cardW) / 2;
      const y = startY + rowIdx * rowH;
      pos.set(String(node.id), { x, y, w: cardW, h: cardH, node });
    });
  });

  const edgeSvg = edges
    .map(edge => {
      const from = pos.get(edge.from);
      const to = pos.get(edge.to);
      if (!from || !to) return '';
      const x1 = from.x + from.w;
      const y1 = from.y + from.h / 2;
      const x2 = to.x;
      const y2 = to.y + to.h / 2;
      const d = `M${x1} ${y1} C${(x1 + x2) / 2} ${y1}, ${(x1 + x2) / 2} ${y2}, ${x2} ${y2}`;
      const stroke = edge.state === 'bad' ? `#${BAD}` : edge.state === 'warn' ? `#${WARN}` : REPORT_PALETTE.lineStrong;
      return `<path d="${d}" fill="none" stroke="${stroke}" stroke-width="${edge.state === 'bad' ? 2.2 : 1.5}" />`;
    })
    .join('');

  const nodeSvg = [...pos.entries()]
    .map(([id, box]) => {
      const { node } = box;
      const bad = node.status === 'bad' || node.status === 'down';
      const warn = node.status === 'warn' || node.status === 'degraded';
      const stroke = bad ? `#${BAD}` : node.highlight ? `#${BRAND}` : warn ? `#${WARN}` : `#${LINE_STRONG}`;
      const fill = bad ? REPORT_PALETTE.badSoft : '#FFFFFF';
      const dot = bad ? `#${BAD}` : warn ? `#${WARN}` : `#${OK}`;
      const maxChars = Math.max(8, Math.floor((box.w - 28) / 7));
      const label = node.name.length > maxChars ? `${node.name.slice(0, maxChars - 1)}…` : node.name;
      const sw = id === data.center || node.highlight ? 2 : 1.25;
      return `<rect x="${box.x}" y="${box.y}" width="${box.w}" height="${box.h}" rx="6" fill="${fill}" stroke="${stroke}" stroke-width="${sw}" />` +
        `<circle cx="${box.x + 12}" cy="${box.y + box.h / 2}" r="4" fill="${dot}" />` +
        `<text x="${box.x + 22}" y="${box.y + box.h / 2 + 4}" fill="#${INK_100}" font-size="12" font-family="Consolas, 'Microsoft YaHei', sans-serif">${escapeXml(label)}</text>`;
    })
    .join('');

  const svg = [
    `<svg xmlns="http://www.w3.org/2000/svg" width="${width}" height="${height}" viewBox="0 0 ${width} ${height}">`,
    `<rect width="${width}" height="${height}" fill="#FFFFFF" />`,
    edgeSvg,
    nodeSvg,
    '</svg>',
  ].join('');

  return { svg, width, height };
}
