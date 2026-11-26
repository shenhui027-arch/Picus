import type { MapView } from './api';

/**
 * The deployment view (?view=deploy): a scrollable multi-column grid of host cards at 100% type
 * size (no zoomable canvas), sections per business system with member chips, the unified toolbar,
 * hover lighting the same unit on every host (lines on an overlay SVG through the gaps between
 * cards), selection shared with the other views, and the tray for offline / empty hosts.
 */
export function DeployView({
  map,
  selectedKey,
  onSelect,
}: {
  map: MapView;
  selectedKey: string | null;
  onSelect: (key: string | null, nodeId?: number) => void;
}) {
  void map;
  void selectedKey;
  void onSelect;
  return null; // TODO(agy)
}
