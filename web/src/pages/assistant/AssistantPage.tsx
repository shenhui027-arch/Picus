import { useQueryClient } from '@tanstack/react-query';
import { ArrowDown, ArrowUpRight, Check, Info, Pencil, Trash2, X } from 'lucide-react';
import { useCallback, useEffect, useLayoutEffect, useRef, useState } from 'react';
import { useTranslation } from 'react-i18next';
import { Navigate, Route, Routes, useNavigate, useParams } from 'react-router';
import { ApiError } from '../../lib/api';
import { useMe } from '../../lib/session';
import { Button, EmptyState, Tooltip } from '../../ui';
import { Composer, type ComposerSettings } from './Composer';
import { MessageList, type ShownMessage } from './MessageList';
import { conversationKey, conversationsKey, createConversation, fetchEarlier, fetchStep, stopReply, useChatModels, useConversation, useDeleteConversation, useRenameConversation } from './api';
import { useFollow, useFramePacer } from './follow';
import { applyEvent, type Live } from './live';
import { replyCodes, retryReply, sendMessage, type ReplyOptions } from './stream';
import type { Message, StreamEvent } from './types';

const exampleKeys = ['errors', 'incidents', 'offline', 'runbook'] as const;

function Welcome({ onPick, idle }: { onPick: (question: string) => void; idle: boolean }) {
  const { t } = useTranslation('assistant');
  return (
    <div className="flex flex-1 flex-col justify-center gap-5 pb-10">
      <h2 className="m-0 text-xl font-semibold leading-7">{t('welcome.title')}</h2>
      {!idle && (
        <div className="grid gap-2 sm:grid-cols-2">
          {exampleKeys.map(key => {
            const question = t(`welcome.examples.${key}`);
            return (
              <button
                key={key}
                type="button"
                onClick={() => onPick(question)}
                className="group flex items-center gap-2 rounded-xl border border-line bg-panel px-3.5 py-2.5 text-left text-[13px] leading-5 text-muted motion-fast transition-colors hover:border-line-strong hover:bg-panel-2 hover:text-fg"
              >
                <span className="min-w-0 flex-1">{question}</span>
                <ArrowUpRight size={14} aria-hidden className="shrink-0 text-dim opacity-0 motion-fast transition-[opacity,transform] group-hover:translate-x-0.5 group-hover:opacity-100" />
              </button>
            );
          })}
        </div>
      )}
    </div>
  );
}

const iconButton = 'grid size-7 place-items-center rounded-md motion-fast transition-colors';

/** Title, rename and delete of the open conversation. */
function TitleBar({ id, title, onDeleted, onBeforeDelete }: { id: string | undefined; title: string; onDeleted: () => void; onBeforeDelete: () => void }) {
  const { t } = useTranslation('assistant');
  const navigate = useNavigate();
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
          <h1 className="m-0 min-w-0 truncate text-base font-semibold leading-6">{title}</h1>
          {id !== undefined && !confirming && (
            <span className="flex items-center gap-0.5">
              <Tooltip content={t('title.rename')}>
                <button
                  type="button"
                  aria-label={t('title.rename')}
                  onClick={() => {
                    setText(title === t('newConversation') ? '' : title);
                    setEditing(true);
                  }}
                  className={`${iconButton} text-dim hover:bg-panel hover:text-fg`}
                >
                  <Pencil size={14} aria-hidden />
                </button>
              </Tooltip>
              <Tooltip content={t('title.delete')}>
                <button type="button" aria-label={t('title.delete')} onClick={() => setConfirming(true)} className={`${iconButton} text-dim hover:bg-panel hover:text-bad`}>
                  <Trash2 size={14} aria-hidden />
                </button>
              </Tooltip>
            </span>
          )}
          {confirming && (
            <span role="alertdialog" aria-label={t('title.confirmLabel')} className="ui-reveal flex flex-wrap items-center gap-2 text-[13px] text-muted">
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
              <Button size="sm" onClick={() => setConfirming(false)}>
                {t('title.cancelAction')}
              </Button>
              {remove.isError && <span role="alert" className="text-xs text-bad">{t('title.deleteFailed', { error: remove.error.message })}</span>}
            </span>
          )}
        </>
      )}
      <span className="ml-auto" />
      <Button onClick={() => navigate('/assistant')}>{t('newConversation')}</Button>
    </header>
  );
}

interface LiveState {
  convId: string;
  live: Live;
}

/** What was just sent, shown at once while the server sets the reply up. */
interface Pending {
  key: string;
  text: string;
}

const retryable = new Set(['failed', 'stopped', 'limit']);

