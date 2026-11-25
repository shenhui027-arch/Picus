import { describe, expect, it } from 'vitest';
import type { ArchComponent, ArchView } from './api';
import { exportDrawio, exportSvg } from './export';
import { layoutArchitecture, type ArchBox } from './layout';

function comp(
  key: string,
  name: string,
  kind: string,
  icon = '',
  overrides: Partial<ArchComponent> = {},
): ArchComponent {
  return {
    key,
    name,
    kind,
    family: kind === 'middleware' ? key.replace(/^family:/, '') : '',
    icon,
    instances: 1,
    hosts: ['host-a'],
    status: 'ok',
    node_ids: [100],
    ...overrides,
  };
}

function sampleArchView(): ArchView {
  return {
    tiers: [
      {
        key: 'entry',
        groups: [
          {
            key: 'entry',
            title: '',
            components: [
              comp('app:shop', 'shop', 'application', '', { hosts: [] }),
              comp('app:pay', 'payment', 'application', '', { hosts: [] }),
            ],
          },
        ],
      },
      {
        key: 'access',
        groups: [
          {
            key: 'access',
            title: '',
            components: [
              comp('family:nginx', 'Nginx & Ingress', 'middleware', 'proxy', {
                instances: 2,
                hosts: ['edge-01', 'edge-02'],
              }),
            ],
          },
        ],
      },
      {
        key: 'app',
        groups: [
          {
            key: 'app:1',
            title: 'shop',
            app_id: 1,
            components: [
              comp('service:1:web-gateway', 'web-gateway', 'service', '', { node_ids: [11] }),
              comp('service:1:order-service', 'order-service', 'service', '', {
                status: 'warn',
                node_ids: [12],
                hosts: ['app-01', 'app-02', 'app-03'],
              }),
              comp('service:1:auth-service', 'auth-service', 'service', '', { node_ids: [13] }),
            ],
          },
          {
            key: 'app:2',
            title: 'payment',
            app_id: 2,
            components: [
              comp('service:2:pay-api', 'pay-api', 'service', '', { node_ids: [21] }),
              comp('service:2:auth-service', 'auth-service', 'service', '', { node_ids: [13] }),
            ],
          },
        ],
      },
      {
        key: 'middleware',
        groups: [
          {
            key: 'middleware',
            title: '',
            components: [
              comp('family:redis', 'Redis', 'middleware', 'cache', {
                instances: 3,
                hosts: ['mw-01', 'mw-02', 'mw-03'],
              }),
              comp('family:kafka', 'Kafka', 'middleware', 'queue', {
                instances: 3,
                hosts: ['mw-01', 'mw-02', 'mw-03'],
              }),
            ],
          },
        ],
      },
      {
        key: 'data',
        groups: [
          {
            key: 'data',
            title: '',
            components: [
              comp('family:mysql', 'MySQL', 'middleware', 'database', {
                instances: 2,
                status: 'bad',
                hosts: ['db-01', 'db-02'],
              }),
            ],
          },
        ],
      },
      {
        key: 'observability',
        groups: [
          {
            key: 'observability',
            title: '',
            components: [
              comp('family:prometheus', 'Prometheus', 'middleware', 'monitoring', {
                hosts: ['ops-01'],
              }),
            ],
          },
        ],
      },
      {
        key: 'infra',
        groups: [
          {
            key: 'infra',
            title: '',
            components: [
              comp('host:1', 'host-a', 'host', '', { hosts: [] }),
              comp('host:2', 'host-b', 'host', '', { hosts: [] }),
              comp('cluster:1', 'k8s-main', 'cluster', '', { hosts: [] }),
            ],
          },
        ],
      },
    ],
    links: [
      { from: 'app:shop', to: 'family:nginx', edges: 1, rps: 125.4, status: 'ok' },
      { from: 'family:nginx', to: 'service:1:web-gateway', edges: 2, rps: 120, status: 'ok' },
      { from: 'service:1:web-gateway', to: 'service:1:order-service', edges: 2, rps: 42.3, status: 'warn' },
      { from: 'service:1:web-gateway', to: 'service:1:auth-service', edges: 1, status: 'ok' },
      { from: 'service:1:order-service', to: 'family:redis', edges: 3, rps: 210, status: 'ok' },
      { from: 'service:1:order-service', to: 'family:kafka', edges: 1, rps: 12, status: 'ok' },
      { from: 'service:1:order-service', to: 'family:mysql', edges: 2, rps: 18.6, status: 'bad' },
      // Self-link & missing-endpoint links should be safely dropped.
      { from: 'service:1:order-service', to: 'service:1:order-service', edges: 1, status: 'ok' },
      { from: 'service:1:order-service', to: 'family:ghost', edges: 1, status: 'ok' },
    ],
  };
}

