import { hashKey } from '@tanstack/react-query';
import type { PanelViews } from './context';
import type { Step } from './host';
import type { FollowupSelection } from './followup';
import type { assistantCatalog } from './catalog';
import { readSnapshot, type Snapshot } from './evidence';
import { uiArgs, type UiArgs } from './format';
import { prepareSurface } from './surface';

export interface Panel {
  key: string;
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
  const p = args.presentation;
  // Older frozen rankings predate bindings. Never collapse them across sources or windows.
  if (p?.ranking_conflicts?.length || p?.scope_conflicts?.length || Object.keys(p?.failures ?? {}).length) return;
  return hashKey([figure, args.data, p?.snapshots[String(id)], p?.bindings?.[String(id)], p?.service_rankings]);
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
    // A saved WhatIf may predate strict formula and step validation. Replay
    // keeps its other metrics readable and marks the unavailable one in place.
    const prepared = input && prepareSurface(input, catalog, true);
    const args = prepared?.args ?? input ?? { components: [] };
    const evidence = new Map<string, Snapshot>();
    if (prepared) {
      for (const c of args.components) {
        const snapshot = readSnapshot(args, c);
        if (snapshot) evidence.set(String(c.id), snapshot);
      }
    }
    const key = args.panel_id && prepared ? 'panel:' + args.panel_id : 'step:' + step.id;
    const panel = { key, id: step.id, args, partial: !!prepared?.partial, invalid: !prepared, evidence };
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

/** Rebase only an unchanged frozen selection. A row number cannot identify new evidence. */
export function revisedSelections(steps: Step[], panels: Panel[], selections: FollowupSelection[], messageId: number) {
  const updates = [];
  for (const selection of selections) {
    const { ref } = selection;
    if (ref.message_id !== messageId || !ref.step_id || !ref.component_id) continue;
    const old = uiArgs(steps.find(step => step.id === ref.step_id)?.arguments);
    if (!old?.panel_id) continue;
    const current = panels.find(p => !p.invalid && p.args.panel_id === old.panel_id);
    if (!current || current.id === ref.step_id) continue;
    const identity = (args: UiArgs) => {
      const node = args.components.find(c => c.id === ref.component_id);
      if (!node) return;
      const { title: _title, ...content } = node;
      return hashKey([content, args.data, args.presentation]);
    };
    const original = identity(old);
    const next = original && original === identity(current.args)
      ? { ...selection, ref: { ...ref, step_id: current.id } } : null;
    updates.push({ ref, next });
  }
  return updates;
}

/** A replacement can move or rename renderer nodes. Only an unchanged original id and type share a view. */
export function projectViews(panels: Panel[], previous: PanelViews) {
  const next: PanelViews = new Map();
  const byPanel = new Map<string, PanelViews>();
  for (const { key, args, invalid } of panels) {
    if (!args.panel_id || invalid) continue;
    const views: PanelViews = new Map();
    for (const { id, component } of args.components) {
      if (component !== 'Table' && component !== 'Chart' && component !== 'BarList') continue;
      const identity = JSON.stringify([key, id, component]);
      const view = previous.get(identity) ?? new Map<string, unknown>();
      next.set(identity, view);
      views.set(String(id), view);
    }
    byPanel.set(key, views);
  }
  return { next, byPanel };
}
