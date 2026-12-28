import type { MapComponent, MapStatus, MapTier, MapView } from './api';
import type { TopoEdge, TopoNode } from '../api';
import type { sampleIssue } from '../../devices/status';
import { componentAbbr, STATUS_RANK } from './visual';

/**
 * The deployment view model (docs/设计/拓扑视觉复审.md §2.3, docs/设计/拓扑三视图重设计.md §5.6):
 * what runs on each machine, who is hurt if it goes down, and where one unit's members live.
 * Built from the component map (`components[].host_ids`) plus host facts; it shares
 * `MapComponent.key` with the flow and architecture views so selection carries across.
 * Pure: the same input gives the same output.
 */

/** Host facts the view needs; metrics are omitted when the host has none (no "—" rows). */
export interface DeployHostInfo {
  id: number;
  name: string;
  address?: string;
  status: MapStatus; // host health: the card's left bar
  online: boolean;
  group?: string; // cluster / room, for ordering
  edgeRuntimes?: string[];
  sampleIssue?: ReturnType<typeof sampleIssue>;
  metrics?: { cpu?: number; memory?: number; disk?: number }; // percent 0–100
}

/** Returns distinct normalized runtimes when a host runs 2+ Edge runtimes; empty otherwise. */
export function dualEdgeRuntimes(runtimes: readonly string[] | undefined): ('host' | 'k8s' | 'unknown')[] {
  if (!runtimes || runtimes.length < 2) return [];
  const unique: ('host' | 'k8s' | 'unknown')[] = [];
  for (const raw of runtimes) {
    const normalized = raw === 'host' || raw === 'k8s' ? raw : 'unknown';
    if (!unique.includes(normalized)) unique.push(normalized);
  }
  return unique.length >= 2 ? unique : [];
}

/** One 24px chip: a component's presence on this host. */
export interface DeployChip {
  key: string; // MapComponent.key
  nodeIds: number[]; // nodes represented by this chip on this host
  label: string; // display name; same-name instances on one host are merged with a count
  fullName: string;
  abbr: string;
  tier: MapTier;
  status: MapStatus;
  /** Unit membership on this host: `Kafka 1/3`, `Redis 主 2/3`, `MySQL 从 2/2`. */
  member?: { index: number; total: number; role?: 'primary' | 'replica' };
  count?: number; // merged same-name instances on this host
}

/** A card section: one business system, then "middleware and data", then "system components". */
export interface DeploySection {
  key: string; // `system:${id}` | 'middleware' | 'platform'
  title: string;
  total: number;
  abnormal: number;
  chips: DeployChip[]; // abnormal first; two rows by default
  more: number; // folded into "+N"
}

export interface DeployCard {
  host: DeployHostInfo;
  sections: DeploySection[];
}

export interface DeployModel {
  cards: DeployCard[]; // fixed order: group, then name
  /** Tray: offline or empty hosts, and components with no host. */
  tray: { offline: DeployHostInfo[]; empty: DeployHostInfo[]; unassigned: string[] };
}

export interface DeployOptions {
  /** Chips per section before "+N" (two rows); the card width decides how many fit a row. */
  chipsPerSection: number;
  language: string;
  hostByNode?: ReadonlyMap<number, number | null>;
}

/** Map host_ids are sorted independently from node_ids. Only attribute an instance to a known, unique host. */
export function deploymentHosts(
  nodes: Pick<TopoNode, 'id' | 'same_machine_as' | 'kind'>[],
  edges: Pick<TopoEdge, 'from' | 'to' | 'relation' | 'stale'>[],
): Map<number, number | null> {
  const hosts = new Map(nodes.filter(n => n.kind === 'host').map(n => [n.id, n.same_machine_as ?? n.id]));
  const result = new Map<number, number | null>();
  for (const edge of edges) {
    if (edge.stale || edge.relation !== 'runs_on') continue;
    const host = hosts.get(edge.to);
    if (host === undefined) continue;
    const previous = result.get(edge.from);
    result.set(edge.from, previous === undefined || previous === host ? host : null);
  }
  return result;
}

const ABNORMAL_RANK: Record<MapStatus, number> = { bad: 2, warn: 1, ok: 0, unknown: 0 };

const compare = (a: string, b: string) => (a < b ? -1 : a > b ? 1 : 0);

