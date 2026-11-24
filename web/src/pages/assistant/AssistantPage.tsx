import * as Dialog from '@radix-ui/react-dialog';
import { Check, FileText, MoreHorizontal, PanelLeftOpen, Pencil, SquarePen, Trash2, X } from 'lucide-react';
import { useEffect, useRef, useState } from 'react';
import { useTranslation } from 'react-i18next';
import { Navigate, Route, Routes, useLocation, useNavigate, useParams, useSearchParams } from 'react-router';
import { ApiError } from '../../lib/api';
import { Button, DropdownMenu, DropdownMenuContent, DropdownMenuItem, DropdownMenuSeparator, DropdownMenuTrigger, IconButton, toast, Tooltip } from '../../ui';
import { Chat, type ChatHeader } from './Chat';
import { ConversationPane, paneFold, paneWidth, usePaneFolded, usePaneNarrow } from './ConversationPane';
import { useCompactConversation, useDeleteConversation, useRenameConversation } from './api';

const iconButton = 'grid size-7 place-items-center rounded-md motion-fast transition-colors';

/** Opens the pane (folded, or a drawer on a narrow window), and starts a new conversation while the pane's own button is out of sight. */
function PaneButtons({ shown, onOpen, onNew }: { shown: boolean; onOpen: () => void; onNew: () => void }) {
  const { t } = useTranslation('assistant');
  return (
    // Its width eases with the pane's, so the title beside it slides rather than jumps.
    <span inert={!shown} className={`motion-slow flex shrink-0 items-center gap-0.5 overflow-hidden transition-[width,opacity,margin] ${shown ? 'mr-1.5 w-[58px] opacity-100' : 'mr-0 w-0 opacity-0'}`}>
      <IconButton label={t('pane.expand')} data-pane-trigger="" onClick={onOpen}>
        <PanelLeftOpen size={16} strokeWidth={1.8} aria-hidden />
      </IconButton>
      <IconButton label={t('newConversation')} onClick={onNew}>
        <SquarePen size={15} aria-hidden />
      </IconButton>
    </span>
  );
}

/** Title of the open conversation, with rename, compaction and delete behind its menu. */
function TitleBar({ id, title, busy, canConvert, onConvert, onNew, onDeleted, onBeforeDelete, paneShown, onOpenPane }: ChatHeader & { onDeleted: () => void; paneShown: boolean; onOpenPane: () => void }) {
  const { t } = useTranslation('assistant');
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
    <header className="flex h-12 shrink-0 items-center gap-x-2 px-3">
      <PaneButtons shown={!paneShown} onOpen={onOpenPane} onNew={onNew} />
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
            className="h-8 min-w-0 max-w-[420px] flex-1 rounded-lg border border-line-strong bg-panel px-2.5 text-[15px] font-semibold outline-none motion-fast transition-colors focus:border-accent-fg"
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
          {/* A new title (another conversation, or the one a first message just named) settles in. A blank
              conversation's is said by its welcome, so here it is only for screen readers. */}
          <h1 key={title} className={id === undefined ? 'sr-only' : 'ui-swap m-0 min-w-0 truncate text-[15px] font-semibold leading-6'}>{title}</h1>
          {id !== undefined && !confirming && (
            <DropdownMenu>
              <Tooltip content={t('title.more')}>
                <DropdownMenuTrigger asChild>
                  <button type="button" aria-label={t('title.more')} className={`${iconButton} shrink-0 text-dim hover:bg-panel hover:text-fg data-[state=open]:bg-panel data-[state=open]:text-fg`}>
                    <MoreHorizontal size={15} aria-hidden />
                  </button>
                </DropdownMenuTrigger>
              </Tooltip>
              <DropdownMenuContent align="start" className="min-w-40">
                <DropdownMenuItem
                  onSelect={() => {
                    setText(title === t('newConversation') ? '' : title);
                    rename.reset();
                    setEditing(true);
                  }}
                >
                  <Pencil size={14} aria-hidden className="text-dim" />
                  {t('pane.rename')}
                </DropdownMenuItem>
                {/* Not while a reply is being written: the summary would miss it. */}
                <DropdownMenuItem disabled={busy || compact.isPending} onSelect={compactNow}>
                  <span aria-hidden className="w-3.5" />
                  {compact.isPending ? t('compaction.running') : t('compaction.action')}
                </DropdownMenuItem>
                <DropdownMenuSeparator />
                <DropdownMenuItem
                  tone="danger"
                  onSelect={() => {
                    remove.reset();
                    setConfirming(true);
                  }}
                >
                  <Trash2 size={14} aria-hidden />
                  {t('pane.delete')}
                </DropdownMenuItem>
              </DropdownMenuContent>
            </DropdownMenu>
          )}
          {confirming && (
            <span
              role="group"
              aria-label={t('title.confirmLabel')}
              onKeyDown={event => event.key === 'Escape' && setConfirming(false)}
              className="ui-reveal flex min-w-0 flex-wrap items-center gap-2 text-[13px] text-muted"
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
              {/* The menu item that opened this is gone: focus goes to the safe choice. */}
              <Button size="sm" autoFocus onClick={() => setConfirming(false)}>
                {t('title.cancelAction')}
              </Button>
              {remove.isError && <span role="alert" className="text-xs text-bad">{t('title.deleteFailed', { error: remove.error.message })}</span>}
            </span>
          )}
          {canConvert && !confirming && (
            <Button
              size="sm"
              variant="secondary"
              onClick={onConvert}
              className="ml-auto shrink-0"
              aria-label={t('convert.actionConversation')}
            >
              <FileText size={13} aria-hidden />
              <span className="hidden sm:inline">{t('convert.actionConversation')}</span>
            </Button>
          )}
        </>
      )}
    </header>
  );
}

