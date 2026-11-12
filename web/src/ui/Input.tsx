import { useId, type ComponentProps, type ReactNode } from 'react';
import { cx } from './cx';

/** The single-line text field; `lg` is for the sign-in pages, where the form stands alone. Mark a failed value with `aria-invalid` (Field does this when it has an error). */
export function Input({ className, size = 'md', ...props }: Omit<ComponentProps<'input'>, 'size'> & { size?: 'md' | 'lg' }) {
  return (
    <input
      {...props}
      className={cx(
        'w-full rounded-lg border border-line-strong bg-bg text-fg motion-fast transition-colors placeholder:text-dim hover:border-dim focus-visible:border-accent-fg disabled:cursor-not-allowed disabled:opacity-60 aria-invalid:border-bad',
        size === 'lg' ? 'h-10 px-3 text-sm' : 'h-8 px-2.5 text-[13px]',
        className,
      )}
    />
  );
}

/** The multi-line text field, styled like `Input`. `editor` is the roomy variant for code and long text. */
export function Textarea({ className, editor, ...props }: ComponentProps<'textarea'> & { editor?: boolean }) {
  return (
    <textarea
      {...props}
      className={cx(
        'w-full rounded-lg border border-line-strong bg-bg text-[13px] text-fg motion-fast transition-colors placeholder:text-dim hover:border-dim focus-visible:border-accent-fg disabled:cursor-not-allowed disabled:opacity-60 aria-invalid:border-bad',
        editor ? 'resize-none px-4 py-3 font-mono leading-6' : 'px-2.5 py-1.5 leading-5',
        className,
      )}
    />
  );
}

type Control = { id: string; 'aria-describedby'?: string; 'aria-invalid'?: true };

/** A label, a control and a hint or an error. The control is rendered by the caller and gets the wiring spread on: `{control => <Input {...control} />}`. */
export function Field({ label, hint, error, children }: { label: ReactNode; hint?: ReactNode; error?: ReactNode; children: (control: Control) => ReactNode }) {
  const id = useId();
  const noteId = `${id}-note`;
  const note = error || hint;
  return (
    <div className="flex flex-col gap-1">
      <label htmlFor={id} className="text-[13px] font-medium">{label}</label>
      {children({ id, 'aria-describedby': note ? noteId : undefined, 'aria-invalid': error ? true : undefined })}
      {note && <p id={noteId} className={cx('text-xs leading-4', error ? 'text-bad' : 'text-dim')}>{note}</p>}
    </div>
  );
}
