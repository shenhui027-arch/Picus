import { Check, ChevronRight, CircleAlert, CircleStop, Copy, FileText, RotateCcw, TriangleAlert } from 'lucide-react';
import { Fragment, memo, useEffect, useId, useMemo, useRef, useState } from 'react';
import { useTranslation } from 'react-i18next';
import { copyToClipboard } from '../../lib/clipboard';
import { formatRecent } from '../../lib/format';
import { useTimezone } from '../incidents/time';
import { Button, toast } from '../../ui';
import { Expand } from '../mcp/parts';
import { useConversationFeedback } from '../feedback/api';
import { ReplyFeedback } from '../feedback/FeedbackButtons';
import { byMessage, type Feedback } from '../feedback/state';
import type { Compaction } from './api';
import { AssistantStepsContext, MarkdownBlocks, type AssistantStepsLookup } from './MarkdownBlocks';
import { QuestionCard, type Answering } from './QuestionCard';
import { failureText } from './retry';
import { ModelCalls } from './ModelCalls';
import { PageArtifactList, PagePublishBanner } from './PageCard';
import { ReplyBody } from './ActivityBlock';
import { pageFailureReason } from './activity';
import type { PagePublishState } from './live';
import type { LoadStep } from './StepRow';
import type { Message, Notice, Step } from './types';

/** A message as the list shows it: `key` keeps one element from the moment it is sent until the server's copy replaces it. */
export interface ShownMessage {
  message: Message;
  key?: string;
}

const noNotices: Notice[] = [];
const noSteps: Step[] = [];

/** Where older turns were summarized for the model: a quiet line that opens onto the summary. */
function CompactionDivider({ compaction, timezone }: { compaction: Compaction; timezone: string | undefined }) {
  const { t } = useTranslation('assistant');
  const [open, setOpen] = useState(false);
  const body = useId();
  return (
    <div className="flex flex-col gap-2">
      <button
        type="button"
        aria-expanded={open}
        aria-controls={body}
        onClick={() => setOpen(value => !value)}
        className="motion-fast flex items-center gap-3 text-[12px] text-dim transition-colors hover:text-muted"
      >
        <span aria-hidden className="h-px flex-1 bg-line" />
        <span className="flex items-center gap-1">
          <ChevronRight size={12} aria-hidden className={`motion-base transition-transform ${open ? 'rotate-90' : ''}`} />
          {t('compaction.divider')}
          <span className="tabular-nums">· {formatRecent(compaction.created_at, timezone)}</span>
        </span>
        <span aria-hidden className="h-px flex-1 bg-line" />
      </button>
      <Expand open={open} id={body}>
        <div className="mx-auto max-w-[680px] rounded-lg border border-line bg-panel px-4 py-3">
          <p className="m-0 mb-2 text-[11px] text-dim">{t('compaction.generated')}</p>
          <div className="whitespace-pre-wrap break-words text-[13px] leading-[22px] text-muted">{compaction.summary}</div>
        </div>
      </Expand>
    </div>
  );
}

const UserMessage = memo(function UserMessage({ message, timezone }: { message: Message; timezone: string | undefined }) {
  // Re-rendered on a language change: the time is worded in the chosen language.
  useTranslation();
  return (
    <div className="group flex items-end justify-end gap-2.5">
      <span className="shrink-0 pb-1 text-xs text-dim opacity-0 motion-base transition-opacity group-hover:opacity-100">{formatRecent(message.created_at, timezone)}</span>
      <p className="m-0 max-w-[80%] whitespace-pre-wrap break-words rounded-2xl rounded-br-md bg-bubble px-4 py-2.5 text-sm leading-[22px]">{message.content}</p>
    </div>
  );
});

