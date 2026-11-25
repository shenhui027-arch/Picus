import type { ArchView } from './api';

/**
 * The architecture view of the topology page (?view=arch): the diagram drawn from layoutArchitecture
 * as SVG, a toolbar with "show status" and the exports (SVG, PNG 2x, draw.io), hover highlights a
 * component's links, clicking a component opens the existing node panel for its first node.
 */
export function ArchDiagram({ view, appName }: { view: ArchView; appName: string | null }) {
  void view;
  void appName;
  return null; // TODO(agy)
}
