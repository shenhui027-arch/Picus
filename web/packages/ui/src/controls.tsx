import { useId, type ComponentProps, type KeyboardEvent, type ReactNode } from 'react';
import { cx } from './cx.js';

export type ControlSize = 'sm' | 'md' | 'lg';
export type ButtonLook = {
  variant?: 'primary' | 'secondary' | 'ghost' | 'success' | 'danger';
  size?: ControlSize;
};

/** Apply the same visual treatment to a navigation link, preserving its link semantics. */
export function buttonClass({ variant = 'secondary', size = 'md' }: ButtonLook = {}) {
  return cx('picus-button', `picus-button--${variant}`, `picus-control--${size}`);
}

export type ButtonProps = ComponentProps<'button'> & ButtonLook & { loading?: boolean };

export function Button({ variant, size, loading, disabled, className, ...props }: ButtonProps) {
  return (
    <button
      type="button"
      {...props}
      disabled={loading || disabled}
      aria-busy={loading || props['aria-busy']}
      className={cx(buttonClass({ variant, size }), loading && 'picus-button--loading', className)}
    />
  );
}

export type IconButtonProps = Omit<ButtonProps, 'variant'> & {
  label: string;
  tone?: 'danger';
  tooltip?: boolean;
};

/** The label is also the native title unless the caller supplies a custom tooltip. */
export function IconButton({ label, tone, size = 'sm', tooltip = true, className, children, ...props }: IconButtonProps) {
  return (
    <Button
      variant="ghost"
      size={size}
      title={tooltip ? label : undefined}
      {...props}
      aria-label={label}
      className={cx('picus-icon-button', tone === 'danger' && 'picus-icon-button--danger', className)}
    >
      {props.loading ? null : children}
    </Button>
  );
}

export type InputProps = Omit<ComponentProps<'input'>, 'size'> & { size?: ControlSize };

export function Input({ className, size = 'md', ...props }: InputProps) {
  return <input {...props} className={cx('picus-input', `picus-control--${size}`, className)} />;
}

export type TextareaProps = ComponentProps<'textarea'> & { editor?: boolean };

export function Textarea({ className, editor, ...props }: TextareaProps) {
  return <textarea {...props} className={cx('picus-textarea', editor && 'picus-textarea--editor', className)} />;
}

export type FieldControl = { id: string; 'aria-describedby'?: string; 'aria-invalid'?: true };
export type FieldProps = Omit<ComponentProps<'div'>, 'children'> & {
  /** The id of the labelled control. A unique id is generated when omitted. */
  id?: string;
  label: ReactNode;
  hint?: ReactNode;
  error?: ReactNode;
  children: (control: FieldControl) => ReactNode;
};

/** Spread the provided props onto the labelled control. An error replaces its hint. */
export function Field({ id, label, hint, error, children, className, ...props }: FieldProps) {
  const generated = useId();
  const controlId = id ?? generated;
  const note = error || hint;
  const noteId = note ? `${controlId}-note` : undefined;
  return (
    <div {...props} className={cx('picus-field', className)}>
      <label htmlFor={controlId} className="picus-field__label">{label}</label>
      {children({ id: controlId, 'aria-describedby': noteId, 'aria-invalid': error ? true : undefined })}
      {noteId && <div key={error ? 'error' : 'hint'} id={noteId} role={error ? 'alert' : undefined} className="picus-field__note">{note}</div>}
    </div>
  );
}

export type SwitchProps = Omit<ComponentProps<'input'>, 'type' | 'role' | 'children'> & {
  onCheckedChange?: (checked: boolean) => void;
};

/** A native checkbox, so form submission, reset and keyboard activation work without a hidden input. */
export function Switch({ className, onCheckedChange, onChange, ...props }: SwitchProps) {
  return (
    <input
      {...props}
      type="checkbox"
      role="switch"
      className={cx('picus-switch', className)}
      onChange={event => {
        onChange?.(event);
        onCheckedChange?.(event.currentTarget.checked);
      }}
    />
  );
}

export type SegmentedOption<T extends string> = { value: T; label: ReactNode; disabled?: boolean };
export type SegmentedProps<T extends string> = Omit<ComponentProps<'div'>, 'children' | 'onChange'> & {
  value: T;
  options: readonly SegmentedOption<T>[];
  onChange: (value: T) => void;
  label: string;
  disabled?: boolean;
};

function moveSelection(event: KeyboardEvent<HTMLButtonElement>) {
  const { key, currentTarget, altKey, ctrlKey, metaKey, shiftKey } = event;
  if (altKey || ctrlKey || metaKey || shiftKey) return;
  const step = key === 'ArrowRight' || key === 'ArrowDown' ? 1
    : key === 'ArrowLeft' || key === 'ArrowUp' ? -1 : 0;
  if (!step && key !== 'Home' && key !== 'End') return;
  event.preventDefault();
  const radios = Array.from(currentTarget.parentElement!.querySelectorAll<HTMLButtonElement>(':scope > [role="radio"]:enabled'));
  const reverse = (key === 'ArrowLeft' || key === 'ArrowRight') && currentTarget.matches(':dir(rtl)');
  const index = key === 'Home' ? 0 : key === 'End' ? radios.length - 1
    : (radios.indexOf(currentTarget) + (reverse ? -step : step) + radios.length) % radios.length;
  const target = radios[index];
  if (target !== currentTarget) {
    target.focus();
    target.click();
  }
}

/** A single tab stop. Arrow keys wrap and skip unavailable choices. */
export function Segmented<T extends string>({
  label, value, options, onChange, disabled, className, ...props
}: SegmentedProps<T>) {
  const selected = options.findIndex(option => option.value === value);
  const tabStop = selected >= 0 && !options[selected].disabled ? selected : options.findIndex(option => !option.disabled);
  return (
    <div
      {...props}
      role="radiogroup"
      aria-label={label}
      aria-disabled={disabled}
      className={cx('picus-segmented', className)}
    >
      <div className="picus-segmented__track">
        {selected >= 0 && (
          <span
            aria-hidden
            className="picus-segmented__indicator"
            style={{ width: `${100 / options.length}%`, insetInlineStart: `${selected * 100 / options.length}%` }}
          />
        )}
        {options.map((option, index) => (
          <button
            key={option.value}
            type="button"
            role="radio"
            aria-checked={selected === index}
            tabIndex={!disabled && tabStop === index ? 0 : -1}
            disabled={disabled || option.disabled}
            onClick={() => onChange(option.value)}
            onKeyDown={moveSelection}
            className="picus-segmented__option"
          >
            {option.label}
          </button>
        ))}
      </div>
    </div>
  );
}
