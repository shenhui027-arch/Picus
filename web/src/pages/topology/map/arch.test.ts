import { createElement } from 'react';
import { renderToStaticMarkup } from 'react-dom/server';
import { describe, expect, it, vi } from 'vitest';
import type { MapComponent, MapLink, MapSystem, MapView } from './api';
import { archExportPages, archToDrawio, archToSvg, type ArchExportOptions } from './archExport';
import { layoutArch } from './archLayout';
import { buildArchModel, rowOf } from './archModel';
import { ArchSvg } from './ArchSvg';
import { fitArchViewport, OVERFLOW_PREVIEW_LIMIT, revealArchSelection, sliceOverflowPreview } from './ArchView';
import { ARCH_CARD_FONT_SIZE, archPalette, foldedOverflowMembers, layoutFoldedChips } from './archTheme';
import { PendingPill } from '../TopologyPage';

vi.mock('../../../i18n', async () => ({ default: (await import('i18next')).createInstance() }));

function comp(
  key: string,
  name: string,
  overrides: Partial<MapComponent> = {},
): MapComponent {
  return {
    key,
    name,
    kind: 'service',
    family: '',
    abbr: '',
    tier: 'app',
    role: '',
    system_ids: [],
    depth: 0,
    instances: 1,
    topology: 'single',
    host_ids: [1],
    node_ids: [100],
    status: 'ok',
    ...overrides,
  };
}

function link(
  from: string,
  to: string,
  overrides: Partial<MapLink> = {},
): MapLink {
  return {
    from,
    to,
    mode: 'sync',
    evidence: 'trace',
    protocol: 'http',
    status: 'ok',
    edge_ids: [`${from}>${to}`],
    ...overrides,
  };
}

