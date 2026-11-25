import type { MapView } from './api';
import type { ArchLayout } from './archModel';

/**
 * The single renderer for the architecture picture: screen and exports draw this same SVG (§5.5).
 * `theme` picks the token set; exports pass 'light' or 'dark' and no handlers.
 */
export function ArchSvg({
  arch,
  theme,
  showStatus,
  showProtocols,
  highlight,
  onHover,
  onSelect,
}: {
  arch: ArchLayout;
  theme: 'screen' | 'light' | 'dark';
  showStatus: boolean;
  showProtocols: boolean;
  highlight?: Set<string>; // block keys kept at full opacity; others drop to 0.25
  onHover?: (key: string | null) => void;
  onSelect?: (key: string) => void;
}) {
  void arch;
  void theme;
  void showStatus;
  void showProtocols;
  void highlight;
  void onHover;
  void onSelect;
  return null; // TODO(agy)
}

/**
 * The architecture view (?view=arch): toolbar (system filter, status toggle, export button), the
 * ArchSvg canvas with pan and zoom, hover lists, double-click to expand a system, and the export panel.
 */
export function ArchView({ map, onSelectNode }: { map: MapView; onSelectNode: (nodeId: number) => void }) {
  void map;
  void onSelectNode;
  return null; // TODO(agy)
}
