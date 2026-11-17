import { describe, expect, it } from 'vitest';
import { displayName, displayPath, editablePath, fromBytes, fromWire, parseTyped, toBytes, toQuery } from './rawpath';

const bytes = (...b: number[]) => Uint8Array.from(b);
const b64 = (b: Uint8Array) => btoa(String.fromCharCode(...b));

describe('remote paths are bytes', () => {
  it('leaves UTF-8 paths alone', () => {
    expect(fromWire('/srv/中文/a b.txt')).toBe('/srv/中文/a b.txt');
    expect(toQuery('/srv/中文/a b.txt')).toBe(encodeURIComponent('/srv/中文/a b.txt'));
  });

  it('round-trips bytes that are not UTF-8', () => {
    const gbk = bytes(0x2f, 0xd6, 0xd0, 0xce, 0xc4, 0x2e, 0x74); // "/中文.t" in GBK
    const path = fromWire('ignored', b64(gbk));
    expect([...toBytes(path)]).toEqual([...gbk]);
    expect(toQuery(path)).toBe('%2F%D6%D0%CE%C4.t');
  });

  it('keeps a real character of the escape range apart from an escaped byte', () => {
    const real = '/'; // valid UTF-8, a private-use character
    const path = fromWire(real);
    expect([...toBytes(path)]).toEqual([...new TextEncoder().encode(real)]);
    expect(fromBytes(toBytes(path))).toBe(path);
  });

  it('shows GB18030 names readably and other bytes as \\xNN', () => {
    expect(displayName(fromBytes(bytes(0xd6, 0xd0, 0xce, 0xc4)))).toBe('中文');
    expect(displayName(fromBytes(bytes(0x61, 0xff)))).toBe('a\\xFF');
    expect(displayPath(fromBytes(bytes(0x2f, 0x78, 0x2f, 0xd6, 0xd0)))).toBe('/x/中');
  });

  it('reads a typed path back', () => {
    const path = fromBytes(bytes(0x2f, 0x61, 0xff));
    expect(parseTyped(editablePath(path))).toBe(path);
  });
});

describe('the path field', () => {
  it('keeps a literal backslash apart from an escaped byte', () => {
    const literal = '/data/\\xC0';
    expect(parseTyped(editablePath(literal))).toBe(literal);
    expect(parseTyped('/a/\\xd6\\xd0')).toBe(fromBytes(Uint8Array.from([0x2f, 0x61, 0x2f, 0xd6, 0xd0])));
  });
});
