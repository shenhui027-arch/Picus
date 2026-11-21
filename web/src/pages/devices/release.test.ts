import { describe, expect, it } from 'vitest';
import { newerRelease } from './release';

describe('newerRelease', () => {
  it('orders releases and pre-releases by semantic-version precedence', () => {
    expect(newerRelease('0.1.1', '0.1.0')).toBe(true);
    expect(newerRelease('0.1.0', '0.1.0-rc.1')).toBe(true);
    expect(newerRelease('0.1.0-rc.1', '0.1.0')).toBe(false);
    expect(newerRelease('0.1.0-rc.10', '0.1.0-rc.2')).toBe(true);
    expect(newerRelease('0.1.0-rc.1', '0.1.0-beta')).toBe(true);
    expect(newerRelease('0.1.0-alpha', '0.1.0-1')).toBe(true);
    expect(newerRelease('0.1.0-rc.1.1', '0.1.0-rc.1')).toBe(true);
    expect(newerRelease('1.0.0', '0.9.9')).toBe(true);
  });

  it('is false for the same release and for versions it cannot read', () => {
    expect(newerRelease('0.1.0', '0.1.0')).toBe(false);
    expect(newerRelease('0.1.0-rc.1', '0.1.0-rc.1')).toBe(false);
    expect(newerRelease('0.1.0', 'dev')).toBe(false);
    expect(newerRelease('', '0.1.0')).toBe(false);
  });
});