function sectionLabels(language: string): { middleware: string; platform: string } {
  const code = language.toLowerCase();
  if (/^zh-(tw|hk|mo)\b/.test(code) || code.includes('hant')) {
    return { middleware: '中介軟體與資料', platform: '系統元件' };
  }
  if (code.startsWith('zh')) {
    return { middleware: '中间件与数据', platform: '系统组件' };
  }
  return { middleware: 'Middleware & Data', platform: 'System Components' };
}

function hostCompare(a: DeployHostInfo, b: DeployHostInfo): number {
  const ga = a.group ?? '';
  const gb = b.group ?? '';
  if (ga !== gb) {
    if (!ga) return 1;
    if (!gb) return -1;
    return compare(ga, gb);
  }
  return compare(a.name, b.name) || a.id - b.id;
}

/** Strips redundant ` · <hostName>` appended to singleton component display names when already inside that host card. */
function cleanHostLabel(compName: string, hostName: string): string {
  if (!hostName || !compName.includes(' · ')) return compName;
  const parts = compName.split(' · ').filter(part => part !== hostName);
  return parts.length > 0 ? parts.join(' · ') : compName;
}

function isMiddlewareOrData(comp: MapComponent): boolean {
  return (
    comp.kind === 'middleware' ||
    comp.kind === 'external' ||
    comp.tier === 'middleware' ||
    comp.tier === 'data'
  );
}

function mergeSameNameChips(drafts: DeployChip[]): DeployChip[] {
  const result: DeployChip[] = [];
  const byLabel = new Map<string, DeployChip>();

  for (const chip of drafts) {
    if (chip.member) {
      result.push(chip);
      continue;
    }
    const existing = byLabel.get(chip.label);
    if (!existing) {
      const copy: DeployChip = { ...chip, nodeIds: [...chip.nodeIds] };
      byLabel.set(chip.label, copy);
      result.push(copy);
      continue;
    }
    const nextCount = (existing.count ?? 1) + (chip.count ?? 1);
    existing.count = nextCount > 1 ? nextCount : undefined;
    existing.nodeIds.push(...chip.nodeIds);

    const existingRank = STATUS_RANK[existing.status];
    const incomingRank = STATUS_RANK[chip.status];
    if (incomingRank > existingRank || (incomingRank === existingRank && compare(chip.key, existing.key) < 0)) {
      existing.key = chip.key;
      existing.fullName = chip.fullName;
      existing.abbr = chip.abbr;
      existing.tier = chip.tier;
      existing.status = chip.status;
    }
  }

  return result;
}

