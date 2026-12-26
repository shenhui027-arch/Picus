import { describe, expect, it } from 'vitest';
import type { MapComponent, MapLink } from './api';
import { layoutLayered, type LayeredLink, type LayeredNode, type LayeredOptions } from './layoutLayered';
import { placeRow } from './placeRow';
import { indexFlowLinks, pathCrumbs, pickDefaultIncidentFocus, pickPrimaryEntry, selectPath } from './pathMode';
import {
  badgeShape,
  buildFlowEdgeGeometry,
  CARD_CHROME_W,
  CARD_MAX_W,
  CARD_MIN_W,
  componentAbbr,
  detectHubs,
  ENTRY_PILL_W,
  flowEdgeStyle,
  GROUP_GAP,
  GROUP_PAD,
  isMiddlewareInternalLink,
  LANE_HEADER_H,
  measureCardWidth,
  measureTextWidth,
  middleEllipsis,
  middleEllipsisToWidth,
  NODE_GAP,
  RANK_GAP,
} from './visual';

const baseOpts: LayeredOptions = {
  direction: 'LR',
  rankGap: 56,
  nodeGap: 12,
  groupGap: 24,
  groupPad: { top: 44, right: 16, bottom: 16, left: 16 },
};

function overlaps(boxes: Map<string, { x: number; y: number; w: number; h: number }>): string[] {
  const entries = [...boxes.entries()];
  const found: string[] = [];
  for (let i = 0; i < entries.length; i += 1) {
    for (let j = i + 1; j < entries.length; j += 1) {
      const [ka, a] = entries[i];
      const [kb, b] = entries[j];
      if (a.x < b.x + b.w && b.x < a.x + a.w && a.y < b.y + b.h && b.y < a.y + a.h) {
        found.push(`${ka}/${kb}`);
      }
    }
  }
  return found;
}

const mkLink = (
  from: string,
  to: string,
  extra: Partial<MapLink> = {},
): MapLink => ({
  from,
  to,
  mode: 'sync',
  evidence: 'trace',
  protocol: 'http',
  status: 'ok',
  edge_ids: [`${from}>${to}`],
  ...extra,
});

