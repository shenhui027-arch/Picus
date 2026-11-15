import { CircleAlert, CircleStop, RotateCcw, TriangleAlert } from 'lucide-react';
import { memo } from 'react';
import { useTranslation } from 'react-i18next';
import { reasonText } from '../llm/api';
import { formatDateTime } from '../../lib/format';
import { useTimezone } from '../incidents/time';
import { Button } from '../../ui';
import { MarkdownBlocks } from './MarkdownBlocks';
import { QuestionCard, type Answering } from './QuestionCard';
import { Steps, type LoadStep } from './StepRow';
import type { Message, Notice } from './types';

/** A message as the list shows it: `key` keeps one element from the moment it is sent until the server's copy replaces it. */
export interface ShownMessage {
  message: Message;
  key?: string;
}

const noNotices: Notice[] = [];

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

const UserMessage = memo(function UserMessage({ message, timezone }: { message: Message; timezone: string | undefined }) {
  return (
    <div className="group flex items-end justify-end gap-2.5">
      <span className="shrink-0 pb-1 text-xs text-dim opacity-0 motion-base transition-opacity group-hover:opacity-100">{when(message.created_at, timezone)}</span>
      <p className="m-0 max-w-[80%] whitespace-pre-wrap break-words rounded-2xl rounded-br-md bg-bubble px-4 py-2.5 text-sm leading-[22px]">{message.content}</p>
    </div>
  );
});

function Thinking() {
  const { t } = useTranslation('assistant');
  return (
    <p role="status" className="m-0 flex h-[22px] items-center gap-2 text-[13px] text-dim">
      <span className="flex items-center gap-1 text-accent-fg" aria-hidden>
        <span className="chat-dot" />
        <span className="chat-dot" />
        <span className="chat-dot" />
      </span>
      {t('message.thinking')}
    </p>
  );
}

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
    const error = code.startsWith('llm.')
      ? reasonText(tLlm, { code: code.slice(4), params: message.error_params }, message.error)
      : code ? t(`message.errorCodes.${code}`, { ...message.error_params, defaultValue: message.error }) : message.error;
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

const AssistantMessage = memo(function AssistantMessage({ message, timezone, live, notices, loadStep, onRetry, answering, onAnswer }: {
  message: Message; timezone: string | undefined; live: boolean; notices: Notice[]; loadStep: LoadStep; onRetry?: () => void;
  answering: Answering | null;
  /** Given while the question can be answered here. */
  onAnswer?: AnswerQuestion;
}) {
  const { t } = useTranslation('assistant');
  const steps = (message.steps ?? []).filter(step => !isAsk(step));
  const top = steps.filter(step => (step.parent_step_id ?? null) === null && !(step.kind === 'model' && step.text.trim() === ''));
  const last = top[top.length - 1];
  const streaming = live && message.status === 'streaming';
  // Between calls and before the first word the model is working out of sight; say so quietly.
  const waiting = streaming && (!last || (last.kind !== 'model' && last.status !== 'running'));
  const writing = streaming && last?.kind === 'model';
  return (
    <div className="flex flex-col gap-3">
      {steps.length > 0 ? (
        <Steps steps={steps} parent={null} loadStep={loadStep} writing={writing} />
      ) : (
        message.content !== '' && message.status !== 'streaming' && <MarkdownBlocks body={message.content} />
      )}
      {waiting && <Thinking />}
      {notices.map((notice, index) => (
        <p key={index} className="ui-reveal m-0 text-xs text-dim">
          {notice.code ? t(`notices.${notice.code.replace(/^assistant./, '')}`, { defaultValue: notice.message }) : notice.message}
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
        <span className="text-xs text-dim">
          {message.model_name && `${message.model_name} · `}
          {when(message.created_at, timezone)}
        </span>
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
}) {
  const { t } = useTranslation('assistant');
  const timezone = useTimezone();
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
      {messages.filter(({ message }) => !(message.role === 'user' && answers.has(message.id))).map(({ message, key }) => (
        <div key={key ?? message.id} className={message.id < 0 || message.id > enterAfter ? 'chat-enter' : undefined}>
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
            />
          )}
        </div>
      ))}
    </div>
  );
}
