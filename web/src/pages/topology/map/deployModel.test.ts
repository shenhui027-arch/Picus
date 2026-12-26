import { describe, expect, it } from 'vitest';
import type { MapComponent, MapSystem, MapView } from './api';
import { routeDeployUnitLinks, type DeployMemberAnchor } from './deployLinks';
import {
  buildDeployModel,
  deploymentHosts,
  dualEdgeRuntimes,
  placeColumns,
  unitMembers,
  type DeployHostInfo,
} from './deployModel';

function comp(overrides: Partial<MapComponent> & Pick<MapComponent, 'key' | 'name'>): MapComponent {
  return {
    kind: 'service',
    family: 'custom',
    abbr: 'SV',
    tier: 'app',
    role: '',
    system_ids: [],
    depth: 1,
    instances: 1,
    topology: 'single',
    host_ids: [],
    node_ids: [],
    status: 'ok',
    ...overrides,
  };
}

function host(overrides: Partial<DeployHostInfo> & Pick<DeployHostInfo, 'id' | 'name'>): DeployHostInfo {
  return {
    status: 'ok',
    online: true,
    ...overrides,
  };
}

function makeView(partial: Partial<MapView> = {}): MapView {
  return {
    systems: [],
    components: [],
    links: [],
    orphans: [],
    coverage: { with_health: 0, total: 0 },
    hosts: [],
    ...partial,
  };
}

function noInteriorsCrossed(
  points: { x: number; y: number }[],
  cards: { left: number; top: number; right: number; bottom: number }[],
): boolean {
  for (let i = 0; i < points.length - 1; i += 1) {
    const a = points[i];
    const b = points[i + 1];
    const minX = Math.min(a.x, b.x);
    const maxX = Math.max(a.x, b.x);
    const minY = Math.min(a.y, b.y);
    const maxY = Math.max(a.y, b.y);
    for (const c of cards) {
      const crossesX = maxX > c.left + 0.5 && minX < c.right - 0.5;
      const crossesY = maxY > c.top + 0.5 && minY < c.bottom - 0.5;
      if (crossesX && crossesY) return false;
    }
  }
  return true;
}

describe('placeColumns', () => {
  it('places host cards round-robin in fixed order so host growth never shifts neighbors', () => {
    const hosts = [1, 2, 3, 4, 5].map(id => host({ id, name: `node-${id}` }));
    const base = buildDeployModel(
      makeView({
        components: [
          comp({ key: 'svc-1', name: 'svc-1', host_ids: [1] }),
          comp({ key: 'svc-2', name: 'svc-2', host_ids: [2] }),
          comp({ key: 'svc-3', name: 'svc-3', host_ids: [3] }),
          comp({ key: 'svc-4', name: 'svc-4', host_ids: [4] }),
          comp({ key: 'svc-5', name: 'svc-5', host_ids: [5] }),
        ],
      }),
      hosts,
      { chipsPerSection: 6, language: 'en' },
    );
    const colsBefore = placeColumns(base.cards, 3).map(col => col.map(c => c.host.id));
    expect(colsBefore).toEqual([
      [1, 4],
      [2, 5],
      [3],
    ]);

    const grown = buildDeployModel(
      makeView({
        systems: [
          { id: 'sys-a', name: 'Orders', derived: false, entry_ids: ['svc-1'] },
          { id: 'sys-b', name: 'Billing', derived: false, entry_ids: ['svc-1b'] },
        ],
        components: [
          comp({ key: 'svc-1', name: 'svc-1', system_ids: ['sys-a'], host_ids: [1] }),
          comp({ key: 'svc-1b', name: 'svc-1b', system_ids: ['sys-b'], host_ids: [1] }),
          comp({ key: 'svc-1c', name: 'svc-1c', tier: 'middleware', kind: 'middleware', host_ids: [1] }),
          comp({ key: 'svc-2', name: 'svc-2', host_ids: [2] }),
          comp({ key: 'svc-3', name: 'svc-3', host_ids: [3] }),
          comp({ key: 'svc-4', name: 'svc-4', host_ids: [4] }),
          comp({ key: 'svc-5', name: 'svc-5', host_ids: [5] }),
        ],
      }),
      hosts,
      { chipsPerSection: 6, language: 'en' },
    );
    const colsAfter = placeColumns(grown.cards, 3).map(col => col.map(c => c.host.id));
    expect(colsAfter).toEqual(colsBefore);
  });

  it('handles empty cards and non-positive column counts gracefully', () => {
    expect(placeColumns([], 3)).toEqual([[], [], []]);
    const model = buildDeployModel(
      makeView({ components: [comp({ key: 'svc-1', name: 'svc-1', host_ids: [1] })] }),
      [host({ id: 1, name: 'h1' })],
      { chipsPerSection: 6, language: 'en' },
    );
    expect(placeColumns(model.cards, 0).map(c => c.map(x => x.host.id))).toEqual([[1]]);
  });
});

