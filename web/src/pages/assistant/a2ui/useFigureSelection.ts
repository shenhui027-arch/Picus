import { useRef } from 'react';
import { useTranslation } from 'react-i18next';
import { formatClock, formatDateTime } from '../../../lib/format';
import { useA2uiReply } from './context';
import type { FollowupField } from './followup';
import { useSource } from './source';
import { rowRange, selectedRows, tableSelectionLimit } from './tableRows';

/** Selection is scoped to a saved reply, step and original component, never its renderer id. */
export function useFigureSelection(componentId: string, label: string, field?: FollowupField, order?: number[],
  describe?: (index: number) => string | undefined) {
  const source = useSource(componentId);
  const { messageId, selections, onSelect, timezone } = useA2uiReply();
  const { t } = useTranslation('assistant');
  const anchor = useRef<number | null>(null);
  const enabled = !!(source && messageId && onSelect);
  const own = enabled ? selections?.filter(({ ref }) => ref.message_id === messageId &&
    ref.component_id === source?.component_id && ref.step_id === source?.step_id) ?? [] : [];
  const full = own.find(({ ref }) => ref.kind === 'component' && !ref.field);
  const items = field ? own.find(({ ref }) => ref.field === field) : undefined;
  const indices = items?.ref.rows ?? [];
  const periods = own.filter(({ ref }) => ref.kind === 'chart');
  const ranges: [number, number][] = periods.flatMap(({ ref }) =>
    ref.from_ms != null && ref.to_ms != null ? [[ref.from_ms, ref.to_ms]] : []);
  const range = ranges.at(-1);
  const base = source && messageId ? { ...source, message_id: messageId } : undefined;
  function clear() {
    if (own.length) onSelect?.(null, own.map(item => item.ref));
  }
  function setIndices(next: number[], detail?: string) {
    if (!base || !field || !onSelect || next.length > tableSelectionLimit) return;
    if (!next.length) {
      if (items) onSelect(null, items.ref);
      return;
    }
    const rows = [...new Set(next)].sort((a, b) => a - b);
    onSelect({
      ref: { ...base, kind: 'component', field, rows }, label,
      detail: detail ?? (rows.length <= 2 && describe && rows.map(describe).filter(Boolean).join(' / ')
        || t('a2ui.figure.selected', { count: rows.length })),
    }, items?.ref ?? full?.ref);
  }
  function selectIndices(next: number[]) {
    setIndices([...new Set([...indices, ...next])]);
  }
  function toggle(index?: number, shift = false) {
    if (!base || !onSelect) return;
    if (index === undefined || !field) {
      if (full) return clear();
      onSelect({ ref: { ...base, kind: 'component' }, label }, own.map(item => item.ref));
      return;
    }
    const start = anchor.current;
    if (shift && start != null && indices.includes(start)) {
      if (order) {
        const next = rowRange(order, indices, start, index);
        if (next) setIndices(next);
      } else if (Math.abs(start - index) < tableSelectionLimit) {
        selectIndices(Array.from({ length: Math.abs(start - index) + 1 }, (_, i) => Math.min(index, start) + i));
      }
      return;
    }
    anchor.current = index;
    setIndices(selectedRows(indices, index));
  }
  function selectTime(from: number, to: number, append = false) {
    if (!base || !onSelect) return;
    const from_ms = Math.min(from, to), to_ms = Math.max(from, to);
    const date = (at: number) => formatDateTime(at, timezone, { dateStyle: 'short' });
    const end = date(from_ms) === date(to_ms) ? formatClock(to_ms, timezone) : formatClock(to_ms, timezone, true);
    const detail = formatClock(from_ms, timezone, true) + (from_ms === to_ms ? '' : ' – ' + end);
    onSelect({ ref: { ...base, kind: 'chart', from_ms, to_ms }, label, detail },
      full?.ref ?? (append ? undefined : periods.at(-1)?.ref));
  }
  return { enabled, whole: !!full, active: own.length > 0, indices, toggle, clear, selectTime, range, ranges,
    setIndices, selectIndices };
}