describe('layoutLayered', () => {
  it('preserves unconstrained starts and pools only colliding cards across ranks', () => {
    expect(placeRow([], [], 12)).toEqual([]);
    expect(placeRow([-13.5], [44], 12)).toEqual([-13.5]);
    const widths = [136, measureCardWidth('checkout-service-with-a-long-instance-name-01'), 168, 44];
    expect(placeRow([100, 100, 101, 800], widths, 12)).toEqual([-77, 71, 307, 800]);
    expect(placeRow([80, 80], [44, 34], 12)).toEqual([52, 108]);
  });

  it('routes long calls through free space in both directions after spreading the ports', () => {
    const nodes = [0, 1, 2, 2, 2, 3, 3].map((rank, i) => ({ key: String(i), w: 156, h: 46, rank }));
    const links = [[0, 1], [1, 2], [1, 3], [1, 4], [1, 5], [1, 6], [2, 5], [3, 5], [3, 6], [6, 0]]
      .map(([from, to]) => ({ from: String(from), to: String(to) }));
    const layout = layoutLayered(nodes, links, { ...baseOpts, direction: 'TB', rankGap: 86, nodeGap: 14, captionSpace: 42 });
    for (const { from, to } of links) {
      const { points } = layout.routes.get(`${from}>${to}`)!;
      for (const [i, a] of points.slice(0, -1).entries()) {
        const b = points[i + 1];
        expect(a.x === b.x || a.y === b.y).toBe(true);
        for (const [key, box] of layout.nodes) {
          if (key === from || key === to) continue;
          const hit = Math.min(a.x, b.x) < box.x + box.w + 3 && Math.max(a.x, b.x) > box.x - 3 &&
            Math.min(a.y, b.y) < box.y + box.h + 3 && Math.max(a.y, b.y) > box.y - 3;
          expect(hit, `${from} → ${to} should clear ${key}`).toBe(false);
        }
      }
    }
  });

  it('keeps stable order without cross-rank links', () => {
    const nodes = ['c', 'a', 'b'].map(key => ({ key, w: 168, h: 44, rank: 0 }));
    const links = [{ from: 'c', to: 'a', weight: 1 }];
    const initial = layoutLayered(nodes, [], baseOpts);
    expect(initial.order.get(0)).toEqual(['a', 'b', 'c']);
    expect(layoutLayered([...nodes].reverse(), links, baseOpts).order).toEqual(initial.order);
  });

  it('places nodes in strict rank order with zero node or group overlaps (LR and TB)', () => {
    const nodes: LayeredNode[] = [
      { key: 'u1', w: 88, h: 34, rank: -1, group: 'lane:0:shop' },
      { key: 'proxy', w: 184, h: 44, rank: 0, group: 'lane:0:shop' },
      { key: 'fe', w: 168, h: 44, rank: 1, group: 'lane:0:shop' },
      { key: 'checkout', w: measureCardWidth('checkout-service-with-a-long-instance-name-01'), h: 44, rank: 2, group: 'lane:0:shop' },
      { key: 'cart', w: 168, h: 44, rank: 2, group: 'lane:0:shop' },
      { key: 'kafka', w: 168, h: 44, rank: 3, group: 'lane:0:shop' },
      { key: 'accounting', w: 168, h: 44, rank: 4, group: 'lane:0:shop' },
      { key: 'u2', w: 88, h: 34, rank: -1, group: 'lane:1:ruoyi' },
      { key: 'nginx', w: 168, h: 44, rank: 0, group: 'lane:1:ruoyi' },
      { key: 'ruoyi', w: 168, h: 44, rank: 1, group: 'lane:1:ruoyi' },
      { key: 'pg', w: 176, h: 44, rank: 5 },
    ];
    const links: LayeredLink[] = [
      { from: 'u1', to: 'proxy', weight: 10 },
      { from: 'proxy', to: 'fe', weight: 5 },
      { from: 'fe', to: 'checkout', weight: 3 },
      { from: 'fe', to: 'cart', weight: 4 },
      { from: 'checkout', to: 'kafka', weight: 2 },
      { from: 'kafka', to: 'accounting', weight: 2 },
      { from: 'accounting', to: 'pg', weight: 1 },
      { from: 'u2', to: 'nginx', weight: 5 },
      { from: 'nginx', to: 'ruoyi', weight: 5 },
      { from: 'ruoyi', to: 'pg', weight: 1 },
    ];

    const lr = layoutLayered(nodes, links, baseOpts);
    expect(overlaps(lr.nodes)).toEqual([]);
    expect(overlaps(lr.groups)).toEqual([]);
    expect(lr.nodes.get('u1')!.x + 88).toBeLessThan(lr.nodes.get('proxy')!.x);
    expect(lr.nodes.get('proxy')!.x + 184).toBeLessThan(lr.nodes.get('fe')!.x);
    expect(lr.nodes.get('fe')!.x + 168).toBeLessThan(lr.nodes.get('checkout')!.x);
    expect(lr.nodes.get('checkout')!.x).toBe(lr.nodes.get('cart')!.x);
    expect(lr.nodes.get('accounting')!.x + 168).toBeLessThan(lr.nodes.get('pg')!.x);
    expect(lr.routes.size).toBe(links.length);

    const tb = layoutLayered(nodes, links, { ...baseOpts, direction: 'TB' });
    expect(overlaps(tb.nodes)).toEqual([]);
    expect(overlaps(tb.groups)).toEqual([]);
    expect(tb.nodes.get('proxy')!.y + 44).toBeLessThan(tb.nodes.get('fe')!.y);
    expect(tb.nodes.get('fe')!.y + 44).toBeLessThan(tb.nodes.get('checkout')!.y);
    expect(tb.routes.size).toBe(links.length);
  });

  it('produces identical output for identical or reordered inputs', () => {
    const nodes: LayeredNode[] = [
      { key: 'a', w: 168, h: 44, rank: 0 },
      { key: 'b', w: 168, h: 44, rank: 1 },
      { key: 'c', w: 168, h: 44, rank: 1 },
      { key: 'd', w: 168, h: 44, rank: 2 },
    ];
    const links: LayeredLink[] = [
      { from: 'a', to: 'b', weight: 5 },
      { from: 'a', to: 'c', weight: 2 },
      { from: 'b', to: 'd', weight: 4 },
      { from: 'c', to: 'd', weight: 1 },
    ];

    const first = layoutLayered(nodes, links, baseOpts);
    const second = layoutLayered([...nodes].reverse(), [...links].reverse(), baseOpts);
    expect([...second.nodes.entries()].sort()).toEqual([...first.nodes.entries()].sort());
    expect([...second.routes.entries()].sort()).toEqual([...first.routes.entries()].sort());
    expect([...second.order.entries()].sort()).toEqual([...first.order.entries()].sort());
  });

  it('preserves existing within-rank relative order when adding a node with memory', () => {
    const nodes: LayeredNode[] = [
      { key: 'fe', w: 168, h: 44, rank: 0, group: 'g1' },
      { key: 'cart', w: 168, h: 44, rank: 1, group: 'g1' },
      { key: 'checkout', w: 168, h: 44, rank: 1, group: 'g1' },
      { key: 'payment', w: 168, h: 44, rank: 1, group: 'g1' },
    ];
    const links: LayeredLink[] = [
      { from: 'fe', to: 'cart', weight: 3 },
      { from: 'fe', to: 'checkout', weight: 8 },
      { from: 'fe', to: 'payment', weight: 2 },
    ];

    const before = layoutLayered(nodes, links, baseOpts);
    const beforeRank1 = before.order.get(1)!;
    expect(beforeRank1).toHaveLength(3);

    // Add a new node in rank 1 and pass previous order as memory.
    const nextNodes: LayeredNode[] = [
      ...nodes,
      { key: 'shipping', w: 168, h: 44, rank: 1, group: 'g1' },
    ];
    const nextLinks: LayeredLink[] = [
      ...links,
      { from: 'fe', to: 'shipping', weight: 1 },
      { from: 'checkout', to: 'shipping', weight: 9 },
    ];

    const after = layoutLayered(nextNodes, nextLinks, { ...baseOpts, memory: before.order });
    const afterRank1 = after.order.get(1)!;
    expect(afterRank1).toHaveLength(4);
    expect(afterRank1.filter(k => k !== 'shipping')).toEqual(beforeRank1);
    expect(overlaps(after.nodes)).toEqual([]);
  });
});

