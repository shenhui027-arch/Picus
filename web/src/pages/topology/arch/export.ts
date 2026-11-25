import type { ArchView } from './api';
import type { ArchLayout } from './layout';

/**
 * Exports of the architecture diagram. All of them use the light export palette (the one the report
 * exports use) whatever the console theme, so a diagram pastes into documents and slides as is.
 */

/** A standalone SVG document of the diagram: inline styles, no external fonts or scripts. */
export function exportSvg(view: ArchView, layout: ArchLayout, options: { title: string; showStatus: boolean }): string {
  void view;
  void layout;
  void options;
  return ''; // TODO(agy)
}

/** A PNG of exportSvg at scale (2 by default), rendered through an offscreen canvas. */
export async function exportPng(svg: string, scale = 2): Promise<Blob> {
  void svg;
  void scale;
  throw new Error('TODO(agy)');
}

/**
 * A draw.io (diagrams.net) file: an mxfile with one diagram whose cells are the tier and group frames
 * (containers), the component boxes and the links as orthogonal edges, at the layout's coordinates,
 * so the diagram opens editable. Plain uncompressed XML.
 */
export function exportDrawio(view: ArchView, layout: ArchLayout, options: { title: string; showStatus: boolean }): string {
  void view;
  void layout;
  void options;
  return ''; // TODO(agy)
}
