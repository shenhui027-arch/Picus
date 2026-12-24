import { ReportRevisions, stripReportProposal } from './ReportRevision';
import { ReplyContent } from './ReplyContent';
import { ChevronRight, CircleAlert, CircleStop, FileText, MousePointerClick, Quote, RotateCcw, TriangleAlert } from 'lucide-react';
import { Fragment, memo, useId, useMemo, useState } from 'react';
import { useTranslation } from 'react-i18next';
import { PicusMark } from '../../app/PicusMark';
import { formatClock, formatRecent } from '../../lib/format';
import { useTimezone } from '../../lib/session';
import { Button, CopyButton, Expand, Tooltip, toast } from '../../ui';
import { useConversationFeedback } from '../feedback/api';
import { ReplyFeedback } from '../feedback/FeedbackButtons';
import { byMessage, type Feedback } from '../feedback/state';
import type { ReportSelectionRef, SelectionRef } from '../../genui/selection';
import { LinkedSession } from '../../genui/linkedSession';
import { followupKey, type FollowupSelection } from '../../genui/followup';
import { A2uiReplyContext, type A2uiReply } from '../../genui/context';
import { parseAction } from '../../genui/format';
import { isShowUi } from '../../genui/ShownUi';
import type { Compaction } from './api';
import { AssistantStepsContext, type AssistantStepsLookup } from './MarkdownBlocks';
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
          <p className="m-0 mb-2 text-xs text-dim">{t('compaction.generated')}</p>
          <div className="whitespace-pre-wrap break-words text-[13px] leading-[22px] text-muted">{compaction.summary}</div>
        </div>
      </Expand>
    </div>
  );
}

/** A message that reports what the reader did with an interface block: what was done, and the values sent with it. */
function ActionBubble({ content }: { content: string }) {
  const { t } = useTranslation('assistant');
  const action = parseAction(content);
  if (!action) return null;
  const values = Object.entries(action.context).filter(([, value]) => value !== null && value !== undefined && value !== '');
  return (
    <div className="flex max-w-[80%] flex-col gap-1 rounded-2xl rounded-br-md bg-bubble px-4 py-2.5 text-sm leading-[22px]">
      <span className="flex items-center gap-1.5">
        <MousePointerClick size={14} aria-hidden className="shrink-0 text-accent-fg" />
        <span className="sr-only">{t('a2ui.action')}</span>
        <span className="min-w-0 break-words font-medium">{action.label}</span>
      </span>
      {values.length > 0 && (
        <dl className="m-0 flex flex-wrap gap-x-3 gap-y-0.5 text-xs text-muted">
          {values.map(([key, value]) => (
            <div key={key} className="flex min-w-0 gap-1">
              <dt className="text-dim">{key}</dt>
              <dd className="m-0 min-w-0 break-all font-mono">{typeof value === 'object' ? JSON.stringify(value) : String(value)}</dd>
            </div>
          ))}
        </dl>
      )}
    </div>
  );
}

