import type { MapStatus, MapTier, MapView } from './api';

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
  metrics?: { cpu?: number; memory?: number; disk?: number }; // percent 0–100
}

/** One 24px chip: a component's presence on this host. */
export interface DeployChip {
  key: string; // MapComponent.key
  label: string; // display name; same-name instances on one host are merged with a count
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
}

export function buildDeployModel(map: MapView, hosts: DeployHostInfo[], options: DeployOptions): DeployModel {
  void map;
  void hosts;
  void options;
  throw new Error('TODO(agy)');
}

/**
 * Column placement: cards fall into columns in their fixed order (round robin by order, each card
 * at its own height). Never "shortest column first": adding a component must not move a card to
 * another column (§5.2 stability).
 */
export function placeColumns(cards: DeployCard[], columns: number): DeployCard[][] {
  void cards;
  void columns;
  throw new Error('TODO(agy)');
}

/** Keys of every chip that belongs to the same unit as `key`, across all hosts (hover highlight). */
export function unitMembers(model: DeployModel, key: string): Set<string> {
  void model;
  void key;
  throw new Error('TODO(agy)');
}
