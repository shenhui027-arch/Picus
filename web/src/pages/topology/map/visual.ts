import type { MapComponent, MapLink } from './api';

export const CARD_HEIGHT = 44;
export const CARD_MIN_W = 168;
export const CARD_MAX_W = 208;
export const USER_W = 88;
export const USER_H = 34;
export const RANK_GAP = 56;
export const NODE_GAP = 12;
export const GROUP_GAP = 24;
export const LANE_HEADER_H = 32;
export const GROUP_PAD = { top: 44, right: 16, bottom: 16, left: 16 };

const ARROW_LEN = 7;
const round = (v: number) => Math.round(v * 10) / 10;
const pt = (p: { x: number; y: number }) => `${round(p.x)},${round(p.y)}`;

/** Estimates single-line text width without DOM measurement so layout stays pure. */
export function estimateTextWidth(text: string, fontSize: number): number {
  let units = 0;
  for (const ch of text) {
    const cp = ch.codePointAt(0) ?? 0;
    if (cp >= 0x2e80) units += 1.0 * fontSize;
    else if (cp >= 0x41 && cp <= 0x5a) units += 0.72 * fontSize;
    else if ('ilI1.:-/ '.includes(ch)) units += 0.36 * fontSize;
    else units += 0.6 * fontSize;
  }
  return Math.ceil(units * 1.04);
}

/** Measures card width in [168, 208] aligned to the 8px grid so names fit on one line without wrapping. */
export function measureCardWidth(name: string, options?: { isEntry?: boolean }): number {
  const textW = estimateTextWidth(name, 13);
  const entryExtra = options?.isEntry ? 38 : 0;
  // Left pad (10) + 24px badge + gap (8) + text + entry pill + status dot/gap (20) + right pad (10)
  const raw = 72 + textW + entryExtra;
  const clamped = Math.max(CARD_MIN_W, Math.min(CARD_MAX_W, raw));
  return Math.ceil(clamped / 8) * 8;
}

/** Truncates long names with middle ellipsis so both prefix and suffix remain readable without wrapping. */
export function middleEllipsis(text: string, maxChars: number): string {
  if (text.length <= maxChars) return text;
  if (maxChars <= 0) return '';
  if (maxChars < 3) return `${text.slice(0, maxChars - 1)}…`;
  const keepLeft = Math.min(maxChars - 2, Math.ceil((maxChars - 1) * 0.58));
  const keepRight = maxChars - 1 - keepLeft;
  return `${text.slice(0, keepLeft)}…${text.slice(text.length - keepRight)}`;
}

/** Two-letter badge abbreviation from catalog `abbr`, falling back to family or display name. */
export function componentAbbr(comp: Pick<MapComponent, 'abbr' | 'name' | 'family'>): string {
  const raw = (comp.abbr || comp.family || comp.name || '').replace(/[^a-zA-Z0-9\u4e00-\u9fff]/g, '');
  if (!raw) return '••';
  if (comp.abbr) return comp.abbr.slice(0, 2);
  const first = raw[0].toUpperCase();
  const second = raw[1]?.toLowerCase() ?? '';
  return `${first}${second}`;
}

export type BadgeShape = 'service' | 'gateway' | 'database' | 'middleware' | 'external';

/** Visual badge category from component kind, role, and tier. */
export function badgeShape(comp: Pick<MapComponent, 'kind' | 'tier' | 'role'>): BadgeShape {
  if (comp.kind === 'external') return 'external';
  if (comp.role === 'gateway' || comp.tier === 'access') return 'gateway';
  if (comp.kind === 'service' || comp.kind === 'workload') return 'service';
  return comp.tier === 'data' ? 'database' : 'middleware';
}

export type FlowEdgeStyle = 'manual' | 'async' | 'tcp' | 'sync';

/** Maps MapLink mode & evidence to the four visual line styles (§4.4). */
export function flowEdgeStyle(link: Pick<MapLink, 'mode' | 'evidence'>): FlowEdgeStyle {
  if (link.evidence === 'manual') return 'manual';
  if (link.mode === 'async') return 'async';
  if (link.evidence === 'tcp') return 'tcp';
  return 'sync';
}

