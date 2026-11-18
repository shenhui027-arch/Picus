import { Check, History, Maximize2, Sparkles, SquarePen, X } from 'lucide-react';
import { useEffect, useRef } from 'react';
import { useTranslation } from 'react-i18next';
import { useNavigate } from 'react-router';
import { assistantDock, useAssistantDock } from '../../lib/assistantDock';
import { DropdownMenu, DropdownMenuContent, DropdownMenuItem, DropdownMenuLabel, DropdownMenuTrigger, IconButton, Tooltip } from '../../ui';
import { Chat } from './Chat';
import { useConversations } from './api';

/** One compact row: the title, then recent, new, open as a page and close. Rename and delete live on the page. */
function DockHeader({ id, title, busy, onOpen, onClose }: { id: string | undefined; title: string; busy: boolean; onOpen: (id: string | undefined) => void; onClose: () => void }) {
  const { t } = useTranslation('assistant');
  const navigate = useNavigate();
  const recent = useConversations(8);
  const items = recent.data?.items ?? [];
  return (
    <header className="flex h-12 shrink-0 items-center gap-0.5 border-b border-panel-2 bg-sidebar pl-4 pr-2">
      <Sparkles size={14} aria-hidden className="mr-1.5 shrink-0 text-accent-fg" />
      <h2 className="m-0 min-w-0 flex-1 truncate pr-2 text-sm font-semibold leading-5" title={title}>
        {title}
      </h2>
      <DropdownMenu>
        <Tooltip content={t('drawer.recent')}>
          <DropdownMenuTrigger asChild>
            <IconButton label={t('drawer.recent')} tooltip={false}>
              <History size={15} aria-hidden />
            </IconButton>
          </DropdownMenuTrigger>
        </Tooltip>
        <DropdownMenuContent className="w-72">
          {recent.isError ? (
            <>
              <DropdownMenuLabel role="alert" className="text-bad">{t('drawer.recentFailed', { error: recent.error.message })}</DropdownMenuLabel>
              <DropdownMenuItem
                onSelect={event => {
                  // The menu stays open for the list to arrive.
                  event.preventDefault();
                  void recent.refetch();
                }}
              >
                {t('page.retry')}
              </DropdownMenuItem>
            </>
          ) : items.length === 0 ? (
            <DropdownMenuLabel>{recent.isPending ? t('tools.loading') : t('drawer.noRecent')}</DropdownMenuLabel>
          ) : (
            items.map(item => {
              const current = String(item.id) === id;
              return (
                <DropdownMenuItem key={item.id} onSelect={() => onOpen(String(item.id))}>
                  <span className={`min-w-0 flex-1 truncate ${current ? 'font-medium' : ''}`}>{item.title || t('newConversation')}</span>
                  {current && <Check size={14} aria-hidden className="shrink-0 text-accent-fg" />}
                </DropdownMenuItem>
              );
            })
          )}
        </DropdownMenuContent>
      </DropdownMenu>
      <IconButton label={t('newConversation')} onClick={() => onOpen(undefined)}>
        <SquarePen size={15} aria-hidden />
      </IconButton>
      <IconButton
        label={t('drawer.expand')}
        disabled={busy}
        onClick={() => {
          onClose();
          navigate(id === undefined ? '/assistant' : `/assistant/${id}`);
        }}
      >
        <Maximize2 size={14} aria-hidden />
      </IconButton>
      <IconButton label={t('drawer.close')} onClick={onClose}>
        <X size={16} aria-hidden />
      </IconButton>
    </header>
  );
}

/** What the shell's drawer holds: the shared conversation view, about whatever the page in front declared. */
export function DockPanel({ open, onClose }: { open: boolean; onClose: () => void }) {
  const { subject, prompt, conversation } = useAssistantDock();
  const inputRef = useRef<HTMLTextAreaElement>(null);

  // Opening puts the reader in the input; with the input off (no model) the panel itself takes focus.
  useEffect(() => {
    if (!open) return;
    const input = inputRef.current;
    if (input && !input.disabled) input.focus({ preventScroll: true });
    else input?.closest<HTMLElement>('aside')?.focus({ preventScroll: true });
  }, [open]);

  return (
    <Chat
      id={conversation}
      onOpen={assistantDock.setConversation}
      variant="panel"
      subject={subject}
      onDismissSubject={assistantDock.dismissSubject}
      prompt={prompt}
      inputRef={inputRef}
      header={({ id, title, busy }) => <DockHeader id={id} title={title} busy={busy} onOpen={assistantDock.setConversation} onClose={onClose} />}
    />
  );
}