function boxesOverlap(a: ArchBox, b: ArchBox): boolean {
  return a.x < b.x + b.w && b.x < a.x + a.w && a.y < b.y + b.h && b.y < a.y + a.h;
}

function parseSvgCoords(d: string): { x: number; y: number }[] {
  const coords: { x: number; y: number }[] = [];
  const re = /(-?\d+(?:\.\d+)?),(-?\d+(?:\.\d+)?)/g;
  let m: RegExpExecArray | null;
  while ((m = re.exec(d)) !== null) {
    coords.push({ x: Number(m[1]), y: Number(m[2]) });
  }
  return coords;
}

describe('layoutArchitecture', () => {
  it('places tiers top-to-bottom without overlaps among components, groups, or tiers', () => {
    const view = sampleArchView();
    const layout = layoutArchitecture(view, 1180);

    expect(layout.width).toBe(1180);
    expect(layout.height).toBeGreaterThan(0);

    const tiers = layout.boxes.filter(b => b.kind === 'tier');
    const groups = layout.boxes.filter(b => b.kind === 'group');
    const comps = layout.boxes.filter(b => b.kind === 'component');

    expect(tiers.map(t => t.key)).toEqual([
      'tier:entry',
      'tier:access',
      'tier:app',
      'tier:middleware',
      'tier:data',
      'tier:observability',
      'tier:infra',
    ]);

    // Strictly top to bottom, no overlapping tier bands.
    for (let i = 1; i < tiers.length; i += 1) {
      expect(tiers[i].y).toBeGreaterThanOrEqual(tiers[i - 1].y + tiers[i - 1].h);
    }

    // No two groups overlap, and each group sits inside its parent tier.
    const appTier = tiers.find(t => t.key === 'tier:app')!;
    expect(groups).toHaveLength(2);
    for (let i = 0; i < groups.length; i += 1) {
      const g = groups[i];
      expect(g.x).toBeGreaterThanOrEqual(appTier.x);
      expect(g.y).toBeGreaterThanOrEqual(appTier.y);
      expect(g.x + g.w).toBeLessThanOrEqual(appTier.x + appTier.w);
      expect(g.y + g.h).toBeLessThanOrEqual(appTier.y + appTier.h);
      for (let j = i + 1; j < groups.length; j += 1) {
        expect(boxesOverlap(g, groups[j])).toBe(false);
      }
    }

    // No two component boxes overlap (even when auth-service appears in two app groups).
    expect(comps.filter(c => c.key.endsWith(':auth-service')).map(c => c.key)).toEqual([
      'service:1:auth-service',
      'service:2:auth-service',
    ]);
    for (let i = 0; i < comps.length; i += 1) {
      for (let j = i + 1; j < comps.length; j += 1) {
        expect(boxesOverlap(comps[i], comps[j])).toBe(false);
      }
      const insideSomeTier = tiers.some(
        t =>
          comps[i].x >= t.x &&
          comps[i].y >= t.y &&
          comps[i].x + comps[i].w <= t.x + t.w &&
          comps[i].y + comps[i].h <= t.y + t.h,
      );
      expect(insideSomeTier).toBe(true);
    }
  });

  it('is pure and deterministic across repeated calls, and wraps at narrower widths', () => {
    const view = sampleArchView();
    const first = layoutArchitecture(view, 1200);
    const second = layoutArchitecture(view, 1200);
    expect(second).toEqual(first);

    const narrow = layoutArchitecture(view, 640);
    expect(narrow.height).toBeGreaterThanOrEqual(first.height);
    const narrowComps = narrow.boxes.filter(b => b.kind === 'component');
    for (let i = 0; i < narrowComps.length; i += 1) {
      for (let j = i + 1; j < narrowComps.length; j += 1) {
        expect(boxesOverlap(narrowComps[i], narrowComps[j])).toBe(false);
      }
    }
  });

  it('emits no component routes by default and aggregates cross-tier summary arrows accurately', () => {
    const view = sampleArchView();
    const layout = layoutArchitecture(view, 1180);

    // 9 input links minus 1 self-link and 1 missing target = 7 valid links total, but 0 component routes by default.
    expect(layout.totalLinks).toBe(7);
    expect(layout.routes).toHaveLength(0);

    // Same-tier links (web-gateway -> order-service, web-gateway -> auth-service) are excluded from tier summaries.
    expect(
      layout.tierRoutes.map(tr => ({
        from: tr.fromTier,
        to: tr.toTier,
        count: tr.count,
        status: tr.status,
      })),
    ).toEqual([
      { from: 'entry', to: 'access', count: 1, status: 'ok' },
      { from: 'access', to: 'app', count: 1, status: 'ok' },
      { from: 'app', to: 'middleware', count: 2, status: 'ok' },
      { from: 'app', to: 'data', count: 1, status: 'bad' },
    ]);
    for (const tr of layout.tierRoutes) {
      expect(tr.fromTier).not.toBe(tr.toTier);
      expect(tr.path).toMatch(/^M/);
      expect(tr.arrow).toMatch(/^M.*Z$/);
    }
  });

  it('routes only direct upstream and downstream links on focus without moving boxes', () => {
    const view = sampleArchView();
    const overview = layoutArchitecture(view, 1180);
    const focused = layoutArchitecture(view, 1180, { focusKey: 'service:1:order-service' });

    expect(focused.width).toBe(overview.width);
    expect(focused.height).toBe(overview.height);
    expect(focused.boxes).toEqual(overview.boxes);
    expect(focused.tierRoutes).toEqual(overview.tierRoutes);

    // Direct neighbors of order-service: web-gateway -> order-service, plus -> redis, kafka, mysql (4 routes).
    expect(focused.routes).toHaveLength(4);
    expect(focused.routes.map(r => `${r.link.from}>${r.link.to}`)).toEqual([
      'service:1:web-gateway>service:1:order-service',
      'service:1:order-service>family:redis',
      'service:1:order-service>family:kafka',
      'service:1:order-service>family:mysql',
    ]);
    for (const route of focused.routes) {
      expect(route.path).toMatch(/^M/);
      expect(route.arrow).toMatch(/^M.*Z$/);
      expect(route.link.from === 'service:1:order-service' || route.link.to === 'service:1:order-service').toBe(true);
    }

    // Same-tier link (web-gateway -> order-service) exits from bottom and loops through the corridor below app tier.
    const appTier = focused.boxes.find(b => b.key === 'tier:app')!;
    const sameTierRoute = focused.routes[0];
    const sameTierCoords = parseSvgCoords(sameTierRoute.path);
    expect(Math.max(...sameTierCoords.map(c => c.y))).toBeGreaterThan(appTier.y + appTier.h);
  });

  it('keeps all tier and component route coordinates within canvas width with no side channel', () => {
    const view = sampleArchView();
    // Add multiple overlapping multi-tier skip links & extra same-tier links across rows.
    view.links.push(
      { from: 'app:pay', to: 'service:2:pay-api', edges: 1, rps: 15, status: 'ok' },
      { from: 'app:shop', to: 'family:mysql', edges: 1, status: 'warn' },
      { from: 'service:2:pay-api', to: 'family:prometheus', edges: 1, status: 'ok' },
      { from: 'service:1:order-service', to: 'service:1:auth-service', edges: 1, status: 'ok' },
    );

    const overview = layoutArchitecture(view, 1180);
    expect(overview.width).toBe(1180);

    // Vertically overlapping skip summary arrows must sit in separate non-crossing vertical columns.
    const skipRoutes = overview.tierRoutes.filter(tr => Math.abs(tr.toTierIdx - tr.fromTierIdx) > 1);
    expect(skipRoutes.length).toBeGreaterThanOrEqual(4);
    for (let i = 0; i < skipRoutes.length; i += 1) {
      const aMin = Math.min(skipRoutes[i].fromTierIdx, skipRoutes[i].toTierIdx);
      const aMax = Math.max(skipRoutes[i].fromTierIdx, skipRoutes[i].toTierIdx);
      for (let j = i + 1; j < skipRoutes.length; j += 1) {
        const bMin = Math.min(skipRoutes[j].fromTierIdx, skipRoutes[j].toTierIdx);
        const bMax = Math.max(skipRoutes[j].fromTierIdx, skipRoutes[j].toTierIdx);
        if (aMin < bMax && bMin < aMax) {
          expect(skipRoutes[i].origin.x).not.toBe(skipRoutes[j].origin.x);
        }
      }
    }

    const focused = layoutArchitecture(view, 1180, { focusKey: 'service:1:web-gateway' });
    const full = layoutArchitecture(view, 1180, { includeComponentLinks: true });

    expect(focused.width).toBe(1180);
    expect(full.width).toBe(1180);
    expect(full.routes).toHaveLength(11);

    for (const layout of [overview, focused, full]) {
      for (const tr of layout.tierRoutes) {
        for (const p of [...parseSvgCoords(tr.path), ...parseSvgCoords(tr.arrow)]) {
          expect(p.x).toBeGreaterThanOrEqual(0);
          expect(p.x).toBeLessThanOrEqual(layout.width);
        }
      }
      for (const route of layout.routes) {
        for (const p of [...parseSvgCoords(route.path), ...parseSvgCoords(route.arrow)]) {
          expect(p.x).toBeGreaterThanOrEqual(0);
          expect(p.x).toBeLessThanOrEqual(layout.width);
        }
      }
    }
  });

  it('routes all valid links with rps labels when includeComponentLinks is true', () => {
    const view = sampleArchView();
    const layout = layoutArchitecture(view, 1180, { includeComponentLinks: true });

    expect(layout.routes).toHaveLength(7);
    for (const route of layout.routes) {
      expect(route.path).toMatch(/^M/);
      expect(route.arrow).toMatch(/^M.*Z$/);
      if (route.link.rps !== undefined) {
        expect(route.label).not.toBeNull();
      } else {
        expect(route.label).toBeNull();
      }
    }
  });

  it('handles empty tiers gracefully', () => {
    const layout = layoutArchitecture({ tiers: [], links: [] }, 1000);
    expect(layout).toEqual({
      width: 1000,
      height: 0,
      boxes: [],
      routes: [],
      tierRoutes: [],
      totalLinks: 0,
    });
  });
});

