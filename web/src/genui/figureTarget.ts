import { useLayoutEffect, useRef, useState, type KeyboardEvent, type MouseEvent } from 'react';
import { bindRangeGesture } from '../ui/rangeGesture';
import { rowRange } from './tableRows';
import { useFigureSelection } from './useFigureSelection';
import './figureTarget.css';

type Choice = ReturnType<typeof useFigureSelection>;

const controls = 'a,button,input,textarea,select,summary,[contenteditable],a2ui-basic-button';

function fromControl(event: MouseEvent | KeyboardEvent) {
  const target = event.target;
  return !(target instanceof Element) || !event.currentTarget.contains(target)
    || !!target.closest(controls)
    || target.closest('[data-figure-target]') !== event.currentTarget;
}

/** Only the innermost selectable surface handles a click. Never intercept an existing control. */
export function figureTarget(choice: Choice, index?: number, group = false) {
  if (!choice.enabled) return;
  const selected = index === undefined ? choice.whole : choice.indices.includes(index);
  return {
    'data-figure-target': index ?? 'whole',
    'data-figure-picked': selected || undefined,
    role: group ? 'group' : 'button',
    tabIndex: 0,
    'aria-pressed': group ? undefined : selected,
    onMouseDown(event: MouseEvent) {
      if (event.shiftKey && event.button === 0 && !fromControl(event)) event.preventDefault();
    },
    onClick(event: MouseEvent) {
      if (event.defaultPrevented || fromControl(event)) return;
      const range = window.getSelection();
      if (range && !range.isCollapsed && range.containsNode(event.currentTarget, true)) return;
      event.stopPropagation();
      choice.toggle(index, event.shiftKey);
    },
    onKeyDown(event: KeyboardEvent) {
      if (event.defaultPrevented || event.target !== event.currentTarget || fromControl(event)) return;
      if (event.key === 'Escape' && choice.active) {
        event.preventDefault();
        event.stopPropagation();
        choice.clear();
        return;
      }
      if (event.key !== 'Enter' && event.key !== ' ') return;
      event.preventDefault();
      event.stopPropagation();
      if (!event.repeat) choice.toggle(index, event.shiftKey);
    },
    onContextMenu(event: MouseEvent) {
      if (!event.altKey || !choice.active || fromControl(event)) return;
      event.preventDefault();
      event.stopPropagation();
      if (index === undefined || choice.whole) choice.clear();
      else if (selected) choice.toggle(index);
    },
  };
}

/** Vertical list gestures use display order, while the draft always addresses saved indices. */
export function useFigureRows(componentId: string, label: string, field: 'items' | 'series', order: number[]) {
  const choice = useFigureSelection(componentId, label, field, order);
  const host = useRef<HTMLElement | null>(null);
  const [preview, setPreview] = useState<number[]>();
  const dragged = useRef(false);
  useLayoutEffect(() => {
    const list = host.current;
    if (!choice.enabled || !list) return;
    return bindRangeGesture(list, event => {
      dragged.current = false;
      const target = event.target;
      if (!(target instanceof Element) || target.closest(controls)) return;
      const row = target.closest<HTMLElement>('[data-figure-target]');
      if (!row || row === list) return;
      const start = Number(row.dataset.figureTarget);
      const remove = choice.indices.includes(start);
      const rows = Array.from(list.querySelectorAll<HTMLElement>('[data-figure-target]'));
      let end = start;
      let next: number[] | null | undefined;
      return {
        move(e) {
          const hit = rows.find(item => item.getBoundingClientRect().bottom > e.clientY) ?? rows.at(-1);
          const id = Number(hit?.dataset.figureTarget);
          if (end !== id) {
            end = id;
            next = rowRange(order, choice.indices, start, end, remove);
            setPreview(next ?? choice.indices);
          }
          return next !== undefined;
        },
        finish(e) {
          setPreview(undefined);
          dragged.current = next !== undefined;
          if (e && next) choice.setIndices(next);
        },
      };
    });
  }, [componentId, field, choice.enabled, choice.whole, choice.indices.join(), order.join()]);
  return {
    frame: {
      ...figureTarget(choice, undefined, true),
      'data-figure-dragging': preview ? true : undefined,
      ref: (node: HTMLElement | null) => { host.current = node; },
      onClickCapture(event: MouseEvent) {
        if (dragged.current && event.detail) {
          event.preventDefault();
          event.stopPropagation();
          dragged.current = false;
        }
      },
    },
    row(index: number) {
      const hit = figureTarget(preview ? { ...choice, indices: preview } : choice, index);
      return hit && { ...hit, 'data-figure-row': true };
    },
  };
}