function placeholder(id: number, role: 'user' | 'assistant', content: string): Message {
  return { id, role, content, status: role === 'user' ? 'complete' : 'streaming', error: '', notice: '', model_name: '', run_id: null, created_at: new Date().toISOString(), steps: [] };
}

function Chat() {
  const { id } = useParams();
  const navigate = useNavigate();
  const client = useQueryClient();
  const { t, i18n } = useTranslation('assistant');
  const me = useMe();
  const models = useChatModels();
  const detail = useConversation(id);

  const [draft, setDraft] = useState('');
  const [liveState, setLiveState] = useState<LiveState | null>(null);
  const [pending, setPending] = useState<Pending | null>(null);
  // The reply a retry replaces: hidden from the moment the retry starts.
  const [replacing, setReplacing] = useState<number | null>(null);
  const [busy, setBusy] = useState(false);
  const [sendError, setSendError] = useState<string | null>(null);
  const [noModel, setNoModel] = useState(false);
  const [picked, setPicked] = useState<number | null>(null);
  const [reasoningPick, setReasoningPick] = useState<ComposerSettings['reasoning']>('');
  const [useKnowledge, setUseKnowledge] = useState(true);
  const inputRef = useRef<HTMLTextAreaElement>(null);
  const abortRef = useRef<AbortController | null>(null);
  // The conversation the running send belongs to ('pending' while it is still being created).
  const sendingRef = useRef<string | null>(null);
  const targetRef = useRef('');
  const scrollRef = useRef<HTMLDivElement>(null);
  const contentRef = useRef<HTMLDivElement>(null);
  const anchorRef = useRef<{ top: number; height: number } | null>(null);
  // Keeps the element of a sent message the same from the moment it is sent to the server's copy.
  const keysRef = useRef(new Map<number, string>());
  const sentCount = useRef(0);
  // Messages newer than this rise in; what a conversation opens with does not.
  const enterRef = useRef<{ id: string | undefined; after: number } | null>(null);
  const [earlier, setEarlier] = useState<{ convId: string; messages: Message[]; hasMore: boolean } | null>(null);
  const [loadingEarlier, setLoadingEarlier] = useState(false);
  const [earlierError, setEarlierError] = useState<string | null>(null);
  const follow = useFollow(scrollRef, contentRef, busy);
  const pacer = useFramePacer((events: StreamEvent[]) =>
    setLiveState(previous => {
      const target = targetRef.current;
      let live = previous && previous.convId === target ? previous.live : null;
      for (const event of events) live = applyEvent(live, event);
      return live ? { convId: target, live } : null;
    }),
  );

  // Leaving the conversation a stream belongs to cancels it; the server keeps what was produced.
  useEffect(() => {
    if (sendingRef.current !== null && sendingRef.current !== 'pending' && sendingRef.current !== id) {
      abortRef.current?.abort();
      pacer.reset();
    }
    follow.toBottom(false);
    setEarlierError(null);
  }, [id]);
  useEffect(() => () => abortRef.current?.abort(), []);
  // The conversation's messages arriving, and the server's copy replacing the streamed reply, keep the end in view.
  const loaded = detail.data !== undefined;
  useEffect(() => {
    if (loaded || !busy) follow.settle();
  }, [loaded, busy, follow.settle]);

  const enabled = (models.data?.items ?? []).filter(model => model.enabled);
  const defaultId = models.data?.defaults.chat ?? null;
  const conversationModel = detail.data?.conversation.model_id ?? null;
  const model = enabled.find(item => item.id === picked) ?? enabled.find(item => item.id === conversationModel) ?? enabled.find(item => item.id === defaultId) ?? enabled[0];
  // A level is only sent to a model that takes one.
  const reasoning = model?.reasoning ? reasoningPick : '';
  const missing = noModel || (models.data !== undefined && enabled.length === 0);

  const live = liveState && liveState.convId === id ? liveState.live : null;
  // Older pages the reader asked for sit before the newest page; a refetch of the newest page may overlap them.
  const older = earlier && earlier.convId === id ? earlier : null;
  const newest = detail.data?.messages ?? [];
  const newestIds = new Set(newest.map(message => message.id));
  const stored = [...(older?.messages.filter(message => !newestIds.has(message.id)) ?? []), ...newest].filter(
    message => message.id !== replacing && (!live || (message.id !== live.user.id && message.id !== live.assistant.id)),
  );
  const ours = busy && (sendingRef.current === 'pending' || sendingRef.current === id);
  let tail: Message[] = [];
  if (live) tail = [live.user, live.assistant];
  else if (ours && pending) tail = pending.text ? [placeholder(-1, 'user', pending.text), placeholder(-2, 'assistant', '')] : [placeholder(-2, 'assistant', '')];
  const messages: ShownMessage[] = [...stored, ...tail].map(message => ({
    message,
    key: message.id === -1 ? `${pending?.key}-u` : message.id === -2 ? `${pending?.key}-a` : keysRef.current.get(message.id),
  }));
  const hasMore = older ? older.hasMore : !!detail.data?.has_more;
  const lastMessage = messages[messages.length - 1]?.message;
  const retryId = !busy && lastMessage?.role === 'assistant' && retryable.has(lastMessage.status) && lastMessage.id > 0 ? lastMessage.id : null;

  if (enterRef.current?.id !== id) {
    if (id === undefined || sendingRef.current === id) enterRef.current = { id, after: 0 };
    else if (detail.data) enterRef.current = { id, after: Math.max(0, ...detail.data.messages.map(message => message.id)) };
  }
  const entering = enterRef.current;
  const enterAfter = entering && entering.id === id ? entering.after : Number.MAX_SAFE_INTEGER;

  // After older messages were added on top, keep what the reader was looking at where it was.
  useLayoutEffect(() => {
    const element = scrollRef.current;
    const anchor = anchorRef.current;
    if (!element || !anchor) return;
    element.scrollTop = anchor.top + element.scrollHeight - anchor.height;
    anchorRef.current = null;
  }, [messages.length]);

  async function loadEarlier() {
    const element = scrollRef.current;
    const first = messages[0]?.message;
    if (id === undefined || !element || !first || loadingEarlier) return;
    setLoadingEarlier(true);
    setEarlierError(null);
    try {
      const page = await fetchEarlier(id, first.id);
      follow.release();
      anchorRef.current = { top: element.scrollTop, height: element.scrollHeight };
      setEarlier({ convId: id, messages: [...page.messages, ...(older?.messages ?? [])], hasMore: page.has_more });
    } catch (error) {
      setEarlierError(error instanceof ApiError ? error.message : t('page.retry'));
    } finally {
      setLoadingEarlier(false);
    }
  }

  // Always the latest `reply`, behind a function that never changes: the list's rows are memoized.
  const replyRef = useRef(reply);
  replyRef.current = reply;
  const retryLast = useCallback(() => void replyRef.current(null), []);

  /** Sends `text`, or with null retries the last reply; both stream the same way. */
  async function reply(text: string | null) {
    setSendError(null);
    setNoModel(false);
    setBusy(true);
    const controller = new AbortController();
    abortRef.current = controller;
    sendingRef.current = id ?? 'pending';
    const key = `out-${++sentCount.current}`;
    setPending({ key, text: text ?? '' });
    if (text === null) setReplacing(retryId);
    else setDraft('');
    follow.toBottom();
    let convId = id;
    let started = false;
    const options: ReplyOptions = { model_id: model?.id ?? null, use_knowledge: useKnowledge, reasoning, language: i18n.resolvedLanguage ?? 'zh-CN' };
    try {
      if (convId === undefined) {
        convId = String((await createConversation()).id);
        if (controller.signal.aborted) return;
        // Set before navigating so the id change is not mistaken for the reader leaving.
        sendingRef.current = convId;
        enterRef.current = { id: convId, after: 0 };
        navigate(`/assistant/${convId}`);
      }
      const target = convId;
      targetRef.current = target;
      const onEvent = (event: StreamEvent) => {
        if (event.type === 'start') {
          started = true;
          if (text !== null) keysRef.current.set(event.user_message.id, `${key}-u`);
          keysRef.current.set(event.assistant_message.id, `${key}-a`);
          void client.invalidateQueries({ queryKey: conversationsKey });
        }
        pacer.push(event);
      };
      const finished = text === null ? await retryReply(target, options, controller.signal, onEvent) : await sendMessage(target, text, options, controller.signal, onEvent);
      await pacer.flush();
      if (!finished) setSendError(t('page.interrupted'));
    } catch (error) {
      pacer.reset();
      if (!controller.signal.aborted) {
        if (error instanceof ApiError && error.code === replyCodes.noModel) setNoModel(true);
        else setSendError(error instanceof ApiError ? error.message : t('page.sendFailed'));
        // Nothing was accepted: give the text back so it is not lost.
        if (!started && text !== null) setDraft(current => (current === '' ? text : current));
      }
    } finally {
      if (convId !== undefined && started) {
        // The server's copy is the truth; keep the local one on screen until it has loaded.
        await Promise.all([client.refetchQueries({ queryKey: conversationKey(convId) }), client.invalidateQueries({ queryKey: conversationsKey })]).catch(() => undefined);
      }
      setLiveState(null);
      setPending(null);
      setReplacing(null);
      setBusy(false);
      if (abortRef.current === controller) abortRef.current = null;
      sendingRef.current = null;
    }
  }

  function stop() {
    const target = sendingRef.current;
    if (target && target !== 'pending') void stopReply(target).catch(() => undefined);
    abortRef.current?.abort();
  }

  function pick(question: string) {
    setDraft(question);
    inputRef.current?.focus();
  }

  const notFound = detail.error instanceof ApiError && detail.error.status === 404;
  const title = detail.data?.conversation.title || t('newConversation');
  let body;
  if (id !== undefined && messages.length === 0) {
    if (detail.isPending) body = <p role="status" className="m-0 pt-10 text-[13px] text-dim">{t('page.loading')}</p>;
    else if (notFound) body = <EmptyState title={t('page.notFound')} action={<Button onClick={() => navigate('/assistant')}>{t('newConversation')}</Button>} />;
    else if (detail.isError) body = <EmptyState tone="bad" title={t('page.loadFailed', { error: detail.error.message })} action={<Button onClick={() => void detail.refetch()}>{t('page.retry')}</Button>} />;
    else body = <Welcome onPick={pick} idle={missing} />;
  } else if (id === undefined && messages.length === 0) {
    body = <Welcome onPick={pick} idle={missing} />;
  } else {
    body = (
      <MessageList
        messages={messages}
        liveId={live?.assistant.id ?? (tail.length > 0 ? -2 : null)}
        notices={live?.notices ?? []}
        loadStep={fetchStep}
        earlier={hasMore ? { loading: loadingEarlier, error: earlierError, onLoad: () => void loadEarlier() } : undefined}
        enterAfter={enterAfter}
        retryId={retryId}
        onRetry={retryLast}
      />
    );
  }

  return (
    <div className="flex h-full flex-col">
      <TitleBar id={id} title={title} onBeforeDelete={() => abortRef.current?.abort()} onDeleted={() => navigate('/assistant')} />
      <div className="relative min-h-0 flex-1">
        <div ref={scrollRef} onScroll={follow.onScroll} className="h-full overflow-y-auto [scrollbar-gutter:stable_both-edges]">
          <div ref={contentRef} className="mx-auto flex min-h-full w-full max-w-[840px] flex-col px-6 pb-8 pt-6">
            {body}
          </div>
        </div>
        <Tooltip content={t('page.toBottom')}>
          <button
            type="button"
            aria-label={t('page.toBottom')}
            tabIndex={follow.atBottom ? -1 : 0}
            aria-hidden={follow.atBottom}
            onClick={() => follow.toBottom()}
            className={`absolute bottom-3 left-1/2 z-10 grid size-8 -translate-x-1/2 place-items-center rounded-full border border-line-strong bg-panel text-muted shadow-lg shadow-code-bg/60 motion-base transition-[opacity,transform,color] hover:text-fg ${
              follow.atBottom ? 'pointer-events-none translate-y-2 opacity-0' : 'opacity-100'
            }`}
          >
            <ArrowDown size={15} aria-hidden />
            {follow.unread && <span className="chat-pop absolute -right-0.5 -top-0.5 size-2.5 rounded-full border-2 border-bg bg-accent-fg" />}
          </button>
        </Tooltip>
      </div>
      {detail.data?.conversation.role_cap === 'viewer' && (
        <p className="m-0 mx-auto flex w-full max-w-[840px] items-center gap-1.5 px-7 pb-1.5 text-xs text-dim">
          <Info size={13} aria-hidden className="shrink-0" />
          {t('page.viewerCap')}
        </p>
      )}
      {sendError && (
        <p role="alert" className="ui-reveal m-0 mx-auto w-full max-w-[840px] px-7 pb-1 text-[13px] text-bad">
          {sendError}
        </p>
      )}
      <Composer
        models={enabled}
        defaultId={defaultId}
        modelsLoading={models.isPending}
        modelsError={models.error?.message}
        missing={missing}
        isAdmin={me.data?.role === 'admin'}
        busy={busy}
        draft={draft}
        onDraft={setDraft}
        inputRef={inputRef}
        settings={{ modelId: model?.id ?? null, reasoning, useKnowledge }}
        onSettings={next => {
          if (next.modelId !== undefined) setPicked(next.modelId);
          if (next.reasoning !== undefined) setReasoningPick(next.reasoning);
          if (next.useKnowledge !== undefined) setUseKnowledge(next.useKnowledge);
        }}
        usage={detail.data?.usage}
        replied={messages.some(({ message }) => message.role === 'assistant' && message.id > 0)}
        onSend={() => void reply(draft.trim())}
        onStop={stop}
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
