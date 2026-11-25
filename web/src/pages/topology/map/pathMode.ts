import type { MapLink } from './api';

/** Path mode (§5.4): everything upstream of a component up to the entries, and everything downstream to the leaves. */
export interface PathSelection {
  focus: string;
  upstream: Set<string>; // component keys, focus excluded
  downstream: Set<string>;
  links: Set<string>; // `${from}>${to}` on the selection
}

/** Computes the selection over the map's links; cycles are walked once. Pure. */
export function selectPath(links: MapLink[], focus: string): PathSelection {
  void links;
  void focus;
  throw new Error('TODO(agy)');
}

/** One crumb of the path bar: a step and, where the path forks, the alternatives ordered by traffic. */
export interface PathCrumb {
  key: string;
  rps?: number;
  p95Ms?: number;
  forks: string[];
}

/** The path bar from an entry through focus to one leaf, choosing the busiest branch at each fork unless chosen. */
export function pathCrumbs(links: MapLink[], entry: string, focus: string, chosen?: Map<string, string>): PathCrumb[] {
  void links;
  void entry;
  void focus;
  void chosen;
  throw new Error('TODO(agy)');
}