/** Realistic test-environment MapView fixture matching §5.5 / §6.2 PR-D. */
function testEnvMap(): MapView {
  const shopSysId = 'derived:service://load-generator';
  const ruoyiSysId = 'derived:service://ruoyi';

  const shopNames = [
    'load-generator',
    'frontend-proxy',
    'frontend',
    'checkout',
    'cart',
    'payment',
    'shipping',
    'quote',
    'email',
    'currency',
    'ad',
    'recommendation',
    'product-catalog',
    'accounting',
    'fraud-detection',
    'flagd',
  ];

  const shopComps: MapComponent[] = shopNames.map((name, idx) =>
    comp(`service://${name}`, name, {
      system_ids: [shopSysId],
      role: name === 'load-generator' ? 'entry' : name === 'frontend-proxy' ? 'gateway' : '',
      status: name === 'flagd' ? 'bad' : 'unknown',
      host_ids: [idx % 2 === 0 ? 1 : 2],
      node_ids: [1000 + idx],
    }),
  );

  const ruoyiComp = comp('service://ruoyi', 'ruoyi', {
    system_ids: [ruoyiSysId],
    role: 'entry',
    status: 'ok',
    host_ids: [2],
    node_ids: [2001],
  });

  const nginx = comp('unit:nginx', 'Nginx', {
    kind: 'middleware',
    family: 'nginx',
    abbr: 'Ng',
    tier: 'access',
    role: 'gateway',
    system_ids: [ruoyiSysId],
    instances: 2,
    topology: 'cluster',
    host_ids: [1, 2],
    node_ids: [3001, 3002],
  });

  const haproxy1 = comp('unit:haproxy-1', 'HAProxy · hadoop101', {
    kind: 'middleware',
    family: 'haproxy',
    abbr: 'Ha',
    tier: 'access',
    role: 'gateway',
    system_ids: [ruoyiSysId],
    host_ids: [1],
    node_ids: [3011],
  });
  const haproxy2 = comp('unit:haproxy-2', 'HAProxy · hadoop102', {
    kind: 'middleware',
    family: 'haproxy',
    abbr: 'Ha',
    tier: 'access',
    role: 'gateway',
    system_ids: [ruoyiSysId],
    host_ids: [2],
    node_ids: [3012],
  });

  const mysql = comp('unit:mysql', 'MySQL', {
    kind: 'middleware',
    family: 'mysql',
    abbr: 'My',
    tier: 'data',
    system_ids: [ruoyiSysId],
    instances: 2,
    topology: 'primary_replica',
    host_ids: [2, 3],
    node_ids: [4001, 4002],
  });
  const redis = comp('unit:redis', 'Redis', {
    kind: 'middleware',
    family: 'redis',
    abbr: 'Rd',
    tier: 'data',
    system_ids: [ruoyiSysId],
    instances: 6,
    topology: 'cluster',
    host_ids: [1, 2, 3],
    node_ids: [4011, 4012, 4013],
  });

  const kafka = comp('unit:kafka', 'Kafka', {
    kind: 'middleware',
    family: 'kafka',
    abbr: 'Kf',
    tier: 'middleware',
    system_ids: [shopSysId],
    instances: 3,
    topology: 'cluster',
    host_ids: [1, 2, 3],
    node_ids: [5001, 5002, 5003],
  });
  const zk = comp('unit:zk', 'ZooKeeper', {
    kind: 'middleware',
    family: 'zookeeper',
    abbr: 'Zk',
    tier: 'data',
    system_ids: [shopSysId],
    instances: 3,
    topology: 'cluster',
    host_ids: [1, 2, 3],
    node_ids: [5011, 5012, 5013],
  });
  const starrocks = comp('unit:starrocks', 'StarRocks', {
    kind: 'middleware',
    family: 'starrocks',
    abbr: 'Sr',
    tier: 'data',
    system_ids: [shopSysId],
    instances: 2,
    topology: 'split',
    host_ids: [3],
    node_ids: [5021, 5022],
  });
  const clickhouse = comp('unit:clickhouse', 'ClickHouse', {
    kind: 'middleware',
    family: 'clickhouse',
    abbr: 'Ck',
    tier: 'data',
    system_ids: [shopSysId],
    host_ids: [2],
    node_ids: [5031],
  });
  const valkey = comp('unit:valkey', 'Valkey', {
    kind: 'middleware',
    family: 'valkey',
    abbr: 'Vk',
    tier: 'middleware',
    system_ids: [shopSysId],
    host_ids: [1],
    node_ids: [5041],
  });
  const pgShop = comp('unit:pg-shop', 'PostgreSQL · hadoop101', {
    kind: 'middleware',
    family: 'postgresql',
    abbr: 'Pg',
    tier: 'data',
    system_ids: [shopSysId],
    host_ids: [1],
    node_ids: [5051],
  });
  const pgOps = comp('unit:pg-ops', 'PostgreSQL · hadoop102', {
    kind: 'middleware',
    family: 'postgresql',
    abbr: 'Pg',
    tier: 'data',
    host_ids: [2],
    node_ids: [5052],
  });

  const exporter = comp('workload:keepalived-exporter', 'keepalived-exporter', {
    kind: 'workload',
    tier: 'observability',
    instances: 2,
    host_ids: [1, 2],
    node_ids: [6001, 6002],
  });

  const systems: MapSystem[] = [
    { id: shopSysId, name: 'load-generator', derived: true, entry_ids: ['service://load-generator'] },
    { id: ruoyiSysId, name: 'nginx', derived: true, entry_ids: ['service://ruoyi'] },
  ];

  const links: MapLink[] = [
    // Internal shop calls (should collapse inside folded box and never appear in arch links)
    link('service://load-generator', 'service://frontend-proxy', { rps: 1.5 }),
    link('service://frontend-proxy', 'service://frontend', { rps: 1.4 }),
    link('service://frontend', 'service://checkout', { rps: 0.4 }),
    link('service://frontend', 'service://cart', { rps: 0.6 }),
    link('service://frontend', 'service://product-catalog', { rps: 0.8 }),
    link('service://frontend', 'service://recommendation', { rps: 0.5 }),
    link('service://frontend', 'service://ad', { rps: 0.3 }),
    link('service://frontend', 'service://flagd', { status: 'bad' }),
    link('service://checkout', 'service://payment'),
    link('service://checkout', 'service://shipping'),
    link('service://shipping', 'service://quote'),
    link('service://checkout', 'service://email'),
    link('service://checkout', 'service://currency'),
    // Outgoing from shop to middleware/data
    link('service://cart', 'unit:valkey', { protocol: 'redis', port: 6379 }),
    link('service://checkout', 'unit:kafka', { mode: 'async', protocol: 'kafka', port: 9092 }),
    link('service://accounting', 'unit:kafka', { mode: 'async', evidence: 'tcp', protocol: 'kafka', port: 9092 }),
    link('service://fraud-detection', 'unit:kafka', { mode: 'async', evidence: 'tcp', protocol: 'kafka', port: 9092 }),
    link('service://accounting', 'unit:pg-shop', { evidence: 'tcp', protocol: 'postgresql', port: 5432 }),
    link('service://product-catalog', 'unit:pg-shop', { evidence: 'tcp', protocol: 'postgresql', port: 5432 }),
    // Middleware internal & downstream
    link('unit:kafka', 'unit:zk', { evidence: 'tcp', protocol: 'zookeeper', port: 2181 }),
    link('unit:kafka', 'unit:clickhouse', { mode: 'async', evidence: 'tcp', protocol: 'kafka' }),
    link('unit:kafka', 'unit:starrocks', { mode: 'async', evidence: 'tcp', protocol: 'kafka' }),
    // Ruoyi chain
    link('unit:nginx', 'service://ruoyi', { protocol: 'http', port: 80 }),
    link('service://ruoyi', 'unit:haproxy-1', { evidence: 'tcp', protocol: 'mysql', port: 3307 }),
    link('service://ruoyi', 'unit:haproxy-2', { evidence: 'tcp', protocol: 'mysql', port: 3307 }),
    link('unit:haproxy-1', 'unit:mysql', { evidence: 'tcp', protocol: 'mysql', port: 3306 }),
    link('unit:haproxy-2', 'unit:mysql', { evidence: 'tcp', protocol: 'mysql', port: 3306 }),
    link('unit:haproxy-1', 'unit:redis', { evidence: 'tcp', protocol: 'redis', port: 6379 }),
    link('unit:haproxy-2', 'unit:redis', { evidence: 'tcp', protocol: 'redis', port: 6379 }),
  ];

  return {
    systems,
    components: [
      ...shopComps,
      ruoyiComp,
      nginx,
      haproxy1,
      haproxy2,
      mysql,
      redis,
      kafka,
      zk,
      starrocks,
      clickhouse,
      valkey,
      pgShop,
      pgOps,
      exporter,
    ],
    links,
    orphans: [],
    coverage: { with_health: 2, total: 31 },
    hosts: [
      { id: 1, name: 'hadoop101' },
      { id: 2, name: 'hadoop102' },
      { id: 3, name: 'hadoop103' },
    ],
  };
}

function segmentHitsBox(
  a: { x: number; y: number },
  b: { x: number; y: number },
  box: { x: number; y: number; w: number; h: number },
): boolean {
  const minX = Math.min(a.x, b.x);
  const maxX = Math.max(a.x, b.x);
  const minY = Math.min(a.y, b.y);
  const maxY = Math.max(a.y, b.y);
  return maxX > box.x + 1 && minX < box.x + box.w - 1 && maxY > box.y + 1 && minY < box.y + box.h - 1;
}

function baseExportOptions(overrides: Partial<ArchExportOptions> = {}): ArchExportOptions {
  return {
    format: 'svg',
    theme: 'light',
    ratio: '16:9',
    showStatus: true,
    expandMembers: false,
    showProtocols: true,
    title: '系统架构图 — 全局',
    scope: '全局',
    dataTime: '2026-11-26 06:00',
    source: '来源：Picus 拓扑图',
    ...overrides,
  };
}

describe('rowOf', () => {
  it('maps component tiers and external kinds to architecture rows', () => {
    expect(rowOf('access', 'middleware')).toBe('access');
    expect(rowOf('app', 'service')).toBe('app');
    expect(rowOf('middleware', 'middleware')).toBe('middleware');
    expect(rowOf('data', 'middleware')).toBe('data');
    expect(rowOf('observability', 'workload')).toBe('observability');
    expect(rowOf('middleware', 'external')).toBe('users');
    expect(rowOf('data', 'external')).toBe('data');
  });
});

