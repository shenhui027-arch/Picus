import { hashKey } from '@tanstack/react-query';
import type { Step } from '../types';
import type { assistantCatalog } from './catalog';
import { readSnapshot, type Snapshot } from './evidence';
import { uiArgs, type UiArgs } from './format';
import { prepareSurface } from './surface';

export interface Panel {
  id: number;
  args: UiArgs;
  partial: boolean;
  invalid: boolean;
  evidence: Map<string, Snapshot>;
}

/** Ignore only the identity and transparent unary layout of a standalone figure. */
function figureKey({ args, evidence }: Panel): string | undefined {
  const nodes = args.components;
  for (const c of nodes.slice(0, -1)) {
    if ((c.component !== 'Row' && c.component !== 'Column') || !Array.isArray(c.children) || c.children.length !== 1 || Object.keys(c).length !== 3) return;
  }
  const { id, ...figure } = nodes[nodes.length - 1];
  if (!['Chart', 'Sparkline', 'BarList'].includes(String(figure.component))) return;
  if (figure.query && !evidence.has(String(id))) return;
  return hashKey([figure, args.data, args.presentation?.snapshots[String(id)]]);
}

/** Project a reply's immutable steps into visible panels. The original steps remain available for audit. */
export function projectPanels(steps: Pick<Step, 'id' | 'seq' | 'arguments'>[], catalog: typeof assistantCatalog): Panel[] {
  const seen = new Set<number>();
  const slots = new Map<string, number>();
  const figures = new Set<string>();
  const panels: Panel[] = [];
  for (const step of [...steps].sort((a, b) => a.seq - b.seq)) {
    if (seen.has(step.id)) continue;
    seen.add(step.id);
    const input = uiArgs(step.arguments);
    const prepared = input && prepareSurface(input, catalog);
    const args = prepared?.args ?? input ?? { components: [] };
    const evidence = new Map<string, Snapshot>();
    if (prepared) {
      for (const c of args.components) {
        const snapshot = readSnapshot(args, c);
        if (snapshot) evidence.set(String(c.id), snapshot);
      }
    }
    const panel = { id: step.id, args, partial: !!prepared?.partial, invalid: !prepared, evidence };
    if (args.panel_id && prepared) {
      const slot = slots.get(args.panel_id) ?? panels.length;
      slots.set(args.panel_id, slot);
      panels[slot] = panel;
      continue;
    }
    if (input && prepared && !prepared.partial && input.components.length === args.components.length) {
      const key = figureKey(panel);
      if (key && figures.has(key)) continue;
      if (key) figures.add(key);
    }
    panels.push(panel);
  }
  return panels;
}
