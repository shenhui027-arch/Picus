/** Keep the draft unchanged until release. Normal clicks and text selection remain native
 * until the surface recognizes a drag. Both charts and tables use the same cancellation rules. */
export function bindRangeGesture(host: HTMLElement, start: (event: PointerEvent) => {
  move: (event: PointerEvent) => boolean;
  finish: (event: PointerEvent | null) => void;
} | undefined, horizontalTouch = false) {
  let active: AbortController | undefined;
  function down(event: PointerEvent) {
    const touch = event.pointerType === 'touch';
    if (!event.isPrimary || event.button !== 0 || (touch && !horizontalTouch) || active) return;
    const gesture = start(event);
    if (!gesture) return;
    const id = event.pointerId;
    let choosingAxis = touch;
    active = new AbortController();
    const options = { signal: active.signal, capture: true };
    const end = (up: PointerEvent | null) => {
      active?.abort();
      active = undefined;
      gesture.finish(up);
    };
    const cancel = () => end(null);
    document.addEventListener('pointermove', e => {
      if (e.pointerId !== id) return;
      if (!(e.buttons & 1)) return cancel();
      // A short tap stays a click. Leave vertical movement to the native scroll container.
      if (choosingAxis) {
        const dx = Math.abs(e.clientX - event.clientX);
        const dy = Math.abs(e.clientY - event.clientY);
        if (Math.max(dx, dy) < 8) return;
        if (dy >= dx) return cancel();
        choosingAxis = false;
      }
      if (gesture.move(e) && !host.hasPointerCapture(id)) {
        host.setPointerCapture(id);
        const selection = window.getSelection();
        if (selection?.anchorNode && host.contains(selection.anchorNode)) selection.removeAllRanges();
      }
    }, options);
    document.addEventListener('pointerup', e => {
      if (e.pointerId === id) end(e.button === 0 ? e : null);
    }, options);
    document.addEventListener('pointercancel', e => { if (e.pointerId === id) cancel(); }, options);
    document.addEventListener('keydown', e => {
      if (e.key !== 'Escape') return;
      e.preventDefault();
      e.stopPropagation();
      cancel();
    }, options);
    document.addEventListener('contextmenu', e => {
      if (!e.altKey) return;
      e.preventDefault();
      e.stopPropagation();
      cancel();
    }, options);
    // Moving focus from the composer to the chart blurs a child during pointerdown.
    window.addEventListener('blur', cancel, { signal: active.signal });
  }
  host.addEventListener('pointerdown', down);
  return () => {
    active?.abort();
    host.removeEventListener('pointerdown', down);
  };
}