/** Failed, stopped or cut short: what happened, and a retry when this is the reply that can be retried. */
function EndNote({ message, onRetry }: { message: Message; onRetry?: () => void }) {
  const { t } = useTranslation('assistant');
  // Not suspended on: the server's wording stands in until the model reasons have loaded.
  const { t: tLlm } = useTranslation('llm', { useSuspense: false });
  let tone: string;
  let icon;
  let text: string;
  if (message.status === 'failed') {
    tone = 'text-bad-text';
    icon = <CircleAlert size={14} className="shrink-0 text-bad" aria-hidden />;
    const code = message.error_code ?? '';
    const params = message.error_params ?? {};
    const error = failureText(tLlm, t, code, params, message.error, known => t(`message.errorCodes.${known.replace(/^assistant\./, '')}`, { ...params, defaultValue: message.error }));
    text = t('message.failed', { error: error || t('message.unknown') });
  } else if (message.status === 'limit') {
    tone = 'text-warn';
    icon = <TriangleAlert size={14} className="shrink-0" aria-hidden />;
    text = t(`message.noticeCodes.${message.notice_code}`, { defaultValue: message.notice }) || t('message.limit');
  } else {
    tone = 'text-muted';
    icon = <CircleStop size={14} className="shrink-0 text-dim" aria-hidden />;
    text = t('message.stopped');
  }
  return (
    <div role={message.status === 'failed' ? 'alert' : undefined} className={`flex flex-wrap items-center gap-x-2 gap-y-1 text-[13px] leading-5 ${tone}`}>
      {icon}
      <span className="min-w-0">{text}</span>
      {onRetry && (
        <Button size="sm" variant="ghost" onClick={onRetry} className="-my-1 h-7 px-2">
          <RotateCcw size={13} aria-hidden />
          {t('message.retry')}
        </Button>
      )}
    </div>
  );
}

/** Answers the question of reply `messageId`; stable across renders, the rows are memoized. */
type AnswerQuestion = (messageId: number, optionId: string, label: string) => void;

// The card stands for the call that asked; a failed call stays a row, the model was told why.
const isHiddenTool = (step: { kind: string; name: string; status: string }) =>
  step.kind === 'tool' && (step.name === 'ask_user' || step.name === 'publish_page') && step.status === 'ok';

function buildMessageLookup(message: Message, conversationByRef: Map<string, Step>): AssistantStepsLookup {
  const byRef = new Map(conversationByRef);
  for (const step of message.steps ?? []) {
    if (step.ref) byRef.set(step.ref, step);
  }
  return { byRef };
}