function SelectionSource({ source, timezone }: { source: SelectionRef; timezone?: string }) {
  const { t } = useTranslation('assistant');
  if (source.kind === 'report') {
    const { id, version, key } = source.report;
    return <a className="max-w-full truncate text-xs leading-5 text-accent-fg hover:underline"
      href={'/reports/' + id + '/v/' + version + '?block=' + encodeURIComponent(key)}>
      {t('followup.report', { id, version })} · {key}
      {source.from_ms != null && source.to_ms != null ? ' · ' + formatClock(source.from_ms, timezone, true) + ' – ' + formatClock(source.to_ms, timezone, true)
        : source.rows?.length ? ' · ' + t('followup.rowCount', { count: source.rows.length }) : ''}
    </a>;
  }
  if (source.kind === 'page') {
    const { label, scope, captured_ms } = source.page;
    return (
      <Tooltip content={[scope, formatClock(captured_ms, timezone, true)].join(' · ')}>
        <span tabIndex={0} className="max-w-full truncate text-end text-xs leading-5 text-muted">{t('followup.page')} · {label}</span>
      </Tooltip>
    );
  }
  const rows = source.rows?.map(row => row + 1);
  const range = source.from_ms != null && source.to_ms != null
    ? t('subject.range', { from: formatClock(source.from_ms, timezone, true), to: formatClock(source.to_ms, timezone, true) })
    : null;
  const label = t(`followup.${source.kind}`, { message: source.message_id, component: source.component_id });
  const detail = source.quote || (rows?.length ? t('followup.rows', { rows: rows.join(', ') }) : range);
  const field = source.field && t(`followup.fields.${source.field}`);
  const compact = rows && rows.length > 8 ? t('followup.rowCount', { count: rows.length }) : detail;
  const description = [label, source.step_id && t('followup.step', { id: source.step_id }), field, detail].filter(Boolean).join(' · ');
  return (
    <Tooltip content={<span className="block max-h-[40dvh] overflow-auto whitespace-pre-wrap [overflow-wrap:anywhere]">{description}</span>}>
      <span tabIndex={0} className="max-w-full truncate rounded text-end text-xs leading-5 text-muted">
        {label}{field && <> · {field}</>}{compact && <> · {compact}</>}
      </span>
    </Tooltip>
  );
}

type SelectSource = NonNullable<A2uiReply['onSelect']>;

/** Only a deliberate click quotes text. The range must be wholly within one saved message body. */
function QuoteMessage({ message, onSelect }: { message: Message; onSelect: SelectSource }) {
  const { t } = useTranslation('assistant');
  const label = t('followup.quote');
  return (
    <Tooltip content={label}>
      <button type="button" aria-label={label}
        className="motion-fast inline-grid size-6 shrink-0 place-items-center rounded text-dim transition-colors hover:bg-panel-2 hover:text-fg"
        onMouseDown={event => event.preventDefault()}
        onClick={event => {
          const selection = window.getSelection();
          let quote: string | undefined;
          if (selection && !selection.isCollapsed) {
            const root = event.currentTarget.closest('[data-message-id]');
            const range = selection.getRangeAt(0);
            const bodies = root?.querySelectorAll('[data-message-body], [data-answer-steps] [data-model-text]');
            quote = selection.toString();
            if (!bodies || !Array.from(bodies).some(body => body.contains(range.commonAncestorContainer)) ||
                Array.from(root?.querySelectorAll('[data-panel-group]') ?? []).some(panel => range.intersectsNode(panel)) ||
                !quote.trim() || !message.content.includes(quote)) {
              toast({ title: t('followup.invalidQuote'), tone: 'warn' });
              return;
            }
            selection.removeAllRanges();
          }
          onSelect({
            ref: { kind: 'message', message_id: message.id, ...(quote && { quote }) },
            label: t(message.role === 'user' ? 'followup.question' : 'followup.reply'),
            detail: quote || message.content.trim().slice(0, 100),
          });
        }}>
        <Quote size={13} aria-hidden />
      </button>
    </Tooltip>
  );
}

