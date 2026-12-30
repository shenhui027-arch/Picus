import { useLayoutEffect, useState, type RefObject } from 'react';

/** Use the panel's laid-out width, unaffected by the slide animation or a collapsing dock column. */
export function useAssistantModal(panel: RefObject<HTMLElement | null>, open: boolean) {
  const [coversPage, setCoversPage] = useState(false);
  useLayoutEffect(() => {
    const drawer = panel.current;
    if (!open || !drawer) {
      setCoversPage(false);
      return;
    }
    const viewport = document.documentElement;
    const measure = () => setCoversPage(drawer.offsetWidth >= viewport.clientWidth);
    measure();
    const observer = new ResizeObserver(measure);
    observer.observe(drawer, { box: 'border-box' });
    observer.observe(viewport);
    return () => observer.disconnect();
  }, [open, panel]);
  return open && coversPage;
}

/** Recover a removed focus target without observing streaming changes in the whole chat. */
export function keepAssistantFocus(panel: HTMLElement) {
  let focused: Element | null;
  const observer = new MutationObserver(() => {
    if (panel.contains(focused)) return;
    observer.disconnect();
    if (document.activeElement === document.body && !panel.closest('[inert], [aria-hidden="true"]')) {
      panel.focus({ preventScroll: true });
    }
  });
  function followFocus() {
    observer.disconnect();
    focused = document.activeElement;
    if (!focused || focused === panel || !panel.contains(focused)) return;
    // The control or any wrapper around it can unmount. Only watch those direct parent links.
    for (let parent = focused.parentElement; parent; parent = parent.parentElement) {
      observer.observe(parent, { childList: true });
      if (parent === panel) break;
    }
  }
  followFocus();
  document.addEventListener('focusin', followFocus, true);
  return () => {
    observer.disconnect();
    document.removeEventListener('focusin', followFocus, true);
  };
}

function tabbable(element: HTMLElement) {
  return element.tabIndex >= 0 && !element.matches(':disabled') && !element.closest('[inert]')
    && element.checkVisibility({ visibilityProperty: true });
}

/** Only wrap the two edges. Portalled dialogs and menus handle their own keys. */
export function assistantKey(event: KeyboardEvent, panel: HTMLElement, modal: boolean, close: () => void) {
  if (event.defaultPrevented || event.isComposing || event.keyCode === 229) return;
  const target = event.target as Node | null;
  // A removed control (e.g. the loading fallback) can temporarily leave focus on the body.
  if (!panel.contains(target) && !(modal && target === document.body)) return;
  if (event.key === 'Escape') {
    event.preventDefault();
    close();
    return;
  }
  if (!modal || event.key !== 'Tab' || event.altKey || event.ctrlKey || event.metaKey) return;
  const controls = Array.from(panel.querySelectorAll<HTMLElement>('a[href], button, input, textarea, select, summary, [tabindex], [contenteditable]'));
  const first = controls.find(tabbable);
  const last = controls.reverse().find(tabbable);
  if (target !== panel && target !== document.body && target !== (event.shiftKey ? first : last)) return;
  event.preventDefault();
  ((event.shiftKey ? last : first) ?? panel).focus();
}