const AssistantMessage = memo(function AssistantMessage({ message, timezone, live, livePageState, notices, loadStep, onRetry, answering, onAnswer, conversationId, feedback, conversationByRef, onConvertMessage, previousUserPrompt, onReusePrompt }: {
  message: Message; timezone: string | undefined; live: boolean; livePageState?: PagePublishState; notices: Notice[]; loadStep: LoadStep; onRetry?: () => void;
  answering: Answering | null;
  /** Given while the question can be answered here. */
  onAnswer?: AnswerQuestion;
  /** Given once the conversation is stored: its replies take feedback. */
  conversationId?: number;
  feedback: Feedback | null;
  conversationByRef: Map<string, Step>;
  onConvertMessage?: (messageId: number) => void;
  previousUserPrompt?: string;
  onReusePrompt?: (prompt: string) => void;
}) {
  const { t } = useTranslation('assistant');
  const [copied, setCopied] = useState(false);
  const copyTimerRef = useRef<number | undefined>(undefined);
  useEffect(() => () => window.clearTimeout(copyTimerRef.current), []);

  const lookup = useMemo(() => buildMessageLookup(message, conversationByRef), [conversationByRef, message]);
  const pages = message.pages ?? [];
  const hasVisibleSteps = (message.steps ?? []).some(step => !isHiddenTool(step));
  const publishFailure = pageFailureReason(message);
  const hasPublishBanner = Boolean((live && livePageState) || message.page_fallback || publishFailure);
  const hasContent = message.content.trim() !== '' || pages.length > 0 || Boolean(message.question);
  const isEmptyFinished = !live && message.status === 'complete' && !hasContent;
  const reuse = isEmptyFinished && previousUserPrompt && onReusePrompt ? () => onReusePrompt(previousUserPrompt) : undefined;

  const copyReply = async () => {
    if (!message.content.trim()) return;
    if (!await copyToClipboard(message.content)) {
      toast({ title: t('common:copyFailed'), tone: 'bad' });
      return;
    }
    setCopied(true);
    window.clearTimeout(copyTimerRef.current);
    copyTimerRef.current = window.setTimeout(() => setCopied(false), 1800);
  };

  return (
    <AssistantStepsContext.Provider value={lookup}>
      <div className="flex flex-col gap-3">
        {hasVisibleSteps || (live && message.status === 'streaming') ? (
          <ReplyBody message={message} live={live} loadStep={loadStep} />
        ) : (
          message.content !== '' && message.status !== 'streaming' && <MarkdownBlocks body={message.content} />
        )}
        <PagePublishBanner
          state={live ? livePageState : undefined}
          fallback={message.page_fallback}
          reason={publishFailure}
          onReusePrompt={reuse}
        />
        {isEmptyFinished && !hasPublishBanner && (
          <div
            role="status"
            className="ui-reveal flex flex-wrap items-center gap-2 rounded-xl border border-warn/40 bg-warn-soft/30 px-3 py-2 text-xs leading-5 text-fg"
          >
            <TriangleAlert size={14} className="shrink-0 text-warn" aria-hidden />
            <span className="min-w-0 flex-1">{t('message.emptyReply')}</span>
            {reuse && (
              <Button size="sm" variant="secondary" onClick={reuse} className="ml-auto h-7 shrink-0 px-2.5 text-xs">
                <RotateCcw size={12} aria-hidden />
                {t('message.reusePrompt')}
              </Button>
            )}
          </div>
        )}
        {pages.length > 0 && <PageArtifactList pages={pages} />}
        {notices.map((notice, index) => (
          <p key={index} className="ui-reveal m-0 text-xs text-dim">
            {notice.code ? t(`notices.${notice.code.replace(/^assistant\./, '')}`, { ...notice.params, defaultValue: notice.message }) : notice.message}
          </p>
        ))}
        {message.question && (
          <QuestionCard
            question={message.question}
            answering={answering}
            disabled={!onAnswer || answering !== null}
            onAnswer={onAnswer && ((optionId, label) => onAnswer(message.id, optionId, label))}
          />
        )}
        {(message.status === 'failed' || message.status === 'limit' || message.status === 'stopped') && <EndNote message={message} onRetry={onRetry} />}
        {message.status !== 'streaming' && (
          <div className="flex flex-wrap items-center gap-x-1.5 gap-y-1 text-xs text-dim">
            <span>
              {message.model_name && `${message.model_name} · `}
              {formatRecent(message.created_at, timezone)}
            </span>
            <ModelCalls steps={message.steps ?? noSteps} separated />
            {!live && message.content.trim() !== '' && (
              <button
                type="button"
                onClick={copyReply}
                className="ml-1 inline-flex items-center gap-1 rounded px-1.5 py-0.5 text-xs text-dim motion-fast transition-colors hover:bg-panel-2 hover:text-fg"
              >
                {copied ? <Check size={12} aria-hidden className="text-ok" /> : <Copy size={12} aria-hidden />}
                <span>{copied ? t('message.copied') : t('message.copy')}</span>
              </button>
            )}
            {!live && hasContent && conversationId !== undefined && message.id > 0 && message.model_name !== '' && onConvertMessage && (
              <button
                type="button"
                onClick={() => onConvertMessage(message.id)}
                className="ml-1 inline-flex items-center gap-1 rounded px-1.5 py-0.5 text-xs text-dim motion-fast transition-colors hover:bg-panel-2 hover:text-fg"
              >
                <FileText size={12} aria-hidden />
                <span>{t('convert.actionTurn')}</span>
              </button>
            )}
            {/* A notice the platform wrote (no model, no run) or an empty failed turn is no answer to judge. */}
            {hasContent && conversationId !== undefined && message.id > 0 && (message.run_id !== null || message.model_name !== '') && (
              <span className="ml-1">
                <ReplyFeedback conversationId={conversationId} messageId={message.id} current={feedback} />
              </span>
            )}
          </div>
        )}
      </div>
    </AssistantStepsContext.Provider>
  );
});

/**
 * The conversation, oldest first. `liveId` is the assistant message still being streamed, if any;
 * messages newer than `enterAfter` (and the one being sent) rise in, the history does not.
 */