/** Logarithmic three-bucket stroke thickness for the flow view (1.25 / 2 / 3 px). */
export function edgeWidthByTraffic(rps: number | undefined, isTcp: boolean): number {
  if (isTcp || rps === undefined || !Number.isFinite(rps) || rps < 1) return 1.25;
  if (rps < 20) return 2;
  return 3;
}

/**
 * Identifies public dependencies / hubs (§4.4): components with in-degree >= 4 and out-degree === 0
 * whose incoming edges collapse to a `◀ N` badge by default.
 */
export function detectHubs(components: Pick<MapComponent, 'key'>[], links: Pick<MapLink, 'from' | 'to'>[]): Set<string> {
  const inCount = new Map<string, number>();
  const outCount = new Map<string, number>();
  for (const link of links) {
    if (link.from === link.to) continue;
    outCount.set(link.from, (outCount.get(link.from) ?? 0) + 1);
    inCount.set(link.to, (inCount.get(link.to) ?? 0) + 1);
  }
  const hubs = new Set<string>();
  for (const comp of components) {
    if ((inCount.get(comp.key) ?? 0) >= 4 && (outCount.get(comp.key) ?? 0) === 0) {
      hubs.add(comp.key);
    }
  }
  return hubs;
}

/** Middleware-to-middleware internal links stay out of FlowView (§5.4). */
export function isMiddlewareInternalLink(
  link: Pick<MapLink, 'from' | 'to' | 'evidence'>,
  compByKey: Map<string, Pick<MapComponent, 'kind' | 'role' | 'tier'>>,
): boolean {
  if (link.evidence === 'manual') return false;
  const from = compByKey.get(link.from);
  const to = compByKey.get(link.to);
  if (!from || !to) return false;
  return (
    from.kind === 'middleware' &&
    to.kind === 'middleware' &&
    from.role !== 'gateway' &&
    from.tier !== 'access'
  );
}

/** Builds a horizontal-tangent cubic Bezier SVG path trimmed cleanly for the arrowhead, plus arrowhead path and midpoint. */
export function buildFlowEdgeGeometry(points: { x: number; y: number }[]): {
  line: string;
  arrow: string;
  mid: { x: number; y: number };
} {
  if (points.length < 2) {
    const p = points[0] ?? { x: 0, y: 0 };
    return { line: '', arrow: '', mid: p };
  }
  const end = points[points.length - 1];
  const before = points[points.length - 2];
  const dx = end.x - before.x;
  const dy = end.y - before.y;
  const len = Math.hypot(dx, dy);
  const dir = len > 0.5 ? { x: dx / len, y: dy / len } : { x: 1, y: 0 };
  const base = { x: end.x - dir.x * ARROW_LEN, y: end.y - dir.y * ARROW_LEN };
  const side = { x: -dir.y * (ARROW_LEN / 2), y: dir.x * (ARROW_LEN / 2) };
  const arrow = `M${pt(end)}L${pt({ x: base.x + side.x, y: base.y + side.y })}L${pt({ x: base.x - side.x, y: base.y - side.y })}Z`;

  const trimmed = [...points.slice(0, -1), base];
  let line = `M${pt(trimmed[0])}`;
  for (let i = 1; i < trimmed.length; i += 1) {
    const a = trimmed[i - 1];
    const b = trimmed[i];
    if (Math.abs(a.y - b.y) < 0.5) {
      line += `L${pt(b)}`;
    } else {
      const midX = round((a.x + b.x) / 2);
      line += `C${midX},${round(a.y)} ${midX},${round(b.y)} ${pt(b)}`;
    }
  }

  const segIdx = Math.floor((trimmed.length - 1) / 2);
  const sa = trimmed[segIdx];
  const sb = trimmed[Math.min(trimmed.length - 1, segIdx + 1)];
  const mid = { x: round((sa.x + sb.x) / 2), y: round((sa.y + sb.y) / 2) };
  return { line, arrow, mid };
}
