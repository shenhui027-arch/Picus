import { useTranslation } from 'react-i18next';
import { formatDateTime } from '../../lib/format';
import { useSystemInfo } from '../../lib/session';
import { MarkdownView } from '../knowledge/MarkdownView';
import { Button } from '../../ui';
import { Steps, type LoadStep } from './StepRow';
import type { Message } from './types';

/** "14:05" for today, a short date and time for other days, in the site's time zone. */
function useStamp(): (iso: string) => string {
  const zone = useSystemInfo().data?.site.timezone ?? Intl.DateTimeFormat().resolvedOptions().timeZone;
  return iso => {
    const sameDay = formatDateTime(iso, zone, { dateStyle: 'short' }) === formatDateTime(Date.now(), zone, { dateStyle: 'short' });
    return formatDateTime(iso, zone, sameDay ? { timeStyle: 'short' } : { dateStyle: 'short', timeStyle: 'short' });
  };
}

function UserMessage({ message, stamp }: { message: Message; stamp: (iso: string) => string }) {
  return (
    <div className="flex flex-col items-end gap-1">
      <p className="m-0 max-w-[78%] whitespace-pre-wrap break-words rounded-xl bg-panel-2 px-3.5 py-2.5 text-sm leading-[22px]">{message.content}</p>
      <span className="text-xs text-dim">{stamp(message.created_at)}</span>
    </div>
  );
}

function AssistantMessage({ message, stamp, live, notices, loadStep }: { message: Message; stamp: (iso: string) => string; live: boolean; notices: Array<{ message: string; code?: string }>; loadStep: LoadStep }) {
  const { t } = useTranslation('assistant');
  const steps = message.steps ?? [];
  const hasText = steps.some(step => step.kind === 'model' && step.text.trim() !== '');
  return (
    <div className="flex flex-col gap-3">
      {steps.length > 0 ? <Steps steps={steps} parent={null} loadStep={loadStep} /> : message.content !== '' && message.status !== 'streaming' && <MarkdownView body={message.content} />}
      {live && message.status === 'streaming' && !hasText && steps.length === 0 && <p role="status" className="m-0 text-[13px] text-dim">{t('message.thinking')}</p>}
      {notices.map((notice, index) => (
        <p key={index} className="m-0 text-xs text-dim">{notice.code ? t(`notices.${notice.code.replace(/^assistant\./, '')}`, { defaultValue: notice.message }) : notice.message}</p>
      ))}
      {message.status === 'failed' && (
        <p role="alert" className="m-0 rounded-lg border border-bad-line bg-bad-soft px-3 py-2 text-[13px] leading-5 text-bad-text">
          {t('message.failed', { reason: message.error || t('message.noReason') })}
        </p>
      )}
      {message.status === 'limit' && (
        <p className="m-0 rounded-lg border border-warn/40 bg-warn-soft px-3 py-2 text-[13px] leading-5 text-warn">{message.notice || t('message.limitFallback')}</p>
      )}
      {message.status === 'stopped' && <p className="m-0 text-xs text-dim">{t('message.stopped')}</p>}
      {message.status === 'streaming' && !live && <p className="m-0 text-xs text-dim">{t('message.interrupted')}</p>}
      {message.status !== 'streaming' && (
        <span className="text-xs text-dim">
          {message.model_name && `${message.model_name} · `}
          {stamp(message.created_at)}
        </span>
      )}
    </div>
  );
}

/** The conversation, oldest first. `liveId` is the assistant message still being streamed, if any. */
export function MessageList({
  messages,
  liveId,
  notices,
  loadStep,
  earlier,
}: {
  messages: Message[];
  liveId: number | null;
  notices: Array<{ message: string; code?: string }>;
  loadStep: LoadStep;
  /** Given when older messages exist: shows the button at the top. */
  earlier?: { loading: boolean; error: string | null; onLoad: () => void };
}) {
  const { t } = useTranslation('assistant');
  const stamp = useStamp();
  return (
    <div className="flex flex-col gap-4">
      {earlier && (
        <div className="flex flex-col items-center gap-1">
          <Button size="sm" disabled={earlier.loading} onClick={earlier.onLoad}>{earlier.loading ? t('earlier.loading') : t('earlier.load')}</Button>
          {earlier.error && <p role="alert" className="m-0 text-xs text-bad">{t('earlier.failed', { reason: earlier.error })}</p>}
        </div>
      )}
      {messages.map(message =>
        message.role === 'user' ? (
          <UserMessage key={message.id} message={message} stamp={stamp} />
        ) : (
          <AssistantMessage key={message.id} message={message} stamp={stamp} live={message.id === liveId} notices={message.id === liveId ? notices : []} loadStep={loadStep} />
        ),
      )}
    </div>
  );
}
