import type { MapComponent, MapStatus, MapTier, MapView } from './api';
import type { LayeredResult } from './layoutLayered';

/**
 * The architecture view model (docs/设计/拓扑三视图重设计.md §5.5): a static, exportable picture of
 * what a system is made of. Application components fold into one box per system (member chips,
 * no internal calls); links leave the box border and are aggregated by target. Middleware and data
 * are logical units (the map's components). Observability and infrastructure are bottom bands
 * without links. Pure: the same map and options give the same model.
 */

/** Tier rows, top to bottom. 'users' holds the synthetic start; the last two are bands without links. */
export type ArchRow = 'users' | 'access' | 'app' | 'middleware' | 'data' | 'observability' | 'infra';

export interface ArchOptions {
  /** One system only (its id), or 'all'. */
  system: string | 'all';
  /** Systems whose members are drawn as cards instead of chips; default: systems with ≤ 8 members. */
  expanded?: Set<string>;
  showStatus: boolean;
  showProtocols: boolean;
}

/** One block on the canvas: a unit card, a folded system box, or the users start. */
export interface ArchBlock {
  key: string; // component key, `system:${id}`, or `users:${systemId}`
  row: ArchRow;
  kind: 'unit' | 'system' | 'users';
  label: string;
  abbr?: string; // two-letter badge for units
  instances?: number;
  topology?: string; // single / primary_replica / cluster / split
  status: MapStatus;
  /** Folded system: member chips in display order (entries and abnormal first), and the overflow count. */
  chips?: { key: string; label: string; status: MapStatus }[];
  more?: number;
  /** Expanded system: member keys drawn as their own unit cards inside the box. */
  members?: string[];
  hostIds: number[];
}

/** One drawn line: aggregated from component links whose ends fold into these blocks. */
export interface ArchLink {
  from: string; // block key
  to: string;
  mode: 'sync' | 'async';
  evidence: 'manual' | 'trace' | 'declared' | 'tcp';
  protocol: string;
  status: MapStatus;
  /** Component-level links behind this line, for the hover list (`checkout → Kafka`). */
  via: { from: string; to: string }[];
}

export interface ArchModel {
  blocks: ArchBlock[];
  links: ArchLink[];
  /** Bottom bands: observability units and hosts (with how many components each carries). */
  bands: { row: 'observability' | 'infra'; items: { key: string; label: string; count?: number }[] }[];
}

/** Maps a component tier to its row. */
export function rowOf(tier: MapTier, kind: MapComponent['kind']): ArchRow {
  void tier;
  void kind;
  throw new Error('TODO(agy)');
}

/** Builds the model: fold, aggregate, order chips; scale rules of §5.5 (50 / 200 / 500 components). */
export function buildArchModel(map: MapView, options: ArchOptions): ArchModel {
  void map;
  void options;
  throw new Error('TODO(agy)');
}

/** The laid-out picture shared by the screen and every export (one geometry, §5.5 导出). */
export interface ArchLayout {
  model: ArchModel;
  layout: LayeredResult; // direction 'TB'; rank = row index; groups = system boxes and tier bands
  width: number;
  height: number;
}

/** Lays the model out with layoutLayered (TB, rows fixed, crossing-minimised order within rows). */
export function layoutArch(model: ArchModel): ArchLayout {
  void model;
  throw new Error('TODO(agy)');
}