/**
 * The page's conversation follows the URL: moving to another one is a navigation. The conversations
 * sit in a pane on the left (folded away, or a drawer on a narrow window); the conversation fills the rest.
 */
function ChatRoute() {
  // The replies' feedback buttons speak `feedback`: loaded with the page, so the first reply of a session
  // does not suspend the whole view (a blank frame) while it arrives.
  const { t } = useTranslation(['assistant', 'feedback']);
  const { id } = useParams();
  const navigate = useNavigate();
  const { pathname } = useLocation();
  const [searchParams, setSearchParams] = useSearchParams();
  const initialTemplateKey = searchParams.get('template') ?? undefined;
  const folded = usePaneFolded();
  const narrow = usePaneNarrow();
  const [drawer, setDrawer] = useState(false);
  // What the conversation view offers its header, for the pane: a new conversation, and cutting the stream before a delete.
  const chatRef = useRef<ChatHeader | null>(null);
  // Opening a conversation (or a new one) from the drawer is done with it.
  useEffect(() => setDrawer(false), [pathname]);
  useEffect(() => {
    if (!narrow) setDrawer(false);
  }, [narrow]);

  const startNew = () => (chatRef.current ? chatRef.current.onNew() : navigate('/assistant'));
  const pane = (onClose: () => void, closeLabel: string) => (
    <ConversationPane
      currentId={id}
      onNew={() => {
        startNew();
        setDrawer(false);
      }}
      onBeforeDelete={() => chatRef.current?.onBeforeDelete()}
      onDeletedCurrent={() => navigate('/assistant')}
      onClose={onClose}
      closeLabel={closeLabel}
    />
  );
  const paneShown = !narrow && !folded;

  return (
    <div className="flex h-full">
      {!narrow && (
        <aside
          aria-label={t('pane.label')}
          inert={folded}
          data-folded={folded || undefined}
          className={`motion-slow shrink-0 overflow-hidden border-r transition-[width,border-color] ${folded ? 'w-0 border-transparent' : `${paneWidth} border-panel-2`}`}
        >
          {/* The content keeps its width and fades: out at once when folding, back in once the room has opened. */}
          <div className={`h-full transition-[opacity,translate] ${folded ? 'motion-fast -translate-x-2 opacity-0' : 'motion-base translate-x-0 opacity-100 delay-[90ms]'}`}>
            {pane(paneFold.toggle, t('pane.collapse'))}
          </div>
        </aside>
      )}
      {narrow && (
        <Dialog.Root open={drawer} onOpenChange={setDrawer}>
          <Dialog.Portal>
            <Dialog.Overlay className="ui-overlay fixed inset-0 z-50 bg-black/55" />
            <Dialog.Content
              aria-describedby={undefined}
              data-quiet-focus
              onOpenAutoFocus={event => {
                // Focus starts on the open conversation, or on the panel when none is, so Tab begins inside.
                const panel = event.currentTarget as HTMLElement;
                event.preventDefault();
                (panel.querySelector<HTMLElement>('[aria-current="page"]') ?? panel).focus({ preventScroll: true });
              }}
              className="ui-drawer ui-drawer-left fixed inset-y-0 left-0 z-50 h-dvh max-w-[85vw] border-r border-panel-2 bg-sidebar text-fg shadow-2xl shadow-black/60 outline-none"
            >
              <Dialog.Title className="sr-only">{t('pane.label')}</Dialog.Title>
              {pane(() => setDrawer(false), t('drawer.close'))}
            </Dialog.Content>
          </Dialog.Portal>
        </Dialog.Root>
      )}
      <div className="min-w-0 flex-1">
        <Chat
          id={id}
          variant="page"
          initialTemplateKey={initialTemplateKey}
          onTemplateConsumed={() => {
            if (!searchParams.has('template')) return;
            const next = new URLSearchParams(searchParams);
            next.delete('template');
            setSearchParams(next, { replace: true });
          }}
          onOpen={next => navigate(next === undefined ? '/assistant' : `/assistant/${next}`)}
          header={header => {
            chatRef.current = header;
            return (
              <TitleBar
                {...header}
                onDeleted={() => navigate('/assistant')}
                paneShown={paneShown}
                onOpenPane={narrow ? () => setDrawer(true) : paneFold.toggle}
              />
            );
          }}
        />
      </div>
    </div>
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
