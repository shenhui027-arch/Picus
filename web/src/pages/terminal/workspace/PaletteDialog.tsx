import * as DialogPrimitive from '@radix-ui/react-dialog';
import { ChevronRight, ShieldAlert, SquareTerminal, TextCursorInput } from 'lucide-react';
import { useEffect, useId, useMemo, useRef, useState, type KeyboardEvent as ReactKeyboardEvent } from 'react';
import { useTranslation } from 'react-i18next';
import { cx } from '../../../ui/cx';
import { Kbd } from './bits';
import { filterPalette, stepChoice, type PaletteItem } from './palette';
import { keyLabel } from './shortcuts';

const groupIcon = { snippet: TextCursorInput, tab: SquareTerminal, command: ChevronRight };

/**
 * The workspace's command palette: snippets, tabs and commands in one list, narrowed by typing.
 * The chosen item runs once the dialog has closed and let go of the keyboard, so it may put the
 * focus wherever it needs (a terminal, another dialog); `onClosed` is for a close without a choice.
 */
export function PaletteDialog({ open, onOpenChange, items, onClosed }: {
  open: boolean;
  onOpenChange: (open: boolean) => void;
  items: PaletteItem[];
  onClosed: () => void;
}) {
  const { t } = useTranslation('terminalWorkspace');
  const [query, setQuery] = useState('');
  const [active, setActive] = useState(0);
  const inputRef = useRef<HTMLInputElement>(null);
  const listRef = useRef<HTMLDivElement>(null);
  const chosen = useRef<(() => void) | null>(null);
  const listId = useId();

  const shown = useMemo(() => filterPalette(items, query), [items, query]);
  const firstChoice = (list: PaletteItem[]) => Math.max(0, list.findIndex(item => !item.blocked));

  useEffect(() => {
    if (open) {
      setQuery('');
      setActive(firstChoice(filterPalette(items, '')));
    }
    // Only when it opens: the list under an open palette may change (a shell ends) without moving the choice.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [open]);

  useEffect(() => {
    const item = shown[active];
    if (!item) return;
    listRef.current?.querySelector<HTMLElement>(`[data-item="${CSS.escape(item.id)}"]`)?.scrollIntoView({ block: 'nearest' });
  }, [active, shown]);

  function choose(item: PaletteItem | undefined) {
    if (!item || item.blocked) return;
    chosen.current = item.run;
    onOpenChange(false);
  }

  function onKeyDown(event: ReactKeyboardEvent<HTMLInputElement>) {
    if (event.nativeEvent.isComposing || event.key === 'Process') return;
    if (event.key === 'ArrowDown' || event.key === 'ArrowUp') {
      event.preventDefault();
      const next = stepChoice(shown, active, event.key === 'ArrowDown' ? 1 : -1);
      if (next >= 0) setActive(next);
    } else if (event.key === 'Home' || event.key === 'End') {
      event.preventDefault();
      const next = event.key === 'Home' ? stepChoice(shown, -1, 1) : stepChoice(shown, shown.length, -1);
      if (next >= 0) setActive(next);
    } else if (event.key === 'Enter') {
      event.preventDefault();
      choose(shown[active]);
    }
  }

  const activeItem = shown[active];
  let lastGroup: PaletteItem['group'] | null = null;

  return (
    <DialogPrimitive.Root open={open} onOpenChange={onOpenChange}>
      <DialogPrimitive.Portal>
        <DialogPrimitive.Overlay className="ui-overlay fixed inset-0 z-50 bg-scrim" />
        <DialogPrimitive.Content
          aria-describedby={undefined}
          onOpenAutoFocus={event => {
            event.preventDefault();
            inputRef.current?.focus();
          }}
          onCloseAutoFocus={event => {
            event.preventDefault();
            const run = chosen.current;
            chosen.current = null;
            if (run) run();
            else onClosed();
          }}
          className="ui-pop fixed left-1/2 top-[12vh] z-50 flex w-[calc(100vw-2rem)] max-w-[560px] -translate-x-1/2 flex-col overflow-hidden rounded-xl border border-line-strong bg-panel shadow-modal outline-none"
        >
          <DialogPrimitive.Title className="sr-only">{t('palette.title')}</DialogPrimitive.Title>
          <div className="motion-fast flex items-center gap-2.5 border-b border-panel-2 px-3.5 py-2.5 transition-colors focus-within:border-line-strong">
            <ChevronRight size={16} strokeWidth={2} aria-hidden className="shrink-0 text-accent-fg" />
            <input
              ref={inputRef}
              type="text"
              role="combobox"
              data-quiet-focus
              aria-expanded
              aria-controls={listId}
              aria-activedescendant={activeItem ? `${listId}-${activeItem.id}` : undefined}
              aria-label={t('palette.placeholder')}
              value={query}
              onChange={event => {
                const next = event.target.value;
                setQuery(next);
                setActive(firstChoice(filterPalette(items, next)));
              }}
              onKeyDown={onKeyDown}
              maxLength={100}
              spellCheck={false}
              autoComplete="off"
              placeholder={t('palette.placeholder')}
              className="min-w-0 flex-1 bg-transparent text-sm text-fg outline-none placeholder:text-dim"
            />
          </div>

          <div ref={listRef} id={listId} role="listbox" aria-label={t('palette.title')} className="max-h-[52vh] overflow-y-auto overscroll-contain px-2 py-1.5">
            {shown.length === 0 && <div className="px-3 py-8 text-center text-sm text-dim">{t('palette.empty', { query: query.trim() })}</div>}
            {shown.map((item, index) => {
              const header = item.group !== lastGroup;
              lastGroup = item.group;
              const Icon = item.icon ?? groupIcon[item.group];
              const isActive = index === active;
              return (
                <div key={item.id}>
                  {header && <div role="presentation" className="px-2.5 pb-1 pt-2 text-[11px] font-medium text-dim">{t(`palette.groups.${item.group}`)}</div>}
                  <div
                    id={`${listId}-${item.id}`}
                    role="option"
                    aria-selected={isActive}
                    aria-disabled={item.blocked ? true : undefined}
                    data-item={item.id}
                    onMouseMove={() => { if (!item.blocked && !isActive) setActive(index); }}
                    onClick={() => choose(item)}
                    className={cx(
                      'flex min-h-9 items-center gap-2.5 rounded-lg px-2.5 py-1.5 text-[13px]',
                      item.blocked ? 'cursor-default text-dim' : 'cursor-pointer',
                      !item.blocked && (isActive ? 'bg-accent-soft text-accent-text' : 'text-muted'),
                    )}
                  >
                    {item.danger
                      ? <ShieldAlert size={15} aria-label={t('palette.danger')} className="shrink-0 text-bad" />
                      : <Icon size={15} strokeWidth={1.8} aria-hidden className={cx('shrink-0', isActive && !item.blocked ? 'text-accent-fg' : 'text-dim')} />}
                    <span className="flex min-w-0 flex-1 flex-col">
                      <span className="truncate font-medium">{item.title}</span>
                      {item.detail && item.detail !== item.title && <span className="truncate font-mono text-[11px] leading-4 text-dim">{item.detail}</span>}
                    </span>
                    {item.blocked
                      ? <span className="max-w-[45%] shrink-0 truncate text-[11px] text-dim">{item.blocked}</span>
                      : item.shortcut && <Kbd>{keyLabel(item.shortcut)}</Kbd>}
                  </div>
                </div>
              );
            })}
          </div>

          <div className="flex items-center gap-3 border-t border-panel-2 bg-bg/50 px-3.5 py-2 text-[11px] text-dim">
            <span>{t('palette.hints.navigate')}</span>
            <span>{t(activeItem?.group === 'snippet' ? 'palette.hints.fill' : 'palette.hints.run')}</span>
            <span>{t('palette.hints.close')}</span>
          </div>
        </DialogPrimitive.Content>
      </DialogPrimitive.Portal>
    </DialogPrimitive.Root>
  );
}
