import { ThumbsDown, ThumbsUp } from 'lucide-react';
import { useState } from 'react';
import { useTranslation } from 'react-i18next';
import { Button, Input, Tooltip } from '../../ui';
import { cx } from '../../ui/cx';
import { useReplyFeedback, useReportFeedback, type Give } from './api';
import { clickResult, correctionLength, MAX_CORRECTION, ratingOf, type Feedback, type Rating } from './state';

interface Props {
  current: Feedback | null;
  pending: boolean;
  error: string | null;
  /** `null` takes the feedback back. */
  onSend: (give: Give | null, onDone?: () => void) => void;
}

/** Useful / not useful thumbs; "not useful" opens an optional one-line correction beside them. */
function Thumbs({ current, pending, error, onSend }: Props) {
  const { t } = useTranslation('feedback');
  const [open, setOpen] = useState(false);
  const [text, setText] = useState('');
  const rating = ratingOf(current);
  const length = correctionLength(text);

  function click(clicked: Rating) {
    const next = clickResult(rating, clicked);
    setOpen(next === 'not_useful');
    if (next === 'not_useful') setText(current?.correction ?? '');
    onSend(next === 'take' ? null : { useful: next === 'useful', correction: '' });
  }

  const thumb = (kind: Rating) => {
    const on = rating === kind;
    const Icon = kind === 'useful' ? ThumbsUp : ThumbsDown;
    const correction = on && !current?.useful ? current?.correction : '';
    const label = on ? (correction ? t('undoWith', { correction }) : t('undo')) : t(kind === 'useful' ? 'useful' : 'notUseful');
    return (
      <Tooltip content={label}>
        <button
          type="button"
          aria-label={label}
          aria-pressed={on}
          aria-disabled={pending || undefined}
          onClick={() => { if (!pending) click(kind); }}
          className={cx(
            'motion-fast grid size-6 shrink-0 place-items-center rounded-md transition-[background-color,color,transform] active:scale-90',
            on ? (kind === 'useful' ? 'bg-ok-soft text-ok' : 'bg-bad-soft text-bad-text') : 'text-dim hover:bg-panel-2 hover:text-fg',
          )}
        >
          <Icon size={13} aria-hidden fill={on ? 'currentColor' : 'none'} fillOpacity={0.2} />
        </button>
      </Tooltip>
    );
  };

  return (
    <span className="inline-flex flex-wrap items-center gap-1">
      {thumb('useful')}
      {thumb('not_useful')}
      {open && rating === 'not_useful' && (
        <form
          className="ui-reveal inline-flex items-center gap-1.5"
          onSubmit={event => {
            event.preventDefault();
            onSend({ useful: false, correction: text.trim() }, () => setOpen(false));
          }}
        >
          <Input
            autoFocus
            value={text}
            onChange={event => setText(event.target.value)}
            onKeyDown={event => { if (event.key === 'Escape') { event.stopPropagation(); setOpen(false); } }}
            aria-label={t('correction')}
            aria-invalid={length > MAX_CORRECTION || undefined}
            placeholder={t('correction')}
            className="h-7 w-56 sm:w-72"
          />
          <Button type="submit" size="sm" variant="primary" className="h-7 px-2.5" disabled={pending || length === 0 || length > MAX_CORRECTION}>
            {t('send')}
          </Button>
        </form>
      )}
      {error && <span role="alert" className="ui-reveal text-xs text-bad">{error}</span>}
    </span>
  );
}

/** Feedback on a reply of the signed-in user's own conversation. */
export function ReplyFeedback({ conversationId, messageId, current }: { conversationId: number; messageId: number; current: Feedback | null }) {
  const send = useReplyFeedback(conversationId, messageId);
  return (
    <Thumbs
      current={current}
      pending={send.isPending}
      error={send.isError ? send.error.message : null}
      onSend={(give, onDone) => send.mutate(give, { onSuccess: () => onDone?.() })}
    />
  );
}

/** The signed-in user's feedback on an investigation report. */
export function ReportFeedback({ reportId }: { reportId: number }) {
  const { query, mutation } = useReportFeedback(reportId);
  if (query.isPending || query.isError) return null;
  return (
    <Thumbs
      current={query.data.feedback}
      pending={mutation.isPending}
      error={mutation.isError ? mutation.error.message : null}
      onSend={(give, onDone) => mutation.mutate(give, { onSuccess: () => onDone?.() })}
    />
  );
}
