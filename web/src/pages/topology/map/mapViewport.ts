export interface FlowBounds {
  minX: number;
  minY: number;
  width: number;
  height: number;
}

export const MIN_FIT_ZOOM = 0.85;
export const MAX_FIT_ZOOM = 1.0;
export const PHONE_FIT_ZOOM = 0.6;

/** Computes tight bounding box for a set of placed node keys. Pure. */
export function computeTargetBounds(
  keys: Iterable<string>,
  nodes: Map<string, { x: number; y: number; w: number; h: number }>,
): FlowBounds | null {
  let minX = Infinity;
  let minY = Infinity;
  let maxX = -Infinity;
  let maxY = -Infinity;
  for (const k of keys) {
    const b = nodes.get(k);
    if (!b) continue;
    minX = Math.min(minX, b.x);
    minY = Math.min(minY, b.y);
    maxX = Math.max(maxX, b.x + b.w);
    maxY = Math.max(maxY, b.y + b.h);
  }
  if (!Number.isFinite(minX) || !Number.isFinite(minY)) return null;
  return { minX, minY, width: Math.max(0, maxX - minX), height: Math.max(0, maxY - minY) };
}

/**
 * Computes the fit viewport inside `container` minus overlays (§4.2):
 * Keeps labels readable on entry, allows the middle detail tier on phones,
 * and pans just far enough to bring `focusBounds` (an active fault/path) into the entry-aligned view. Pure.
 */
export function computeFitViewport(
  container: { width: number; height: number },
  bounds: FlowBounds,
  padding: { x: number; top: number; bottom: number },
  zoomLimits?: { min: number; max: number },
  focusBounds?: FlowBounds | null,
): { x: number; y: number; zoom: number } | null {
  if (container.width <= 0 || container.height <= 0 || bounds.width <= 0 || bounds.height <= 0) {
    return null;
  }
  const availW = Math.max(120, container.width - padding.x * 2);
  const availH = Math.max(120, container.height - padding.top - padding.bottom);
  const rawZoom = Math.min(availW / bounds.width, availH / bounds.height);
  const minZoom = zoomLimits?.min ?? (container.width < 640 && !focusBounds ? PHONE_FIT_ZOOM : MIN_FIT_ZOOM);
  const zoom = Math.min(zoomLimits?.max ?? MAX_FIT_ZOOM, Math.max(minZoom, rawZoom));
  const scaledW = bounds.width * zoom;
  const scaledH = bounds.height * zoom;

  const entryX = padding.x - bounds.minX * zoom;
  const minPanX = container.width - padding.x - (bounds.minX + bounds.width) * zoom;
  let x = scaledW <= availW ? padding.x + (availW - scaledW) / 2 - bounds.minX * zoom : entryX;

  const topY = padding.top - bounds.minY * zoom;
  const minPanY = container.height - padding.bottom - (bounds.minY + bounds.height) * zoom;
  const offsetY = container.width < 640 && !zoomLimits ? (availH - scaledH) / 2 : Math.min(36, (availH - scaledH) / 3);
  let y = topY + Math.max(0, offsetY);

  if (focusBounds && focusBounds.width > 0 && focusBounds.height > 0) {
    if (scaledW > availW) {
      const fLeft = focusBounds.minX * zoom + x;
      const fRight = (focusBounds.minX + focusBounds.width) * zoom + x;
      const right = container.width - padding.x;
      if (fRight > right && focusBounds.width * zoom <= availW) {
        // Pan only as far as the fault needs, so as much of the entry side as possible stays in view.
        x = Math.min(entryX, Math.max(minPanX, x - (fRight - right)));
      } else if (fLeft < padding.x || fRight > right) {
        const focusCenterX = (focusBounds.minX + focusBounds.width / 2) * zoom;
        const centeredX = container.width / 2 - focusCenterX;
        x = Math.min(entryX, Math.max(minPanX, centeredX));
      }
    }
    if (scaledH > availH) {
      const fTop = focusBounds.minY * zoom + y;
      const fBottom = (focusBounds.minY + focusBounds.height) * zoom + y;
      if (fTop < padding.top || fBottom > container.height - padding.bottom) {
        const focusCenterY = (focusBounds.minY + focusBounds.height / 2) * zoom;
        const centeredY = padding.top + availH / 2 - focusCenterY;
        y = Math.min(topY, Math.max(minPanY, centeredY));
      }
    }
  }

  return { x, y, zoom };
}
