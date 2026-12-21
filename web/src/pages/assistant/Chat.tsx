import { useQueryClient } from '@tanstack/react-query';
import { AlertTriangle, ArrowDown, ArrowUpLeft, ArrowUpRight, Bell, BookOpen, ChartLine, Info, MessageSquareOff, PanelRightClose, PanelRightOpen, Server } from 'lucide-react';
import { useCallback, useEffect, useLayoutEffect, useMemo, useRef, useState, type ReactNode, type RefObject } from 'react';
import { useTranslation } from 'react-i18next';
import { Link } from 'react-router';
import { PicusMark } from '../../app/PicusMark';
import { ApiError } from '../../lib/api';
import { assistantDock, type DockPrompt, type PageSubject, type TrendAttachment } from '../../lib/assistantDock';
import { useIsAdmin } from '../../lib/session';
import { Button, buttonClass, EmptyState, IconButton, SkeletonRows, Tooltip, toast } from '../../ui';
import { usePageTemplates } from '../reports/api';
import type { PageTemplate } from '../reports/types';
import { exceedsSelectionBudget, maxFollowups, type SelectionRef } from '../../genui/selection';
import { editSelections, type FollowupRef, type FollowupSelection } from '../../genui/followup';
import { Composer, type ComposerSettings } from './Composer';
import { ContextPanel } from './ContextPanel';
import { ConvertReportDialog } from './ConvertReportDialog';
import { MessageList, type ShownMessage } from './MessageList';
import { unusedSteers } from './activity';
import { conversationKey, conversationsKey, createConversation, discardConversation, fetchConversation, fetchEarlier, fetchStep, steerReply, stopReply, useChatModels, useCompactConversation, useConversation } from './api';
import { useFollow, useFramePacer } from './follow';
import { applyEvent, stopLocally, type Live } from './live';
import type { Answering } from './QuestionCard';
import { answerQuestion, conversationSubject, replyCodes, retryReply, sendMessage, settleReply, shouldRestoreAbortedDraft, type ReplyContext, type ReplyOptions } from './stream';
import type { Message, StreamEvent } from './types';
import './assistant.css';

export type ChatVariant = 'page' | 'panel';

const suggestions = [
  { key: 'errors', Icon: ChartLine },
  { key: 'incidents', Icon: Bell },
  { key: 'offline', Icon: Server },
  { key: 'runbook', Icon: BookOpen },
] as const;

// The curve of the console's transitions (--ease-smooth), for animations started from script.
const easeSmooth = 'cubic-bezier(0.2, 0.8, 0.2, 1)';
const reducedMotion = () => window.matchMedia('(prefers-reduced-motion: reduce)').matches;

/** Questions are editable starting points. Nothing is sent by picking one. */
function Examples({ onPick }: { onPick: (question: string) => void }) {
  const { t } = useTranslation('assistant');
  return (
    <div className="assistant-examples">
      {suggestions.map(({ key, Icon }) => {
        const question = t(`welcome.examples.${key}`);
        return (
          <button key={key} type="button" onClick={() => onPick(question)}>
            <Icon size={16} strokeWidth={1.8} aria-hidden />
            <span>{question}</span>
            <ArrowUpLeft size={15} aria-hidden />
          </button>
        );
      })}
    </div>
  );
}