describe('buildArchModel and layoutArch', () => {
  it('folds large systems, aggregates outgoing links, keeps default links <= 20, and places obs/hosts in bands', () => {
    const map = testEnvMap();
    const model = buildArchModel(map, { system: 'all', showStatus: true, showProtocols: true });

    // 16-member system is folded; 1-member system is expanded.
    const shopBox = model.blocks.find(b => b.key === 'system:derived:service://load-generator')!;
    expect(shopBox.kind).toBe('system');
    expect(shopBox.instances).toBe(16);
    expect(shopBox.chips).toHaveLength(12);
    expect(shopBox.more).toBe(4);
    // Entry and abnormal chips appear first.
    expect(shopBox.chips![0].key).toBe('service://load-generator');
    expect(shopBox.chips![1].key).toBe('service://flagd');

    const ruoyiBox = model.blocks.find(b => b.key === 'system:derived:service://ruoyi')!;
    expect(ruoyiBox.members).toEqual(['service://ruoyi']);

    // Aggregated outgoing link counts (via) when folded.
    const shopToKafka = model.links.find(l => l.from === shopBox.key && l.to === 'unit:kafka')!;
    expect(shopToKafka.via).toHaveLength(3);
    expect(shopToKafka.mode).toBe('async');

    const shopToPg = model.links.find(l => l.from === shopBox.key && l.to === 'unit:pg-shop')!;
    expect(shopToPg.via).toHaveLength(2);

    const shopToValkey = model.links.find(l => l.from === shopBox.key && l.to === 'unit:valkey')!;
    expect(shopToValkey.via).toHaveLength(1);

    // Internal app-to-app links stay out; total default links stay well under 20.
    expect(model.links.length).toBeLessThanOrEqual(20);
    expect(model.links.some(l => l.from === 'service://frontend' && l.to === 'service://checkout')).toBe(false);

    // Observability and hosts live in bottom bands without links.
    expect(model.blocks.some(b => b.key === 'workload:keepalived-exporter')).toBe(false);
    expect(model.bands.map(b => b.row)).toEqual(['observability', 'infra']);
    expect(model.bands[0].items.map(i => i.key)).toEqual(['workload:keepalived-exporter']);
    expect(model.bands[1].items.map(i => ({ label: i.label, count: i.count }))).toEqual([
      { label: 'hadoop101', count: 16 },
      { label: 'hadoop102', count: 18 },
      { label: 'hadoop103', count: 5 },
    ]);
  });

  it('omits orphan cards, system members and links, and shows the count beside the export source', () => {
    const map = testEnvMap();
    const orphan = comp('workload:docker-proxy', 'docker-proxy@unconnected', {
      host_ids: [4],
      system_ids: [map.systems[0].id],
    });
    const orphanObserver = comp('workload:orphan-observer', 'orphan-observer', { tier: 'observability', host_ids: [4] });
    map.components.push(orphan, orphanObserver);
    map.links.push(link(orphan.key, 'unit:mysql'));
    map.orphans.push({ key: orphan.key, reason: 'no_traffic' }, { key: orphanObserver.key, reason: 'infra_only' });

    const arch = layoutArch(buildArchModel(map, { system: 'all', showStatus: true, showProtocols: true }));
    expect(arch.model.orphanCount).toBe(2);
    expect(arch.model.blocks.some(b => b.key === orphan.key || b.chips?.some(c => c.key === orphan.key))).toBe(false);
    expect(arch.model.links.some(l => l.via.some(v => v.from === orphan.key || v.to === orphan.key))).toBe(false);
    expect(arch.model.bands[0].items.map(i => i.key)).toEqual(['workload:keepalived-exporter']);
    for (const exported of [archToSvg(arch, baseExportOptions()), archToDrawio(arch, baseExportOptions())]) {
      expect(exported).toContain('来源：Picus 拓扑图 · 另有 2 个组件无拓扑连线');
      expect(exported).not.toContain(orphan.name);
      expect(exported).not.toContain(orphanObserver.name);
    }

    map.orphans.push({ key: 'workload:keepalived-exporter', reason: 'infra_only' });
    const options = { system: 'all', showStatus: true, showProtocols: false };
    const observerOnly = layoutArch(buildArchModel({
      ...map,
      systems: [],
      components: [orphanObserver, ...map.components.filter(c => c.key === 'workload:keepalived-exporter')],
      links: [],
    }, options));
    expect(observerOnly.model.bands).toEqual([{
      row: 'observability',
      items: [{ key: 'observability:orphans', label: '', count: 2, summary: 'orphans' }],
    }]);
    const baseline = layoutArch(buildArchModel(map, options));
    const withoutOrphanObservers = layoutArch(buildArchModel({
      ...map, components: map.components.filter(c => c.tier !== 'observability'),
    }, options));
    expect(baseline.width).toBe(withoutOrphanObservers.width);
  });

  it('lists only occupied hosts and counts each component once across same-name host IDs', () => {
    const map: MapView = {
      systems: [],
      components: [
        comp('one', 'one', { host_ids: [1, 2] }),
        comp('two', 'two', { host_ids: [2] }),
        comp('observer', 'observer', { host_ids: [5], tier: 'observability' }),
        comp('orphan', 'orphan', { host_ids: [3] }),
      ],
      links: [link('one', 'two')],
      orphans: [{ key: 'orphan', reason: 'no_traffic' }],
      coverage: { with_health: 4, total: 4 },
      hosts: [
        { id: 2, name: 'shared' },
        { id: 1, name: 'shared' },
        { id: 3, name: 'orphan-only' },
        { id: 4, name: 'empty' },
        { id: 5, name: 'monitor' },
      ],
    };
    const model = buildArchModel(map, { system: 'all', showStatus: true, showProtocols: false });
    expect(model.bands.find(b => b.row === 'infra')?.items).toEqual([
      { key: 'host:5', label: 'monitor', count: 1, hostIds: [5] },
      { key: 'host:1', label: 'shared', count: 2, hostIds: [1, 2] },
    ]);
  });

  it('fits a 40-component map into two rows per layer with a bounded width and readable card text', () => {
    const map = testEnvMap();
    const extra = Array.from({ length: 40 - map.components.length }, (_, i) =>
      comp(`unit:extra-${i}`, `Long middleware unit name ${i}`, { tier: 'data' }),
    );
    map.components.push(...extra);
    for (const c of extra) map.links.push(link('service://ruoyi', c.key));
    const layout = layoutArch(buildArchModel(map, { system: 'all', showStatus: true, showProtocols: false }));
    const dataBlocks = layout.model.blocks.filter(b => b.row === 'data');
    const overflow = dataBlocks.find(b => b.key === 'overflow:data')!;
    expect(overflow.more).toBeGreaterThan(0);
    expect(dataBlocks.length - 1 + overflow.more!).toBe(map.components.filter(c => c.tier === 'data').length);
    expect(new Set(dataBlocks.map(b => layout.layout.nodes.get(b.key)!.y)).size).toBe(2);
    expect(layout.width).toBeLessThanOrEqual(1512);

    const viewport = { width: 1200, height: 650 }; // 1440×900 window minus console navigation and toolbars
    expect((viewport.width - 48) / layout.width).toBeGreaterThan(0.6);
    const fit = fitArchViewport(viewport, layout)!;
    expect(fit.zoom * ARCH_CARD_FONT_SIZE).toBeGreaterThanOrEqual(11);
    expect(fit.y).toBe(20);
    const wideFit = fitArchViewport({ width: 1440, height: 500 }, { width: 1450, height: 950 })!;
    expect(wideFit.zoom).toBeCloseTo((1440 - 48) / 1450);
    expect(fitArchViewport({ width: 360, height: 550 }, layout)?.x).toBe(24);
  });

  it('pans only as far as needed to reveal the selection above the controls after the inspector opens', () => {
    const view = { x: 0, y: 0, zoom: 0.8 };
    const stage = { w: 740, h: 600 };
    const controls = { x: 540, y: 552 };
    const card = { x: 900, y: 700, w: 180, h: 50 };
    const next = revealArchSelection(view, card, stage, controls);
    expect(next).toEqual({ x: -140, y: -64, zoom: 0.8 });
    expect(revealArchSelection(next, card, stage, controls)).toBe(next);
    expect(revealArchSelection(view, { ...card, x: 20, y: 680 }, stage, controls)).toBe(view);
  });

  it('produces deterministic TB layout with aligned chains, zero overlaps, and card-avoiding routes', () => {
    const map = testEnvMap();
    const model = buildArchModel(map, { system: 'all', showStatus: true, showProtocols: true });
    const arch1 = layoutArch(model);
    const arch2 = layoutArch(buildArchModel(map, { system: 'all', showStatus: false, showProtocols: false }));

    // Toggling showStatus or showProtocols does not alter geometry.
    expect([...arch2.layout.nodes.entries()]).toEqual([...arch1.layout.nodes.entries()]);
    expect([...arch2.layout.routes.entries()]).toEqual([...arch1.layout.routes.entries()]);

    // Strict top-to-bottom row ordering.
    const nginxRect = arch1.layout.nodes.get('unit:nginx')!;
    const ruoyiRect = arch1.layout.nodes.get('service://ruoyi')!;
    const ha1Rect = arch1.layout.nodes.get('unit:haproxy-1')!;
    const mysqlRect = arch1.layout.nodes.get('unit:mysql')!;
    expect(nginxRect.y + nginxRect.h).toBeLessThan(ruoyiRect.y);
    expect(ruoyiRect.y + ruoyiRect.h).toBeLessThan(ha1Rect.y);
    expect(ha1Rect.y + ha1Rect.h).toBeLessThan(mysqlRect.y);

    // Nginx sits directly above ruoyi (centers closely aligned).
    const nginxCx = nginxRect.x + nginxRect.w / 2;
    const ruoyiCx = ruoyiRect.x + ruoyiRect.w / 2;
    expect(Math.abs(nginxCx - ruoyiCx)).toBeLessThan(40);

    // Zero overlaps among placed nodes.
    const boxes = [...arch1.layout.nodes.entries()];
    for (let i = 0; i < boxes.length; i += 1) {
      for (let j = i + 1; j < boxes.length; j += 1) {
        const [ka, a] = boxes[i];
        const [kb, b] = boxes[j];
        const overlap = a.x < b.x + b.w && b.x < a.x + a.w && a.y < b.y + b.h && b.y < a.y + a.h;
        expect(overlap, `overlap between ${ka} and ${kb}`).toBe(false);
      }
    }

    // No routed segment intersects any unrelated card (including skip-row app -> data links).
    for (const [id, route] of arch1.layout.routes) {
      const [fromKey, toKey] = id.split('>');
      expect(route.path).toMatch(/^M/);
      for (let i = 0; i < route.points.length - 1; i += 1) {
        const a = route.points[i];
        const b = route.points[i + 1];
        for (const [nodeKey, box] of arch1.layout.nodes) {
          if (nodeKey === fromKey && i === 0) continue;
          if (nodeKey === toKey && i === route.points.length - 2) continue;
          expect(segmentHitsBox(a, b, box), `route ${id} seg ${i} hit ${nodeKey}`).toBe(false);
        }
      }
    }
  });

  it('keeps single-system view compact and centered without excessive trailing whitespace', () => {
    const map = testEnvMap();
    const model = buildArchModel(map, {
      system: 'derived:service://ruoyi',
      showStatus: true,
      showProtocols: true,
    });
    const arch = layoutArch(model);
    expect(arch.width).toBeLessThan(760);
    const appBand = arch.layout.groups.get('band:app')!;
    const ruoyiSys = arch.layout.groups.get('system:derived:service://ruoyi')!;
    // System sits centered inside app band content area.
    expect(ruoyiSys.x).toBeGreaterThan(appBand.x + 88);
    expect(ruoyiSys.x + ruoyiSys.w).toBeLessThan(appBand.x + appBand.w);
  });

  it.each([
    { total: 200, membersPerSystem: 34, chipsPerSystem: 2 },
    { total: 500, membersPerSystem: 94, chipsPerSystem: 0 },
  ])('folds and paginates a $total-component map', ({ total, membersPerSystem, chipsPerSystem }) => {
    const bigComponents: MapComponent[] = [];
    const bigLinks: MapLink[] = [];
    const bigSystems: MapSystem[] = [];

    for (let s = 0; s < 5; s += 1) {
      const sid = `app:${s + 1}`;
      const entry = `service://s${s}-0`;
      bigSystems.push({ id: sid, name: `system-${s + 1}`, derived: false, entry_ids: [entry] });
      for (let m = 0; m < membersPerSystem; m += 1) {
        bigComponents.push(
          comp(`service://s${s}-${m}`, `svc-${s}-${m}`, {
            system_ids: [sid],
            role: m === 0 ? 'entry' : '',
            status: m === 1 ? 'warn' : 'ok',
          }),
        );
      }
      bigLinks.push(link(entry, `unit:mw-${s}`));
      bigLinks.push(link(entry, `unit:db-${s}`));
    }
    for (let u = 0; u < 15; u += 1) {
      bigComponents.push(
        comp(`unit:mw-${u}`, `mq-${u}`, { kind: 'middleware', tier: 'middleware', abbr: 'Mq' }),
      );
      bigComponents.push(
        comp(`unit:db-${u}`, `db-${u}`, { kind: 'middleware', tier: 'data', abbr: 'Db' }),
      );
    }

    const bigMap: MapView = {
      systems: bigSystems,
      components: bigComponents,
      links: bigLinks,
      orphans: [],
      coverage: { with_health: total, total },
      hosts: [{ id: 1, name: 'h1' }],
    };

    expect(bigMap.components).toHaveLength(total);
    const model = buildArchModel(bigMap, { system: 'all', showStatus: true, showProtocols: false });
    const systemBlocks = model.blocks.filter(b => b.kind === 'system');
    expect(systemBlocks).toHaveLength(bigSystems.length);
    for (const b of systemBlocks) {
      expect(b.members).toBeUndefined();
      expect(b.chips).toHaveLength(chipsPerSystem);
      expect(b.more).toBe(membersPerSystem - chipsPerSystem);
      if (chipsPerSystem > 0) {
        const entry = bigSystems.find(system => `system:${system.id}` === b.key)!.entry_ids[0];
        expect(b.chips?.map(chip => chip.key)).toEqual([entry, entry.replace(/-0$/, '-1')]);
      }
    }
    for (const row of ['middleware', 'data']) {
      expect(model.blocks.filter(b => b.row === row)).toHaveLength(11);
      expect(model.blocks.find(b => b.key === `overflow:${row}`)?.more).toBe(5);
    }

    const pages = archExportPages(layoutArch(model));
    expect(pages).toHaveLength(6); // 1 overview + 5 systems
    expect(pages[0].title).toBe('系统总览');
  });
});

