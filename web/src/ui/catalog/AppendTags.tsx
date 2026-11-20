import { Lock, X } from 'lucide-react';
import { useState, type KeyboardEvent, type ReactNode } from 'react';
import { useTranslation } from 'react-i18next';
import { cx } from '../cx';
import { Tooltip } from '../Tooltip';

/**
 * A list field that only grows (`append` in the catalog): what the layers below already have shows
 * as locked chips that cannot be removed, what the console adds as chips with a remove button. Type
 * and press Enter (or a comma) to add; a refused word shakes the box. Or pass `adder` (a picker)
 * instead of the text box. Words already there are not added twice, whatever their case.
 *
 *   <AppendTags locked={below.peer_labels} value={added} onChange={setAdded} lockNote={rule?.note} />
 */
export function AppendTags({ locked = [], value, onChange, lockNote, accept, placeholder, disabled, mono, label, chip, decorate, onHover, highlight, adder, onDraft, invalid, id, ...aria }: {
  /** From the server file or the system default: shown, never removable. */
  locked?: string[];
  /** What the console adds. */
  value: string[];
  onChange: (value: string[]) => void;
  /** Why a locked chip stays (the field rule's note). */
  lockNote?: ReactNode;
  /** Refuses a word: the box shakes and keeps it. */
  accept?: (word: string) => boolean;
  placeholder?: string;
  /** Read only: no text box, no remove buttons. */
  disabled?: boolean;
  mono?: boolean;
  /** Renders a chip's text (e.g. a tool's display name). */
  label?: (word: string) => ReactNode;
  /** The tooltip of a chip, before the lock note. */
  chip?: (word: string) => ReactNode;
  /** Something after a chip's text, e.g. a mark for a weak feature. */
  decorate?: (word: string) => ReactNode;
  /** Pointer over a chip, or null when it leaves: for previews such as a pattern's hits. */
  onHover?: (word: string | null) => void;
  /** Lights a chip up: it matches the example under the pointer, or what a try just found. */
  highlight?: (word: string) => boolean;
  /** Replaces the text box, e.g. a searchable picker. */
  adder?: ReactNode;
  /** What is typed but not yet added, for a live preview. */
  onDraft?: (draft: string) => void;
  invalid?: boolean;
  id?: string;
  'aria-label'?: string;
  'aria-describedby'?: string;
  'aria-invalid'?: boolean;
}) {
  const { t } = useTranslation('catalog');
  const [draft, setDraft] = useState('');
  const [refused, setRefused] = useState(false);
  const [shaking, setShaking] = useState(false);
  const all = [...locked, ...value];
  const known = (word: string) => all.some(w => w.toLowerCase() === word.toLowerCase());
  const type = (next: string) => { setDraft(next); onDraft?.(next); };
  const add = () => {
    const word = draft.trim().replace(/,$/, '').trim();
    if (!word) return;
    if (known(word)) { type(''); return; }
    if (accept && !accept(word)) { setRefused(true); setShaking(true); return; }
    onChange([...value, word]);
    type('');
    setRefused(false);
  };
  const onKeyDown = (event: KeyboardEvent<HTMLInputElement>) => {
    if (event.nativeEvent.isComposing || event.keyCode === 229) return;
    if (event.key === 'Enter' || event.key === ',') { event.preventDefault(); add(); return; }
    if (event.key === 'Backspace' && draft === '' && value.length > 0) onChange(value.slice(0, -1));
  };
  const render = (word: string, isLocked: boolean) => {
    const hit = highlight?.(word);
    const hover = onHover && { onMouseEnter: () => onHover(word), onMouseLeave: () => onHover(null), onFocus: () => onHover(word), onBlur: () => onHover(null) };
    const body = (
      <span key={`${isLocked ? 'l' : 'v'}:${word}`} tabIndex={isLocked ? 0 : undefined} {...hover}
        className={cx(
          'chat-pop motion-fast inline-flex h-6 max-w-full items-center gap-1 rounded-md text-xs outline-offset-1 transition-[background-color,color,box-shadow]',
          mono && 'font-mono text-[11.5px]',
          isLocked ? 'bg-panel-2/60 pl-1.5 pr-2 text-muted' : 'bg-accent-soft/60 pl-2 pr-0.5 text-fg shadow-[inset_0_0_0_1px_var(--color-accent-soft)]',
          hit && 'bg-accent-soft text-accent-text shadow-[inset_0_0_0_1px_var(--color-accent)]',
        )}>
        {isLocked && <Lock size={10} aria-label={t('append.lockedLabel')} className="shrink-0 text-dim" />}
        <span className="truncate">{label ? label(word) : word}</span>
        {decorate?.(word)}
        {hit && <span className="sr-only">{t('append.matched')}</span>}
        {!isLocked && !disabled && (
          <button type="button" aria-label={t('append.remove', { word })} onClick={() => onChange(value.filter(item => item !== word))}
            className="motion-fast grid size-5 place-items-center rounded text-dim transition-colors hover:bg-line-strong hover:text-fg">
            <X size={11} aria-hidden />
          </button>
        )}
      </span>
    );
    const own = chip?.(word);
    const tip = isLocked ? <>{own}{own && <br />}<span className="text-muted">{lockNote ?? t('append.locked')}</span></> : own;
    return tip ? <Tooltip key={`${isLocked ? 'l' : 'v'}:${word}`} content={tip}>{body}</Tooltip> : body;
  };
  const isInvalid = invalid || refused || aria['aria-invalid'];
  return (
    <div
      onMouseDown={event => {
        if (event.target === event.currentTarget) {
          event.preventDefault();
          event.currentTarget.querySelector('input')?.focus();
        }
      }}
      onAnimationEnd={event => { if (event.target === event.currentTarget && event.animationName === 'ui-shake') setShaking(false); }}
      className={cx(
        'motion-fast flex min-h-8 w-full flex-wrap items-center gap-1 rounded-lg border bg-bg px-1 py-[3px] transition-colors focus-within:border-accent-fg',
        isInvalid ? 'border-bad' : 'border-line-strong hover:border-dim',
        shaking && 'ui-shake',
        disabled && 'opacity-70',
      )}
    >
      {locked.map(word => render(word, true))}
      {value.map(word => render(word, false))}
      {!disabled && (adder ?? (
        <input
          id={id} {...aria} aria-invalid={isInvalid || undefined} value={draft} data-quiet-focus spellCheck={false}
          placeholder={all.length ? '' : placeholder}
          onChange={event => { type(event.target.value); if (refused) setRefused(false); }}
          onKeyDown={onKeyDown} onBlur={add}
          className={cx('h-6 min-w-[96px] flex-1 border-0 bg-transparent px-1.5 text-[13px] text-fg outline-none placeholder:font-sans placeholder:text-dim', mono && 'font-mono text-xs')}
        />
      ))}
      {disabled && all.length === 0 && <span className="px-1.5 text-xs text-dim">{t('append.none')}</span>}
    </div>
  );
}
