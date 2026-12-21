import { useLayoutEffect, useRef, useState, type KeyboardEvent, type MouseEvent } from 'react';
import { bindRangeGesture } from '../ui/rangeGesture';
import { rowRange, selectedRows, tableSelectionLimit } from './tableRows';

interface RowSelection {
  scope?: string;
  order: number[];
  shown: number[];
  selected: number[];
  whole?: boolean;
  limit?: number;
  replace?: boolean;
  commit: (ids: number[]) => void;
}

const control = 'a,button:not([role="checkbox"]),input,select,textarea,[contenteditable],[data-row-action]';

export function clickedRow(event: MouseEvent<HTMLTableRowElement>) {
  const target = event.target;
  if (event.defaultPrevented || !(target instanceof Element) || !event.currentTarget.contains(target)
    || target.closest(control + ',button,[role="button"]')) return false;
  const range = window.getSelection();
  return !range || range.isCollapsed || !range.containsNode(event.currentTarget, true);
}

/** Display order governs gesture geometry. Draft coordinates always use the original rows. */
export function useTableSelection({ scope, order, shown, selected, whole, limit = tableSelectionLimit, replace, commit }: RowSelection) {
  const body = useRef<HTMLTableSectionElement>(null);
  const anchor = useRef<number | null>(null);
  const [preview, setPreview] = useState<number[]>();
  const [overflow, setOverflow] = useState(false);
  function apply(ids: number[] | null) {
    setOverflow(ids === null);
    if (!ids || (!whole && ids.length === selected.length && ids.every((id, i) => id === selected[i]))) return;
    commit(ids);
  }
  const finish = useRef(apply);
  useLayoutEffect(() => { finish.current = apply; });
  useLayoutEffect(() => { anchor.current = null; }, [scope]);

  function choose(index: number, shift: boolean) {
    if (!scope) return;
    const start = anchor.current;
    if (shift && start != null && selected.includes(start) && order.includes(start)) {
      apply(rowRange(order, selected, start, index, false, limit));
      return;
    }
    anchor.current = index;
    if (replace && !shift && !selected.includes(index)) apply([index]);
    else if (!selected.includes(index) && selected.length >= limit) apply(null);
    else apply(selectedRows(selected, index, limit));
  }

  // Changes of page, order, selection or source cancel a gesture instead of rebasing it on new rows.
  const page = shown.join(','), revision = selected.join(',');
  useLayoutEffect(() => {
    const host = body.current;
    setPreview(undefined);
    setOverflow(false);
    if (!scope || !host || !shown.length) return;
    return bindRangeGesture(host, event => {
      const target = event.target;
      if (!(target instanceof Element) || target.closest(control)) return;
      const row = target.closest('tr');
      if (!row || row.parentElement !== host) return;
      const start = shown[row.sectionRowIndex];
      if (start == null) return;
      const remove = selected.includes(start);
      const previous = replace && !event.shiftKey && !remove ? [] : selected;
      let last = start;
      let next: number[] | null | undefined;
      return {
        move(e) {
          // Horizontal drags stay native, so values can still be copied.
          const rows = host.rows;
          let low = 0, high = rows.length - 1;
          while (low < high) {
            const mid = (low + high) >>> 1;
            if (e.clientY < rows[mid].getBoundingClientRect().bottom) high = mid;
            else low = mid + 1;
          }
          const index = shown[low];
          if (index != null && index !== last) {
            last = index;
            next = rowRange(order, previous, start, index, remove, limit);
            setPreview(next ?? selected);
          }
          return next !== undefined;
        },
        finish(event) {
          setPreview(undefined);
          if (!event || next === undefined) return;
          anchor.current = start;
          finish.current(next);
        },
      };
    });
  }, [scope, order, page, revision, whole, replace, limit]);

  function cancel(event: MouseEvent) {
    const target = event.target;
    if (!scope || !event.altKey || (!selected.length && !whole) || !(target instanceof Element) ||
      !event.currentTarget.contains(target) || target.closest(control)) return;
    event.preventDefault();
    event.stopPropagation();
    const row = target.closest('tr');
    if (row && row.parentElement === body.current && !whole) {
      const index = shown[row.sectionRowIndex];
      if (selected.includes(index)) apply(selectedRows(selected, index, limit));
    } else apply([]);
  }

  function keyDown(event: KeyboardEvent) {
    const target = event.target;
    if (!scope || event.defaultPrevented || !(target instanceof Element) ||
      !event.currentTarget.contains(target) || target.closest(control)) return;
    if (event.key === 'Escape' && (whole || selected.length)) {
      event.preventDefault();
      event.stopPropagation();
      apply([]);
      return;
    }
    const row = target.closest('tr');
    if (!row || !body.current || row.parentElement !== body.current || event.altKey || event.ctrlKey || event.metaKey) return;
    const i = row.sectionRowIndex;
    if (event.key === 'Enter' || event.key === ' ') {
      event.preventDefault();
      event.stopPropagation();
      if (!event.repeat) choose(shown[i], event.shiftKey);
      return;
    }
    const next = event.key === 'ArrowUp' ? i - 1 : event.key === 'ArrowDown' ? i + 1 :
      event.key === 'Home' ? 0 : event.key === 'End' ? shown.length - 1 : undefined;
    if (next === undefined || next < 0 || next >= shown.length) return;
    event.preventDefault();
    event.stopPropagation();
    const other = body.current.rows[next];
    (other.querySelector<HTMLElement>('[role="checkbox"]:enabled') ?? other).focus();
    if (event.shiftKey) {
      const start = anchor.current;
      if (start == null || !selected.includes(start) || !order.includes(start)) anchor.current = shown[i];
      apply(rowRange(order, selected, anchor.current!, shown[next], false, limit));
    }
  }

  return { body, preview, overflow, choose, cancel, keyDown };
}