describe('ArchSvg, archToSvg, and archToDrawio', () => {
  it('renders screen and exported SVG from the exact same layout object with text preserved and zero external refs', () => {
    const map = testEnvMap();
    const arch = layoutArch(
      buildArchModel(map, { system: 'all', showStatus: true, showProtocols: true }),
    );

    const restartMarks = new Map([
      ['unit:nginx', { countText: '999+', label: '1248 restarts', abnormal: true }],
      ['host:1', { countText: '3', label: '3 restarts', abnormal: false }],
    ]);
    const screenMarkup = renderToStaticMarkup(
      createElement(ArchSvg, { arch, theme: 'screen', showStatus: true, showProtocols: true, restartMarks }),
    );
    const exportSvg = archToSvg(arch, baseExportOptions({ theme: 'light', ratio: '16:9' }));
    expect(screenMarkup).toContain('>999+</text>');
    for (const mark of restartMarks.values()) {
      expect(screenMarkup).toContain(`aria-label="${mark.label}"`);
      expect(exportSvg).not.toContain(mark.label);
    }

    for (const svg of [screenMarkup, exportSvg]) {
      expect(svg).toContain('>Ng</text>');
      expect(svg).toContain('>My</text>');
    }

    // Both embed the exact same routed path strings from `arch.layout.routes`.
    for (const route of arch.layout.routes.values()) {
      expect(screenMarkup).toContain(route.path);
      expect(exportSvg).toContain(route.path);
    }

    // Exported SVG has text elements, title, scope, dataTime, source, and zero CSS variables or external refs.
    expect(exportSvg).toContain('<text');
    expect(exportSvg).toContain('系统架构图 — 全局');
    expect(exportSvg).toContain('2026-11-26 06:00');
    expect(exportSvg).toContain('来源：Picus 拓扑图');
    expect(exportSvg).not.toContain('var(--');
    expect(exportSvg).not.toMatch(/<script/i);
    expect(exportSvg).not.toMatch(/<link/i);
    expect(exportSvg).not.toMatch(/@import/i);
    expect(exportSvg.replaceAll('http://www.w3.org/2000/svg', '')).not.toMatch(/https?:\/\//i);

    // 16:9 aspect ratio check.
    const w = Number(/\bwidth="(\d+)"/.exec(exportSvg)![1]);
    const h = Number(/\bheight="(\d+)"/.exec(exportSvg)![1]);
    expect(Math.abs(w / h - 16 / 9)).toBeLessThan(0.02);

    // Status off omits warn/bad hex colors.
    const cleanSvg = archToSvg(arch, baseExportOptions({ showStatus: false }));
    expect(cleanSvg).not.toContain(archPalette('light').bad);
    expect(cleanSvg).not.toContain(archPalette('light').warn);
  });

  it('exports valid draw.io XML with native container hierarchy and endpoint-bound edges', () => {
    const map = testEnvMap();
    const arch = layoutArch(
      buildArchModel(map, { system: 'all', showStatus: true, showProtocols: true }),
    );
    const xml = archToDrawio(arch, baseExportOptions({ format: 'drawio', theme: 'light' }));

    expect(xml.startsWith('<?xml version="1.0" encoding="UTF-8"?>')).toBe(true);
    expect(xml).toContain('<mxfile host="Picus"');
    expect(xml).toContain('<mxGraphModel');
    expect(xml).toContain('<root>');
    expect(xml).toContain('</mxfile>');

    const cells = [...xml.matchAll(/<mxCell\s+([^>]+)>/g)].map(m => m[1]);
    const idOf = (attrs: string) => /\bid="([^"]+)"/.exec(attrs)?.[1] ?? '';
    const parentOf = (attrs: string) => /\bparent="([^"]+)"/.exec(attrs)?.[1] ?? '';
    const valueOf = (attrs: string) => /\bvalue="([^"]*)"/.exec(attrs)?.[1] ?? '';

    const allIds = new Set(cells.map(idOf));

    // App band is a swimlane container; folded system box is a swimlane inside app band; chips are inside folded system box.
    const appBand = cells.find(c => valueOf(c) === '应用' && c.includes('swimlane'))!;
    expect(appBand).toBeDefined();
    const shopSys = cells.find(c => valueOf(c).startsWith('load-generator · 16') && c.includes('swimlane'))!;
    expect(shopSys).toBeDefined();
    expect(parentOf(shopSys)).toBe(idOf(appBand));

    const checkoutChip = cells.find(c => valueOf(c) === 'checkout')!;
    expect(checkoutChip).toBeDefined();
    expect(parentOf(checkoutChip)).toBe(idOf(shopSys));

    // Expanded ruoyi service sits inside its system swimlane container.
    const ruoyiSys = cells.find(c => valueOf(c).startsWith('nginx · 1') && c.includes('swimlane'))!;
    expect(ruoyiSys).toBeDefined();
    const ruoyiSvc = cells.find(c => valueOf(c) === 'ruoyi')!;
    expect(ruoyiSvc).toBeDefined();
    expect(parentOf(ruoyiSvc)).toBe(idOf(ruoyiSys));

    // Every edge references existing source & target vertex IDs and preserves §4.4 styles.
    const edgeCells = cells.filter(c => c.includes('edge="1"'));
    expect(edgeCells).toHaveLength(arch.model.links.length);
    for (const edge of edgeCells) {
      const src = /\bsource="([^"]+)"/.exec(edge)?.[1] ?? '';
      const tgt = /\btarget="([^"]+)"/.exec(edge)?.[1] ?? '';
      expect(allIds.has(src)).toBe(true);
      expect(allIds.has(tgt)).toBe(true);
    }

    const kafkaCell = cells.find(c => valueOf(c).startsWith('Kafka'))!;
    const shopToKafkaEdge = edgeCells.find(
      e => e.includes(`source="${idOf(shopSys)}"`) && e.includes(`target="${idOf(kafkaCell)}"`),
    )!;
    expect(shopToKafkaEdge).toBeDefined();
    expect(shopToKafkaEdge).toContain('dashPattern=8 4');
    expect(shopToKafkaEdge).toContain('×3');

    // TCP edge uses dotted style + hollow arrow (endFill=0).
    const zkCell = cells.find(c => valueOf(c).startsWith('ZooKeeper'))!;
    const kafkaToZkEdge = edgeCells.find(
      e => e.includes(`source="${idOf(kafkaCell)}"`) && e.includes(`target="${idOf(zkCell)}"`),
    )!;
    expect(kafkaToZkEdge).toBeDefined();
    expect(kafkaToZkEdge).toContain('dashPattern=2 4');
    expect(kafkaToZkEdge).toContain('endFill=0');

    // showStatus: false strips warn/bad colors.
    const cleanXml = archToDrawio(arch, baseExportOptions({ format: 'drawio', showStatus: false }));
    expect(cleanXml).not.toContain(archPalette('light').bad);
    expect(cleanXml).not.toContain(archPalette('light').warn);
  });

  it('exports light and dark SVG and draw.io with tier identification colors, status shapes, and zero external refs', () => {
    const map: MapView = {
      systems: [{ id: 'app:sys-1', name: 'sys-1', derived: false, entry_ids: ['svc:ok'] }],
      components: [
        comp('gw:access', 'gw-access', {
          kind: 'middleware',
          tier: 'access',
          role: 'gateway',
          abbr: 'Gw',
          status: 'ok',
        }),
        comp('svc:ok', 'svc-ok', {
          system_ids: ['app:sys-1'],
          role: 'entry',
          status: 'ok',
        }),
        comp('svc:warn', 'svc-warn', {
          system_ids: ['app:sys-1'],
          status: 'warn',
        }),
        comp('mq:bad', 'mq-bad', {
          kind: 'middleware',
          tier: 'middleware',
          abbr: 'Mq',
          status: 'bad',
        }),
        comp('db:unk', 'db-unk', {
          kind: 'middleware',
          tier: 'data',
          abbr: 'Db',
          status: 'unknown',
        }),
        comp('obs:agent', 'obs-agent', {
          kind: 'workload',
          tier: 'observability',
          status: 'unknown',
        }),
      ],
      links: [
        link('gw:access', 'svc:ok'),
        link('svc:ok', 'mq:bad', { mode: 'async', status: 'bad' }),
        link('svc:warn', 'db:unk', { evidence: 'tcp', status: 'warn' }),
      ],
      orphans: [],
      coverage: { with_health: 4, total: 6 },
      hosts: [{ id: 1, name: 'node-1' }],
    };

    const arch = layoutArch(
      buildArchModel(map, { system: 'all', showStatus: true, showProtocols: true }),
    );

    for (const theme of ['light', 'dark'] as const) {
      const pal = archPalette(theme);
      const svg = archToSvg(arch, baseExportOptions({ theme, ratio: 'content' }));

      // Tier colors (wash, line, fg, soft) are present for exported SVG.
      expect(svg).toContain(pal.tiers.access.wash);
      expect(svg).toContain(pal.tiers.access.line);
      expect(svg).toContain(pal.tiers.app.fg);
      expect(svg).toContain(pal.tiers.mw.soft);
      expect(svg).toContain(pal.tiers.data.wash);
      expect(svg).toContain(pal.tiers.neutral.wash);

      // All four status shapes are encoded in SVG without external references or CSS vars.
      expect(svg).toContain('data-status-shape="circle"');
      expect(svg).toContain('data-status-shape="triangle"');
      expect(svg).toContain('data-status-shape="square"');
      expect(svg).toContain('data-status-shape="ring"');
      expect(svg).toContain('<polygon');
      expect(svg).not.toContain('var(--');
      expect(svg.replaceAll('http://www.w3.org/2000/svg', '')).not.toMatch(/https?:\/\//i);

      // draw.io uses tier wash/line on band containers and encodes status shapes natively.
      const xml = archToDrawio(arch, baseExportOptions({ format: 'drawio', theme }));
      expect(xml).toContain(`fillColor=${pal.tiers.access.wash};strokeColor=${pal.tiers.access.line};fontColor=${pal.tiers.access.fg}`);
      expect(xml).toContain(`fillColor=${pal.tiers.mw.wash};strokeColor=${pal.tiers.mw.line};fontColor=${pal.tiers.mw.fg}`);
      expect(xml).toContain(`fillColor=${pal.tiers.data.wash};strokeColor=${pal.tiers.data.line};fontColor=${pal.tiers.data.fg}`);
      expect(xml).toContain('triangle;direction=north;');
      expect(xml).toContain(`fillColor=${pal.bad};`);
      expect(xml).toContain(`strokeColor=${pal.sub};`);
    }
  });

  it('routes cross-layer skip links strictly orthogonally through inter-tier channels without intersecting intermediate cards', () => {
    const denseMiddleware = Array.from({ length: 10 }, (_, i) =>
      comp(`unit:mw-${i}`, `middleware-node-${i}`, {
        kind: 'middleware',
        tier: 'middleware',
        abbr: 'Mw',
      }),
    );
    const map: MapView = {
      systems: [
        { id: 'app:s1', name: 'sys-alpha', derived: false, entry_ids: ['svc:a0'] },
        { id: 'app:s2', name: 'sys-beta', derived: false, entry_ids: ['svc:b0'] },
      ],
      components: [
        comp('gw:edge', 'gateway-edge', { kind: 'middleware', tier: 'access', role: 'gateway', abbr: 'Gw' }),
        comp('svc:a0', 'svc-a0', { system_ids: ['app:s1'], role: 'entry' }),
        comp('svc:a1', 'svc-a1', { system_ids: ['app:s1'] }),
        comp('svc:b0', 'svc-b0', { system_ids: ['app:s2'], role: 'entry' }),
        ...denseMiddleware,
        comp('db:primary', 'db-primary', { kind: 'middleware', tier: 'data', abbr: 'Db' }),
        comp('db:archive', 'db-archive', { kind: 'middleware', tier: 'data', abbr: 'Ar' }),
      ],
      links: [
        link('gw:edge', 'svc:a0'),
        link('gw:edge', 'svc:b0'),
        // Cross-layer links jumping over the dense middleware tier and app tier
        link('gw:edge', 'unit:mw-3', { evidence: 'tcp', protocol: 'tcp' }),
        link('gw:edge', 'db:primary', { evidence: 'tcp', protocol: 'tcp' }),
        link('svc:a0', 'unit:mw-0', { mode: 'async', protocol: 'async' }),
        link('svc:a1', 'db:primary', { evidence: 'tcp', protocol: 'tcp' }),
        link('svc:b0', 'db:archive', { mode: 'async', protocol: 'async' }),
        link('unit:mw-4', 'db:archive'),
        // Upward cross-layer link (data -> app)
        link('db:archive', 'svc:a1', { evidence: 'tcp', protocol: 'tcp' }),
      ],
      orphans: [],
      coverage: { with_health: 15, total: 15 },
      hosts: [{ id: 1, name: 'h1' }],
    };

    const arch = layoutArch(buildArchModel(map, { system: 'all', showStatus: true, showProtocols: true }));
    const blockMap = new Map(arch.model.blocks.map(b => [b.key, b]));
    const rowOrder: Record<string, number> = { users: 0, access: 1, app: 2, middleware: 3, data: 4 };

    // Assert every routed segment is strictly orthogonal and avoids every non-endpoint card rectangle.
    for (const [id, route] of arch.layout.routes) {
      const [fromKey, toKey] = id.split('>');
      expect(route.points.length).toBeGreaterThanOrEqual(2);
      for (let i = 0; i < route.points.length - 1; i += 1) {
        const a = route.points[i];
        const b = route.points[i + 1];
        const orthogonal = Math.abs(a.x - b.x) < 0.5 || Math.abs(a.y - b.y) < 0.5;
        expect(orthogonal, `non-orthogonal segment ${i} on ${id}`).toBe(true);

        for (const [nodeKey, box] of arch.layout.nodes) {
          if (nodeKey === fromKey && i === 0) continue;
          if (nodeKey === toKey && i === route.points.length - 2) continue;
          expect(segmentHitsBox(a, b, box), `route ${id} seg ${i} hit ${nodeKey}`).toBe(false);
        }
      }

      const fromBlock = blockMap.get(fromKey);
      const toBlock = blockMap.get(toKey);
      if (fromBlock && toBlock && Math.abs(rowOrder[fromBlock.row] - rowOrder[toBlock.row]) > 1) {
        // Cross-layer route uses horizontal corridors and stays clear of intermediate-row cards (+10px margin).
        expect(route.points.length).toBeGreaterThanOrEqual(4);
        const minR = Math.min(rowOrder[fromBlock.row], rowOrder[toBlock.row]);
        const maxR = Math.max(rowOrder[fromBlock.row], rowOrder[toBlock.row]);
        for (let i = 0; i < route.points.length - 1; i += 1) {
          const a = route.points[i];
          const b = route.points[i + 1];
          for (const [nodeKey, box] of arch.layout.nodes) {
            const nb = blockMap.get(nodeKey);
            if (!nb) continue;
            const nr = rowOrder[nb.row];
            if (nr > minR && nr < maxR) {
              const padded = { x: box.x - 10, y: box.y - 10, w: box.w + 20, h: box.h + 20 };
              expect(segmentHitsBox(a, b, padded), `skip route ${id} seg ${i} crossed intermediate ${nodeKey}`).toBe(false);
            }
          }
        }
      }
    }
  });

  it('keeps expanded multi-row system detours and spread ports orthogonal without hitting sibling cards', () => {
    const members = Array.from({ length: 6 }, (_, i) =>
      comp(`svc:m-${i}`, `member-${i}`, { system_ids: ['app:exp'], role: i === 0 ? 'entry' : '' }),
    );
    const map: MapView = {
      systems: [{ id: 'app:exp', name: 'expanded-sys', derived: false, entry_ids: ['svc:m-0'] }],
      components: [
        comp('gw:0', 'gw-0', { kind: 'middleware', tier: 'access', role: 'gateway', abbr: 'Gw' }),
        ...members,
        comp('mw:0', 'mw-0', { kind: 'middleware', tier: 'middleware', abbr: 'Mw' }),
        comp('db:0', 'db-0', { kind: 'middleware', tier: 'data', abbr: 'Db' }),
      ],
      links: [
        // Upstream hits multiple members including lower-row members
        link('gw:0', 'svc:m-0'),
        link('gw:0', 'svc:m-3'),
        link('gw:0', 'svc:m-4'),
        // Multiple members converge on the same downstream targets (triggers port spreading)
        link('svc:m-0', 'mw:0'),
        link('svc:m-1', 'mw:0'),
        link('svc:m-2', 'db:0', { evidence: 'tcp' }),
        link('svc:m-5', 'db:0', { evidence: 'tcp' }),
      ],
      orphans: [],
      coverage: { with_health: 9, total: 9 },
      hosts: [{ id: 1, name: 'h1' }],
    };

    const arch = layoutArch(buildArchModel(map, {
      system: 'all',
      expanded: new Set(['app:exp']),
      showStatus: true,
      showProtocols: false,
    }));

    for (const [id, route] of arch.layout.routes) {
      const [fromKey, toKey] = id.split('>');
      for (let i = 0; i < route.points.length - 1; i += 1) {
        const a = route.points[i];
        const b = route.points[i + 1];
        const orthogonal = Math.abs(a.x - b.x) < 0.5 || Math.abs(a.y - b.y) < 0.5;
        expect(orthogonal, `non-orthogonal segment ${i} on ${id}`).toBe(true);
        for (const [nodeKey, box] of arch.layout.nodes) {
          if (nodeKey === fromKey && i === 0) continue;
          if (nodeKey === toKey && i === route.points.length - 2) continue;
          expect(segmentHitsBox(a, b, box), `route ${id} seg ${i} hit sibling/card ${nodeKey}`).toBe(false);
        }
      }
    }
  });

  it('collects hidden members for +N overflow badges, caps preview at 12, and enables keyboard focus only in interactive mode', () => {
    const map = testEnvMap();
    const arch = layoutArch(buildArchModel(map, { system: 'all', showStatus: true, showProtocols: true }));
    const shopBox = arch.model.blocks.find(b => b.key === 'system:derived:service://load-generator')!;
    const boxRect = arch.layout.nodes.get(shopBox.key)!;
    const placedChips = layoutFoldedChips(shopBox, boxRect);
    const moreChip = placedChips.find(c => c.isMore)!;
    expect(moreChip).toBeDefined();

    const hidden = foldedOverflowMembers(shopBox, placedChips);
    expect(hidden).toHaveLength(Number(moreChip.label.slice(1)));
    expect(hidden.every(item => item.label.length > 0 && typeof item.status === 'string')).toBe(true);

    // Preview limit capping at 12 with remaining count.
    const twentyMembers = Array.from({ length: 20 }, (_, i) => ({
      key: `svc:${i}`,
      label: `member-${i}`,
      status: (i === 0 ? 'bad' : i === 1 ? 'warn' : 'ok') as MapComponent['status'],
    }));
    const capped = sliceOverflowPreview(twentyMembers);
    expect(capped.visible).toHaveLength(OVERFLOW_PREVIEW_LIMIT);
    expect(capped.remaining).toBe(8);
    expect(sliceOverflowPreview(twentyMembers.slice(0, 8))).toEqual({
      visible: twentyMembers.slice(0, 8),
      remaining: 0,
    });

    // Interactive ArchSvg exposes focusable role="button" + tabindex="0" on +N chip; export omits tabindex.
    const interactiveMarkup = renderToStaticMarkup(
      createElement(ArchSvg, {
        arch,
        theme: 'screen',
        showStatus: true,
        showProtocols: false,
        onHover: () => undefined,
        onFocusKey: () => undefined,
      }),
    );
    expect(interactiveMarkup).toContain('tabindex="0"');
    expect(interactiveMarkup).toContain('role="button"');

    const exportedSvg = archToSvg(arch, baseExportOptions());
    expect(exportedSvg).not.toContain('tabindex=');
  });

  it('renders PendingPill with unified pending badge structure for both warn and muted tones', () => {
    const warnHtml = renderToStaticMarkup(
      createElement(PendingPill, { tone: 'warn', onClick: () => undefined, children: 'Pending item A' }),
    );
    const mutedHtml = renderToStaticMarkup(
      createElement(PendingPill, { tone: 'muted', onClick: () => undefined, children: 'Pending item B' }),
    );
    expect(warnHtml).toContain('<button type="button"');
    expect(warnHtml).toContain('rounded-full');
    expect(warnHtml).toContain('bg-warn');
    expect(warnHtml).toContain('Pending item A');
    expect(mutedHtml).toContain('<button type="button"');
    expect(mutedHtml).toContain('rounded-full');
    expect(mutedHtml).toContain('bg-dim');
    expect(mutedHtml).toContain('Pending item B');
  });
});
