import type { MapView } from './api';

/**
 * The flow view (链路, ?view=flow, the default): one swimlane per system, a "users" start per entry,
 * shared middleware in a column on the right, hubs folded to a badge, orphans in a tray, path mode
 * on click (§5.4). Reads only the component map; instance details stay in the existing node panel.
 */
export function FlowView({ map, onSelectNode }: { map: MapView; onSelectNode: (nodeId: number) => void }) {
  void map;
  void onSelectNode;
  return null; // TODO(agy)
}
