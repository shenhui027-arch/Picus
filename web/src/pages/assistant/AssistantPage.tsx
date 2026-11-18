import { Check, MoreHorizontal, Pencil, Trash2, X } from 'lucide-react';
import { useEffect, useState } from 'react';
import { useTranslation } from 'react-i18next';
import { Navigate, Route, Routes, useNavigate, useParams } from 'react-router';
import { ApiError } from '../../lib/api';
import { Button, DropdownMenu, DropdownMenuContent, DropdownMenuItem, DropdownMenuTrigger, toast, Tooltip } from '../../ui';
import { Chat, type ChatHeader } from './Chat';
import { HistoryMenu } from './HistoryMenu';
import { useCompactConversation, useDeleteConversation, useRenameConversation } from './api';

const iconButton = 'grid size-7 place-items-center rounded-md motion-fast transition-colors';

/** Title, rename and delete of the open conversation. */
function TitleBar({ id, title, busy, canNew, onNew, onDeleted, onBeforeDelete }: ChatHeader & { onDeleted: () => void }) {
  const { t } = useTranslation('assistant');
  const navigate = useNavigate();
  const [editing, setEditing] = useState(false);
  const [text, setText] = useState('');
  const [confirming, setConfirming] = useState(false);
  const rename = useRenameConversation(id ?? '');
  const remove = useDeleteConversation(id ?? '');
  const compact = useCompactConversation(id ?? '');
  const compactNow = () =>
    compact.mutate(undefined, {
      onSuccess: () => toast({ title: t('compaction.done'), tone: 'ok' }),
      onError: error =>
        // Stopped by the person: said as it is, not as a failure.
        error instanceof ApiError && error.code === 'assistant.compact_canceled'
          ? toast({ title: error.message, tone: 'info' })
          : toast({ title: t('compaction.failed', { error: error.message }), tone: 'bad' }),
    });
  // Another conversation is another title bar's state; an earlier failure is not about it.
  useEffect(() => {
    setEditing(false);
    setConfirming(false);
    rename.reset();
    remove.reset();
  }, [id]);

  function save() {
    const next = text.trim();
    if (next === '' || next === title) return setEditing(false);
    rename.mutate(next, { onSuccess: () => setEditing(false) });
  }

  return (
    <header className="flex min-h-[57px] flex-wrap items-center gap-x-3 gap-y-2 border-b border-panel-2 px-6 py-3">
      {editing ? (
        <form
          className="flex min-w-0 flex-1 items-center gap-1.5"
          onSubmit={event => {
            event.preventDefault();
            save();
          }}
        >
          <input
            autoFocus
            aria-label={t('title.field')}
            value={text}
            maxLength={100}
            onChange={event => setText(event.target.value)}
            onKeyDown={event => event.key === 'Escape' && setEditing(false)}
            className="h-8 min-w-0 max-w-[420px] flex-1 rounded-lg border border-line-strong bg-panel px-2.5 text-base font-semibold outline-none motion-fast transition-colors focus:border-accent-fg"
          />
          <Tooltip content={t('title.save')}>
            <button type="submit" aria-label={t('title.save')} disabled={rename.isPending} className={`${iconButton} text-ok hover:bg-panel`}>
              <Check size={15} aria-hidden />
            </button>
          </Tooltip>
          <Tooltip content={t('title.cancel')}>
            <button type="button" aria-label={t('title.cancel')} onClick={() => setEditing(false)} className={`${iconButton} text-dim hover:bg-panel hover:text-fg`}>
              <X size={15} aria-hidden />
            </button>
          </Tooltip>
          {rename.isError && <span role="alert" className="ui-reveal text-xs text-bad">{t('title.renameFailed', { error: rename.error.message })}</span>}
        </form>
      ) : (
        <>
          <h1 className="m-0 min-w-0 truncate text-xl font-semibold leading-7">{title}</h1>
          {id !== undefined && !confirming && (
            <span className="flex items-center gap-0.5">
              <Tooltip content={t('title.rename')}>
                <button
                  type="button"
                  aria-label={t('title.rename')}
                  onClick={() => {
                    setText(title === t('newConversation') ? '' : title);
                    rename.reset();
                    setEditing(true);
                  }}
                  className={`${iconButton} text-dim hover:bg-panel hover:text-fg`}
                >
                  <Pencil size={14} aria-hidden />
                </button>
              </Tooltip>
              <Tooltip content={t('title.delete')}>
                <button
                  type="button"
                  aria-label={t('title.delete')}
                  onClick={() => {
                    remove.reset();
                    setConfirming(true);
                  }}
                  className={`${iconButton} text-dim hover:bg-panel hover:text-bad`}
                >
                  <Trash2 size={14} aria-hidden />
                </button>
              </Tooltip>
              <DropdownMenu>
                <Tooltip content={t('title.more')}>
                  <DropdownMenuTrigger asChild>
                    <button type="button" aria-label={t('title.more')} className={`${iconButton} text-dim hover:bg-panel hover:text-fg`}>
                      <MoreHorizontal size={15} aria-hidden />
                    </button>
                  </DropdownMenuTrigger>
                </Tooltip>
                <DropdownMenuContent align="start">
                  {/* Not while a reply is being written: the summary would miss it. */}
                  <DropdownMenuItem disabled={busy || compact.isPending} onSelect={compactNow}>
                    {compact.isPending ? t('compaction.running') : t('compaction.action')}
                  </DropdownMenuItem>
                </DropdownMenuContent>
              </DropdownMenu>
            </span>
          )}
          {confirming && (
            <span
              role="group"
              aria-label={t('title.confirmLabel')}
              onKeyDown={event => event.key === 'Escape' && setConfirming(false)}
              className="ui-reveal flex flex-wrap items-center gap-2 text-[13px] text-muted"
            >
              {t('title.confirm')}
              <Button
                size="sm"
                variant="danger"
                disabled={remove.isPending}
                onClick={() => {
                  onBeforeDelete();
                  remove.mutate(undefined, { onSuccess: onDeleted });
                }}
              >
                {t('title.deleteAction')}
              </Button>
              {/* The delete button that had focus is gone: focus goes to the safe choice. */}
              <Button size="sm" autoFocus onClick={() => setConfirming(false)}>
                {t('title.cancelAction')}
              </Button>
              {remove.isError && <span role="alert" className="text-xs text-bad">{t('title.deleteFailed', { error: remove.error.message })}</span>}
            </span>
          )}
        </>
      )}
      <span className="ml-auto flex items-center gap-1.5">
        <HistoryMenu currentId={id} onOpen={next => navigate(`/assistant/${next}`)} />
        {canNew && <Button onClick={onNew}>{t('newConversation')}</Button>}
      </span>
    </header>
  );
}

/** The page's conversation follows the URL: moving to another one is a navigation. */
function ChatRoute() {
  const { id } = useParams();
  const navigate = useNavigate();
  return (
    <Chat
      id={id}
      variant="page"
      onOpen={next => navigate(next === undefined ? '/assistant' : `/assistant/${next}`)}
      header={header => <TitleBar {...header} onDeleted={() => navigate('/assistant')} />}
    />
  );
}

/** /assistant is a blank new conversation; /assistant/:id is one that exists. */
export function AssistantPage() {
  return (
    <Routes>
      <Route path=":id?" element={<ChatRoute />} />
      <Route path="*" element={<Navigate to="/assistant" replace />} />
    </Routes>
  );
}
