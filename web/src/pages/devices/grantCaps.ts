import type { DeviceCapability, DeviceSkillTools } from './api';

/** Capabilities the grant rows show with their own state: not repeated in the capabilities line. */
const grantRowCaps = ['terminal', 'file.upload', 'file.download', 'action', 'containers'];

/** What the grant rows cover: the skill tools row stands for skilltool once the Edge reports that row. */
export function coveredCaps(skillTools: DeviceSkillTools | null | undefined): Set<string> {
  return new Set(skillTools ? [...grantRowCaps, 'skilltool'] : grantRowCaps);
}

/**
 * What keeps granted skill tools from running, for their row: the skilltool capability when it is not ok,
 * unless all it says is the unreadable connections file, which the row has its own badge for.
 */
export function skillToolsBlocked(skillTools: DeviceSkillTools | null | undefined, capabilities: DeviceCapability[] | null | undefined): DeviceCapability | undefined {
  if (!skillTools?.enabled) return undefined;
  const cap = capabilities?.find((c) => c.name === 'skilltool');
  if (!cap || cap.state === 'ok' || cap.reason === 'not_applicable') return undefined;
  if (skillTools.connections_error && cap.detail === skillTools.connections_error) return undefined;
  return cap;
}
