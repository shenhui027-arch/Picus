import { X } from 'lucide-react';
import { useEffect, useId, useRef, useState, type ReactNode } from 'react';

/*
 * Motion: the duration and easing tokens are read from styles.css when they exist, with these fallbacks.
 * Entering is a little slower (and decelerates) than leaving (which accelerates), so a panel arrives
 * softly and gets out of the way quickly.
 */
const enter = 'data-[state=open]:duration-[var(--motion-duration-slow,260ms)] data-[state=open]:ease-[var(--motion-ease-out,cubic-bezier(0.2,0,0,1))]';
const leave = 'duration-[var(--motion-duration-base,180ms)] ease-[var(--motion-ease-in,cubic-bezier(0.4,0,1,1))]';
const backdrop = [
  'backdrop:bg-black/55 backdrop:transition-opacity',
  'backdrop:duration-[var(--motion-duration-base,180ms)] backdrop:ease-[var(--motion-ease-out,cubic-bezier(0.2,0,0,1))]',
  'data-[state=closed]:backdrop:opacity-0',
].join(' ');

const placements = {
  // Slides in from the right edge; with reduced motion it only fades.
  right: [
    'inset-y-0 right-0 left-auto m-0 h-dvh max-h-dvh max-w-[100vw] border-l border-line shadow-[-24px_0_48px_-12px_rgb(0_0_0/0.5)]',
    'transition-[translate,opacity] data-[state=closed]:translate-x-full',
    'data-[state=closed]:motion-reduce:translate-x-0 data-[state=closed]:motion-reduce:opacity-0',
  ].join(' '),
  // Rises and scales up a touch from the middle; with reduced motion it only fades.
  center: [
    'm-auto max-h-[calc(100dvh-48px)] max-w-[calc(100vw-32px)] rounded-xl border border-line shadow-[0_24px_64px_-12px_rgb(0_0_0/0.6)]',
    'transition-[translate,scale,opacity] data-[state=closed]:translate-y-2 data-[state=closed]:scale-[0.98] data-[state=closed]:opacity-0',
    'data-[state=closed]:motion-reduce:translate-y-0 data-[state=closed]:motion-reduce:scale-100',
  ].join(' '),
};

/** The longest of an element's transition durations, in milliseconds (0 when nothing transitions). */
function transitionMs(element: Element): number {
  const style = getComputedStyle(element);
  const seconds = (list: string) => list.split(',').map(part => (part.trim().endsWith('ms') ? parseFloat(part) / 1000 : parseFloat(part)) || 0);
  const durations = seconds(style.transitionDuration);
  const delays = seconds(style.transitionDelay);
  return Math.max(0, ...durations.map((duration, index) => (duration + (delays[index] ?? 0)) * 1000));
}

export interface DrawerProps {
  /** Opening and closing animate; keep the drawer mounted and flip this (see `useKept` for its content). */
  open: boolean;
  /** Escape, the backdrop and the close button ask for this; the parent then sets `open` to false. */
  onClose: () => void;
  title: ReactNode;
  /** Accessible name of the close button. */
  closeLabel: string;
  /** A line under the title: tags, status. */
  meta?: ReactNode;
  /** Buttons on the right of the title row. */
  actions?: ReactNode;
  /** A bar under the scrolling body, for the form's buttons. */
  footer?: ReactNode;
  placement?: keyof typeof placements;
  /** A width class, such as `w-[640px]`. */
  width?: string;
  children: ReactNode;
}

/**
 * A side drawer (or, with `placement="center"`, a dialog) on the native modal `<dialog>`, which brings
 * the top layer, the focus trap, Escape and focus return. The open and close are animated by switching
 * `data-state` around `showModal()` / `close()`. Mark the field to focus on open with `data-autofocus`.
 */
export function Drawer({ open, onClose, title, closeLabel, meta, actions, footer, placement = 'right', width, children }: DrawerProps) {
  const ref = useRef<HTMLDialogElement>(null);
  const titleId = useId();
  const wanted = useRef(open);
  const pressedOnBackdrop = useRef(false);
  const close = useRef(onClose);
  useEffect(() => {
    close.current = onClose;
  });

  useEffect(() => {
    const dialog = ref.current;
    if (!dialog) return;
    wanted.current = open;
    if (open) {
      if (!dialog.open) {
        dialog.dataset.state = 'closed';
        dialog.showModal();
        // Focus the field marked `data-autofocus`, or else the panel itself, rather than the first button (the close).
        const target = dialog.querySelector<HTMLElement>('[data-autofocus]') ?? dialog;
        target.focus({ preventScroll: true });
        // Resolve the closed styles first, so the switch below is a transition and not a jump.
        void dialog.getBoundingClientRect();
      }
      dialog.dataset.state = 'open';
      return;
    }
    if (!dialog.open) return;
    dialog.dataset.state = 'closed';
    const timer = window.setTimeout(() => {
      if (!wanted.current) dialog.close();
    }, transitionMs(dialog));
    return () => window.clearTimeout(timer);
  }, [open]);

  return (
    <dialog
      ref={ref}
      aria-labelledby={titleId}
      tabIndex={-1}
      // The panel takes focus only so that Tab starts inside it; it is not a control, so no focus ring (an inline style beats the global :focus-visible rule).
      style={{ outline: 'none' }}
      onCancel={event => {
        event.preventDefault();
        close.current();
      }}
      // Closed by the browser itself (a second Escape can force it): tell the parent.
      onClose={() => {
        if (wanted.current) close.current();
      }}
      onMouseDown={event => {
        pressedOnBackdrop.current = event.target === event.currentTarget;
      }}
      onClick={event => {
        if (pressedOnBackdrop.current && event.target === event.currentTarget) close.current();
      }}
      className={`fixed overflow-hidden bg-panel p-0 text-fg ${placements[placement]} ${leave} ${enter} ${backdrop} ${width ?? (placement === 'right' ? 'w-[min(640px,100vw)]' : 'w-[560px]')}`}
    >
      <div className={`flex flex-col ${placement === 'right' ? 'h-full' : 'max-h-[inherit]'}`}>
        <header className="flex shrink-0 items-start gap-3 border-b border-panel-2 px-5 py-4">
          <div className="flex min-w-0 flex-1 flex-col gap-1.5">
            <h2 id={titleId} className="break-words text-base font-semibold leading-6">{title}</h2>
            {meta}
          </div>
          {actions && <div className="flex shrink-0 items-center gap-1.5">{actions}</div>}
          <button
            type="button" aria-label={closeLabel} title={closeLabel} onClick={() => close.current()}
            className="-mr-1.5 inline-flex size-8 shrink-0 items-center justify-center rounded-lg text-muted transition-[background-color,color,scale] duration-150 hover:bg-panel-2 hover:text-fg active:scale-95"
          >
            <X size={16} aria-hidden />
          </button>
        </header>
        <div data-drawer-body className="min-h-0 flex-1 overflow-y-auto overscroll-contain">{children}</div>
        {footer && <footer className="flex shrink-0 items-center gap-2 border-t border-panel-2 px-5 py-3">{footer}</footer>}
      </div>
    </dialog>
  );
}

/**
 * The last non-null value: the content a drawer keeps showing while it slides out after its
 * subject was cleared.
 */
export function useKept<T>(value: T | null | undefined): T | null {
  const [kept, setKept] = useState<T | null>(value ?? null);
  if (value != null && value !== kept) setKept(value);
  return value ?? kept;
}
