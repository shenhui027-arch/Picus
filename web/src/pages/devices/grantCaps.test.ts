import { describe, expect, it } from 'vitest';
import type { DeviceCapability } from './api';
import { coveredCaps, skillToolsBlocked } from './grantCaps';

const cap = (over: Partial<DeviceCapability>): DeviceCapability => ({ name: 'skilltool', granted: true, state: 'ok', ...over }) as DeviceCapability;

describe('grant rows and the capabilities line', () => {
  it('leaves skilltool to the skill tools row once the Edge reports it', () => {
    expect(coveredCaps({ enabled: true, scripts: false }).has('skilltool')).toBe(true);
    expect(coveredCaps(null).has('skilltool')).toBe(false);
    expect(coveredCaps(null).has('terminal')).toBe(true);
  });

  it('does not repeat the unreadable connections file', () => {
    const tools = { enabled: true, scripts: false, connections_error: 'open /etc/picus/connections.yaml: permission denied' };
    expect(skillToolsBlocked(tools, [cap({ state: 'degraded', reason: 'permission_denied', detail: tools.connections_error })])).toBeUndefined();
  });

  it('keeps what else stops the tools, for the row', () => {
    const blocked = cap({ state: 'unavailable', reason: 'permission_denied', detail: 'no CAP_SETUID' });
    expect(skillToolsBlocked({ enabled: true, scripts: false }, [blocked])).toBe(blocked);
    expect(skillToolsBlocked({ enabled: false, scripts: false }, [blocked])).toBeUndefined();
    expect(skillToolsBlocked({ enabled: true, scripts: false }, [cap({ state: 'unavailable', reason: 'not_applicable' })])).toBeUndefined();
    expect(skillToolsBlocked({ enabled: true, scripts: false }, [cap({})])).toBeUndefined();
  });
});