export function buildDeployModel(map: MapView, hosts: DeployHostInfo[], options: DeployOptions): DeployModel {
  const hostMap = new Map<number, DeployHostInfo>();
  for (const h of hosts) {
    hostMap.set(h.id, h);
  }
  for (const mh of map.hosts) {
    if (!hostMap.has(mh.id)) {
      hostMap.set(mh.id, { id: mh.id, name: mh.name, status: 'unknown', online: true });
    }
  }

  const allHosts = [...hostMap.values()].sort(hostCompare);
  const hostOrderIndex = new Map<number, number>(allHosts.map((h, idx) => [h.id, idx]));

  const offline: DeployHostInfo[] = [];
  const onlineHosts: DeployHostInfo[] = [];
  for (const h of allHosts) {
    if (h.online) onlineHosts.push(h);
    else offline.push(h);
  }
  const onlineHostIds = new Set(onlineHosts.map(h => h.id));

  const systemsSorted = [...map.systems].sort((a, b) => compare(a.name, b.name) || compare(a.id, b.id));
  const systemById = new Map(systemsSorted.map(s => [s.id, s]));
  const labels = sectionLabels(options.language);

  // hostId -> sectionKey -> DeployChip[]
  const perHostSections = new Map<number, Map<string, DeployChip[]>>();
  for (const h of onlineHosts) {
    perHostSections.set(h.id, new Map());
  }

  const unassignedSet = new Set<string>();

  for (const comp of map.components) {
    const uniqueHostIds = [...new Set(comp.host_ids)].sort(
      (a, b) => (hostOrderIndex.get(a) ?? Number.MAX_SAFE_INTEGER) - (hostOrderIndex.get(b) ?? Number.MAX_SAFE_INTEGER) || a - b,
    );
    const activeHostIds = uniqueHostIds.filter(hid => onlineHostIds.has(hid));
    if (uniqueHostIds.length === 0 || activeHostIds.length === 0) {
      unassignedSet.add(comp.key);
      continue;
    }

    let sectionKey: string;
    if (comp.tier === 'observability') {
      sectionKey = 'platform';
    } else if (isMiddlewareOrData(comp)) {
      sectionKey = 'middleware';
    } else {
      const matchedSysId = comp.system_ids.find(sid => systemById.has(sid));
      sectionKey = matchedSysId ? `system:${matchedSysId}` : 'platform';
    }

    const totalMembers = uniqueHostIds.length;
    const isMultiHostUnit = totalMembers >= 2;

    for (const hid of activeHostIds) {
      const host = hostMap.get(hid)!;
      const memberIndex = uniqueHostIds.indexOf(hid) + 1;
      const member: DeployChip['member'] = isMultiHostUnit
        ? {
            index: memberIndex,
            total: totalMembers,
            ...(comp.topology === 'primary_replica'
              ? { role: memberIndex === 1 ? 'primary' : 'replica' }
              : {}),
          }
        : undefined;

      const chip: DeployChip = {
        key: comp.key,
        nodeIds: isMultiHostUnit ? comp.node_ids.filter(id => options.hostByNode?.get(id) === hid) : comp.node_ids,
        label: comp.fullName ? comp.name : cleanHostLabel(comp.name, host.name),
        fullName: comp.fullName ?? comp.name,
        abbr: componentAbbr(comp),
        tier: comp.tier,
        status: comp.status,
        ...(member ? { member } : comp.instances > 1 ? { count: comp.instances } : {}),
      };

      const secMap = perHostSections.get(hid)!;
      const list = secMap.get(sectionKey);
      if (list) list.push(chip);
      else secMap.set(sectionKey, [chip]);
    }
  }

  const limit =
    options.chipsPerSection > 0 && Number.isFinite(options.chipsPerSection)
      ? Math.floor(options.chipsPerSection)
      : Number.POSITIVE_INFINITY;

  const cards: DeployCard[] = [];
  const empty: DeployHostInfo[] = [];

  for (const host of onlineHosts) {
    const secMap = perHostSections.get(host.id)!;
    const sectionOrder: { key: string; title: string }[] = [];
    for (const sys of systemsSorted) {
      const sk = `system:${sys.id}`;
      if ((secMap.get(sk)?.length ?? 0) > 0) {
        sectionOrder.push({ key: sk, title: sys.name });
      }
    }
    if ((secMap.get('middleware')?.length ?? 0) > 0) {
      sectionOrder.push({ key: 'middleware', title: labels.middleware });
    }
    if ((secMap.get('platform')?.length ?? 0) > 0) {
      sectionOrder.push({ key: 'platform', title: labels.platform });
    }

    if (sectionOrder.length === 0) {
      empty.push(host);
      continue;
    }

    const sections: DeploySection[] = sectionOrder.map(({ key, title }) => {
      const merged = mergeSameNameChips(secMap.get(key) ?? []);
      merged.sort(
        (a, b) =>
          ABNORMAL_RANK[b.status] - ABNORMAL_RANK[a.status] ||
          compare(a.label, b.label) ||
          compare(a.key, b.key),
      );
      const abnormal = merged.filter(c => c.status === 'bad' || c.status === 'warn').length;
      const shown = Number.isFinite(limit) ? merged.slice(0, limit) : merged;
      const more = Math.max(0, merged.length - shown.length);
      return {
        key,
        title,
        total: merged.length,
        abnormal,
        chips: shown,
        more,
      };
    });

    cards.push({ host, sections });
  }

  const unassigned = [...unassignedSet].sort(compare);
  return {
    cards,
    tray: { offline, empty, unassigned },
  };
}

/**
 * Column placement: cards fall into columns in their fixed order (round robin by order, each card
 * at its own height). Never "shortest column first": adding a component must not move a card to
 * another column (§5.2 stability).
 */
export function placeColumns(cards: DeployCard[], columns: number): DeployCard[][] {
  const count = Number.isFinite(columns) ? Math.max(1, Math.floor(columns)) : 1;
  const cols: DeployCard[][] = Array.from({ length: count }, () => []);
  cards.forEach((card, index) => {
    cols[index % count].push(card);
  });
  return cols;
}

/** Keys of every chip that belongs to the same unit as `key`, across all hosts (hover highlight). */
export function unitMembers(model: DeployModel, key: string): Set<string> {
  const result = new Set<string>();
  if (!key) return result;
  for (const card of model.cards) {
    for (const sec of card.sections) {
      for (const chip of sec.chips) {
        if (chip.key === key) {
          result.add(chip.key);
        }
      }
    }
  }
  return result;
}
