import { readFileSync } from 'node:fs';
import type { ExportTheme } from '../src/ui/chart/exportTheme';

// Exports and headless renders need concrete values without a DOM. Read only
// Picus's literal chart tokens and aliases at build time, never ship the CSS parser.
export function chartPalettes() {
  const css = readFileSync(new URL('../packages/ui/src/palette.css', import.meta.url), 'utf8');
  const values = new Map<string, string>();
  const scopes = [...css.matchAll(/:where\(([^{}]+)\)\s*\{([^{}]*)\}/g)];
  function resolve(name: string, depth = 0): string {
    const value = values.get(name);
    if (value && depth < values.size) {
      const alias = /^var\(--picus-([\w-]+)\)$/.exec(value);
      if (alias) return resolve(alias[1], depth + 1);
      if (/^#[\da-f]{6}$/i.test(value) || name === 'font' || name === 'mono') return value;
    }
    throw new Error(`Missing or unsupported chart value in palette.css: --picus-${name}`);
  }
  function read(dark: boolean): ExportTheme {
    const scope = scopes.find(([, selectors]) => selectors.includes('data-picus-theme="dark"') === dark);
    if (!scope) throw new Error('Missing chart theme scope in palette.css');
    for (const [, key, value] of scope[2].matchAll(/--picus-([\w-]+):\s*([^;]+);/g)) values.set(key, value.trim());
    return {
      scheme: dark ? 'dark' : 'light',
      topology: Object.fromEntries([...values.keys()].filter(key => key.startsWith('topo-')).map(key => [key.slice(5), resolve(key)])),
      okSoft: resolve('ok-soft'), warnSoft: resolve('warn-soft'), badSoft: resolve('bad-soft'), badText: resolve('bad-text'), info: resolve('info'),
      bg: resolve('bg'), panel: resolve('panel'), panel2: resolve('panel-2'),
      gridLine: resolve('chart-grid'), line: resolve('line'), lineStrong: resolve('line-strong'),
      text: resolve('fg'), muted: resolve('muted'), dim: resolve('dim'),
      accent: resolve('primary'), ok: resolve('ok'), warn: resolve('warn'), danger: resolve('bad'),
      bar: resolve('bar'), series: Array.from({ length: 6 }, (_, i) => resolve('series-' + (i + 1))),
      sequential: Array.from({ length: 5 }, (_, i) => resolve('chart-seq-' + (i + 1))),
      fontSans: resolve('font'), fontMono: resolve('mono'),
    };
  }
  // The dark scope inherits shared values (including typography) from the base scope.
  const light = read(false);
  return { light, dark: read(true) };
}
