import { PenLine, ThumbsDown, ThumbsUp } from 'lucide-react';
import { useState } from 'react';
import { useTranslation } from 'react-i18next';
import { Button, Input, Tooltip } from '../../ui';
import { cx } from '../../ui/cx';
import { useReplyFeedback, useReportFeedback, type Give } from './api';
import { clickResult, correctionLength, correctionToSend, MAX_CORRECTION, ratingOf, type Feedback, type Rating } from './state';

interface Props {
  current: Feedback | null;
  pending: boolean;
  error: string | null;
  /** `null` takes the feedback back. */
  onSend: (give: Give | null, onDone?: () => void) => void;
}

/**
 * Useful / not useful thumbs. "Not useful" first opens an optional one-line correction beside them;
 * it is sent once, when the box is submitted or closed. Once given, the correction can be opened
 * again to edit it; the thumb given takes the feedback back.
 */
function Thumbs({ current, pending, error, onSend }: Props) {
  const { t } = useTranslation('feedback');
  const [open, setOpen] = useState(false);
  const [text, setText] = useState('');
  const rating = ratingOf(current);
  const length = correctionLength(text);

  function edit() {
    setText(current && !current.useful ? current.correction : '');
    setOpen(true);
  }

  function submit(value: string) {
    // Enter submits the form even while the button is disabled.
    if (pending || correctionLength(value) > MAX_CORRECTION) return;
    const give = correctionToSend(current, value);
    if (give) onSend(give, () => setOpen(false));
    else setOpen(false);
  }

  // Closing the box gives "not useful" without a correction, unless it was an edit of one given.
  function collapse() {
    if (rating === 'not_useful') setOpen(false);
    else submit('');
  }

  function click(clicked: Rating) {
    if (clicked === 'not_useful' && open) return collapse();
    const next = clickResult(rating, clicked);
    if (next === 'not_useful') return edit();
    setOpen(false);
    onSend(next === 'take' ? null : { useful: true, correction: '' });
  }

  const thumb = (kind: Rating) => {
    const on = rating === kind || (kind === 'not_useful' && open);
    const Icon = kind === 'useful' ? ThumbsUp : ThumbsDown;
    const label = rating === kind ? t('undo') : t(kind === 'useful' ? 'useful' : 'notUseful');
    return (
      <Tooltip content={label}>
        <button
          type="button"
          aria-label={label}
          aria-pressed={on}
          aria-disabled={pending || undefined}
          onClick={() => { if (!pending) click(kind); }}
          className={cx(
            'motion-fast grid size-7 shrink-0 pointer-coarse:size-9 place-items-center rounded-md transition-[background-color,color,scale] motion-safe:active:scale-95',
            on ? (kind === 'useful' ? 'bg-ok-soft text-ok' : 'bg-bad-soft text-bad-text') : 'text-muted hover:bg-panel-2 hover:text-fg',
          )}
        >
          <Icon size={13} aria-hidden fill={on ? 'currentColor' : 'none'} fillOpacity={0.2} />
        </button>
      </Tooltip>
    );
  };

  return (
    <span className="inline-flex min-w-0 max-w-full flex-wrap items-center gap-1">
      {thumb('useful')}
      {thumb('not_useful')}
      {rating === 'not_useful' && !open && (
        <Tooltip content={current?.correction ? t('editWith', { correction: current.correction }) : t('edit')}>
          <button
            type="button"
            aria-label={t('edit')}
            disabled={pending}
            onClick={edit}
            className="motion-fast grid size-7 shrink-0 pointer-coarse:size-9 place-items-center rounded-md text-muted transition-[background-color,color] hover:bg-panel-2 hover:text-fg"
          >
            <PenLine size={12} aria-hidden />
          </button>
        </Tooltip>
      )}
      {open && (
        <form
          className="ui-reveal inline-flex min-w-0 max-w-full items-center gap-1.5"
          onSubmit={event => {
            event.preventDefault();
            submit(text);
          }}
        >
          <Input
            autoFocus
            value={text}
            onChange={event => setText(event.target.value)}
            onKeyDown={event => { if (event.key === 'Escape') { event.stopPropagation(); collapse(); } }}
            aria-label={t('correction')}
            aria-invalid={length > MAX_CORRECTION || undefined}
            placeholder={t('correction')}
            className="h-7 w-56 min-w-0 sm:w-72"
          />
          <Button type="submit" size="sm" variant="primary" className="h-7 px-2.5" disabled={pending || length > MAX_CORRECTION}>
            {t('send')}
          </Button>
        </form>
      )}
      {open && length > MAX_CORRECTION && (
        <span role="alert" className="ui-reveal text-xs text-bad-text">{t('errors.correction_too_long', { max: MAX_CORRECTION, size: length })}</span>
      )}
      {error && <span role="alert" className="ui-reveal text-xs text-bad-text">{error}</span>}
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
