import { newId, paneIds, remove, split, type LayoutNode } from './layout';

export interface Tab {
  id: string;
  /** The person's own name for the tab; null shows the default. */
  title: string | null;
  /** The tab's number among the tabs opened for its host, for the default title. */
  number: number;
  layout: LayoutNode;
  focused: string;
  maximized: string | null;
  /** What is typed in one pane goes to every pane of the tab. Never on with a single pane. */
  broadcast: boolean;
}

/** A new tab of one pane; `number` is its place among the tabs opened for the same host. */
export function createTab(number: number): Tab {
  const pane = newId('p');
  return { id: newId('t'), title: null, number, layout: { kind: 'pane', id: pane }, focused: pane, maximized: null, broadcast: false };
}

export function splitTab(tab: Tab, dir: 'row' | 'column', target = tab.focused): { tab: Tab; pane: string } {
  const pane = newId('p');
  return { tab: { ...tab, layout: split(tab.layout, target, pane, dir), focused: pane, maximized: null }, pane };
}

/** The tab without the pane, or null when it was the last one. */
export function removePane(tab: Tab, pane: string): Tab | null {
  const layout = remove(tab.layout, pane);
  if (!layout) return null;
  const ids = paneIds(layout);
  const before = paneIds(tab.layout);
  // Focus moves to the pane that was next to the closed one.
  const focused = tab.focused === pane ? ids[Math.min(before.indexOf(pane), ids.length - 1)] ?? ids[0] : tab.focused;
  return { ...tab, layout, focused, maximized: tab.maximized === pane ? null : tab.maximized, broadcast: tab.broadcast && ids.length > 1 };
}