function Welcome({ onPick, missing, isAdmin, variant }: {
  onPick: (question: string) => void; missing: boolean; isAdmin: boolean; variant: ChatVariant;
}) {
  const { t } = useTranslation('assistant');
  return (
    <div className="assistant-welcome">
      <div className="assistant-greeting">
        <PicusMark size={32} />
        <h2>{missing ? t(isAdmin ? 'composer.noModel' : 'composer.askAdmin') : t('welcome.title')}</h2>
      </div>
      {missing && isAdmin && (
        <Link to="/settings/models" className={buttonClass({ variant: 'primary' })}>
          {t('composer.setup')}<ArrowUpRight size={15} aria-hidden />
        </Link>
      )}
      {variant === 'panel' && !missing && <Examples onPick={onPick} />}
    </div>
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
  selections?: SelectionRef[];
}

interface ComposerDraft {
  text: string;
  selections?: FollowupSelection[];
  trends?: TrendAttachment[];
  overflow?: boolean;
  undo?: Pick<ComposerDraft, 'selections' | 'trends'>;
  template?: PageTemplate | null;
}

// Keep one reversible edit per draft. Never capture the prompt, tool actions or send state.
function changeSources(current: ComposerDraft, selections?: FollowupSelection[], trends?: TrendAttachment[]): ComposerDraft {
  if (current.selections === selections && current.trends === trends) return current;
  return { ...current, selections, trends, overflow: false, undo: { selections: current.selections, trends: current.trends } };
}

function attachTrends(current: ComposerDraft, items: TrendAttachment[]): ComposerDraft {
  const unique = new Map(current.trends?.map(item => [item.key, item]));
  for (const item of items) unique.set(item.key, item);
  const room = maxFollowups - (current.selections?.length ?? 0);
  if (unique.size > room) return { ...current, overflow: true };
  const trends = [...unique.values()];
  return { ...current, trends: trends.length ? trends : undefined, overflow: false };
}

const retryable = new Set(['failed', 'stopped', 'limit']);

function placeholder(id: number, role: 'user' | 'assistant', content: string): Message {
  return { id, role, content, status: role === 'user' ? 'complete' : 'streaming', error: '', notice: '', model_name: '', run_id: null, created_at: new Date().toISOString(), steps: [] };
}

/** What the caller's header needs: the open conversation and a way to cut its stream before deleting it. */
export interface ChatHeader {
  id: string | undefined;
  title: string;
  onBeforeDelete: () => void;
  busy: boolean;
  canNew: boolean;
  onNew: () => void;
  canConvert: boolean;
  onConvert: () => void;
  contextToggle: ReactNode;
  compactNow: () => void;
  compacting: boolean;
}

interface ChatProps {
  /** The open conversation; undefined is a blank new one. */
  id: string | undefined;
  /** Moves to another conversation (or a new one): a navigation on the page, a state change in the drawer. */
  onOpen: (id: string | undefined) => void;
  variant: ChatVariant;
  narrow?: boolean;
  header: (info: ChatHeader) => ReactNode;
  /** What the reader is looking at; sent with a new message while shown. */
  subject?: PageSubject | null;
  onDismissSubject?: () => void;
  /** Text to place in the input (never sent on its own); applied whenever `seq` changes. */
  prompt?: DockPrompt | null;
  /** Optional template key pre-selected from URL (?template=...). */
  initialTemplateKey?: string;
  onTemplateConsumed?: () => void;
  /** The input, for a caller that moves focus into it. */
  inputRef?: RefObject<HTMLTextAreaElement | null>;
}

/** One conversation: its messages, the stream of the reply being written, and the input. Shared by the page and the drawer. */
export function Chat({ id, onOpen, variant, narrow, header, subject = null, onDismissSubject, prompt, initialTemplateKey, onTemplateConsumed, inputRef: givenInputRef }: ChatProps) {
  const client = useQueryClient();
  const { t, i18n } = useTranslation('assistant');
  const isAdmin = useIsAdmin();
  const models = useChatModels();
  const detail = useConversation(id);
  const panel = variant === 'panel';
  const workspace = useRef<HTMLDivElement>(null);
  const [contextOpen, setContextOpen] = useState(false);
  const [toolsRequest, setToolsRequest] = useState(0);
  const [compactWidth, setCompactWidth] = useState(false);
  useLayoutEffect(() => {
    const box = workspace.current;
    if (!box || variant === 'panel' || narrow) return;
    const measure = () => setCompactWidth(box.clientWidth < 780);
    measure();
    const observer = new ResizeObserver(measure);
    observer.observe(box);
    return () => observer.disconnect();
  }, [variant, narrow]);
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

  const templatesQuery = usePageTemplates(true, 'assistant');
  const templateItems = templatesQuery.data?.items ?? [];

  // Keep unsent text and its source together, scoped to this chat and conversation.
  const [drafts, setDrafts] = useState(() => new Map<string | undefined, ComposerDraft>());
  const { text: draft, selections, trends, overflow, undo, template: selectedTemplate } = drafts.get(id) ?? { text: '' };
  const pageRefs = useMemo(() => trends?.map(item => 'report' in item ? { kind: 'report' as const, report: item.report, field: item.field, rows: item.rows, from_ms: item.from_ms, to_ms: item.to_ms } : { kind: 'page' as const, page: item.page }), [trends]);
  const tooLarge = useMemo(() => pageRefs && exceedsSelectionBudget(pageRefs), [pageRefs]);
  const updateDraft = useCallback((change: (current: ComposerDraft) => ComposerDraft, target = id) => {
    setDrafts(previous => {
      const next = new Map(previous);
      const value = change(previous.get(target) ?? { text: '' });
      if (value.text || value.selections?.length || value.trends?.length || value.undo || value.template || value.overflow) next.set(target, value);
      else next.delete(target);
      return next;
    });
  }, [id]);
  function setDraft(value: string | ((text: string) => string)) {
    updateDraft(current => ({ ...current, text: typeof value === 'string' ? value : value(current.text) }));
  }
  function setSelectedTemplate(template: PageTemplate | null) {
    updateDraft(current => ({ ...current, template }));
  }
  const [convertState, setConvertState] = useState<{ open: boolean; messageId?: number }>({ open: false });
  const [liveState, setLiveState] = useState<LiveState | null>(null);
  const [pending, setPending] = useState<Pending | null>(null);
  // The reply a retry replaces: hidden from the moment the retry starts.
  const [replacing, setReplacing] = useState<number | null>(null);
  // The choice being sent: its card shows it as made, and its message has no bubble of its own.
  const [answering, setAnswering] = useState<Answering | null>(null);
  const [busy, setBusy] = useState(false);
  const [sendError, setSendError] = useState<string | null>(null);
  const [noModel, setNoModel] = useState(false);
  const [picked, setPicked] = useState<number | null>(null);
  const [reasoningPick, setReasoningPick] = useState<ComposerSettings['reasoning']>('');
  const [useKnowledge, setUseKnowledge] = useState(true);
  const ownInputRef = useRef<HTMLTextAreaElement>(null);
  const inputRef = givenInputRef ?? ownInputRef;
  const abortRef = useRef<AbortController | null>(null);
  const stopSendRef = useRef<(() => void) | null>(null);
  // The conversation the running send belongs to ('pending' while it is still being created).
  const sendingRef = useRef<string | null>(null);
  // What the user added while the reply was written, and the reply as last seen: what the run did
  // not take up when it ends (or is stopped) goes back into the box instead of being lost.
  const steersRef = useRef<string[]>([]);
  const liveRef = useRef<LiveState | null>(null);
  liveRef.current = liveState;
  // The conversation on screen as of the latest render, for a send that was waiting meanwhile.
  const idRef = useRef(id);
  idRef.current = id;
  const selectSource = useCallback((source: FollowupSelection | null, replace?: FollowupRef | FollowupRef[]) => {
    if (!id || idRef.current !== id) return;
    updateDraft(current => {
      const previous = current.selections ?? [];
      const next = editSelections(previous, source, replace);
      if (next === previous) return current;
      if (!next || next.length + (current.trends?.length ?? 0) > maxFollowups) return { ...current, overflow: true };
      return changeSources(current, next.length ? next : undefined, current.trends);
    });
    setSendError(null);
  }, [id, updateDraft]);
  const clearSources = () => {
    updateDraft(current => changeSources(current));
    setSendError(null);
    inputRef.current?.focus({ preventScroll: true });
  };
  // Counts sends; a send whose number is no longer the current one has lost the view (the reader moved on,
  // or sent again) and must not touch what is on screen.
  const opRef = useRef(0);
  // The text of a first message whose conversation the reader left before it existed: back in the input of the next blank conversation.
  const strandedRef = useRef('');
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
  // A reply the server is writing that this view does not stream (begun in another tab, in the drawer,
  // or before the reader came back here): shown as in progress, followed, and it can be stopped from here.
  const elsewhere = busy ? undefined : detail.data?.messages.find(message => message.status === 'streaming');
  const working = busy || elsewhere !== undefined;

  function showContext(open: boolean, tools = false) {
    if (!panel && !narrow && !compactWidth && follow.atBottom) follow.settle();
    setToolsRequest(request => tools ? request + 1 : 0);
    setContextOpen(open);
  }
  const pacer = useFramePacer((events: StreamEvent[]) =>
    setLiveState(previous => {
      const target = targetRef.current;
      let live = previous && previous.convId === target ? previous.live : null;
      for (const event of events) live = applyEvent(live, event);
      return live ? { convId: target, live } : null;
    }),
  );

  // Leaving the conversation closes this view's stream. The server keeps writing the reply.
  useEffect(() => {
    if (sendingRef.current !== null && sendingRef.current !== id && !(sendingRef.current === 'pending' && id === undefined)) {
      // The view is the new conversation's at once: nothing of the old send stays on it or blocks its input,
      // however long the old request still takes.
      opRef.current++;
      abortRef.current?.abort();
      abortRef.current = null;
      stopSendRef.current = null;
      sendingRef.current = null;
      pacer.reset();
      setLiveState(null);
      setPending(null);
      setReplacing(null);
      setAnswering(null);
      setBusy(false);
    }
    // Another stored conversation answers with its own model, and the last one's error is not about it;
    // a conversation that a send has just created keeps what it was sent with.
    if (sendingRef.current !== id) {
      if (id !== undefined) setPicked(null);
      setSendError(null);
      setNoModel(false);
    }
    if (id === undefined && strandedRef.current) {
      const text = strandedRef.current;
      strandedRef.current = '';
      setDraft(current => (current === '' ? text : current));
    }
    follow.toBottom(false);
    anchorRef.current = null;
    setLoadingEarlier(false);
    setEarlierError(null);
  }, [id]);
  // Leaving altogether closes the view's stream.
  useEffect(
    () => () => {
      opRef.current++;
      abortRef.current?.abort();
    },
    [],
  );
  // A quick question lands in the input for the reader to send or change; the same one is not placed twice.
  const placedRef = useRef(0);
  useEffect(() => {
    if (!prompt || prompt.seq === placedRef.current) return;
    placedRef.current = prompt.seq;
    if ('trends' in prompt) {
      const items = assistantDock.takeTrends(prompt, id);
      if (!items) return;
      updateDraft(current => {
        const next = attachTrends(current, items);
        return { ...changeSources(current, next.selections, next.trends), overflow: next.overflow };
      });
    } else {
      updateDraft(current => ({ ...current, text: prompt.text, undo: undefined, selections: undefined, trends: undefined, overflow: false }));
    }
    setSendError(null);
    const element = inputRef.current;
    if (!element) return;
    element.focus({ preventScroll: true });
    // After the draft has rendered, put the caret at its end.
    requestAnimationFrame(() => element.setSelectionRange(element.value.length, element.value.length));
  }, [prompt, inputRef, id, updateDraft]);

  const enabled = (models.data?.items ?? []).filter(model => model.enabled);
  const defaultId = models.data?.defaults.chat ?? null;
  const conversationModel = detail.data?.conversation.model_id ?? null;
  const model = enabled.find(item => item.id === picked) ?? enabled.find(item => item.id === conversationModel) ?? enabled.find(item => item.id === defaultId) ?? enabled[0];
  // A level is only sent to a model that offers it.
  const reasoning = model?.reasoning && reasoningPick !== '' && model.reasoning_levels.includes(reasoningPick) ? reasoningPick : '';
  const missing = noModel || (models.data !== undefined && enabled.length === 0);

  const live = liveState && liveState.convId === id ? liveState.live : null;
  // Older pages the reader asked for sit before the newest page. They also hold what was the newest page
  // when they were loaded, so the newest page moving on as the conversation grows leaves no gap; from the
  // newest page's first message on, the newest page is the truth (a retried reply is gone from it).
  const older = earlier && earlier.convId === id ? earlier : null;
  const newest = detail.data?.messages ?? [];
  const cut = newest[0]?.id ?? Number.MAX_SAFE_INTEGER;
  const history = [...(older?.messages.filter(message => message.id < cut) ?? []), ...newest];
  const stored = history.filter(
    message => message.id !== replacing && (!live || (message.id !== live.user.id && message.id !== live.assistant.id)),
  );
  const ours = busy && (sendingRef.current === 'pending' || sendingRef.current === id);
  let tail: Message[] = [];
  if (live) tail = answering ? [live.assistant] : [live.user, live.assistant];
  else if (ours && pending) tail = pending.text ? [{ ...placeholder(-1, 'user', pending.text), selections: pending.selections }, placeholder(-2, 'assistant', '')] : [placeholder(-2, 'assistant', '')];
  const messages: ShownMessage[] = [...stored, ...tail].map(message => ({
    message,
    key: message.id === -1 ? `${pending?.key}-u` : message.id === -2 ? `${pending?.key}-a` : keysRef.current.get(message.id),
  }));
  const follow = useFollow(scrollRef, contentRef, working, messages.length > 0);
  // The conversation's messages arriving, and the server's copy replacing the streamed reply, keep the end in view.
  const loaded = detail.data !== undefined;
  useEffect(() => {
    if (loaded || !busy) follow.settle();
  }, [loaded, busy, follow.settle]);
  const hasMore = older ? older.hasMore : !!detail.data?.has_more;
  // A note the platform added afterwards (no run, no model: an external call's outcome) does not hide the reply before it.
  const lastMessage = [...messages].reverse().find(({ message: m }) => !(m.role === 'assistant' && m.run_id === null && !m.model_name && m.id > 0))?.message;
  const lastSubject = conversationSubject(messages.map(({ message: m }) => m));
  const retryId = !working && lastMessage?.role === 'assistant' && retryable.has(lastMessage.status) && lastMessage.id > 0 ? lastMessage.id : null;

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
    const target = id;
    if (target === undefined || !element || !first || loadingEarlier) return;
    setLoadingEarlier(true);
    setEarlierError(null);
    // An answer for a conversation the reader has left is dropped; the one on screen keeps its own state.
    try {
      const page = await fetchEarlier(target, first.id);
      if (idRef.current !== target) return;
      follow.release();
      anchorRef.current = { top: element.scrollTop, height: element.scrollHeight };
      setEarlier({ convId: target, messages: [...page.messages, ...history], hasMore: page.has_more });
    } catch (error) {
      if (idRef.current === target) setEarlierError(error instanceof ApiError ? error.message : t('page.retry'));
    } finally {
      if (idRef.current === target) setLoadingEarlier(false);
    }
  }

  /**
   * Waits until the server has stored how reply `messageId` ended, and puts its copy in the cache for the
   * streamed one to give way to: right after a stream ends (stopped, cut off) the server may still be
   * closing the reply, or be out of reach. Ends early when the view moves on, the conversation is gone,
   * an unrecoverable server/network failure occurs, or the bounded poll window elapses.
   */
  async function settle(convId: string, messageId: number, mine: () => boolean) {
    await settleReply(convId, messageId, mine, {
      fetchPage: fetchConversation,
      onPage: page => client.setQueryData(conversationKey(convId), page),
    });
  }

  // Always the latest `reply`, behind a function that never changes: the list's rows are memoized.
  const replyRef = useRef(reply);
  replyRef.current = reply;
  const retryLast = useCallback(() => void replyRef.current(null), []);
  const answerOne = useCallback((messageId: number, optionId: string, label: string) => {
    // The card's options are done with: the reader goes on in the input (the card keeps focus when there is none).
    const input = inputRef.current;
    if (input && !input.disabled) input.focus({ preventScroll: true });
    void replyRef.current(null, { messageId, optionId, label });
  }, [inputRef]);
  const sendUiAction = useCallback((content: string) => void replyRef.current(content, undefined, true), []);

  const onTemplateConsumedRef = useRef(onTemplateConsumed);
  onTemplateConsumedRef.current = onTemplateConsumed;

  useEffect(() => {
    if (!initialTemplateKey || templateItems.length === 0) return;
    const match = templateItems.find(item => item.key === initialTemplateKey);
    if (match) setSelectedTemplate(match);
    onTemplateConsumedRef.current?.();
  }, [initialTemplateKey, templateItems]);

  /** Sends `text`, answers a question with `answer`, or with neither retries the last reply; all stream the same way. */
  async function reply(text: string | null, answer?: Answering, uiAction = false) {
    const lang = i18n.resolvedLanguage ?? 'zh-CN';
    if (working || sendingRef.current !== null) return;
    const manual = text !== null && !answer && !uiAction;
    const activeTpl = manual ? selectedTemplate : null;
    const sources = manual ? selections : undefined;
    const attached = manual ? trends : undefined;
    if (manual && tooLarge) return;
    const refs = sources || attached ? [...(sources?.map(item => item.ref) ?? []), ...(pageRefs ?? [])] : undefined;
    const outgoingText = text;
    setSendError(null);
    setNoModel(false);
    setBusy(true);
    const controller = new AbortController();
    const op = ++opRef.current;
    const mine = () => opRef.current === op;
    abortRef.current = controller;
    sendingRef.current = id ?? 'pending';
    steersRef.current = [];
    const key = `out-${++sentCount.current}`;
    setPending({ key, text: outgoingText ?? '', selections: refs });
    if (answer) setAnswering(answer);
    else if (text === null) setReplacing(retryId);
    // What the reader did with an interface block leaves what they are typing alone.
    else if (manual) updateDraft(() => ({ text: '' }));
    follow.toBottom();
    let convId = id;
    // The reply's message, once the server has started it.
    let replyId: number | null = null;
    const options: ReplyOptions = {
      model_id: model?.id ?? null,
      use_knowledge: useKnowledge,
      reasoning,
      language: lang,
      ...(activeTpl ? { template_key: activeTpl.key } : {}),
    };
    const context: ReplyContext | undefined = manual && !refs && subject && !subject.tooLong ? { kind: subject.kind, id: subject.id, name: subject.name, from: subject.range?.from, to: subject.range?.to } : undefined;
    if (refs) options.selections = refs;
    if (context) options.context = context;
    try {
      if (convId === undefined) {
        convId = String((await createConversation()).id);
        if (!mine() || controller.signal.aborted || idRef.current !== undefined) {
          // The reader opened another conversation meanwhile: stay there, and leave no empty one behind.
          // The request is let finish rather than cancelled, so that the conversation it made can be removed.
          controller.abort();
          void discardConversation(convId).catch(() => undefined);
          if (text !== null && !uiAction) {
            if (mine() && idRef.current === undefined) {
              updateDraft(current => attachTrends({ ...current, text: current.text || text }, attached ?? []));
            } else strandedRef.current = text;
          }
          return;
        }
        // Set before moving there so the id change is not mistaken for the reader leaving.
        sendingRef.current = convId;
        enterRef.current = { id: convId, after: 0 };
        const createdId = convId;
        setDrafts(previous => {
          const next = new Map(previous);
          const first = next.get(undefined);
          if (first) next.set(createdId, first);
          next.delete(undefined);
          return next;
        });
        onOpen(convId);
      }
      const target = convId;
      targetRef.current = target;
      let stopRequested = false;
      stopSendRef.current = () => {
        if (replyId === null) stopRequested = true;
        else stopRun(target, replyId);
      };
      const onEvent = (event: StreamEvent) => {
        if (event.type === 'start') {
          replyId = event.assistant_message.id;
          if (stopRequested) stopRun(target, replyId);
          if (outgoingText !== null) keysRef.current.set(event.user_message.id, `${key}-u`);
          keysRef.current.set(event.assistant_message.id, `${key}-a`);
          void client.invalidateQueries({ queryKey: conversationsKey });
        }
        if (mine()) pacer.push(event);
      };
      const finished = answer
        ? await answerQuestion(target, answer.messageId, answer.optionId, options, controller.signal, onEvent)
        : outgoingText === null ? await retryReply(target, options, controller.signal, onEvent) : await sendMessage(target, outgoingText, options, controller.signal, onEvent);
      if (!mine()) return;
      await pacer.flush();
      if (!finished && mine()) setSendError(t('page.interrupted'));
    } catch (error) {
      // Stopped by the reader: what had already arrived still goes on screen.
      if (mine()) await pacer.flush();
      if (mine() && !controller.signal.aborted) {
        if (error instanceof ApiError && error.code === replyCodes.noModel) setNoModel(true);
        else setSendError(error instanceof ApiError ? error.message : t('page.sendFailed'));
        // Answered elsewhere, skipped or expired meanwhile: show the card as it is now.
        if (replyId === null && answer && convId !== undefined) void client.invalidateQueries({ queryKey: conversationKey(convId) });
      }
    } finally {
      // A refusal or a stream that ended before start never acknowledged this draft.
      if (manual && replyId === null && !controller.signal.aborted && mine()) {
        updateDraft(current => attachTrends({
          text: current.text && current.text !== draft ? [draft, current.text].join('\n') : draft,
          selections: current.selections ?? sources,
          template: current.template ?? activeTpl,
          trends: attached,
        }, current.trends ?? []), convId);
      } else if (shouldRestoreAbortedDraft({
        manual,
        hasSelections: Boolean(sources),
        hasTrends: Boolean(attached),
        replyStarted: replyId !== null,
        movedAway: idRef.current !== convId,
        inExistingChat: id !== undefined,
      })) {
        // Navigation canceled the request. Never overwrite a newer draft or populate the new chat.
        updateDraft(current => current.text || current.selections || current.trends || current.template ? current
          : { text: draft, selections: sources, trends: attached, template: activeTpl }, convId);
      }
      if (convId !== undefined && replyId !== null) {
        // The server's copy is the truth; the streamed one stays on screen (and the reply counts as
        // running) until the server has stored how it ended.
        try {
          await settle(convId, replyId, mine);
        } finally {
          void client.invalidateQueries({ queryKey: conversationsKey });
        }
      }
      // A send that lost the view leaves the state of whatever runs there now alone.
      if (mine()) {
        const unused = unusedSteers(steersRef.current, liveRef.current?.live.assistant.steps ?? []);
        steersRef.current = [];
        // Back in front of whatever is being typed now, so neither is lost.
        if (unused.length > 0) updateDraft(current => ({ ...current, text: [...unused, current.text.trim()].filter(Boolean).join('\n') }), convId);
        setLiveState(null);
        setPending(null);
        setReplacing(null);
        setAnswering(null);
        setBusy(false);
        abortRef.current = null;
        stopSendRef.current = null;
        sendingRef.current = null;
      }
    }
  }

  function stopRun(target: string, messageId: number) {
    const op = opRef.current;
    void stopReply(target, messageId).then(() => {
      if (op !== opRef.current || idRef.current !== target) return;
      setLiveState(previous => previous?.convId === target && previous.live.assistant.id === messageId ? { ...previous, live: stopLocally(previous.live) } : previous);
    }).catch((error: unknown) => {
      if (op === opRef.current && idRef.current === target) {
        setSendError(error instanceof ApiError ? error.message : t('page.stopFailed'));
      }
    });
  }

  function stop() {
    if (stopSendRef.current) stopSendRef.current();
    else if (sendingRef.current === 'pending') abortRef.current?.abort();
    else if (id && elsewhere) stopRun(id, elsewhere.id);
  }

  // Adds the text in the box to the reply being written. It leaves the box at once, so it cannot go twice;
  // it comes back, and the user is told, if the reply has ended meanwhile or the note was refused.
  function steer() {
    const target = sendingRef.current;
    const content = draft.trim();
    if (!target || target === 'pending' || content === '') return;
    setDraft('');
    void steerReply(target, content).then(
      () => {
        // Only a note of the reply still running here is weighed when it ends.
        if (sendingRef.current === target) steersRef.current.push(content);
      },
      (error: unknown) => {
        setDraft(current => [content, current.trim()].filter(Boolean).join('\n'));
        toast({ title: t('composer.steerFailed'), description: error instanceof Error ? error.message : undefined, tone: 'bad' });
      },
    );
  }

  function pick(question: string) {
    updateDraft(current => ({ ...current, text: question, undo: undefined, selections: undefined, trends: undefined, overflow: false }));
    inputRef.current?.focus();
  }

  const notFound = detail.error instanceof ApiError && detail.error.status === 404;
  const unavailable = id !== undefined && messages.length === 0 && (notFound || detail.isError);
  const title = detail.data?.conversation.title || t('newConversation');
  const canNew = id !== undefined || draft !== '' || !!trends;
  const startNew = () => {
    setDrafts(previous => {
      const next = new Map(previous);
      next.delete(undefined);
      return next;
    });
    setConvertState({ open: false });
    setSendError(null);
    onOpen(undefined);
    inputRef.current?.focus({ preventScroll: true });
  };
  const numericConvId = id !== undefined && /^\d+$/.test(id);
  const canConvert =
    numericConvId
    && !working
    && messages.some(({ message }) => message.role === 'assistant' && message.id > 0 && message.model_name !== '');
  // The page's blank conversation: the welcome and the input sit together in the middle, until the first message.
  // Not while a send is under way: between the conversation being created and the view moving to it there
  // can be a render with nothing to show, and the input must not bounce back to the middle for it.
  const welcome = !busy && messages.length === 0 && (id === undefined || (!detail.isPending && !detail.isError));
  const centered = !panel && welcome;

  // Another conversation's content settles in; a conversation that a send has just created is already on screen.
  const revealedRef = useRef<string | null>(null);
  const ready = id === undefined || detail.data !== undefined || detail.isError;
  useLayoutEffect(() => {
    const key = id ?? '';
    if (!ready || revealedRef.current === key) return;
    const first = revealedRef.current === null;
    revealedRef.current = key;
    if (first || sendingRef.current === id || reducedMotion()) return;
    contentRef.current?.animate([{ opacity: 0, transform: 'translateY(6px)' }, { opacity: 1, transform: 'none' }], { duration: 220, easing: easeSmooth });
  }, [id, ready]);

  // The input glides between the middle of a blank conversation and the bottom, rather than jumping.
  const composerRef = useRef<HTMLDivElement>(null);
  const placeRef = useRef<{ centered: boolean; top: number } | null>(null);
  useLayoutEffect(() => {
    const element = composerRef.current;
    const previous = placeRef.current;
    if (!element || (!centered && !previous?.centered)) {
      placeRef.current = null;
      return;
    }
    const top = element.getBoundingClientRect().top;
    placeRef.current = { centered, top };
    if (previous && previous.centered !== centered && previous.top !== top && !reducedMotion()) {
      element.animate([{ transform: `translateY(${previous.top - top}px)` }, { transform: 'none' }], { duration: 320, easing: easeSmooth });
    }
  }, [centered]);

  let body;
  if (id !== undefined && messages.length === 0) {
    if (detail.isPending) body = <div className="pt-8"><SkeletonRows rows={4} label={t('page.loading')} /></div>;
    else if (notFound) body = <div className="my-auto"><EmptyState icon={<MessageSquareOff size={20} />} title={t('page.notFound')} action={<Button size="sm" onClick={startNew}>{t('newConversation')}</Button>} /></div>;
    else if (detail.isError) body = <div className="my-auto"><EmptyState tone="bad" icon={<AlertTriangle size={20} />} title={t('page.loadFailed', { error: detail.error.message })} action={<Button size="sm" onClick={() => void detail.refetch()}>{t('page.retry')}</Button>} /></div>;
    else body = <Welcome onPick={pick} missing={missing} isAdmin={isAdmin} variant={variant} />;
  } else if (id === undefined && messages.length === 0) {
    // The same moment as above: the welcome does not flash back while the first message is being set up.
    body = busy ? null : <Welcome onPick={pick} missing={missing} isAdmin={isAdmin} variant={variant} />;
  } else {
    body = (
      <MessageList
        conversationId={numericConvId ? Number(id) : undefined}
        messages={messages}
        liveId={live?.assistant.id ?? (tail.length > 0 ? -2 : (elsewhere?.id ?? null))}
        livePageState={live?.pageState}
        notices={live?.notices ?? []}
        loadStep={fetchStep}
        earlier={hasMore ? { loading: loadingEarlier, error: earlierError, onLoad: () => void loadEarlier() } : undefined}
        enterAfter={enterAfter}
        retryId={retryId}
        onRetry={retryLast}
        answering={answering}
        onAnswer={working ? undefined : answerOne}
        onUiAction={working ? undefined : sendUiAction}
        selections={selections}
        onSelect={working || missing || !model || detail.data?.conversation.id !== Number(id) ? undefined : selectSource}
        compactions={detail.data?.compactions}
        onConvertMessage={canConvert ? (messageId => setConvertState({ open: true, messageId })) : undefined}
        onReusePrompt={pick}
      />
    );
  }

  // Notes share the reading width of the messages and composer.
  const note = 'assistant-note m-0';
  return (
    <div ref={workspace} className="flex h-full min-w-0">
      {/* A size container: the welcome grid and the input's toolbar fit the width they are given, not the window's. */}
      <div className="@container assistant-chat flex-1" data-variant={variant} data-welcome={welcome || undefined}>
        {header({
          id: unavailable ? undefined : id,
          title,
          busy: working,
          canNew,
          onNew: startNew,
          canConvert: unavailable ? false : canConvert,
          onConvert: () => setConvertState({ open: true }),
          onBeforeDelete: () => working && stop(),
          compactNow,
          compacting: compact.isPending,
          contextToggle: unavailable ? null : (
            <IconButton
              label={t(contextOpen ? 'context.close' : 'context.open')}
              aria-expanded={contextOpen}
              data-state={contextOpen ? 'open' : 'closed'}
              onClick={() => showContext(!contextOpen)}
            >
              {contextOpen ? <PanelRightClose size={16} aria-hidden /> : <PanelRightOpen size={16} aria-hidden />}
            </IconButton>
          ),
        })}
        {centered && <div aria-hidden className="assistant-spacer" />}
        <div className="assistant-reading">
          <div ref={scrollRef} onScroll={follow.onScroll} className="assistant-scroll" data-at-bottom={follow.atBottom || undefined}>
            <div ref={contentRef} className="assistant-content" onPointerDownCapture={follow.interact} onKeyDownCapture={follow.interact}>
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
              className={`absolute bottom-3 left-1/2 z-10 grid size-8 -translate-x-1/2 place-items-center rounded-full border border-line-strong bg-float text-muted shadow-float motion-base transition-[opacity,transform,color] hover:text-fg ${
                follow.atBottom ? 'pointer-events-none translate-y-2 opacity-0' : 'opacity-100'
              }`}
            >
              <ArrowDown size={15} aria-hidden />
              {follow.unread && <span className="chat-pop absolute -right-0.5 -top-0.5 size-2.5 rounded-full border-2 border-bg bg-accent-fg" />}
            </button>
          </Tooltip>
        </div>
        {/* The same gutters as the messages' scroll area, so the input lines up with the text above it. */}
        {!unavailable && !(missing && messages.length === 0) && (
          <div ref={composerRef} className="assistant-controls">
            {detail.data?.conversation.role_cap === 'viewer' && (
              <p className={`${note} flex items-center gap-1.5 pb-1.5 text-xs text-dim`}>
                <Info size={13} aria-hidden className="shrink-0" />
                {t('page.viewerCap')}
              </p>
            )}
            {(tooLarge || sendError) && (
              <p role="alert" className={`${note} ui-reveal pb-1 text-[13px] text-bad`}>
                {tooLarge ? t('errors.selection_too_large') : sendError}
              </p>
            )}
            <Composer
              variant={variant}
              models={enabled}
              defaultId={defaultId}
              modelsLoading={models.isPending}
              modelsError={models.error?.message}
              missing={missing}
              empty={messages.length === 0}
              hideDisclaimer={centered}
              onRetryModels={() => void models.refetch()}
              isAdmin={isAdmin}
              busy={working}
              draft={draft}
              onDraft={setDraft}
              inputRef={inputRef}
              settings={{ modelId: model?.id ?? null, reasoning, useKnowledge }}
              onSettings={next => {
                if (next.modelId !== undefined) setPicked(next.modelId);
                if (next.reasoning !== undefined) setReasoningPick(next.reasoning);
                if (next.useKnowledge !== undefined) setUseKnowledge(next.useKnowledge);
              }}
              selections={selections}
              trends={trends}
              onRemoveTrend={key => {
                updateDraft(current => {
                  const remaining = current.trends?.filter(item => item.key !== key);
                  return changeSources(current, current.selections, remaining?.length ? remaining : undefined);
                });
                setSendError(null);
                inputRef.current?.focus({ preventScroll: true });
              }}
              selectionOverflow={overflow}
              selectionTooLarge={tooLarge}
              onRemoveSelection={ref => selectSource(null, ref)}
              onClearSelections={clearSources}
              onUndoSelection={undo ? () => {
                updateDraft(current => current.undo ? { ...current, ...current.undo, undo: undefined, overflow: false } : current);
                setSendError(null);
                inputRef.current?.focus({ preventScroll: true });
              } : undefined}
              subject={selections || trends ? null : subject}
              lastSubject={selections || trends ? null : lastSubject}
              onDismissSubject={onDismissSubject}
              templates={templateItems}
              template={selectedTemplate}
              onTemplateChange={setSelectedTemplate}
              usage={detail.data?.usage}
              replied={messages.some(({ message }) => message.role === 'assistant' && message.id > 0)}
              onSend={() => void reply(draft.trim())}
              onOpenTools={() => showContext(true, true)}
              onStop={stop}
              onSteer={busy && !selections && !trends && !(pending?.selections && !live) ? steer : undefined}
            />
            {centered && !missing && <Examples onPick={pick} />}
          </div>
        )}
        {centered && (
          <div className="assistant-spacer assistant-disclaimer">
            <p className="text-center text-xs leading-5 text-dim">{t('page.disclaimer')}</p>
          </div>
        )}
        {numericConvId && (
          <ConvertReportDialog
            open={convertState.open}
            onOpenChange={open => setConvertState(s => ({ ...s, open }))}
            conversationId={id!}
            messageId={convertState.messageId}
            defaultTemplateKey={selectedTemplate?.key}
            language={i18n.resolvedLanguage ?? 'zh-CN'}
          />
        )}
      </div>
      <ContextPanel
        key={id ?? 'new'}
        open={contextOpen}
        overlay={panel || !!narrow || compactWidth}
        onClose={() => showContext(false)}
        toolsRequest={toolsRequest}
        usage={detail.data?.usage}
        capacity={model?.context_window ?? detail.data?.usage?.context_window ?? 0}
        messages={messages}
        hasMore={hasMore}
        useKnowledge={useKnowledge}
        canCompact={numericConvId && !working && !!newest.length}
        compacting={compact.isPending}
        onCompact={compactNow}
      />
    </div>
  );
}