export function MessageList({
  messages,
  liveId,
  livePageState,
  notices,
  loadStep,
  earlier,
  enterAfter,
  retryId,
  onRetry,
  answering,
  onAnswer,
  compactions,
  conversationId,
  onConvertMessage,
  onReusePrompt,
}: {
  messages: ShownMessage[];
  liveId: number | null;
  livePageState?: PagePublishState;
  notices: Notice[];
  loadStep: LoadStep;
  /** Given when older messages exist: shows the button at the top. */
  earlier?: { loading: boolean; error: string | null; onLoad: () => void };
  enterAfter: number;
  /** The reply that can be retried now, if any. */
  retryId: number | null;
  onRetry: () => void;
  /** The answer being sent, if one is. */
  answering: Answering | null;
  /** Absent while a reply is being written: nothing can be answered then. */
  onAnswer?: AnswerQuestion;
  /** Where older turns were summarized for the model; each is a divider after the last message it covers. */
  compactions?: Compaction[];
  /** The stored conversation the messages are of; undefined while it is a new one. */
  conversationId?: number;
  onConvertMessage?: (messageId: number) => void;
  onReusePrompt?: (prompt: string) => void;
}) {
  const { t } = useTranslation('assistant');
  const timezone = useTimezone();
  const feedback = useConversationFeedback(conversationId);
  const feedbackOf = useMemo(() => byMessage(feedback.data?.items), [feedback.data]);
  const conversationByRef = useMemo(() => {
    const map = new Map<string, Step>();
    for (const { message } of messages) {
      if (message.role !== 'assistant' || message.id <= 0) continue;
      for (const step of message.steps ?? []) {
        if (step.ref) map.set(`m${message.id}:${step.ref}`, step);
      }
    }
    return map;
  }, [messages]);
  // A click is the reader's message, but the card already says what was chosen: its bubble is left out.
  const answers = new Set(messages.flatMap(({ message }) => (message.question?.answer ? [message.question.answer.message_id] : [])));
  const shownMessages = messages.filter(({ message }) => !(message.role === 'user' && answers.has(message.id)));
  return (
    <div className="flex flex-col gap-6">
      {earlier && (
        <div className="flex flex-col items-center gap-1">
          <Button size="sm" variant="ghost" disabled={earlier.loading} onClick={earlier.onLoad}>
            {earlier.loading ? t('page.earlierLoading') : t('page.earlier')}
          </Button>
          {earlier.error && <p role="alert" className="m-0 text-xs text-bad">{t('page.earlierFailed', { error: earlier.error })}</p>}
        </div>
      )}
      {/* A summary that covers only messages older than this page goes on top. */}
      {compactions
        ?.filter(c => messages.length > 0 && messages[0].message.id > c.upto_message_id)
        .slice(-1)
        .map(c => <CompactionDivider key={c.id} compaction={c} timezone={timezone} />)}
      {shownMessages.map(({ message, key }, index) => {
        let previousUserPrompt: string | undefined;
        if (message.role === 'assistant') {
          for (let i = index - 1; i >= 0; i -= 1) {
            if (shownMessages[i].message.role === 'user') {
              previousUserPrompt = shownMessages[i].message.content;
              break;
            }
          }
        }
        return (
          <Fragment key={key ?? message.id}>
            <div className={message.id < 0 || message.id > enterAfter ? 'chat-enter' : undefined}>
              {message.role === 'user' ? (
                <UserMessage message={message} timezone={timezone} />
              ) : (
                <AssistantMessage
                  message={message}
                  timezone={timezone}
                  live={message.id === liveId}
                  livePageState={message.id === liveId ? livePageState : undefined}
                  notices={message.id === liveId ? notices : noNotices}
                  loadStep={loadStep}
                  onRetry={message.id === retryId ? onRetry : undefined}
                  answering={answering?.messageId === message.id ? answering : null}
                  onAnswer={message.question?.status === 'pending' ? onAnswer : undefined}
                  conversationId={conversationId}
                  feedback={feedbackOf.get(message.id) ?? null}
                  conversationByRef={conversationByRef}
                  onConvertMessage={onConvertMessage}
                  previousUserPrompt={previousUserPrompt}
                  onReusePrompt={onReusePrompt}
                />
              )}
            </div>
            {compactions?.filter(c => c.upto_message_id === message.id).map(c => <CompactionDivider key={c.id} compaction={c} timezone={timezone} />)}
          </Fragment>
        );
      })}
    </div>
  );
}
