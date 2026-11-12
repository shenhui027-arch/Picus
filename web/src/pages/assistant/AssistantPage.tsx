import { useQueryClient } from '@tanstack/react-query';
import { Check, Pencil, Trash2, X } from 'lucide-react';
import { useEffect, useLayoutEffect, useRef, useState, type ReactNode } from 'react';
import { useTranslation } from 'react-i18next';
import { Navigate, Route, Routes, useNavigate, useParams } from 'react-router';
import { ApiError } from '../../lib/api';
import { useMe } from '../../lib/session';
import { Button, Dialog, DialogClose, DialogContent, DialogFooter, EmptyState, Input, Tooltip } from '../../ui';
import { Composer, type SendInput } from './Composer';
import { MessageList } from './MessageList';
import { conversationKey, conversationsKey, createConversation, fetchEarlier, fetchStep, useChatModels, useConversation, useDeleteConversation, useRenameConversation } from './api';
import { applyEvent, type Live } from './live';
import type { Message } from './types';
import { sendMessage } from './stream';

const examples = ['errorRate', 'incidents', 'offline', 'runbook'] as const;

function Welcome({ onPick }: { onPick: (question: string) => void }) {
  const { t } = useTranslation('assistant');
  return (
    <div className="flex flex-col gap-4 pt-10">
      <h2 className="m-0 text-lg font-semibold leading-[26px]">{t('welcome.title')}</h2>
      <div className="flex flex-wrap gap-2">
        {examples.map(key => {
          const question = t(`welcome.examples.${key}`);
          return (
            <button key={key} type="button" onClick={() => onPick(question)} className="motion-fast rounded-lg border border-line-strong bg-panel px-3 py-2 text-left text-[13px] leading-5 transition-colors hover:bg-panel-2">
              {question}
            </button>
          );
        })}
      </div>
    </div>
  );
}

/** An icon-only button: the label is both its accessible name and its tooltip. */
function IconButton({ label, onClick, type = 'button', disabled, tone = 'hover:text-fg', children }: { label: string; onClick?: () => void; type?: 'button' | 'submit'; disabled?: boolean; tone?: string; children: ReactNode }) {
  return (
    <Tooltip content={label}>
      <button type={type} aria-label={label} disabled={disabled} onClick={onClick} className={`motion-fast grid size-7 place-items-center rounded-md text-dim transition-colors hover:bg-panel ${tone}`}>
        {children}
      </button>
    </Tooltip>
  );
}

/** Title, rename and delete of the open conversation. */
function TitleBar({ id, title, onDeleted, onBeforeDelete }: { id: string | undefined; title: string; onDeleted: () => void; onBeforeDelete: () => void }) {
  const { t } = useTranslation('assistant');
  const [editing, setEditing] = useState(false);
  const [text, setText] = useState('');
  const [confirming, setConfirming] = useState(false);
  const rename = useRenameConversation(id ?? '');
  const remove = useDeleteConversation(id ?? '');
  // Another conversation is another title bar's state.
  useEffect(() => {
    setEditing(false);
    setConfirming(false);
  }, [id]);

  function save() {
    const next = text.trim();
    if (next === '' || next === title) return setEditing(false);
    rename.mutate(next, { onSuccess: () => setEditing(false) });
  }

  return (
    <header className="flex flex-wrap items-center gap-x-3 gap-y-2 border-b border-panel-2 px-7 py-3.5">
      {editing ? (
        <form
          className="flex min-w-0 flex-1 items-center gap-1.5"
          onSubmit={event => {
            event.preventDefault();
            save();
          }}
        >
          <Input
            autoFocus
            aria-label={t('titleBar.titleLabel')}
            value={text}
            maxLength={100}
            onChange={event => setText(event.target.value)}
            onKeyDown={event => event.key === 'Escape' && setEditing(false)}
            className="min-w-0 max-w-[420px] flex-1 text-base font-semibold"
          />
          <IconButton type="submit" label={t('titleBar.save')} disabled={rename.isPending} tone="text-ok">
            <Check size={15} aria-hidden />
          </IconButton>
          <IconButton label={t('titleBar.cancelRename')} onClick={() => setEditing(false)}>
            <X size={15} aria-hidden />
          </IconButton>
          {rename.isError && <span role="alert" className="text-xs text-bad">{t('titleBar.renameFailed', { reason: rename.error.message })}</span>}
        </form>
      ) : (
        <>
          <h1 className="m-0 min-w-0 truncate text-base font-semibold leading-6">{title || t('newConversation')}</h1>
          {id !== undefined && (
            <span className="flex items-center gap-0.5">
              <IconButton
                label={t('titleBar.rename')}
                onClick={() => {
                  setText(title);
                  setEditing(true);
                }}
              >
                <Pencil size={14} aria-hidden />
              </IconButton>
              <IconButton label={t('titleBar.delete')} onClick={() => setConfirming(true)} tone="hover:text-bad">
                <Trash2 size={14} aria-hidden />
              </IconButton>
            </span>
          )}
        </>
      )}
      <span className="ml-auto" />
      <NewConversationButton />
      <Dialog open={confirming} onOpenChange={setConfirming}>
        <DialogContent title={t('deleteDialog.title')} description={t('deleteDialog.body')} size="sm">
          {remove.isError && <p role="alert" className="m-0 text-xs text-bad">{t('deleteDialog.failed', { reason: remove.error.message })}</p>}
          <DialogFooter>
            <DialogClose asChild>
              <Button>{t('deleteDialog.cancel')}</Button>
            </DialogClose>
            <Button
              variant="danger"
              disabled={remove.isPending}
              onClick={() => {
                onBeforeDelete();
                remove.mutate(undefined, { onSuccess: onDeleted });
              }}
            >
              {t('deleteDialog.confirm')}
            </Button>
          </DialogFooter>
        </DialogContent>
      </Dialog>
    </header>
  );
}

