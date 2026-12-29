import type { KeyboardEvent } from 'react';
import { exceedsSelectionBudget, maxFollowups, type SelectionRef } from '../../genui/selection';
import type { FollowupSelection } from '../../genui/followup';
import type { TrendAttachment } from '../../lib/assistantDock';
import type { PageTemplate } from '../reports/types';

export interface ComposerDraft {
  text: string;
  selections?: FollowupSelection[];
  trends?: TrendAttachment[];
  overflow?: boolean;
  undo?: Pick<ComposerDraft, 'selections' | 'trends'>;
  template?: PageTemplate | null;
}

/** One undoable source edit. Never rewind typed text, model settings or a template choice. */
export function changeSources(current: ComposerDraft, selections?: FollowupSelection[], trends?: TrendAttachment[]): ComposerDraft {
  if (current.selections === selections && current.trends === trends) return current;
  return { ...current, selections, trends, overflow: false, undo: { selections: current.selections, trends: current.trends } };
}

export function sourceShortcut(event: KeyboardEvent<HTMLElement>, clear?: () => void, undo?: () => void) {
  const { target, currentTarget } = event;
  if (event.defaultPrevented || event.nativeEvent.isComposing || event.keyCode === 229 || event.shiftKey || event.altKey ||
      !(target instanceof Element) || !currentTarget.contains(target)) return;
  // The drawer enclosing the chat is itself a dialog on narrow screens. Only yield to controls inside the chat.
  const owner = target.closest('input, textarea, select, [contenteditable="true"], [role="textbox"], [role="dialog"], [role="menu"]');
  if (owner && currentTarget.contains(owner)) return;
  if (event.key === 'Escape' && clear) {
    event.preventDefault();
    clear();
  } else if (undo && (event.ctrlKey || event.metaKey) && event.key.toLowerCase() === 'z') {
    event.preventDefault();
    undo();
  }
}

export function trendRefs(trends: TrendAttachment[]) {
  return trends.map(item => 'report' in item
    ? { kind: 'report' as const, report: item.report, field: item.field, rows: item.rows, from_ms: item.from_ms, to_ms: item.to_ms }
    : { kind: 'page' as const, page: item.page });
}

export function originGroupCount(origins: (SelectionRef | TrendAttachment)[]) {
  return new Set(origins.map(ref => {
    if ('page' in ref) return 'page:' + ref.page.scope;
    if ('report' in ref) return 'report:' + ref.report.id + ':' + ref.report.version;
    return 'message:' + ref.message_id;
  })).size;
}

/** A page handoff is atomic, including when a second page adds to an already full draft. */
export function mergeTrends(current: ComposerDraft, items: TrendAttachment[]) {
  const unique = new Map(current.trends?.map(item => [item.key, item]));
  for (const item of items) unique.set(item.key, item);
  if (unique.size + (current.selections?.length ?? 0) > maxFollowups) return 'full';
  const trends = [...unique.values()];
  return exceedsSelectionBudget(trendRefs(trends)) ? 'large' : trends;
}

/** While send is pending, incoming page transfers wait. The reader may already be typing again. */
export function restoreDraft(current: ComposerDraft, submitted: ComposerDraft): ComposerDraft {
  return {
    ...submitted,
    text: current.text && current.text !== submitted.text ? [submitted.text, current.text].filter(Boolean).join('\n') : submitted.text,
    template: current.template ?? submitted.template,
  };
}
