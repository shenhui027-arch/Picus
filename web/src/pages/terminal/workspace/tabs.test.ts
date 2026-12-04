import { describe, expect, it } from 'vitest';
import { paneIds } from './layout';
import { createTab, removePane, splitTab } from './tabs';

describe('tabs', () => {
  it('starts without broadcast and keeps it through a split', () => {
    const tab = createTab(1);
    expect(tab.broadcast).toBe(false);
    const { tab: two } = splitTab({ ...tab, broadcast: true }, 'row');
    expect(two.broadcast).toBe(true);
    expect(paneIds(two.layout)).toHaveLength(2);
  });

  it('stops broadcasting once a single pane is left', () => {
    const { tab: two, pane: second } = splitTab(createTab(1), 'row');
    const { tab: three, pane: third } = splitTab({ ...two, broadcast: true }, 'column');
    const afterOne = removePane(three, third);
    expect(afterOne?.broadcast).toBe(true);
    const afterTwo = removePane(afterOne!, second);
    expect(afterTwo?.broadcast).toBe(false);
    expect(paneIds(afterTwo!.layout)).toHaveLength(1);
  });
});
