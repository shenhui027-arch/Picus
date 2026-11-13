/**
 * The panes of a tab as a binary tree: a leaf is one terminal, a split divides its box in two along
 * `dir` ('row': side by side, 'column': one above the other) at `ratio` (the share of the first child).
 * Panes are drawn absolutely from the boxes computed here, so a split never remounts a terminal.
 */

export type LayoutNode =
  | { kind: 'pane'; id: string }
  | { kind: 'split'; id: string; dir: 'row' | 'column'; ratio: number; a: LayoutNode; b: LayoutNode };

/** A box in fractions of the tab's area. */
export interface Box { x: number; y: number; w: number; h: number }

export interface Divider {
  splitId: string;
  dir: 'row' | 'column';
  /** The box of the split the divider belongs to; dragging sets the ratio within it. */
  parent: Box;
  /** Where the boundary sits, as a fraction of the tab's area (x for 'row', y for 'column'). */
  at: number;
}

let counter = 0;
export const newId = (prefix: string) => `${prefix}${++counter}`;

export function paneIds(node: LayoutNode): string[] {
  return node.kind === 'pane' ? [node.id] : [...paneIds(node.a), ...paneIds(node.b)];
}

export function boxes(node: LayoutNode, box: Box = { x: 0, y: 0, w: 1, h: 1 }, panes = new Map<string, Box>(), dividers: Divider[] = []) {
  if (node.kind === 'pane') {
    panes.set(node.id, box);
  } else if (node.dir === 'row') {
    const w = box.w * node.ratio;
    boxes(node.a, { ...box, w }, panes, dividers);
    boxes(node.b, { ...box, x: box.x + w, w: box.w - w }, panes, dividers);
    dividers.push({ splitId: node.id, dir: 'row', parent: box, at: box.x + w });
  } else {
    const h = box.h * node.ratio;
    boxes(node.a, { ...box, h }, panes, dividers);
    boxes(node.b, { ...box, y: box.y + h, h: box.h - h }, panes, dividers);
    dividers.push({ splitId: node.id, dir: 'column', parent: box, at: box.y + h });
  }
  return { panes, dividers };
}

/** Splits the pane `target`, putting `added` after it (right or below). */
export function split(node: LayoutNode, target: string, added: string, dir: 'row' | 'column'): LayoutNode {
  if (node.kind === 'pane') {
    return node.id === target ? { kind: 'split', id: newId('s'), dir, ratio: 0.5, a: node, b: { kind: 'pane', id: added } } : node;
  }
  return { ...node, a: split(node.a, target, added, dir), b: split(node.b, target, added, dir) };
}

/** The tree without `target`; its sibling takes the place of their split. null when it was the only pane. */
export function remove(node: LayoutNode, target: string): LayoutNode | null {
  if (node.kind === 'pane') return node.id === target ? null : node;
  const a = remove(node.a, target);
  const b = remove(node.b, target);
  if (!a) return b;
  if (!b) return a;
  return a === node.a && b === node.b ? node : { ...node, a, b };
}

export function setRatio(node: LayoutNode, splitId: string, ratio: number): LayoutNode {
  if (node.kind === 'pane') return node;
  if (node.id === splitId) return { ...node, ratio };
  return { ...node, a: setRatio(node.a, splitId, ratio), b: setRatio(node.b, splitId, ratio) };
}
