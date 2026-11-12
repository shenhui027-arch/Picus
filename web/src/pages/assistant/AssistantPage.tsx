import { useQueryClient } from '@tanstack/react-query';
import { Check, Pencil, Trash2, X } from 'lucide-react';
import { useEffect, useLayoutEffect, useRef, useState } from 'react';
import { Navigate, Route, Routes, useNavigate, useParams } from 'react-router';
import { ApiError } from '../../lib/api';
import { useMe } from '../../lib/session';
import { Button, EmptyState } from '../../ui';
import { Composer, type SendInput } from './Composer';
import { MessageList } from './MessageList';
import { conversationKey, conversationsKey, createConversation, fetchEarlier, fetchStep, useChatModels, useConversation, useDeleteConversation, useRenameConversation } from './api';
import { applyEvent, type Live } from './live';
import type { Message } from './types';
import { SendError, sendMessage } from './stream';

const examples = ['过去一小时哪个服务的错误率最高？', '最近有哪些进行中的事件？', '哪些设备现在离线？', '知识库里有没有处理磁盘告警的 runbook？'];

function Welcome({ onPick }: { onPick: (question: string) => void }) {
  return (
    <div className="flex flex-col gap-4 pt-10">
      <div>
        <h2 className="m-0 text-lg font-semibold leading-[26px]">有什么想查的？</h2>
        <p className="m-0 mt-1 max-w-[640px] text-[13px] leading-5 text-muted">
          我可以查指标、日志、调用链、设备、事件和知识库，帮你把线索串起来。这一期我只读不写：不会改动任何被管环境，我的结论只是候选，请你确认。
        </p>
      </div>
      <div className="flex flex-wrap gap-2">
        {examples.map(question => (
          <button key={question} type="button" onClick={() => onPick(question)} className="rounded-lg border border-line-strong bg-panel px-3 py-2 text-left text-[13px] leading-5 hover:bg-panel-2">
            {question}
          </button>
        ))}
      </div>
    </div>
  );
}

/** Title, rename and delete of the open conversation. */
function TitleBar({ id, title, onDeleted, onBeforeDelete }: { id: string | undefined; title: string; onDeleted: () => void; onBeforeDelete: () => void }) {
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
          <input
            autoFocus
            aria-label="会话标题"
            value={text}
            maxLength={100}
            onChange={event => setText(event.target.value)}
            onKeyDown={event => event.key === 'Escape' && setEditing(false)}
            className="h-8 min-w-0 max-w-[420px] flex-1 rounded-lg border border-line-strong bg-panel px-2.5 text-base font-semibold outline-none focus:border-accent-fg"
          />
          <button type="submit" aria-label="保存标题" title="保存标题" disabled={rename.isPending} className="grid size-7 place-items-center rounded-md text-ok hover:bg-panel">
            <Check size={15} aria-hidden />
          </button>
          <button type="button" aria-label="取消改名" title="取消改名" onClick={() => setEditing(false)} className="grid size-7 place-items-center rounded-md text-dim hover:bg-panel hover:text-fg">
            <X size={15} aria-hidden />
          </button>
          {rename.isError && <span role="alert" className="text-xs text-bad">改名失败：{rename.error.message}</span>}
        </form>
      ) : (
        <>
          <h1 className="m-0 min-w-0 truncate text-base font-semibold leading-6">{title}</h1>
          {id !== undefined && !confirming && (
            <span className="flex items-center gap-0.5">
              <button
                type="button"
                aria-label="重命名会话"
                title="重命名会话"
                onClick={() => {
                  setText(title === '新会话' ? '' : title);
                  setEditing(true);
                }}
                className="grid size-7 place-items-center rounded-md text-dim hover:bg-panel hover:text-fg"
              >
                <Pencil size={14} aria-hidden />
              </button>
              <button type="button" aria-label="删除会话" title="删除会话" onClick={() => setConfirming(true)} className="grid size-7 place-items-center rounded-md text-dim hover:bg-panel hover:text-bad">
                <Trash2 size={14} aria-hidden />
              </button>
            </span>
          )}
          {confirming && (
            <span role="alertdialog" aria-label="确认删除会话" className="flex items-center gap-2 text-[13px] text-muted">
              删除这个会话和它的全部消息？删除后无法恢复。
              <Button
                size="sm"
                variant="danger"
                disabled={remove.isPending}
                onClick={() => {
                  onBeforeDelete();
                  remove.mutate(undefined, { onSuccess: onDeleted });
                }}
              >
                删除
              </Button>
              <Button size="sm" onClick={() => setConfirming(false)}>取消</Button>
              {remove.isError && <span role="alert" className="text-xs text-bad">删除失败：{remove.error.message}</span>}
            </span>
          )}
        </>
      )}
      <span className="ml-auto" />
      <NewConversationButton />
    </header>
  );
}

function NewConversationButton() {
  const navigate = useNavigate();
  return <Button onClick={() => navigate('/assistant')}>新会话</Button>;
}

interface LiveState {
  convId: string;
  live: Live;
}

function Chat() {
  const { id } = useParams();
  const navigate = useNavigate();
  const client = useQueryClient();
  const me = useMe();
  const models = useChatModels();
  const detail = useConversation(id);

  const [draft, setDraft] = useState('');
  const [liveState, setLiveState] = useState<LiveState | null>(null);
  const [busy, setBusy] = useState(false);
  const [sendError, setSendError] = useState<string | null>(null);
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
  const [earlierError, setEarlierError] = useState<string | null>(null);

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
      setEarlierError(error instanceof ApiError ? error.message : '请重试');
    } finally {
      setLoadingEarlier(false);
    }
  }

  async function send(input: SendInput) {
    setSendError(null);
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
      if (!finished) setSendError('连接中断了，下面显示的是服务器上已保存的内容。');
    } catch (error) {
      if (!controller.signal.aborted) {
        if (error instanceof SendError && error.code === 'no_model') setNoModel(true);
        else setSendError(error instanceof ApiError ? error.message : '发送失败，请重试');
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
  const title = detail.data?.conversation.title || '新会话';
  let body;
  if (id !== undefined && messages.length === 0 && !live) {
    if (detail.isPending) body = <p role="status" className="m-0 pt-10 text-[13px] text-dim">正在加载会话…</p>;
    else if (notFound)
      body = (
        <EmptyState title="找不到这个会话" action={<Button onClick={() => navigate('/assistant')}>新会话</Button>}>
          它可能已被删除，或属于其他用户。
        </EmptyState>
      );
    else if (detail.isError)
      body = (
        <EmptyState tone="bad" title="会话加载失败" action={<Button onClick={() => void detail.refetch()}>重试</Button>}>
          {detail.error.message}。检查网络后重试。
        </EmptyState>
      );
    else body = busy ? null : <Welcome onPick={pick} />;
  } else if (id === undefined && !busy) {
    body = <Welcome onPick={pick} />;
  } else {
    body = <MessageList
        messages={messages}
        liveId={live?.assistant.id ?? null}
        notices={live?.notices ?? []}
        loadStep={fetchStep}
        earlier={hasMore ? { loading: loadingEarlier, error: earlierError, onLoad: () => void loadEarlier() } : undefined}
      />;
  }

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
