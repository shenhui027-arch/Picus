import { expect, it } from 'vitest';
import { rankingWarnings } from './ranking';
import { rendererSurface } from './surface';

const section = { id: 'root', component: 'Section', title: '② 错误率 Top 2 · BarList + Table', children: ['bl1', 'tbl-1'] };
const bar = {
  id: 'bl1', component: 'BarList', title: '错误率 Top 2（服务，[E4] 15:41:57 瞬时）', unit: '%', limit: 2,
  items: [{ label: 'lab/a/checkout', value: 12.34 }, { label: 'lab/b/checkout', value: 32.0121, hint: '[E4]' }, { label: 'cart', value: 1 }],
};
const table = {
  id: 'tbl-1', component: 'Table', columns: ['服务', '状态', 'RPS', '错误率'],
  rows: [['lab/b/checkout', 'down', '1.0', '32.01%'], ['lab/a/checkout', 'down', '1.0', 0.1234]],
};

it('flags only the conflicting table under its renderer id and preserves the original evidence', () => {
  const rows = [['checkout-017', 'down', '1.0', '32.07%'], table.rows[1]];
  const args = { components: [section, bar, { ...table, rows }] };
  const original = structuredClone(args);
  const { render, names } = rendererSurface(args);
  expect([...rankingWarnings(render)]).toEqual([names.get(table.id)]);
  expect(args).toEqual(original);
});

it('uses the visible order, full service identity, rounding and explicit units', () => {
  const check = (rows: (string | number)[][]) => rankingWarnings({ components: [section, bar, { ...table, rows }] }).has(table.id);
  expect(check(table.rows)).toBe(false);
  expect(check([...table.rows].reverse())).toBe(true);
  expect(check([table.rows[0], ['lab/b/checkout', 'down', '1.0', '12.34%']])).toBe(true);
  expect(check([table.rows[0], ['lab/a/checkout', 'down', '1.0', '0.1234%']])).toBe(true);
  expect(check([table.rows[0]])).toBe(true);
});

it('does not compare unrelated, ambiguous or independently captioned tables', () => {
  const other = { ...table, id: 'other' };
  const empty = { ...table, rows: [] };
  expect(rankingWarnings({ components: [section, bar, { ...empty, columns: ['主机', '错误率'] }] }).size).toBe(0);
  expect(rankingWarnings({ components: [section, bar, { ...empty, caption: '昨日流量' }] }).size).toBe(0);
  expect(rankingWarnings({ components: [{ ...section, children: [...section.children, other.id] }, bar, empty, other] }).size).toBe(0);
});