describe('exportSvg', () => {
  it('exports tier summary arrows by default in a standalone light-themed SVG', () => {
    const view = sampleArchView();
    const layout = layoutArchitecture(view, 1180);
    const svg = exportSvg(view, layout, { title: '系统架构图 — <全局>', showStatus: true });

    expect(svg).toContain('<svg xmlns="http://www.w3.org/2000/svg"');
    expect(svg).toContain('fill="#ffffff"');
    expect(svg).toContain('order-service');
    expect(svg).toContain('×3');
    expect(svg).toContain('系统架构图 — &lt;全局&gt;');
    expect(svg).toContain('2 条调用');
    expect(svg).not.toContain('12/s');

    // No external fonts, scripts, links, or CSS variable dependencies.
    expect(svg).not.toMatch(/<script/i);
    expect(svg).not.toMatch(/<link/i);
    expect(svg).not.toMatch(/@import/i);
    const withoutXmlns = svg.replaceAll('http://www.w3.org/2000/svg', '');
    expect(withoutXmlns).not.toMatch(/https?:\/\//i);
    expect(svg).not.toContain('var(--');
    // Status colors present when showStatus is true.
    expect(svg).toContain('#dc2626');
    expect(svg).toContain('#d97706');
  });

  it('includes component links and rps labels when layout has component routes', () => {
    const view = sampleArchView();
    const layout = layoutArchitecture(view, 1180, { includeComponentLinks: true });
    const svg = exportSvg(view, layout, { title: 'Full links', showStatus: true });

    expect(svg).toContain('12/s');
    expect(svg).not.toContain('2 条调用');
  });

  it('omits bad/warn status styling when showStatus is false', () => {
    const view = sampleArchView();
    const layout = layoutArchitecture(view, 1180);
    const svg = exportSvg(view, layout, { title: 'Structure only', showStatus: false });

    expect(svg).not.toContain('#dc2626');
    expect(svg).not.toContain('#fef2f2');
    expect(svg).not.toContain('#d97706');
    expect(svg).not.toContain('#fffbeb');
  });
});

describe('exportDrawio', () => {
  it('outputs tier summary edges by default in valid uncompressed XML', () => {
    const view = sampleArchView();
    const layout = layoutArchitecture(view, 1180);
    const xml = exportDrawio(view, layout, { title: 'Architecture & Ops', showStatus: true });

    expect(xml.startsWith('<?xml version="1.0" encoding="UTF-8"?>')).toBe(true);
    expect(xml).toContain('<mxfile host="Picus"');
    expect(xml).toContain('<mxGraphModel');
    expect(xml).toContain('Architecture &amp; Ops');
    expect(xml).toContain('2 条调用');
    expect(xml).toContain('</mxfile>');

    const vertexMatches = xml.match(/vertex="1"/g) ?? [];
    const edgeMatches = xml.match(/edge="1"/g) ?? [];
    const allCellMatches = xml.match(/<mxCell\b/g) ?? [];

    expect(vertexMatches).toHaveLength(layout.boxes.length);
    expect(edgeMatches).toHaveLength(layout.tierRoutes.length);
    expect(allCellMatches).toHaveLength(2 + layout.boxes.length + layout.tierRoutes.length);
  });

  it('outputs component edges when layout includes component routes', () => {
    const view = sampleArchView();
    const fullLayout = layoutArchitecture(view, 1180, { includeComponentLinks: true });
    const xml = exportDrawio(view, fullLayout, { title: 'With Component Links', showStatus: true });

    const vertexMatches = xml.match(/vertex="1"/g) ?? [];
    const edgeMatches = xml.match(/edge="1"/g) ?? [];
    const allCellMatches = xml.match(/<mxCell\b/g) ?? [];

    expect(vertexMatches).toHaveLength(fullLayout.boxes.length);
    expect(edgeMatches).toHaveLength(fullLayout.routes.length);
    expect(allCellMatches).toHaveLength(2 + fullLayout.boxes.length + fullLayout.routes.length);
  });

  it('routes and exports the App A api card in either group order', () => {
    const appA = {
      key: 'app:1',
      title: 'App A',
      app_id: 1,
      components: [comp('service:1:api', 'api', 'service', '', { hosts: [], node_ids: [11] })],
    };
    const appB = {
      key: 'app:2',
      title: 'App B',
      app_id: 2,
      components: [comp('service:2:api', 'api', 'service', '', { hosts: [], node_ids: [21] })],
    };
    const link = { from: 'service:1:api', to: 'family:mysql', edges: 1, status: 'ok' } as const;
    const options = { title: '', showStatus: true };

    for (const groups of [[appA, appB], [appB, appA]]) {
      const view: ArchView = {
        tiers: [
          { key: 'app', groups },
          {
            key: 'data',
            groups: [{
              key: 'data',
              title: '',
              components: [comp('family:mysql', 'MySQL', 'middleware', 'database', { hosts: [] })],
            }],
          },
        ],
        links: [link],
      };
      const full = layoutArchitecture(view, 1180, { includeComponentLinks: true });
      expect(full.routes).toHaveLength(1);
      const [route] = full.routes;
      const sourceBox = full.boxes.find(b => b.key === link.from)!;
      const targetBox = full.boxes.find(b => b.key === link.to)!;
      const appBBox = full.boxes.find(b => b.key === appB.components[0].key)!;
      expect(sourceBox.x < appBBox.x).toBe(groups[0] === appA);
      expect(parseSvgCoords(route.path)[0]).toEqual({ x: sourceBox.x + sourceBox.w / 2, y: sourceBox.y + sourceBox.h });
      expect(parseSvgCoords(route.arrow)[0]).toEqual({ x: targetBox.x + targetBox.w / 2, y: targetBox.y });
      expect(layoutArchitecture(view, 1180, { focusKey: appA.components[0].key }).routes.map(r => r.link)).toEqual([link]);
      expect(layoutArchitecture(view, 1180, { focusKey: appB.components[0].key }).routes).toHaveLength(0);
      expect(exportSvg(view, full, options)).toContain(`<path d="${route.path}"`);

      const xml = exportDrawio(view, full, options);
      const cells = [...xml.matchAll(/<mxCell id="([^"]+)"[^>]*>/g)];
      const edges = cells.filter(([cell]) => cell.includes(' edge="1"'));
      expect(edges).toHaveLength(1);
      const sourceId = edges[0][0].match(/\bsource="([^"]+)"/)?.[1];
      const targetId = edges[0][0].match(/\btarget="([^"]+)"/)?.[1];
      const appAId = cells.find(([cell]) => cell.includes(' value="App A"'))?.[1];
      const source = cells.find(([, id]) => id === sourceId)?.[0];
      const target = cells.find(([, id]) => id === targetId)?.[0];
      expect(source).toContain(' value="api"');
      expect(source).toContain(` parent="${appAId}"`);
      expect(target).toContain(' value="MySQL"');
    }
  });

  it('drops warn/bad colors in draw.io cells when showStatus is false', () => {
    const view = sampleArchView();
    const layout = layoutArchitecture(view, 1180);
    const xml = exportDrawio(view, layout, { title: 'Clean', showStatus: false });

    expect(xml).not.toContain('#dc2626');
    expect(xml).not.toContain('#d97706');
  });
});