const UserMessage = memo(function UserMessage({ message, timezone, onSelect }: {
  message: Message; timezone: string | undefined; onSelect?: SelectSource;
}) {
  useTranslation();
  const sources = message.selections?.length ? message.selections : message.selection ? [message.selection] : [];
  const isAction = !sources.length && parseAction(message.content) !== null;
  return (
    <div className="assistant-user">
      {sources.length > 0 && (
        <div className="flex max-h-24 max-w-[85%] flex-col items-end overflow-y-auto overscroll-contain [scrollbar-width:thin] [&>span]:shrink-0">
          {sources.map((source, i) => <SelectionSource key={source.kind === 'page' || source.kind === 'report' ? source.kind + i : followupKey(source)} source={source} timezone={timezone} />)}
        </div>
      )}
      {isAction ? (
        <ActionBubble content={message.content} />
      ) : (
        <p data-message-body className="assistant-user-text">{message.content}</p>
      )}
      <div className="flex items-center gap-1">
        {onSelect && !isAction && message.content.trim() && <QuoteMessage message={message} onSelect={onSelect} />}
        <time dateTime={message.created_at}>{formatRecent(message.created_at, timezone)}</time>
      </div>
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
  (step.kind === 'tool' && (step.name === 'ask_user' || step.name === 'publish_page') && step.status === 'ok') || isShowUi(step);

function buildMessageLookup(message: Message, conversationByRef: Map<string, Step>): AssistantStepsLookup {
  const byRef = new Map(conversationByRef);
  for (const step of message.steps ?? []) {
    if (step.ref) byRef.set(step.ref, step);
  }
  return { byRef };
}

const AssistantMessage = memo(function AssistantMessage({ message: original, timezone, live, livePageState, notices, loadStep, onRetry, answering, onAnswer, onUiAction, onUiNavigate, selections, onSelect, historical, conversationId, feedback, conversationByRef, onConvertMessage, previousUserPrompt, reportRefs, onReusePrompt }: {
  message: Message; timezone: string | undefined; live: boolean; livePageState?: PagePublishState; notices: Notice[]; loadStep: LoadStep; onRetry?: () => void;
  answering: Answering | null;
  /** Given while the question can be answered here. */
  onAnswer?: AnswerQuestion;
  /** Given while what the reader does with an interface block can be sent. */
  onUiAction?: (content: string) => void;
  /** Navigates directly to a governed in-app console route for typed ActionBar intents. */
  onUiNavigate?: (path: string) => void;
  selections?: FollowupSelection[];
  onSelect?: A2uiReply['onSelect'];
  historical: boolean;
  /** Given once the conversation is stored: its replies take feedback. */
  conversationId?: number;
  feedback: Feedback | null;
  conversationByRef: Map<string, Step>;
  onConvertMessage?: (messageId: number) => void;
  previousUserPrompt?: string;
  reportRefs?: ReportSelectionRef[];
  onReusePrompt?: (prompt: string) => void;
}) {
  const { t } = useTranslation('assistant');

  // Text can arrive either as the final answer or in model steps. Keep edit data out of both reading paths.
  const message = useMemo(() => {
    const content = stripReportProposal(original.content);
    const hasEdit = original.steps?.some(step => step.kind === 'model' && step.text?.includes('```picus-edit'));
    if (!hasEdit && content === original.content) return original;
    const steps = hasEdit ? original.steps?.map(step => step.kind === 'model' && step.text
      ? { ...step, text: stripReportProposal(step.text) } : step) : original.steps;
    return { ...original, content, steps };
  }, [original]);
  const lookup = useMemo(() => buildMessageLookup(message, conversationByRef), [conversationByRef, message]);
  const [streamed] = useState(live);
  const ui = useMemo<A2uiReply>(() => {
    const reply = { viewId: message.id, streamed, onAction: historical || live ? undefined : onUiAction, onNavigate: live ? undefined : onUiNavigate, timezone, historical };
    if (!onSelect || !message.steps?.some(step => Number.isSafeInteger(step.id) && step.id > 0 && isShowUi(step))) return reply;
    return { ...reply, messageId: message.id, selections, onSelect };
  }, [onUiAction, onUiNavigate, timezone, historical, live, streamed, onSelect, message, selections]);
  const pages = message.pages ?? [];
  const hasVisibleSteps = (message.steps ?? []).some(step => !isHiddenTool(step));
  const publishFailure = pageFailureReason(message);
  const hasPublishBanner = Boolean((live && livePageState) || message.page_fallback || publishFailure);
  const hasContent = message.content.trim() !== '' || Boolean(reportRefs?.length && original.content.trim())
    || pages.length > 0 || Boolean(message.question) || message.steps?.some(isShowUi) === true;
  const isEmptyFinished = !live && message.status === 'complete' && !hasContent;
  const reuse = isEmptyFinished && previousUserPrompt && onReusePrompt ? () => onReusePrompt(previousUserPrompt) : undefined;

  return (
    <AssistantStepsContext.Provider value={lookup}>
      <A2uiReplyContext.Provider value={ui}>
      <div className="assistant-reply">
        <div className="assistant-author">
          <PicusMark size={20} />
          <strong>Picus</strong>
          {message.model_name && <span className="truncate">{message.model_name}</span>}
        </div>
        {hasVisibleSteps || message.steps?.some(isShowUi) || (live && message.status === 'streaming') ? (
          <ReplyBody message={message} live={live} loadStep={loadStep} />
        ) : (
          <ReplyContent body={message.status !== 'streaming' ? message.content : ''} steps={message.steps} live={live} />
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
        {message.status === 'complete' && original.content.trim() && !!reportRefs?.length &&
          <ReportRevisions refs={reportRefs} reply={original.content} />}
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
          <div className="assistant-message-actions">
            <time dateTime={message.created_at}>{formatRecent(message.created_at, timezone)}</time>
            <ModelCalls steps={message.steps ?? noSteps} separated />
            {onSelect && message.content.trim() && <QuoteMessage message={message} onSelect={onSelect} />}
            {!live && message.content.trim() !== '' && (
              <CopyButton
                text={message.content}
                label={t('message.copy')}
                actionText={t('message.copy')}
                showText
                size="xs"
                className="ml-1"
              />
            )}
            {!live && hasContent && conversationId !== undefined && message.id > 0 && message.model_name !== '' && onConvertMessage && (
              <Button
                size="sm"
                variant="ghost"
                onClick={() => onConvertMessage(message.id)}
                className="ml-1 px-2 text-xs text-dim"
              >
                <FileText size={12} aria-hidden />
                <span>{t('convert.actionTurn')}</span>
              </Button>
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
      </A2uiReplyContext.Provider>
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
  onUiAction,
  onUiNavigate,
  selections,
  onSelect,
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
  /** Sends what the reader did with an interface block; absent while a reply is being written. */
  onUiAction?: (content: string) => void;
  /** Navigates directly to a governed console route for typed ActionBar intents. */
  onUiNavigate?: (path: string) => void;
  selections?: FollowupSelection[];
  onSelect?: A2uiReply['onSelect'];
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
  const bySource = useMemo(() => {
    const refs = new Map<number, FollowupSelection[]>();
    for (const item of selections ?? []) {
      const id = item.ref.message_id;
      const list = refs.get(id) ?? [];
      list.push(item);
      refs.set(id, list);
    }
    return refs;
  }, [selections]);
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
  return (
    <LinkedSession scope={conversationId}>
    <div className="assistant-stream">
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
      {messages.map(({ message, key }, index) => {
        if (message.role === 'user' && answers.has(message.id)) return null;
        const select = conversationId && message.id !== liveId && message.status === 'complete'
          && Number.isSafeInteger(message.id) && message.id > 0 ? onSelect : undefined;
        // A later platform notice or the reply to a hidden choice must not inherit a previous report edit.
        const previous = messages[index - 1]?.message;
        const question = previous?.role === 'user' && !answers.has(previous.id) ? previous : undefined;
        return (
          <Fragment key={key ?? message.id}>
            <div data-message-id={message.id} className={message.id < 0 || message.id > enterAfter ? 'chat-enter' : undefined}>
              {message.role === 'user' ? (
                <UserMessage message={message} timezone={timezone} onSelect={select} />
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
                  historical={message !== messages.at(-1)?.message}
                  onUiAction={onUiAction}
                  onUiNavigate={onUiNavigate}
                  selections={bySource.get(message.id)}
                  onSelect={select}
                  conversationId={conversationId}
                  feedback={feedbackOf.get(message.id) ?? null}
                  conversationByRef={conversationByRef}
                  onConvertMessage={onConvertMessage}
                  reportRefs={question?.selections?.filter(item => item.kind === 'report')}
                  previousUserPrompt={question?.content}
                  onReusePrompt={onReusePrompt}
                />
              )}
            </div>
            {compactions?.filter(c => c.upto_message_id === message.id).map(c => <CompactionDivider key={c.id} compaction={c} timezone={timezone} />)}
          </Fragment>
        );
      })}
    </div>
    </LinkedSession>
  );
}