describe('selectPath and pathCrumbs', () => {
  const demoLinks: MapLink[] = [
    mkLink('frontend-proxy', 'frontend', { rps: 1.2, p95_ms: 8 }),
    mkLink('frontend', 'checkout', { rps: 0.4, p95_ms: 12 }),
    mkLink('frontend', 'cart', { rps: 0.6, p95_ms: 6 }),
    mkLink('frontend', 'product-catalog', { rps: 0.9, p95_ms: 5 }),
    mkLink('checkout', 'payment', { rps: 0.3, p95_ms: 20 }),
    mkLink('checkout', 'shipping', { rps: 0.2, p95_ms: 15 }),
    mkLink('checkout', 'kafka', { mode: 'async', rps: 0.1, p95_ms: 85 }),
    mkLink('kafka', 'accounting', { mode: 'async', rps: 0.1 }),
    mkLink('accounting', 'postgresql', { evidence: 'tcp' }),
    mkLink('cart', 'valkey', { rps: 0.6, p95_ms: 2 }),
  ];

  it('collects all upstream up to entries and all downstream down to leaves, excluding focus', () => {
    const sel = selectPath(indexFlowLinks(demoLinks), 'checkout');
    expect(sel.focus).toBe('checkout');
    expect(sel.upstream).toEqual(new Set(['frontend-proxy', 'frontend']));
    expect(sel.downstream).toEqual(new Set(['payment', 'shipping', 'kafka', 'accounting', 'postgresql']));
    expect(sel.upstream.has('checkout')).toBe(false);
    expect(sel.downstream.has('checkout')).toBe(false);
    expect(sel.links.has('frontend-proxy>frontend')).toBe(true);
    expect(sel.links.has('frontend>checkout')).toBe(true);
    expect(sel.links.has('accounting>postgresql')).toBe(true);
    expect(sel.links.has('cart>valkey')).toBe(false);
  });

  it('handles cycles without infinite loops and excludes focus', () => {
    const cyclic: MapLink[] = [
      mkLink('entry', 'a'),
      mkLink('a', 'b'),
      mkLink('b', 'c'),
      mkLink('c', 'a'),
      mkLink('c', 'db'),
    ];
    const sel = selectPath(indexFlowLinks(cyclic), 'b');
    expect(sel.upstream).toEqual(new Set(['entry', 'a', 'c']));
    expect(sel.downstream).toEqual(new Set(['c', 'a', 'db']));
    expect(sel.upstream.has('b')).toBe(false);
    expect(sel.downstream.has('b')).toBe(false);
  });

  it('skips a busier cyclic detour that cannot reach focus without revisiting a node', () => {
    const links = [
      mkLink('entry', 'api', { rps: 100 }),
      mkLink('api', 'worker', { rps: 80 }),
      mkLink('worker', 'api', { rps: 70 }),
      mkLink('api', 'db', { rps: 10 }),
    ];
    expect(pathCrumbs(indexFlowLinks(links), 'entry', 'db').map(({ key, rps }) => [key, rps])).toEqual([
      ['entry', undefined],
      ['api', 100],
      ['db', 10],
    ]);
  });

  it('builds pathCrumbs from entry through focus to leaf, picking busiest fork or chosen override', () => {
    const crumbs = pathCrumbs(indexFlowLinks(demoLinks), 'frontend-proxy', 'accounting');
    expect(crumbs.map(c => c.key)).toEqual([
      'frontend-proxy',
      'frontend',
      'checkout',
      'kafka',
      'accounting',
      'postgresql',
    ]);
    // At frontend, forks are sorted by RPS descending: product-catalog (0.9) > cart (0.6) > checkout (0.4).
    const feCrumb = crumbs.find(c => c.key === 'frontend')!;
    expect(feCrumb.forks).toEqual(['product-catalog', 'cart', 'checkout']);

    // Focus at checkout picks busiest downstream (payment 0.3), unless overridden via chosen.
    const checkoutDefault = pathCrumbs(indexFlowLinks(demoLinks), 'frontend-proxy', 'checkout');
    expect(checkoutDefault.map(c => c.key)).toEqual(['frontend-proxy', 'frontend', 'checkout', 'payment']);

    const chosen = new Map([['checkout', 'kafka']]);
    const checkoutChosen = pathCrumbs(indexFlowLinks(demoLinks), 'frontend-proxy', 'checkout', chosen);
    expect(checkoutChosen.map(c => c.key)).toEqual([
      'frontend-proxy',
      'frontend',
      'checkout',
      'kafka',
      'accounting',
      'postgresql',
    ]);
  });
});

