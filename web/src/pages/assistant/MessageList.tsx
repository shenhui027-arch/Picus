import { formatTime, useTimezone } from '../incidents/time';
import { MarkdownView } from '../knowledge/MarkdownView';
import { Button } from '../../ui';
import { Steps, type LoadStep } from './StepRow';
import type { Message } from './types';

function UserMessage({ message, timezone }: { message: Message; timezone: string | undefined }) {
  return (
    <div className="flex flex-col items-end gap-1">
      <p className="m-0 max-w-[78%] whitespace-pre-wrap break-words rounded-xl bg-[#1f1f29] px-3.5 py-2.5 text-sm leading-[22px]">{message.content}</p>
      <span className="text-xs text-dim">{formatTime(message.created_at, timezone)}</span>
    </div>
  );
}

function AssistantMessage({ message, timezone, live, notices, loadStep }: { message: Message; timezone: string | undefined; live: boolean; notices: string[]; loadStep: LoadStep }) {
  const steps = message.steps ?? [];
  const hasText = steps.some(step => step.kind === 'model' && step.text.trim() !== '');
  return (
    <div className="flex flex-col gap-3">
      {steps.length > 0 ? <Steps steps={steps} parent={null} loadStep={loadStep} /> : message.content !== '' && message.status !== 'streaming' && <MarkdownView body={message.content} />}
      {live && message.status === 'streaming' && !hasText && steps.length === 0 && <p role="status" className="m-0 text-[13px] text-dim">正在思考…</p>}
      {notices.map((notice, index) => (
        <p key={index} className="m-0 text-xs text-dim">{notice}</p>
      ))}
      {message.status === 'failed' && (
        <p role="alert" className="m-0 rounded-lg border border-bad-line bg-bad-soft px-3 py-2 text-[13px] leading-5 text-bad-text">
          这次回答没有完成：{message.error || '服务端没有给出原因'}。已产生的内容保留在上面，可以重新发送。
        </p>
      )}
      {message.status === 'limit' && (
        <p className="m-0 rounded-lg border border-warn/40 bg-warn-soft px-3 py-2 text-[13px] leading-5 text-warn">{message.notice || '触到了调用上限，回答可能不完整。'}</p>
      )}
      {message.status === 'stopped' && <p className="m-0 text-xs text-dim">已停止</p>}
      {message.status === 'streaming' && !live && <p className="m-0 text-xs text-dim">这条回复没有结束，可能已被中断。</p>}
      {message.status !== 'streaming' && (
        <span className="text-xs text-dim">
          {message.model_name && `${message.model_name} · `}
          {formatTime(message.created_at, timezone)}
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
  notices: string[];
  loadStep: LoadStep;
  /** Given when older messages exist: shows the button at the top. */
  earlier?: { loading: boolean; error: string | null; onLoad: () => void };
}) {
  const timezone = useTimezone();
  return (
    <div className="flex flex-col gap-4">
      {earlier && (
        <div className="flex flex-col items-center gap-1">
          <Button size="sm" disabled={earlier.loading} onClick={earlier.onLoad}>{earlier.loading ? '正在加载…' : '加载更早的消息'}</Button>
          {earlier.error && <p role="alert" className="m-0 text-xs text-bad">加载失败：{earlier.error}</p>}
        </div>
      )}
      {messages.map(message =>
        message.role === 'user' ? (
          <UserMessage key={message.id} message={message} timezone={timezone} />
        ) : (
          <AssistantMessage key={message.id} message={message} timezone={timezone} live={message.id === liveId} notices={message.id === liveId ? notices : []} loadStep={loadStep} />
        ),
      )}
    </div>
  );
}
