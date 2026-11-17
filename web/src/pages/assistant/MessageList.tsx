import { ChevronRight, CircleAlert, CircleStop, RotateCcw, TriangleAlert } from 'lucide-react';
import { Fragment, memo, useId, useMemo, useState } from 'react';
import { useTranslation } from 'react-i18next';
import { formatDateTime } from '../../lib/format';
import { useTimezone } from '../incidents/time';
import { Button } from '../../ui';
import { Expand } from '../mcp/parts';
import { useConversationFeedback } from '../feedback/api';
import { ReplyFeedback } from '../feedback/FeedbackButtons';
import { byMessage, type Feedback } from '../feedback/state';
import type { Compaction } from './api';
import { MarkdownBlocks } from './MarkdownBlocks';
import { QuestionCard, type Answering } from './QuestionCard';
import { failureText } from './retry';
import { ModelCalls } from './ModelCalls';
import { ReplyBody } from './ActivityBlock';
import type { LoadStep } from './StepRow';
import type { Message, Notice, Step } from './types';

/** A message as the list shows it: `key` keeps one element from the moment it is sent until the server's copy replaces it. */
export interface ShownMessage {
  message: Message;
  key?: string;
}

const noNotices: Notice[] = [];
const noSteps: Step[] = [];

const dayFormats = new Map<string, Intl.DateTimeFormat>();
function day(value: Date, timezone: string | undefined): string {
  let format = dayFormats.get(timezone ?? '');
  if (!format) {
    format = new Intl.DateTimeFormat('en-CA', { timeZone: timezone, year: 'numeric', month: '2-digit', day: '2-digit' });
    dayFormats.set(timezone ?? '', format);
  }
  return format.format(value);
}

/** The time only for today, the date as well before that; in the site's time zone and the chosen language. */
function when(iso: string, timezone: string | undefined): string {
  if (!iso) return '';
  const at = new Date(iso);
  const now = new Date();
  const zone = timezone ?? Intl.DateTimeFormat().resolvedOptions().timeZone;
  if (day(at, timezone) === day(now, timezone)) return formatDateTime(at, zone, { hour: '2-digit', minute: '2-digit' });
  const sameYear = day(at, timezone).slice(0, 4) === day(now, timezone).slice(0, 4);
  return formatDateTime(at, zone, { ...(sameYear ? {} : { year: 'numeric' }), month: 'short', day: 'numeric', hour: '2-digit', minute: '2-digit' });
}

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
          <span className="tabular-nums">· {when(compaction.created_at, timezone)}</span>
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
  return (
    <div className="group flex items-end justify-end gap-2.5">
      <span className="shrink-0 pb-1 text-xs text-dim opacity-0 motion-base transition-opacity group-hover:opacity-100">{when(message.created_at, timezone)}</span>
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
    const error = failureText(tLlm, t, code, params, message.error, known => t(`message.errorCodes.${known}`, { ...params, defaultValue: message.error }));
    text = t('message.failed', { error: error || t('message.unknown') });
  } else if (message.status === 'limit') {
    tone = 'text-warn';
    icon = <TriangleAlert size={14} className="shrink-0" aria-hidden />;
    text = (message.notice_code ? t(`message.noticeCodes.${message.notice_code}`, { defaultValue: message.notice }) : message.notice) || t('message.limit');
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
export type AnswerQuestion = (messageId: number, optionId: string, label: string) => void;

// The card stands for the call that asked; a failed call stays a row, the model was told why.
const isAsk = (step: { kind: string; name: string; status: string }) => step.kind === 'tool' && step.name === 'ask_user' && step.status === 'ok';

const AssistantMessage = memo(function AssistantMessage({ message, timezone, live, notices, loadStep, onRetry, answering, onAnswer, conversationId, feedback }: {
  message: Message; timezone: string | undefined; live: boolean; notices: Notice[]; loadStep: LoadStep; onRetry?: () => void;
  answering: Answering | null;
  /** Given while the question can be answered here. */
  onAnswer?: AnswerQuestion;
  /** Given once the conversation is stored: its replies take feedback. */
  conversationId?: number;
  feedback: Feedback | null;
}) {
  const { t } = useTranslation('assistant');
  return (
    <div className="flex flex-col gap-3">
      {(message.steps ?? []).some(step => !isAsk(step)) || (live && message.status === 'streaming') ? (
        <ReplyBody message={message} live={live} loadStep={loadStep} />
      ) : (
        message.content !== '' && message.status !== 'streaming' && <MarkdownBlocks body={message.content} />
      )}
      {notices.map((notice, index) => (
        <p key={index} className="ui-reveal m-0 text-xs text-dim">
          {notice.code ? t(`notices.${notice.code.replace(/^assistant./, '')}`, { ...notice.params, defaultValue: notice.message }) : notice.message}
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
      {message.status === 'streaming' && !live && <p className="m-0 text-xs text-dim">{t('message.interrupted')}</p>}
      {message.status !== 'streaming' && (
        <div className="flex flex-wrap items-center gap-x-1.5 text-xs text-dim">
          <span>
            {message.model_name && `${message.model_name} · `}
            {when(message.created_at, timezone)}
          </span>
          <ModelCalls steps={message.steps ?? noSteps} separated />
          {/* A notice the platform wrote (no model, no run) is no answer to judge. */}
          {conversationId !== undefined && message.id > 0 && (message.run_id !== null || message.model_name !== '') && (
            <span className="ml-1">
              <ReplyFeedback conversationId={conversationId} messageId={message.id} current={feedback} />
            </span>
          )}
        </div>
      )}
    </div>
  );
});

/**
 * The conversation, oldest first. `liveId` is the assistant message still being streamed, if any;
 * messages newer than `enterAfter` (and the one being sent) rise in, the history does not.
 */
export function MessageList({
  messages,
  liveId,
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
}: {
  messages: ShownMessage[];
  liveId: number | null;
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
}) {
  const { t } = useTranslation('assistant');
  const timezone = useTimezone();
  const feedback = useConversationFeedback(conversationId);
  const feedbackOf = useMemo(() => byMessage(feedback.data?.items), [feedback.data]);
  // A click is the reader's message, but the card already says what was chosen: its bubble is left out.
  const answers = new Set(messages.flatMap(({ message }) => (message.question?.answer ? [message.question.answer.message_id] : [])));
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
      {messages.filter(({ message }) => !(message.role === 'user' && answers.has(message.id))).map(({ message, key }) => (
        <Fragment key={key ?? message.id}>
          <div className={message.id < 0 || message.id > enterAfter ? 'chat-enter' : undefined}>
            {message.role === 'user' ? (
              <UserMessage message={message} timezone={timezone} />
            ) : (
              <AssistantMessage
                message={message}
                timezone={timezone}
                live={message.id === liveId}
                notices={message.id === liveId ? notices : noNotices}
                loadStep={loadStep}
                onRetry={message.id === retryId ? onRetry : undefined}
                answering={answering?.messageId === message.id ? answering : null}
                onAnswer={message.question?.status === 'pending' ? onAnswer : undefined}
                conversationId={conversationId}
                feedback={feedbackOf.get(message.id) ?? null}
              />
            )}
          </div>
          {compactions?.filter(c => c.upto_message_id === message.id).map(c => <CompactionDivider key={c.id} compaction={c} timezone={timezone} />)}
        </Fragment>
      ))}
    </div>
  );
}