describe('buildDeployModel', () => {
  it('keeps merged IDs but attributes multi-host restarts only through unambiguous live host links', () => {
    const hostByNode = deploymentHosts(
      [{ id: 1, kind: 'host' }, { id: 2, kind: 'host' }, { id: 3, kind: 'host', same_machine_as: 1 }],
      [
        { from: 22, to: 3, relation: 'runs_on', stale: false },
        { from: 21, to: 2, relation: 'runs_on', stale: false },
        { from: 22, to: 2, relation: 'runs_on', stale: true },
        { from: 23, to: 1, relation: 'runs_on', stale: false },
        { from: 23, to: 2, relation: 'runs_on', stale: false },
        { from: 24, to: 1, relation: 'calls', stale: false },
      ],
    );
    const map = makeView({ components: [
      comp({ key: 'a', name: 'cache', host_ids: [1], node_ids: [11] }),
      comp({ key: 'b', name: 'cache', host_ids: [1], node_ids: [12] }),
      comp({ key: 'c', name: 'cache', host_ids: [2], node_ids: [13] }),
      comp({ key: 'unit', name: 'db', host_ids: [1, 2], node_ids: [21, 22, 23, 24, 25] }),
    ] });
    const hosts = [host({ id: 1, name: 'h1' }), host({ id: 2, name: 'h2' })];
    const model = buildDeployModel(map, hosts, { hostByNode, chipsPerSection: 6, language: 'en' });
    expect(model.cards.map(card => card.sections[0].chips.map(chip => chip.nodeIds))).toEqual([
      [[11, 12], [22]], [[13], [21]],
    ]);
    expect(map.components[0].node_ids).toEqual([11]);
  });

  it('assigns multi-host unit member indices, primary/replica roles, and preserves total count when offline', () => {
    const systems: MapSystem[] = [{ id: 'sys-core', name: 'Core', derived: false, entry_ids: ['api'] }];
    const map = makeView({
      systems,
      components: [
        comp({
          key: 'kv-cluster',
          name: 'Redis',
          kind: 'middleware',
          tier: 'data',
          topology: 'primary_replica',
          instances: 3,
          host_ids: [1, 2, 3],
          status: 'warn',
        }),
        comp({
          key: 'api',
          name: 'api-gw',
          system_ids: ['sys-core'],
          instances: 3,
          host_ids: [1, 2, 3],
        }),
      ],
    });
    const hosts = [
      host({ id: 1, name: 'host-1', online: true }),
      host({ id: 2, name: 'host-2', online: true }),
      host({ id: 3, name: 'host-3', online: false, status: 'bad' }),
    ];

    const model = buildDeployModel(map, hosts, { chipsPerSection: 6, language: 'zh-CN' });
    expect(model.cards.map(c => c.host.id)).toEqual([1, 2]);
    expect(model.tray.offline.map(h => h.id)).toEqual([3]);

    const kvHost1 = model.cards[0].sections.flatMap(s => s.chips).find(c => c.key === 'kv-cluster');
    const kvHost2 = model.cards[1].sections.flatMap(s => s.chips).find(c => c.key === 'kv-cluster');
    expect(kvHost1?.member).toEqual({ index: 1, total: 3, role: 'primary' });
    expect(kvHost2?.member).toEqual({ index: 2, total: 3, role: 'replica' });

    const apiHost1 = model.cards[0].sections.flatMap(s => s.chips).find(c => c.key === 'api');
    const apiHost2 = model.cards[1].sections.flatMap(s => s.chips).find(c => c.key === 'api');
    expect(apiHost1?.member).toEqual({ index: 1, total: 3 });
    expect(apiHost2?.member).toEqual({ index: 2, total: 3 });
  });

  it('merges same-name instances on one host with count and handles multi-instance single-host components', () => {
    const map = makeView({
      components: [
        comp({
          key: 'mw-1',
          name: 'Nginx · node-a',
          kind: 'middleware',
          tier: 'middleware',
          host_ids: [1],
          status: 'ok',
        }),
        comp({
          key: 'mw-2',
          name: 'Nginx · node-a',
          kind: 'middleware',
          tier: 'middleware',
          host_ids: [1],
          status: 'bad',
        }),
        comp({
          key: 'worker',
          name: 'worker',
          host_ids: [1],
          instances: 4,
          status: 'ok',
        }),
      ],
    });
    const model = buildDeployModel(map, [host({ id: 1, name: 'node-a' })], {
      chipsPerSection: 6,
      language: 'en',
    });

    const allChips = model.cards[0].sections.flatMap(s => s.chips);
    const merged = allChips.find(c => c.label === 'Nginx');
    expect(merged?.count).toBe(2);
    expect(merged?.status).toBe('bad');
    expect(allChips.find(c => c.key === 'worker')?.count).toBe(4);
  });

  it('orders sections, sorts abnormal chips first, folds +N overflow, and populates tray buckets', () => {
    const map = makeView({
      systems: [
        { id: 'sys-main', name: 'MainApp', derived: false, entry_ids: ['m-1'] },
        { id: 'sys-derived', name: 'DerivedApp', derived: true, entry_ids: ['d-1'] },
      ],
      components: [
        comp({ key: 'obs-1', name: 'collector', kind: 'middleware', tier: 'observability', host_ids: [1] }),
        comp({ key: 'data-1', name: 'postgres', kind: 'middleware', tier: 'data', host_ids: [1] }),
        comp({ key: 'd-1', name: 'batch', system_ids: ['sys-derived'], host_ids: [1] }),
        comp({ key: 'm-1', name: 'web-1', system_ids: ['sys-main'], host_ids: [1], status: 'ok' }),
        comp({ key: 'm-2', name: 'web-2', system_ids: ['sys-main'], host_ids: [1], status: 'ok' }),
        comp({ key: 'm-3', name: 'web-3', system_ids: ['sys-main'], host_ids: [1], status: 'bad' }),
        comp({ key: 'm-4', name: 'web-4', system_ids: ['sys-main'], host_ids: [1], status: 'warn' }),
        comp({ key: 'ghost', name: 'unplaced', host_ids: [] }),
        comp({ key: 'ext', name: 'stripe', kind: 'external', tier: 'access', host_ids: [] }),
      ],
    });
    const hosts = [
      host({ id: 1, name: 'app-01' }),
      host({ id: 2, name: 'idle-02', online: true }),
      host({ id: 3, name: 'dead-03', online: false, status: 'bad' }),
    ];

    const modelZh = buildDeployModel(map, hosts, { chipsPerSection: 2, language: 'zh-CN' });
    expect(modelZh.cards.map(c => c.host.id)).toEqual([1]);
    expect(modelZh.cards[0].sections.map(s => s.title)).toEqual([
      'DerivedApp',
      'MainApp',
      '中间件与数据',
      '系统组件',
    ]);
    const mainSec = modelZh.cards[0].sections[1];
    expect(mainSec.total).toBe(4);
    expect(mainSec.abnormal).toBe(2);
    expect(mainSec.more).toBe(2);
    expect(mainSec.chips.map(c => c.key)).toEqual(['m-3', 'm-4']);

    expect(modelZh.tray.offline.map(h => h.id)).toEqual([3]);
    expect(modelZh.tray.empty.map(h => h.id)).toEqual([2]);
    expect(modelZh.tray.unassigned).toEqual(['ext', 'ghost']);

    const modelEn = buildDeployModel(map, hosts, { chipsPerSection: 6, language: 'en' });
    expect(modelEn.cards[0].sections.map(s => s.title)).toEqual([
      'DerivedApp',
      'MainApp',
      'Middleware & Data',
      'System Components',
    ]);
  });

  it('collects unitMembers across hosts and ignores unknown keys', () => {
    const model = buildDeployModel(
      makeView({
        components: [
          comp({ key: 'cache', name: 'redis', kind: 'middleware', tier: 'data', instances: 2, host_ids: [1, 2] }),
        ],
      }),
      [host({ id: 1, name: 'h1' }), host({ id: 2, name: 'h2' })],
      { chipsPerSection: 6, language: 'en' },
    );
    expect([...unitMembers(model, 'cache')]).toEqual(['cache']);
    expect(unitMembers(model, 'missing').size).toBe(0);
  });

  it('normalizes dual edge runtimes only when two distinct runtimes exist', () => {
    expect(dualEdgeRuntimes(['host', 'k8s'])).toEqual(['host', 'k8s']);
    expect(dualEdgeRuntimes(['host'])).toEqual([]);
    expect(dualEdgeRuntimes(['host', 'host'])).toEqual([]);
    expect(dualEdgeRuntimes(undefined)).toEqual([]);
  });

  it('preserves edgeRuntimes on built deploy cards', () => {
    const model = buildDeployModel(
      makeView({ components: [comp({ key: 'svc-1', name: 'svc-1', host_ids: [1] })] }),
      [host({ id: 1, name: 'node-1', edgeRuntimes: ['host', 'k8s'] })],
      { chipsPerSection: 6, language: 'en' },
    );
    expect(model.cards[0].host.edgeRuntimes).toEqual(['host', 'k8s']);
  });
});

