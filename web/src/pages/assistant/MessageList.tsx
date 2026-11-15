import { ChevronRight, CircleAlert, CircleStop, RotateCcw, TriangleAlert } from 'lucide-react';
import { Fragment, memo, useEffect, useId, useRef, useState } from 'react';
import { useTranslation } from 'react-i18next';
import type { TFunction } from 'i18next';
import { reasonText } from '../llm/api';
import { formatSpan } from '../investigate/format';
import { formatDateTime, formatDuration } from '../../lib/format';
import { useTimezone } from '../incidents/time';
import { Button } from '../../ui';
import { Expand } from '../mcp/parts';
import type { Compaction } from './api';
import { MarkdownBlocks } from './MarkdownBlocks';
import { QuestionCard, type Answering } from './QuestionCard';
import { ModelCalls } from './ModelCalls';
import { Steps, type LoadStep } from './StepRow';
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

/** The tail of a long text, from a line or sentence start where one is near: a glimpse of the latest. */
function tailOf(text: string, size = 220): string {
  if (text.length <= size) return text;
  const tail = text.slice(-size);
  const start = tail.search(/[\n。！？.!?]\s*\S/);
  return '…' + (start >= 0 && start < size / 2 ? tail.slice(start + 1).trimStart() : tail);
}

/**
 * Before the model writes or calls a tool it is working out of sight. When the service streams its
 * thinking, the latest of it shows beneath, quietly; the label opens all of it.
 */
function Thinking({ text }: { text: string }) {
  const { t } = useTranslation('assistant');
  const [open, setOpen] = useState(false);
  const boxRef = useRef<HTMLDivElement>(null);
  const thought = text.trim();
  // An open box follows the thinking as it grows.
  useEffect(() => {
    if (open && boxRef.current) boxRef.current.scrollTop = boxRef.current.scrollHeight;
  }, [open, thought]);
  const dots = (
    <span className="flex items-center gap-1 text-accent-fg" aria-hidden>
      <span className="chat-dot" />
      <span className="chat-dot" />
      <span className="chat-dot" />
    </span>
  );
  if (!thought) {
    return (
      <p role="status" className="m-0 flex h-[22px] items-center gap-2 text-[13px] text-dim">
        {dots}
        {t('message.thinking')}
      </p>
    );
  }
  return (
    <div className="flex flex-col gap-1.5">
      <button
        type="button"
        aria-expanded={open}
        onClick={() => setOpen(!open)}
        className="-ml-1 flex h-[22px] w-fit items-center gap-2 rounded-md px-1 text-[13px] text-dim motion-fast transition-colors hover:text-muted"
      >
        {dots}
        <span role="status">{t('message.thinking')}</span>
        <ChevronRight size={13} aria-hidden className={`motion-fast transition-transform ${open ? 'rotate-90' : ''}`} />
      </button>
      {open ? (
        <div ref={boxRef} className="ui-reveal max-h-60 overflow-y-auto whitespace-pre-wrap break-words border-l-2 border-line pl-3 text-xs leading-5 text-dim [scrollbar-width:thin]">
          {thought}
        </div>
      ) : (
        <p className="ui-reveal m-0 line-clamp-2 whitespace-pre-wrap break-words border-l-2 border-line pl-3 text-xs leading-5 text-dim">{tailOf(thought)}</p>
      )}
    </div>
  );
}

/** What the retries of a failed model call came to, from its params: how many were made, or the wait the service asked for that was not waited out. */
function retriesText(t: TFunction<'assistant'>, params: Record<string, string | number>): string {
  const { retries, retry_after_s: asked, retry_cap_s: cap } = params;
  // Whole minutes read as "1 分钟", not "1 分 0 秒".
  const span = (seconds: number) => (seconds >= 60 && seconds % 60 === 0 ? formatDuration(seconds * 1000) : formatSpan(seconds * 1000));
  if (typeof asked === 'number' && typeof cap === 'number') return t('message.retryTooLong', { asked: span(asked), max: span(cap) });
  if (typeof retries === 'number' && retries > 0) return t('message.retried', { count: retries });
  return '';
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
    const params = message.error_params ?? {};
    const worded = code.startsWith('llm.')
      ? reasonText(tLlm, { code: code.slice(4), params }, message.error)
      : code ? t(`message.errorCodes.${code}`, { ...params, defaultValue: message.error }) : message.error;
    // The server's own wording already says what the retries came to; a worded reason gets it from the params.
    const retries = worded === message.error ? '' : retriesText(t, params);
    text = t('message.failed', { error: (worded || t('message.unknown')) + retries });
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

const AssistantMessage = memo(function AssistantMessage({ message, timezone, live, notices, thinking, loadStep, onRetry, answering, onAnswer }: {
  message: Message; timezone: string | undefined; live: boolean; notices: Notice[]; thinking: string; loadStep: LoadStep; onRetry?: () => void;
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
      {waiting && <Thinking text={thinking} />}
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
  thinking,
  loadStep,
  earlier,
  enterAfter,
  retryId,
  onRetry,
  answering,
  onAnswer,
  compactions,
}: {
  messages: ShownMessage[];
  liveId: number | null;
  notices: Notice[];
  /** The live reply's thinking so far. */
  thinking: string;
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
                thinking={message.id === liveId ? thinking : ''}
                loadStep={loadStep}
                onRetry={message.id === retryId ? onRetry : undefined}
                answering={answering?.messageId === message.id ? answering : null}
                onAnswer={message.question?.status === 'pending' ? onAnswer : undefined}
              />
            )}
          </div>
          {compactions?.filter(c => c.upto_message_id === message.id).map(c => <CompactionDivider key={c.id} compaction={c} timezone={timezone} />)}
        </Fragment>
      ))}
    </div>
  );
}
