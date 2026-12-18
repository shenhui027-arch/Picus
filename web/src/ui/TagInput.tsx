import { X } from 'lucide-react';
import { useState, type KeyboardEvent } from 'react';
import { useTranslation } from 'react-i18next';
import { cx } from './cx';

/**
 * A short list of words typed one by one: Enter or a comma adds the word as a chip, Backspace in
 * the empty box takes the last one back. `accept` refuses a word (the box shakes and keeps it).
 */
export function TagInput({ value, onChange, accept, max, placeholder, id, invalid, disabled, mono, ...aria }: {
  value: string[];
  onChange: (value: string[]) => void;
  accept?: (word: string) => boolean;
  max?: number;
  placeholder?: string;
  id?: string;
  invalid?: boolean;
  disabled?: boolean;
  mono?: boolean;
  'aria-describedby'?: string;
  'aria-label'?: string;
  'aria-invalid'?: boolean;
}) {
  const { t } = useTranslation('ui');
  const [draft, setDraft] = useState('');
  const [refused, setRefused] = useState(false);
  const [shaking, setShaking] = useState(false);
  const full = max !== undefined && value.length >= max;
  const isInvalid = Boolean(invalid || aria['aria-invalid']);
  const refuse = () => {
    setRefused(true);
    setShaking(true);
  };
  const add = () => {
    const word = draft.trim().replace(/,$/, '');
    if (!word) return;
    if ((accept && !accept(word)) || full) { refuse(); return; }
    if (!value.includes(word)) onChange([...value, word]);
    setDraft('');
    setRefused(false);
  };
  const onKeyDown = (event: KeyboardEvent<HTMLInputElement>) => {
    if (event.nativeEvent.isComposing || event.keyCode === 229) return;
    if (event.key === 'Enter' || event.key === ',') { event.preventDefault(); add(); return; }
    if (event.key === 'Backspace' && draft === '' && value.length > 0) {
      onChange(value.slice(0, -1));
      setRefused(false);
      return;
    }
    if (full && !event.ctrlKey && !event.metaKey && !event.altKey && event.key.length === 1) {
      event.preventDefault();
      setShaking(true);
    }
  };
  return (
    <div
      onMouseDown={event => {
        if (event.target === event.currentTarget) {
          event.preventDefault();
          event.currentTarget.querySelector('input')?.focus();
        }
      }}
      onAnimationEnd={event => {
        if (event.target === event.currentTarget && event.animationName === 'ui-shake') setShaking(false);
      }}
      className={cx(
        'motion-fast flex min-h-[var(--control-height)] w-full flex-wrap items-center gap-1 rounded-[var(--picus-radius)] border bg-field px-1 py-[3px] transition-colors focus-within:border-accent-fg has-[input:focus-visible]:outline-2 has-[input:focus-visible]:outline-offset-2 has-[input:focus-visible]:outline-accent-fg',
        isInvalid || refused ? 'border-bad' : 'border-line-strong hover:border-dim',
        shaking && 'ui-shake',
        disabled && 'pointer-events-none opacity-50',
      )}
    >
      {value.map(word => (
        <span key={word} className={cx('chat-pop inline-flex h-6 max-w-full items-center gap-0.5 rounded-md bg-panel-2 pl-2 pr-0.5 text-xs text-fg', mono && 'font-mono')}>
          <span className="truncate">{word}</span>
          <button
            type="button" aria-label={t('tags.remove', { word })} disabled={disabled} onClick={() => onChange(value.filter(item => item !== word))}
            className="motion-fast grid size-5 place-items-center rounded text-dim transition-colors hover:bg-line-strong hover:text-fg"
          >
            <X size={11} aria-hidden />
          </button>
        </span>
      ))}
      <input
        id={id} {...aria} aria-invalid={isInvalid || undefined} value={draft} readOnly={full} disabled={disabled}
        placeholder={value.length || full ? '' : placeholder} data-quiet-focus
        onChange={event => {
          if (full) return;
          setDraft(event.target.value);
          if (refused) setRefused(false);
        }}
        onKeyDown={onKeyDown} onBlur={add} spellCheck={false}
        className={cx(
          'h-6 border-0 bg-transparent text-[13px] text-fg outline-none placeholder:text-dim',
          full && value.length > 0 ? 'w-0 min-w-0 px-0' : 'min-w-[96px] flex-1 px-1.5',
          mono && 'font-mono text-xs',
        )}
      />
    </div>
  );
}
