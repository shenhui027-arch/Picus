import { FileText, Maximize2, Sparkles, SquarePen, X } from 'lucide-react';
import { useEffect, useRef } from 'react';
import { useTranslation } from 'react-i18next';
import { useNavigate } from 'react-router';
import { assistantDock, useAssistantDock } from '../../lib/assistantDock';
import { IconButton, Tooltip } from '../../ui';
import { Chat, type ChatHeader } from './Chat';
import { HistoryMenu } from './HistoryMenu';

/** One compact row: the title, then recent, new, open as a page and close. Rename and delete live on the page. */
function DockHeader({ id, title, contextToggle, busy, canNew, canConvert, onConvert, onNew, onOpen, onClose }: ChatHeader & { onOpen: (id: string | undefined) => void; onClose: () => void }) {
  const { t } = useTranslation('assistant');
  const navigate = useNavigate();
  return (
    <header className="flex h-14 shrink-0 items-center gap-0.5 border-b border-line bg-panel pl-4 pr-2">
      <Sparkles size={14} aria-hidden className="mr-1.5 shrink-0 text-accent-fg" />
      <Tooltip content={title}>
        <h2 className="m-0 min-w-0 flex-1 truncate pr-2 text-sm font-semibold leading-5">
          {title}
        </h2>
      </Tooltip>
      {canConvert && (
        <IconButton label={t('convert.actionConversation')} onClick={onConvert}>
          <FileText size={14} aria-hidden />
        </IconButton>
      )}
      {contextToggle}
      <HistoryMenu currentId={id} onOpen={onOpen} />
      <IconButton label={t('newConversation')} disabled={!canNew} onClick={onNew}>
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
      header={header => <DockHeader {...header} onOpen={assistantDock.setConversation} onClose={onClose} />}
    />
  );
}
