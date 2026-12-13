import * as Primitive from '@radix-ui/react-dialog';
import { X } from 'lucide-react';
import { useState, type ReactNode } from 'react';
import { useTranslation } from 'react-i18next';
import { cx } from './cx';
import { useFocusReturn } from './useFocusReturn';

interface DrawerProps {
  /** Opening and closing animate; keep the drawer mounted and flip this (see `useKept` for its content). */
  open: boolean;
  /** Escape, the backdrop and the close button ask for this; the parent then sets `open` to false. */
  onClose: () => void;
  title: ReactNode;
  /** A line under the title: tags, status. */
  meta?: ReactNode;
  /** Buttons on the right of the title row. */
  actions?: ReactNode;
  /** A bar under the scrolling body, for the form's buttons. */
  footer?: ReactNode;
  /** A width class, such as `w-[640px]`. */
  width?: string;
  children: ReactNode;
}

/**
 * A side drawer: the same Radix Dialog primitive as `Dialog` (focus trap, Escape, scroll lock, focus
 * return), laid out as a panel that slides in from the right. Mark the field to focus on open with
 * `data-autofocus`; otherwise the panel itself takes focus rather than the close button.
 */
export function Drawer({ open, onClose, title, meta, actions, footer, width = 'w-[min(640px,100vw)]', children }: DrawerProps) {
  const { t } = useTranslation('ui');
  const focus = useFocusReturn();
  return (
    <Primitive.Root open={open} onOpenChange={next => { if (!next) onClose(); }}>
      <Primitive.Portal>
        {/* One layer below dialogs (z-50), so a confirmation opened from a drawer is never under it. */}
        <Primitive.Overlay className="ui-overlay fixed inset-0 z-40 bg-scrim" />
        <Primitive.Content
          aria-describedby={undefined}
          data-quiet-focus
          onCloseAutoFocus={focus.restore}
          onOpenAutoFocus={event => {
            focus.remember();
            const panel = event.currentTarget as HTMLElement;
            event.preventDefault();
            (panel.querySelector<HTMLElement>('[data-autofocus]') ?? panel).focus({ preventScroll: true });
          }}
          // The panel takes focus only so that Tab starts inside it; it is not a control, so it gets no ring.
          className={cx('ui-drawer fixed inset-y-0 right-0 z-40 flex h-dvh max-w-[100vw] flex-col border-l border-line bg-panel text-fg shadow-modal outline-none', width)}
        >
          <header className="flex shrink-0 flex-wrap items-start gap-x-3 gap-y-2 border-b border-line px-4 py-3 sm:px-5 sm:py-[18px]">
            <div className="flex min-w-0 flex-1 flex-col gap-1.5">
              <Primitive.Title className="ui-dialog-title">{title}</Primitive.Title>
              {meta}
            </div>
            {actions && <div className="flex max-w-full flex-wrap items-center gap-1.5 max-sm:order-last max-sm:w-full">{actions}</div>}
            <Primitive.Close
              aria-label={t('dialog.close')}
              className="ui-dismiss -mr-1 -mt-0.5"
            >
              <X size={16} aria-hidden />
            </Primitive.Close>
          </header>
          <div data-drawer-body className="min-h-0 flex-1 overflow-y-auto overscroll-contain scroll-py-4">{children}</div>
          {footer && <footer className="flex shrink-0 flex-wrap items-center gap-2 border-t border-line px-4 py-3.5 sm:px-5">{footer}</footer>}
        </Primitive.Content>
      </Primitive.Portal>
    </Primitive.Root>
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
