import { describe, expect, it } from 'vitest';

// reason-codes.json is generated from the server's reason codes (server/internal/reasoncodes): every
// code there needs a text in every language. A plural key counts through its _other form.
const snapshot = Object.values(import.meta.glob<Record<string, unknown>>('./reason-codes.json', { eager: true, import: 'default' }))[0] ?? {};
const files = import.meta.glob<unknown>('./*/*.json', { eager: true, import: 'default' });

const languages = [...new Set(Object.keys(files).map(path => path.split('/')[1]))].sort();
const modules = Object.entries(snapshot).filter(([namespace]) => !namespace.startsWith('$')) as [string, Record<string, string[]>][];

function lookup(tree: unknown, path: string): unknown {
  return path.split('.').reduce<unknown>((node, key) => (node && typeof node === 'object' ? (node as Record<string, unknown>)[key] : undefined), tree);
}

describe('reason codes', () => {
  it('are listed and cover zh-CN, en and zh-TW', () => {
    expect(modules.length).toBeGreaterThan(0);
    expect(languages).toEqual(['en', 'zh-CN', 'zh-TW']);
  });

  for (const language of languages) {
    it(`have a text in ${language}`, () => {
      const missing: string[] = [];
      for (const [namespace, prefixes] of modules) {
        const tree = files[`./${language}/${namespace}.json`];
        for (const [prefix, codes] of Object.entries(prefixes)) {
          for (const code of codes) {
            const key = `${prefix}.${code}`;
            if (typeof lookup(tree, key) !== 'string' && typeof lookup(tree, `${key}_other`) !== 'string') missing.push(`${namespace}:${key}`);
          }
        }
      }
      expect(missing).toEqual([]);
    });
  }
});
