import { describe, expect, it } from 'vitest';
import { globMatch, validGlob } from './glob';

describe('globMatch', () => {
  it('reads patterns as path.Match does', () => {
    expect(globMatch('Host*', 'HostDown')).toBe(true);
    expect(globMatch('Host*', 'MySQLDown')).toBe(false);
    expect(globMatch('Node?', 'Node1')).toBe(true);
    expect(globMatch('Node?', 'Node12')).toBe(false);
    expect(globMatch('*Disk*', 'NodeDiskFull')).toBe(true);
    expect(globMatch('[HN]ost*', 'Nost')).toBe(true);
    expect(globMatch('[^H]ost', 'Host')).toBe(false);
    expect(globMatch('[a-c]x', 'bx')).toBe(true);
    expect(globMatch('a\\*b', 'a*b')).toBe(true);
    expect(globMatch('a\\*b', 'axb')).toBe(false);
    expect(globMatch('*', 'a/b')).toBe(false);
  });
  it('refuses malformed patterns', () => {
    expect(validGlob('Host[')).toBe(false);
    expect(validGlob('a\\')).toBe(false);
    expect(validGlob('[]')).toBe(false);
    expect(validGlob('[-a]')).toBe(false);
    expect(validGlob('  ')).toBe(false);
    expect(validGlob('Kube*Pod')).toBe(true);
  });
});