function NewConversationButton() {
  const { t } = useTranslation('assistant');
  const navigate = useNavigate();
  return <Button onClick={() => navigate('/assistant')}>{t('newConversation')}</Button>;
}

interface LiveState {
  convId: string;
  live: Live;
}

/** What went wrong with the last send, kept as data so the text follows a change of language. */
type SendProblem = { kind: 'interrupted' } | { kind: 'failed'; error: unknown };

function Chat() {
  const { t } = useTranslation('assistant');
  const { id } = useParams();
  const navigate = useNavigate();
  const client = useQueryClient();
  const me = useMe();
  const models = useChatModels();
  const detail = useConversation(id);

  const [draft, setDraft] = useState('');
  const [liveState, setLiveState] = useState<LiveState | null>(null);
  const [busy, setBusy] = useState(false);
  const [sendProblem, setSendProblem] = useState<SendProblem | null>(null);
  const [noModel, setNoModel] = useState(false);
  const inputRef = useRef<HTMLTextAreaElement>(null);
  const abortRef = useRef<AbortController | null>(null);
  // The conversation the running send belongs to ('pending' while it is still being created).
  const sendingRef = useRef<string | null>(null);
  const scrollRef = useRef<HTMLDivElement>(null);
  const stickRef = useRef(true);
  const anchorRef = useRef<{ top: number; height: number } | null>(null);
  const [earlier, setEarlier] = useState<{ convId: string; messages: Message[]; hasMore: boolean } | null>(null);
  const [loadingEarlier, setLoadingEarlier] = useState(false);
  const [earlierError, setEarlierError] = useState<{ error: unknown } | null>(null);

  // Leaving the conversation a stream belongs to cancels it; the server keeps what was produced.
  useEffect(() => {
    if (sendingRef.current !== null && sendingRef.current !== 'pending' && sendingRef.current !== id) abortRef.current?.abort();
    stickRef.current = true;
    setEarlierError(null);
  }, [id]);
  useEffect(() => () => abortRef.current?.abort(), []);

  const live = liveState && liveState.convId === id ? liveState.live : null;
  // Older pages the reader asked for sit before the newest page; a refetch of the newest page may overlap them.
  const older = earlier && earlier.convId === id ? earlier : null;
  const newest = detail.data?.messages ?? [];
  const newestIds = new Set(newest.map(message => message.id));
  const stored = [...(older?.messages.filter(message => !newestIds.has(message.id)) ?? []), ...newest].filter(
    message => !live || (message.id !== live.user.id && message.id !== live.assistant.id),
  );
  const messages = live ? [...stored, live.user, live.assistant] : stored;
  const hasMore = older ? older.hasMore : !!detail.data?.has_more;

  // Follow the answer as it grows, unless the reader has scrolled up; after older messages
  // were added on top, keep what the reader was looking at where it was.
  useLayoutEffect(() => {
    const element = scrollRef.current;
    if (!element) return;
    const anchor = anchorRef.current;
    if (anchor) {
      element.scrollTop = anchor.top + element.scrollHeight - anchor.height;
      anchorRef.current = null;
    } else if (stickRef.current) element.scrollTop = element.scrollHeight;
  }, [messages.length, live?.assistant, id]);

  async function loadEarlier() {
    const element = scrollRef.current;
    const first = messages[0];
    if (id === undefined || !element || !first || loadingEarlier) return;
    setLoadingEarlier(true);
    setEarlierError(null);
    try {
      const page = await fetchEarlier(id, first.id);
      stickRef.current = false;
      anchorRef.current = { top: element.scrollTop, height: element.scrollHeight };
      setEarlier({ convId: id, messages: [...page.messages, ...(older?.messages ?? [])], hasMore: page.has_more });
    } catch (error) {
      setEarlierError({ error });
    } finally {
      setLoadingEarlier(false);
    }
  }

  async function send(input: SendInput) {
    setSendProblem(null);
    setNoModel(false);
    setBusy(true);
    const controller = new AbortController();
    abortRef.current = controller;
    sendingRef.current = id ?? 'pending';
    const text = input.content;
    setDraft('');
    let convId = id;
    let started = false;
    try {
      if (convId === undefined) {
        convId = String((await createConversation()).id);
        if (controller.signal.aborted) return;
        // Set before navigating so the id change is not mistaken for the reader leaving.
        sendingRef.current = convId;
        navigate(`/assistant/${convId}`);
      }
      const target = convId;
      stickRef.current = true;
      const finished = await sendMessage(target, { content: text, model_id: input.modelId, use_knowledge: input.useKnowledge }, controller.signal, event => {
        if (event.type === 'start') {
          started = true;
          void client.invalidateQueries({ queryKey: conversationsKey });
        }
        setLiveState(previous => {
          const next = applyEvent(previous && previous.convId === target ? previous.live : null, event);
          return next ? { convId: target, live: next } : null;
        });
      });
      if (!finished) setSendProblem({ kind: 'interrupted' });
    } catch (error) {
      if (!controller.signal.aborted) {
        if (error instanceof ApiError && error.code === 'assistant.no_model') setNoModel(true);
        else setSendProblem({ kind: 'failed', error });
        // Nothing was accepted: give the text back so it is not lost.
        if (!started) setDraft(current => (current === '' ? text : current));
      }
    } finally {
      if (convId !== undefined && started) {
        // The server's copy is the truth; keep the local one on screen until it has loaded.
        await Promise.all([client.refetchQueries({ queryKey: conversationKey(convId) }), client.invalidateQueries({ queryKey: conversationsKey })]).catch(() => undefined);
      }
      setLiveState(null);
      setBusy(false);
      if (abortRef.current === controller) abortRef.current = null;
      sendingRef.current = null;
    }
  }

  function pick(question: string) {
    setDraft(question);
    inputRef.current?.focus();
  }

  const notFound = detail.error instanceof ApiError && detail.error.status === 404;
  const title = detail.data?.conversation.title ?? '';
  let body;
  if (id !== undefined && messages.length === 0 && !live) {
    if (detail.isPending)
      body = (
        <div role="status" aria-label={t('loading', { ns: 'common' })} className="flex flex-col gap-3 pt-10">
          <div className="ui-skeleton h-5 w-1/3 rounded-lg" />
          <div className="ui-skeleton h-16 w-full rounded-lg" />
        </div>
      );
    else if (notFound) body = <EmptyState title={t('conversation.notFound')} action={<Button onClick={() => navigate('/assistant')}>{t('newConversation')}</Button>} />;
    else if (detail.isError) body = <EmptyState tone="bad" title={t('conversation.loadFailed', { reason: detail.error.message })} action={<Button onClick={() => void detail.refetch()}>{t('conversation.retry')}</Button>} />;
    else body = busy ? null : <Welcome onPick={pick} />;
  } else if (id === undefined && !busy) {
    body = <Welcome onPick={pick} />;
  } else {
    body = (
      <MessageList
        messages={messages}
        liveId={live?.assistant.id ?? null}
        notices={live?.notices ?? []}
        loadStep={fetchStep}
        earlier={
          hasMore
            ? { loading: loadingEarlier, error: earlierError && (earlierError.error instanceof ApiError ? earlierError.error.message : t('earlier.tryAgain')), onLoad: () => void loadEarlier() }
            : undefined
        }
      />
    );
  }

  const sendError = sendProblem && (sendProblem.kind === 'interrupted' ? t('send.interrupted') : sendProblem.error instanceof ApiError ? sendProblem.error.message : t('send.failed'));

  return (
    <div className="flex h-full flex-col">
      <TitleBar id={id} title={title} onBeforeDelete={() => abortRef.current?.abort()} onDeleted={() => navigate('/assistant')} />
      <div
        ref={scrollRef}
        onScroll={event => {
          const element = event.currentTarget;
          stickRef.current = element.scrollHeight - element.scrollTop - element.clientHeight < 80;
        }}
        className="min-h-0 flex-1 overflow-y-auto"
      >
        <div className="mx-auto w-full max-w-[880px] px-7 pb-4 pt-6">{body}</div>
      </div>
      {sendError && (
        <p role="alert" className="m-0 mx-auto w-full max-w-[920px] px-7 pb-1 text-[13px] text-bad">
          {sendError}
        </p>
      )}
      <Composer
        models={models.data}
        modelsLoading={models.isPending}
        modelsError={models.error?.message}
        noModel={noModel}
        isAdmin={me.data?.role === 'admin'}
        busy={busy}
        draft={draft}
        onDraft={setDraft}
        inputRef={inputRef}
        onSend={input => void send(input)}
        onStop={() => abortRef.current?.abort()}
      />
    </div>
  );
}

/** /assistant is a blank new conversation; /assistant/:id is one that exists. */
export function AssistantPage() {
  return (
    <Routes>
      <Route path=":id?" element={<Chat />} />
      <Route path="*" element={<Navigate to="/assistant" replace />} />
    </Routes>
  );
}
