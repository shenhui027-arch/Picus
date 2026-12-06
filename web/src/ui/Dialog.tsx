import * as Primitive from '@radix-ui/react-dialog';
import { X } from 'lucide-react';
import type { ComponentProps, ReactNode } from 'react';
import { useTranslation } from 'react-i18next';
import { Button } from './Button';
import { cx } from './cx';
import { Spinner } from './Spinner';

export const Dialog = Primitive.Root;
export const DialogTrigger = Primitive.Trigger;
export const DialogClose = Primitive.Close;

const widths = { sm: 'max-w-[400px]', md: 'max-w-[480px]', lg: 'max-w-[640px]', xl: 'max-w-[1040px]' };

/** The modal: dimmed backdrop, title, optional description and a close button. Buttons go in a `DialogFooter`. */
/** `align="top"` pins the dialog near the top for a form that grows as it is filled, so it does not re-center and jump. */
export function DialogContent({ title, description, size = 'md', align = 'center', children, ...props }: Omit<ComponentProps<typeof Primitive.Content>, 'title'> & { title: ReactNode; description?: ReactNode; size?: keyof typeof widths; align?: 'center' | 'top' }) {
  const { t } = useTranslation('ui');
  // Radix warns about a missing description unless the attribute is explicitly undefined.
  const describedBy = description ? {} : { 'aria-describedby': undefined };
  return (
    <Primitive.Portal>
      <Primitive.Overlay className="ui-overlay fixed inset-0 z-50 bg-black/60" />
      <Primitive.Content
        {...describedBy}
        // Focus starts on the control marked `data-autofocus` rather than on the close button.
        onOpenAutoFocus={event => {
          const marked = (event.currentTarget as HTMLElement).querySelector<HTMLElement>('[data-autofocus]');
          if (!marked) return;
          event.preventDefault();
          marked.focus({ preventScroll: true });
        }}
        {...props}
        className={cx('ui-pop fixed left-1/2 z-50 flex w-[calc(100vw-2rem)] -translate-x-1/2 flex-col', align === 'top' ? 'top-[8vh] max-h-[84vh]' : 'top-1/2 max-h-[calc(100vh-2rem)] -translate-y-1/2', ' gap-3 overflow-y-auto rounded-[10px] border border-line-strong bg-panel p-4 shadow-2xl shadow-black/60', widths[size])}
      >
        <div className="flex items-start gap-3">
          <div className="min-w-0 flex-1">
            <Primitive.Title className="text-sm font-semibold">{title}</Primitive.Title>
            {description && <Primitive.Description className="mt-1 text-[13px] leading-5 text-muted">{description}</Primitive.Description>}
          </div>
          <Primitive.Close aria-label={t('dialog.close')} className="motion-fast -mr-1 -mt-1 grid size-7 shrink-0 place-items-center rounded-md text-muted transition-colors hover:bg-panel-2 hover:text-fg">
            <X size={16} aria-hidden />
          </Primitive.Close>
        </div>
        {children}
      </Primitive.Content>
    </Primitive.Portal>
  );
}

export function DialogFooter({ children }: { children: ReactNode }) {
  // Sticky, so a long dialog that scrolls keeps its buttons in view.
  return <div className="sticky -bottom-4 z-10 -mx-4 -mb-4 flex justify-end gap-2 bg-panel px-4 pb-4 pt-1">{children}</div>;
}

/**
 * A yes/no before something that cannot be taken back: the consequence is the description. The
 * confirm button is `danger` unless `tone="primary"` (a reversible but noticeable change).
 */
export function ConfirmDialog({ open, onOpenChange, title, children, confirm, pending, disabled, tone = 'danger', error, onConfirm }: {
  open: boolean;
  onOpenChange: (open: boolean) => void;
  title: string;
  children?: ReactNode;
  confirm: string;
  pending?: boolean;
  /** The confirm button stays off without a spinner: what it would act on is not known (the error says why). */
  disabled?: boolean;
  tone?: 'danger' | 'primary';
  error?: string;
  onConfirm: () => void;
}) {
  const { t } = useTranslation('ui');
  return (
    <Primitive.Root open={open} onOpenChange={onOpenChange}>
      <DialogContent size="sm" title={title} description={children}>
        {error && <p role="alert" className="ui-reveal m-0 text-[13px] text-bad">{error}</p>}
        <DialogFooter>
          <Button data-autofocus onClick={() => onOpenChange(false)}>{t('dialog.cancel')}</Button>
          <Button variant={tone} disabled={pending || disabled} onClick={onConfirm}>
            {pending && <Spinner />}
            {confirm}
          </Button>
        </DialogFooter>
      </DialogContent>
    </Primitive.Root>
  );
}