describe('visual helpers', () => {
  it('detects hubs with inDegree >= 4 and outDegree === 0', () => {
    const comps: Pick<MapComponent, 'key'>[] = [
      { key: 'a' }, { key: 'b' }, { key: 'c' }, { key: 'd' }, { key: 'flagd' }, { key: 'fe' },
    ];
    const links: Pick<MapLink, 'from' | 'to'>[] = [
      { from: 'a', to: 'flagd' },
      { from: 'b', to: 'flagd' },
      { from: 'c', to: 'flagd' },
      { from: 'd', to: 'flagd' },
      { from: 'a', to: 'fe' },
    ];
    expect(detectHubs(comps, links)).toEqual(new Set(['flagd']));
    expect(detectHubs(comps, [...links, { from: 'flagd', to: 'fe' }])).toEqual(new Set());
  });

  it('truncates long names with middle ellipsis and snaps card widths to 8px grid', () => {
    const truncated = middleEllipsis('recommendation', 11);
    expect(truncated).toMatch(/^recom.*….*tion$/);
    expect(truncated.length).toBeLessThanOrEqual(11);
    expect(middleEllipsis('recommendation', 3)).toBe('r…n');
    expect(middleEllipsis('recommendation', 2)).toBe('r…');
    expect(middleEllipsis('recommendation', 1)).toBe('…');
    expect(middleEllipsis('recommendation', 0)).toBe('');
    expect(middleEllipsis('checkout', 12)).toBe('checkout');
    const w = measureCardWidth('frontend-proxy', { isEntry: true });
    expect(w).toBeGreaterThanOrEqual(CARD_MIN_W);
    expect(w).toBeLessThanOrEqual(CARD_MAX_W);
    expect(w % 8).toBe(0);
  });

  it('sizes cards adaptively up to 224px without truncating medium names, and middle-ellipsizes overflow', () => {
    const shortW = measureCardWidth('api');
    for (const item of [
      { name: 'fraud-detection', isEntry: true },
      { name: 'load-generator', isEntry: true },
      { name: 'Valkey · hadoop101', isEntry: false },
    ]) {
      const w = measureCardWidth(item.name, { isEntry: item.isEntry });
      expect(w).toBeGreaterThan(shortW);
      expect(w).toBeLessThanOrEqual(CARD_MAX_W);
      const budget = w - CARD_CHROME_W - (item.isEntry ? ENTRY_PILL_W : 0);
      expect(middleEllipsisToWidth(item.name, budget, 13, 600)).toBe(item.name);
    }

    const longName = 'PostgreSQL · hadoop101 · postgresql';
    const longW = measureCardWidth(longName, { isEntry: false });
    expect(longW).toBe(224);
    const budget = longW - CARD_CHROME_W;
    expect(measureTextWidth(longName, 13, 600)).toBeGreaterThan(budget);
    const truncated = middleEllipsisToWidth(longName, budget, 13, 600);
    const parts = truncated.split('…');
    expect(parts).toHaveLength(2);
    const [prefix, suffix] = parts;
    expect(prefix).not.toBe('');
    expect(suffix).not.toBe('');
    expect(longName.startsWith(prefix)).toBe(true);
    expect(longName.endsWith(suffix)).toBe(true);
    expect(measureTextWidth(truncated, 13, 600)).toBeLessThanOrEqual(budget);
  });

  it('routes LR fan-out, fan-in, and long cross-column edges along trunks and perimeter corridors without crossing cards', () => {
    const nodes: LayeredNode[] = [
      { key: 'u', w: 72, h: 32, rank: -1, group: 'lane:0:shop' },
      { key: 'accounting', w: 152, h: 44, rank: 0, group: 'lane:0:shop' },
      { key: 'fraud', w: 216, h: 44, rank: 0, group: 'lane:0:shop' },
      { key: 'fe-proxy', w: 192, h: 44, rank: 1, group: 'lane:0:shop' },
      { key: 'fe', w: 144, h: 44, rank: 2, group: 'lane:0:shop' },
      { key: 'rec', w: 176, h: 44, rank: 3, group: 'lane:0:shop' },
      { key: 'checkout', w: 144, h: 44, rank: 3, group: 'lane:0:shop' },
      { key: 'ad', w: 136, h: 44, rank: 3, group: 'lane:0:shop' },
      { key: 'catalog', w: 176, h: 44, rank: 4, group: 'lane:0:shop' },
      { key: 'shipping', w: 144, h: 44, rank: 4, group: 'lane:0:shop' },
      { key: 'payment', w: 144, h: 44, rank: 4, group: 'lane:0:shop' },
      { key: 'cart', w: 136, h: 44, rank: 4, group: 'lane:0:shop' },
      { key: 'quote', w: 136, h: 44, rank: 5, group: 'lane:0:shop' },
      { key: 'pg', w: 224, h: 44, rank: 6, group: 'lane:0:shop' },
      { key: 'kafka', w: 136, h: 44, rank: 6, group: 'lane:0:shop' },
      { key: 'valkey', w: 200, h: 44, rank: 6, group: 'lane:0:shop' },
    ];
    const links: LayeredLink[] = [
      { from: 'u', to: 'fe-proxy', weight: 5 },
      { from: 'fe-proxy', to: 'fe', weight: 5 },
      { from: 'fe', to: 'rec', weight: 2 },
      { from: 'fe', to: 'checkout', weight: 3 },
      { from: 'fe', to: 'ad', weight: 2 },
      { from: 'checkout', to: 'shipping', weight: 2 },
      { from: 'checkout', to: 'payment', weight: 2 },
      { from: 'checkout', to: 'cart', weight: 2 },
      { from: 'checkout', to: 'kafka', weight: 2 },
      { from: 'shipping', to: 'quote', weight: 2 },
      { from: 'cart', to: 'valkey', weight: 2 },
      { from: 'catalog', to: 'pg', weight: 2 },
      { from: 'accounting', to: 'pg', weight: 1 },
      { from: 'accounting', to: 'kafka', weight: 1 },
      { from: 'fraud', to: 'kafka', weight: 1 },
    ];

    const res = layoutLayered(nodes, links, {
      direction: 'LR',
      rankGap: 44,
      nodeGap: 10,
      groupGap: 16,
      groupPad: { top: 38, right: 12, bottom: 12, left: 12 },
    });

    const segmentHitsBox = (
      a: { x: number; y: number },
      b: { x: number; y: number },
      box: { x: number; y: number; w: number; h: number },
    ) => {
      const minX = Math.min(a.x, b.x);
      const maxX = Math.max(a.x, b.x);
      const minY = Math.min(a.y, b.y);
      const maxY = Math.max(a.y, b.y);
      return maxX > box.x + 0.5 && minX < box.x + box.w - 0.5 && maxY > box.y + 0.5 && minY < box.y + box.h - 0.5;
    };

    for (const [id, route] of res.routes) {
      const [fromKey, toKey] = id.split('>');
      for (let i = 0; i < route.points.length - 1; i += 1) {
        const a = route.points[i];
        const b = route.points[i + 1];
        for (const [nodeKey, box] of res.nodes) {
          if (nodeKey === fromKey && i === 0) continue;
          if (nodeKey === toKey && i === route.points.length - 2) continue;
          expect(segmentHitsBox(a, b, box), `route ${id} seg ${i} hit ${nodeKey}`).toBe(false);
        }
      }
    }

    // Fan-out from checkout shares a vertical exit trunk; fan-in to kafka shares an entry trunk or corridor.
    const shipPts = res.routes.get('checkout>shipping')!.points;
    const payPts = res.routes.get('checkout>payment')!.points;
    expect(shipPts[1].x).toBe(payPts[1].x);

    const cardBoxes = [...res.nodes.values()];
    const minCardY = Math.min(...cardBoxes.map(b => b.y));
    const maxCardBottom = Math.max(...cardBoxes.map(b => b.y + b.h));
    const laneBox = res.groups.get('lane:0:shop')!;
    for (const longId of ['accounting>pg', 'accounting>kafka', 'fraud>kafka']) {
      const pts = res.routes.get(longId)!.points;
      expect(pts.length).toBeGreaterThanOrEqual(4);
      const corridorY = pts[2].y;
      expect(corridorY < minCardY || corridorY > maxCardBottom).toBe(true);
      expect(corridorY).toBeGreaterThanOrEqual(laneBox.y);
      expect(corridorY).toBeLessThanOrEqual(laneBox.y + laneBox.h);
    }

    const geom = buildFlowEdgeGeometry(res.routes.get('accounting>pg')!.points);
    expect(geom.line).toContain('Q');
    expect(geom.mid.y).toBe(res.routes.get('accounting>pg')!.points[2].y);
  });

  it('routes inter-group LR edges around swimlane headers and keeps top corridors clear of header text', () => {
    const nodes: LayeredNode[] = [
      { key: 'u-order', w: 72, h: 32, rank: -1, group: 'lane:0:order' },
      { key: 'order-api', w: 168, h: 44, rank: 0, group: 'lane:0:order' },
      { key: 'checkout', w: 168, h: 44, rank: 1, group: 'lane:0:order' },
      { key: 'u-pay', w: 72, h: 32, rank: -1, group: 'lane:1:pay' },
      { key: 'payment-api', w: 168, h: 44, rank: 0, group: 'lane:1:pay' },
      { key: 'ledger', w: 168, h: 44, rank: 1, group: 'lane:1:pay' },
      { key: 'u-notify', w: 72, h: 32, rank: -1, group: 'lane:2:notify' },
      { key: 'mailer', w: 168, h: 44, rank: 0, group: 'lane:2:notify' },
    ];
    const links: LayeredLink[] = [
      { from: 'u-order', to: 'order-api', weight: 10 },
      { from: 'order-api', to: 'checkout', weight: 6 },
      { from: 'u-pay', to: 'payment-api', weight: 10 },
      { from: 'payment-api', to: 'ledger', weight: 6 },
      { from: 'u-notify', to: 'mailer', weight: 5 },
      // Inter-group edges: down (order -> pay), up (ledger -> order-api), and skipping middle group (checkout -> mailer).
      { from: 'checkout', to: 'payment-api', weight: 4 },
      { from: 'ledger', to: 'order-api', weight: 2 },
      { from: 'checkout', to: 'mailer', weight: 1 },
    ];

    const res = layoutLayered(nodes, links, {
      direction: 'LR',
      rankGap: RANK_GAP,
      nodeGap: NODE_GAP,
      groupGap: GROUP_GAP,
      groupPad: GROUP_PAD,
    });

    const segmentHitsBox = (
      a: { x: number; y: number },
      b: { x: number; y: number },
      box: { x: number; y: number; w: number; h: number },
    ) => {
      const minX = Math.min(a.x, b.x);
      const maxX = Math.max(a.x, b.x);
      const minY = Math.min(a.y, b.y);
      const maxY = Math.max(a.y, b.y);
      return maxX > box.x + 0.5 && minX < box.x + box.w - 0.5 && maxY > box.y + 0.5 && minY < box.y + box.h - 0.5;
    };

    for (const [id, route] of res.routes) {
      const [fromKey, toKey] = id.split('>');
      for (let i = 0; i < route.points.length - 1; i += 1) {
        const a = route.points[i];
        const b = route.points[i + 1];
        expect(a.x >= 0 && b.x >= 0, `route ${id} seg ${i} must keep non-negative X`).toBe(true);
        for (const [groupKey, groupBox] of res.groups) {
          const headerBox = { x: groupBox.x, y: groupBox.y, w: groupBox.w, h: LANE_HEADER_H + 6 };
          expect(segmentHitsBox(a, b, headerBox), `route ${id} seg ${i} crossed header of ${groupKey}`).toBe(false);
        }
        for (const [nodeKey, box] of res.nodes) {
          if (nodeKey === fromKey && i === 0) continue;
          if (nodeKey === toKey && i === route.points.length - 2) continue;
          expect(segmentHitsBox(a, b, box), `route ${id} seg ${i} hit card ${nodeKey}`).toBe(false);
        }
      }
    }
  });

  it('picks unhealthy component for incident focus and busiest entry for breadcrumb start', () => {
    const comps: Pick<MapComponent, 'key' | 'name' | 'status'>[] = [
      { key: 'service://fraud-detection', name: 'fraud-detection', status: 'ok' },
      { key: 'service://load-generator', name: 'load-generator', status: 'ok' },
      { key: 'service://flagd', name: 'flagd', status: 'warn' },
    ];
    expect(
      pickDefaultIncidentFocus(
        comps,
        [{ service: 'fraud-detection', labels: { service_name: 'fraud-detection' } }],
        true,
      ),
    ).toBe('service://flagd');
    expect(pickDefaultIncidentFocus(comps, [], false)).toBeNull();

    const links: MapLink[] = [
      mkLink('service://load-generator', 'service://frontend-proxy', { rps: 0.3 }),
      mkLink('service://frontend-proxy', 'service://frontend', { rps: 0.2 }),
      mkLink('service://frontend', 'service://flagd', { rps: 0.1 }),
      mkLink('service://fraud-detection', 'unit:kafka', { evidence: 'tcp' }),
      mkLink('service://fraud-detection', 'service://flagd', { evidence: 'tcp' }),
    ];
    const scope = new Set([
      'service://load-generator',
      'service://frontend-proxy',
      'service://frontend',
      'service://fraud-detection',
      'service://flagd',
    ]);
    expect(
      pickPrimaryEntry(indexFlowLinks(links), ['service://fraud-detection', 'service://load-generator'], scope),
    ).toBe('service://load-generator');
  });

  it('chooses badge shapes from component kind, role, and tier', () => {
    expect(badgeShape({ kind: 'middleware', role: '', tier: 'data' })).toBe('database');
    expect(badgeShape({ kind: 'middleware', role: '', tier: 'middleware' })).toBe('middleware');
    expect(badgeShape({ kind: 'middleware', role: 'gateway', tier: 'middleware' })).toBe('gateway');
    expect(badgeShape({ kind: 'middleware', role: '', tier: 'access' })).toBe('gateway');
    expect(badgeShape({ kind: 'workload', role: '', tier: 'app' })).toBe('service');
    expect(badgeShape({ kind: 'external', role: '', tier: 'data' })).toBe('external');
  });

  it('computes abbreviations, edge styles, and filters middleware-internal links', () => {
    expect(componentAbbr({ abbr: 'Pg', family: 'postgresql', name: 'pg-main' })).toBe('Pg');
    expect(componentAbbr({ abbr: '', family: 'kafka', name: 'kafka' })).toBe('Ka');
    expect(flowEdgeStyle({ mode: 'sync', evidence: 'trace' })).toBe('sync');
    expect(flowEdgeStyle({ mode: 'async', evidence: 'trace' })).toBe('async');
    expect(flowEdgeStyle({ mode: 'sync', evidence: 'tcp' })).toBe('tcp');
    expect(flowEdgeStyle({ mode: 'sync', evidence: 'manual' })).toBe('manual');

    const map = new Map<string, Pick<MapComponent, 'kind' | 'role' | 'tier'>>([
      ['kafka', { kind: 'middleware', role: '', tier: 'middleware' }],
      ['zk', { kind: 'middleware', role: '', tier: 'data' }],
      ['haproxy', { kind: 'middleware', role: 'gateway', tier: 'access' }],
      ['mysql', { kind: 'middleware', role: '', tier: 'data' }],
    ]);
    expect(isMiddlewareInternalLink({ from: 'kafka', to: 'zk', evidence: 'tcp' }, map)).toBe(true);
    expect(isMiddlewareInternalLink({ from: 'haproxy', to: 'mysql', evidence: 'tcp' }, map)).toBe(false);
    expect(isMiddlewareInternalLink({ from: 'kafka', to: 'zk', evidence: 'manual' }, map)).toBe(false);
  });
});
