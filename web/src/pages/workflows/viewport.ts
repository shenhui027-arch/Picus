import type { ReactFlowInstance } from '@xyflow/react';
import { NODE_W, type WfEdge, type WfNode } from './model';

/** How much of the canvas the open side panel covers on the right: its width and its margins. */
export const PANEL_COVER = 404;
/** The zoom the graph is shown at: never so small the text cannot be read, never blown up. */
const ZOOM = { min: 0.9, max: 1 } as const;
const PAD = 56;
const NODE_H = 58;

type Flow = ReactFlowInstance<WfNode, WfEdge>;

/** The width the panel leaves free; on a canvas too narrow to keep a card beside it, the panel goes over the cards and the whole width counts. */
const freeWidth = (box: HTMLElement, cover: number) => (box.clientWidth - cover >= NODE_W + 2 * PAD ? box.clientWidth - cover : box.clientWidth);

const sizeOf = (node: WfNode) => ({ w: node.measured?.width ?? NODE_W, h: node.measured?.height ?? NODE_H });

/**
 * Fits the graph into the part of the canvas the panel leaves free: centered when it fits at a
 * readable zoom, otherwise at the smallest readable zoom with its start (the trigger) in view, so
 * the rest is a pan away.
 */
export function fitGraph(flow: Flow, box: HTMLElement | null, cover: number, duration = 0) {
  const nodes = flow.getNodes();
  if (!box || nodes.length === 0) return;
  let [x0, y0, x1, y1] = [Infinity, Infinity, -Infinity, -Infinity];
  for (const node of nodes) {
    const { w, h } = sizeOf(node);
    x0 = Math.min(x0, node.position.x); y0 = Math.min(y0, node.position.y);
    x1 = Math.max(x1, node.position.x + w); y1 = Math.max(y1, node.position.y + h);
  }
  const width = freeWidth(box, cover);
  const height = box.clientHeight;
  const zoom = Math.min(ZOOM.max, Math.max(ZOOM.min, Math.min((width - 2 * PAD) / (x1 - x0), (height - 2 * PAD) / (y1 - y0))));
  const fitsX = (x1 - x0) * zoom <= width - 2 * PAD;
  const fitsY = (y1 - y0) * zoom <= height - 2 * PAD;
  const x = fitsX ? (width - (x1 - x0) * zoom) / 2 - x0 * zoom : PAD - x0 * zoom;
  const y = fitsY ? (height - (y1 - y0) * zoom) / 2 - y0 * zoom : PAD - y0 * zoom;
  void flow.setViewport({ x, y, zoom }, { duration });
}

/** Pans (never zooms) so that a card sits fully in the part of the canvas the panel leaves free. */
export function revealNode(flow: Flow, box: HTMLElement | null, cover: number, id: string, duration: number) {
  const node = flow.getNode(id);
  if (!box || !node) return;
  const { w, h } = sizeOf(node);
  const { x, y, zoom } = flow.getViewport();
  const width = freeWidth(box, cover);
  const height = box.clientHeight;
  const left = node.position.x * zoom + x;
  const top = node.position.y * zoom + y;
  const margin = 32;
  if (left >= margin && left + w * zoom <= width - margin && top >= margin && top + h * zoom <= height - margin) return;
  // Sideways the card comes to the middle of the free part; up or down it moves only as far as needed.
  const outX = left < margin || left + w * zoom > width - margin;
  const nx = outX ? width / 2 - (node.position.x + w / 2) * zoom : x;
  const dy = top < margin ? margin - top : top + h * zoom > height - margin ? height - margin - (top + h * zoom) : 0;
  void flow.setViewport({ x: nx, y: y + dy, zoom }, { duration });
}
