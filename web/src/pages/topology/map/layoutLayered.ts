/**
 * The layered layout kernel shared by the flow (链路) and architecture (架构) views
 * (docs/设计/拓扑三视图重设计.md §5.1, §5.2). dagre (@dagrejs/dagre, MIT, already a dependency)
 * orders nodes within ranks and reserves room for long edges; routing is our own orthogonal
 * paths with rounded corners. Pure: the same input gives the same output.
 */

export interface LayeredNode {
  key: string;
  w: number;
  h: number;
  rank: number; // flow: call depth; architecture: tier index
  group?: string; // swimlane / system box; nodes of one group stay together
}

export interface LayeredLink {
  from: string;
  to: string;
  weight?: number; // traffic, to keep busy links short and straight
}

export interface LayeredOptions {
  direction: 'LR' | 'TB';
  rankGap: number; // between ranks (columns in LR)
  nodeGap: number; // between nodes in a rank
  groupGap: number; // between groups
  groupPad: { top: number; right: number; bottom: number; left: number };
  /** Previous within-rank order per rank (stability §5.2): used as the initial order; new keys go next to their busiest neighbour. */
  memory?: Map<number, string[]>;
}

export interface LayeredResult {
  width: number;
  height: number;
  nodes: Map<string, { x: number; y: number; w: number; h: number }>;
  groups: Map<string, { x: number; y: number; w: number; h: number }>;
  routes: Map<string, { path: string; points: { x: number; y: number }[] }>; // key: `${from}>${to}`
  /** The within-rank order to remember for the next layout. */
  order: Map<number, string[]>;
}

export function layoutLayered(nodes: LayeredNode[], links: LayeredLink[], options: LayeredOptions): LayeredResult {
  void nodes;
  void links;
  void options;
  throw new Error('TODO(agy)');
}
