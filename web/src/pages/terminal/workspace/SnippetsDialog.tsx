import { Pencil, Plus, ShieldAlert, Trash2, Undo2 } from 'lucide-react';
import { useEffect, useState } from 'react';
import { useTranslation } from 'react-i18next';
import { Button, Dialog, DialogContent, DialogFooter, EmptyState, Field, IconButton, Input, Textarea, Tooltip } from '../../../ui';
import { cx } from '../../../ui/cx';
import { matchDangerousPatterns } from './paste';
import { oneLine, snippetLimits, snippetTitle, useSnippets, type Snippet } from './snippets';

interface Draft { id?: string; name: string; command: string }

/**
 * The person's snippets: the list (a row types its command into the terminal), and a form for a
 * new or changed one. `start` opens straight on the form, with a command already in it.
 */
export function SnippetsDialog({ open, start, canFill, onFill, onOpenChange, onClosed }: {
  open: boolean;
  start: { command: string } | null;
  /** Whether a shell is there to type into; without one the rows only show. */
  canFill: boolean;
  onFill: (snippet: Snippet) => void;
  onOpenChange: (open: boolean) => void;
  onClosed: () => void;
}) {
  const { t } = useTranslation('terminalWorkspace');
  const { snippets, save, remove, restore } = useSnippets();
  const [draft, setDraft] = useState<Draft | null>(null);
  const [removed, setRemoved] = useState<{ snippet: Snippet; index: number } | null>(null);

  useEffect(() => {
    if (!open) return;
    setDraft(start ? { name: '', command: oneLine(start.command).trim() } : null);
    setRemoved(null);
  }, [open, start]);

  const full = snippets.length >= snippetLimits.count;
  const command = draft?.command.trim() ?? '';
  const dangers = draft ? matchDangerousPatterns(draft.command) : [];

  function submit() {
    if (!draft || !command) return;
    if (save(draft)) setDraft(null);
  }

  return (
    <Dialog open={open} onOpenChange={onOpenChange}>
      <DialogContent
        size="lg"
        align="top"
        title={draft ? t(draft.id ? 'snippets.editTitle' : 'snippets.newTitle') : t('snippets.title')}
        description={t('snippets.note')}
        onCloseAutoFocus={event => { event.preventDefault(); onClosed(); }}
      >
        {draft ? (
          <form className="flex flex-col gap-3" onSubmit={event => { event.preventDefault(); submit(); }}>
            <Field label={t('snippets.command')} error={dangers.length > 0 ? t('snippets.danger', { patterns: dangers.join(' · ') }) : undefined}>
              {control => (
                <Textarea
                  {...control}
                  data-autofocus
                  autoFocus
                  rows={3}
                  value={draft.command}
                  maxLength={snippetLimits.command}
                  spellCheck={false}
                  autoComplete="off"
                  className="resize-none font-mono"
                  onChange={event => setDraft({ ...draft, command: oneLine(event.target.value) })}
                  onKeyDown={event => {
                    if (event.key !== 'Enter' || event.nativeEvent.isComposing) return;
                    event.preventDefault();
                    submit();
                  }}
                />
              )}
            </Field>
            <Field label={t('snippets.name')}>
              {control => (
                <Input {...control} value={draft.name} maxLength={snippetLimits.name} placeholder={t('snippets.namePlaceholder')} autoComplete="off" onChange={event => setDraft({ ...draft, name: event.target.value })} />
              )}
            </Field>
            <DialogFooter>
              <Button type="button" onClick={() => setDraft(null)}>{t('snippets.cancel')}</Button>
              <Button type="submit" variant="primary" disabled={!command}>{t('snippets.save')}</Button>
            </DialogFooter>
          </form>
        ) : (
          <>
            {removed && (
              <div role="status" className="ui-reveal flex items-center gap-2 rounded-lg bg-panel-2 px-3 py-1.5 text-[13px] text-muted">
                <span className="min-w-0 flex-1 truncate">{t('snippets.removed', { name: snippetTitle(removed.snippet) })}</span>
                <Button size="sm" onClick={() => { restore(removed.snippet, removed.index); setRemoved(null); }}><Undo2 size={13} aria-hidden />{t('snippets.undo')}</Button>
              </div>
            )}
            {snippets.length === 0 ? (
              <EmptyState compact title={t('snippets.empty')} />
            ) : (
              <ul className="m-0 flex list-none flex-col gap-0.5 p-0">
                {snippets.map((snippet, index) => {
                  const danger = matchDangerousPatterns(snippet.command).length > 0;
                  return (
                    <li key={snippet.id} className="group flex items-center gap-1 rounded-lg pr-1 hover:bg-panel-2/60 focus-within:bg-panel-2/60">
                      <button
                        type="button"
                        disabled={!canFill}
                        onClick={() => onFill(snippet)}
                        aria-label={t('snippets.fill', { name: snippetTitle(snippet) })}
                        className={cx('flex min-w-0 flex-1 items-center gap-2.5 rounded-lg px-2.5 py-1.5 text-left', canFill ? 'cursor-pointer' : 'cursor-default')}
                      >
                        {danger && <ShieldAlert size={15} aria-label={t('palette.danger')} className="shrink-0 text-bad" />}
                        <span className="flex min-w-0 flex-1 flex-col">
                          {snippet.name && <span className="truncate text-[13px] font-medium">{snippet.name}</span>}
                          <span className={cx('truncate font-mono', snippet.name ? 'text-[11px] leading-4 text-dim' : 'text-xs leading-5 text-fg')}>{snippet.command}</span>
                        </span>
                      </button>
                      <IconButton label={t('snippets.edit', { name: snippetTitle(snippet) })} onClick={() => setDraft({ ...snippet })}><Pencil size={14} aria-hidden /></IconButton>
                      <IconButton label={t('snippets.remove', { name: snippetTitle(snippet) })} tone="danger" onClick={() => { remove(snippet.id); setRemoved({ snippet, index }); }}><Trash2 size={14} aria-hidden /></IconButton>
                    </li>
                  );
                })}
              </ul>
            )}
            <DialogFooter>
              {full ? (
                <Tooltip content={t('snippets.full', { max: snippetLimits.count })}>
                  <span tabIndex={0} className="inline-flex rounded-lg [&>button]:pointer-events-none">
                    <Button variant="primary" disabled>
                      <Plus size={14} aria-hidden />{t('snippets.new')}
                    </Button>
                  </span>
                </Tooltip>
              ) : (
                <Button variant="primary" data-autofocus autoFocus onClick={() => setDraft({ name: '', command: '' })}>
                  <Plus size={14} aria-hidden />{t('snippets.new')}
                </Button>
              )}
            </DialogFooter>
          </>
        )}
      </DialogContent>
    </Dialog>
  );
}