describe('routeDeployUnitLinks', () => {
  const card0 = { left: 20, top: 40, right: 300, bottom: 200 };
  const card0Lower = { left: 20, top: 216, right: 300, bottom: 360 };
  const card1 = { left: 320, top: 40, right: 600, bottom: 220 };
  const card2 = { left: 620, top: 40, right: 900, bottom: 200 };
  const colBounds = [
    { left: 20, right: 300 },
    { left: 320, right: 600 },
    { left: 620, right: 900 },
  ];

  it('routes between adjacent columns cleanly through the shared column gap', () => {
    const anchors: DeployMemberAnchor[] = [
      { hostId: 1, col: 0, card: card0, chipY: 120 },
      { hostId: 2, col: 1, card: card1, chipY: 160 },
    ];
    const routes = routeDeployUnitLinks(anchors, colBounds, 10);
    expect(routes).toHaveLength(1);
    expect(routes[0].path).toContain('M300,120');
    expect(noInteriorsCrossed(routes[0].points, [card0, card1])).toBe(true);
  });

  it('routes between cards in the same column along the right gutter', () => {
    const anchors: DeployMemberAnchor[] = [
      { hostId: 1, col: 0, card: card0, chipY: 120 },
      { hostId: 4, col: 0, card: card0Lower, chipY: 280 },
    ];
    const routes = routeDeployUnitLinks(anchors, colBounds, 10);
    expect(routes).toHaveLength(1);
    expect(noInteriorsCrossed(routes[0].points, [card0, card0Lower])).toBe(true);
  });

  it('routes across skipped columns via the top corridor without crossing intermediate cards', () => {
    const anchors: DeployMemberAnchor[] = [
      { hostId: 1, col: 0, card: card0, chipY: 130 },
      { hostId: 3, col: 2, card: card2, chipY: 110 },
    ];
    const routes = routeDeployUnitLinks(anchors, colBounds, 12);
    expect(routes).toHaveLength(1);
    expect(routes[0].points.some(p => p.y <= 12)).toBe(true);
    expect(noInteriorsCrossed(routes[0].points, [card0, card1, card2])).toBe(true);
  });
});
