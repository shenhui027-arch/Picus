import { describe, expect, it } from 'vitest';
import { filterPalette, stepChoice, type PaletteItem } from './palette';
import { cleanSnippet, oneLine, sanitizeSnippets, snippetLimits } from './snippets';

const item = (id: string, group: PaletteItem['group'], title: string, extra: Partial<PaletteItem> = {}): PaletteItem => ({ id, group, title, run: () => {}, ...extra });

describe('command palette', () => {
  const items = [
    item('c1', 'command', '新建标签页', { keywords: 'new tab' }),
    item('c2', 'command', '向右拆分', { keywords: 'split right' }),
    item('s1', 'snippet', '看磁盘', { detail: 'df -h' }),
    item('s2', 'snippet', 'journal', { detail: 'journalctl -u nginx --since "10 min ago"' }),
    item('t1', 'tab', '切换到 app@web-1 (2)'),
  ];

  it('lists everything in group order for an empty query', () => {
    expect(filterPalette(items, '  ').map(entry => entry.id)).toEqual(['s1', 's2', 't1', 'c1', 'c2']);
  });

  it('matches every word against name, command and keywords, ignoring case', () => {
    expect(filterPalette(items, 'NGINX journal').map(entry => entry.id)).toEqual(['s2']);
    expect(filterPalette(items, 'split').map(entry => entry.id)).toEqual(['c2']);
    expect(filterPalette(items, 'df').map(entry => entry.id)).toEqual(['s1']);
    expect(filterPalette(items, 'nothing here')).toEqual([]);
  });

  it('puts a name that starts with the query before one that only holds it', () => {
    const list = [item('a', 'command', '重新打开文件'), item('b', 'command', '文件'), item('c', 'command', '外观', { keywords: '文件' })];
    expect(filterPalette(list, '文件').map(entry => entry.id)).toEqual(['b', 'a', 'c']);
  });

  it('steps over items that cannot be chosen and wraps', () => {
    const list = [{}, { blocked: 'no' }, {}];
    expect(stepChoice(list, 0, 1)).toBe(2);
    expect(stepChoice(list, 2, 1)).toBe(0);
    expect(stepChoice(list, 0, -1)).toBe(2);
    expect(stepChoice([{ blocked: 'no' }], 0, 1)).toBe(-1);
    expect(stepChoice([], 0, 1)).toBe(-1);
  });
});

describe('snippets', () => {
  it('never keeps a line break, so choosing one cannot run anything', () => {
    expect(oneLine('systemctl restart nginx\n')).toBe('systemctl restart nginx');
    expect(oneLine('a\r\nb\rc\nd')).toBe('a b c d');
    expect(cleanSnippet({ name: ' 重启\n', command: 'reboot\r\n' })).toMatchObject({ name: '重启', command: 'reboot' });
  });

  it('drops entries with nothing to type and keeps ids unique', () => {
    const list = sanitizeSnippets([
      { id: 'a', name: 'x', command: 'ls' },
      { id: 'a', name: 'y', command: 'pwd' },
      { id: 'b', name: 'empty', command: ' \n' },
      'junk',
      null,
      { name: 3, command: 'uptime' },
    ]);
    expect(list.map(entry => entry.command)).toEqual(['ls', 'pwd', 'uptime']);
    expect(new Set(list.map(entry => entry.id)).size).toBe(3);
    expect(list[2].name).toBe('');
    expect(sanitizeSnippets({ not: 'a list' })).toEqual([]);
  });

  it('holds the list and its fields to their limits', () => {
    const many = Array.from({ length: snippetLimits.count + 5 }, (_, index) => ({ id: `i${index}`, name: 'n'.repeat(100), command: 'c'.repeat(3000) }));
    const list = sanitizeSnippets(many);
    expect(list).toHaveLength(snippetLimits.count);
    expect(list[0].name).toHaveLength(snippetLimits.name);
    expect(list[0].command).toHaveLength(snippetLimits.command);
  });
});
