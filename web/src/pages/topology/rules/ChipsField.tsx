import { Lock, X } from 'lucide-react';
import { useState, type KeyboardEvent, type ReactNode } from 'react';
import { useTranslation } from 'react-i18next';
import { Tooltip } from '../../../ui';
import { cx } from '../../../ui/cx';

/**
 * A list of words where the ones from below (a server file, the built-in catalog) are locked chips
 * that cannot be removed, and the console's own are removable. Enter or a comma adds a word; a
 * refused one shakes the box. Words in `hits` glow: what a try just matched.
 */
export function ChipsField({ locked = [], value, onChange, accept, hits, placeholder, lockNote, disabled, mono = true, decorate, id, ...aria }: {
  locked?: string[];
  value: string[];
  onChange: (value: string[]) => void;
  accept?: (word: string) => boolean;
  hits?: (word: string) => boolean;
  placeholder?: string;
  lockNote?: string;
  disabled?: boolean;
  mono?: boolean;
  /** Something after a chip's word, e.g. a mark for a weak feature. */
  decorate?: (word: string) => ReactNode;
  id?: string;
  'aria-label'?: string;
  'aria-describedby'?: string;
  'aria-invalid'?: boolean;
}) {
  const { t } = useTranslation('topoRules');
  const [draft, setDraft] = useState('');
  const [shaking, setShaking] = useState(false);
  const [refused, setRefused] = useState(false);
  const all = [...locked, ...value];
  const known = (word: string) => all.some(w => w.toLowerCase() === word.toLowerCase());
  const add = () => {
    const word = draft.trim().replace(/,$/, '').trim();
    if (!word) return;
    if (known(word)) { setDraft(''); return; }
    if (accept && !accept(word)) { setRefused(true); setShaking(true); return; }
    onChange([...value, word]);
    setDraft('');
    setRefused(false);
  };
  const onKeyDown = (event: KeyboardEvent<HTMLInputElement>) => {
    if (event.nativeEvent.isComposing || event.keyCode === 229) return;
    if (event.key === 'Enter' || event.key === ',') { event.preventDefault(); add(); return; }
    if (event.key === 'Backspace' && draft === '' && value.length > 0) onChange(value.slice(0, -1));
  };
  const chip = (word: string, lockedChip: boolean) => {
    const hit = hits?.(word);
    const body = (
      <span key={`${lockedChip ? 'l' : 'v'}:${word}`} className={cx(
        'chat-pop inline-flex h-6 max-w-full items-center gap-1 rounded-md text-xs motion-fast transition-[background-color,box-shadow,color]',
        lockedChip ? 'bg-panel-2/70 pl-1.5 pr-2 text-muted' : 'bg-panel-2 pl-2 pr-0.5 text-fg',
        hit && 'bg-accent-soft text-accent-text shadow-[0_0_0_1px_var(--color-accent)]',
        mono && 'font-mono',
      )}>
        {lockedChip && <Lock size={10} aria-hidden className="shrink-0 opacity-60" />}
        <span className="truncate">{word}</span>
        {decorate?.(word)}
        {hit && <span className="sr-only">{t('try.matched')}</span>}
        {!lockedChip && (
          <button type="button" aria-label={t('chips.remove', { word })} disabled={disabled} onClick={() => onChange(value.filter(w => w !== word))}
            className="motion-fast grid size-5 place-items-center rounded text-dim transition-colors hover:bg-line-strong hover:text-fg">
            <X size={11} aria-hidden />
          </button>
        )}
      </span>
    );
    return lockedChip && lockNote ? <Tooltip key={`l:${word}`} content={lockNote}>{body}</Tooltip> : body;
  };
  const invalid = refused || aria['aria-invalid'];
  return (
    <div
      onMouseDown={event => {
        if (event.target === event.currentTarget) { event.preventDefault(); event.currentTarget.querySelector('input')?.focus(); }
      }}
      onAnimationEnd={event => { if (event.animationName === 'ui-shake') setShaking(false); }}
      className={cx(
        'motion-fast flex min-h-8 w-full flex-wrap items-center gap-1 rounded-lg border bg-bg px-1 py-[3px] transition-colors focus-within:border-accent-fg',
        invalid ? 'border-bad' : 'border-line-strong hover:border-dim',
        shaking && 'ui-shake',
        disabled && 'opacity-70',
      )}
    >
      {locked.map(w => chip(w, true))}
      {value.map(w => chip(w, false))}
      {!disabled && (
        <input
          id={id} {...aria} value={draft} placeholder={all.length ? '' : placeholder} data-quiet-focus spellCheck={false}
          onChange={event => { setDraft(event.target.value); if (refused) setRefused(false); }}
          onKeyDown={onKeyDown} onBlur={add}
          className={cx('h-6 min-w-[96px] flex-1 border-0 bg-transparent px-1.5 text-[13px] text-fg outline-none placeholder:font-sans placeholder:text-dim', mono && 'font-mono text-xs')}
        />
      )}
      {disabled && all.length === 0 && <span className="px-1.5 text-xs text-dim">{t('chips.none')}</span>}
    </div>
  );
}
