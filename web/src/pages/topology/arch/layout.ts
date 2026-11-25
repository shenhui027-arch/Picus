import type { ArchLink, ArchView } from './api';

/** A placed box, in diagram units (1 unit = 1 CSS px at zoom 1). */
export interface ArchBox {
  key: string; // ArchComponent.key, or "tier:<key>" / "group:<key>" for frames
  kind: 'tier' | 'group' | 'component';
  x: number;
  y: number;
  w: number;
  h: number;
}

/** A routed link: an orthogonal path from the source box's bottom to the target box's top. */
export interface ArchRoute {
  link: ArchLink;
  path: string; // SVG path data
  arrow: string; // SVG path data of the arrowhead at the target
  label: { x: number; y: number } | null; // where the rate label goes; null when the link has no rps
}

export interface ArchLayout {
  width: number;
  height: number;
  boxes: ArchBox[];
  routes: ArchRoute[];
}

/**
 * Lays the view out top to bottom, one band per tier in the order given, groups side by side
 * inside a band, components on a wrapping grid inside a group. Pure: same input, same output.
 * Links route orthogonally between tiers; a link inside one tier routes around the side.
 */
export function layoutArchitecture(view: ArchView, width: number): ArchLayout {
  void view;
  void width;
  return { width: 0, height: 0, boxes: [], routes: [] }; // TODO(agy)
}
