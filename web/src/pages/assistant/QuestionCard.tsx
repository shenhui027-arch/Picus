import { CircleCheck, CircleHelp, CircleSlash } from 'lucide-react';
import { memo, useRef } from 'react';
import { useTranslation } from 'react-i18next';
import { Button } from '../../ui';
import type { Question } from './types';

/** The choice being sent for a question: shown as made at once, before the server has it. */
export interface Answering {
  messageId: number;
  optionId: string;
  label: string;
}

/**
 * The question a reply ended with. Open, it offers its options as buttons; once answered, skipped
 * or expired it folds into one line. Question and labels come from the model: plain text only.
 * A question with a template (continuing a version trace) is worded here from its params instead,
 * so what a button says is what it does, whatever the model wrote.
 */
export const QuestionCard = memo(function QuestionCard({ question, answering, disabled, onAnswer }: {
  question: Question;
  /** The option being sent for this question, if one is. */
  answering: Answering | null;
  disabled: boolean;
  onAnswer?: (optionId: string, label: string) => void;
}) {
  const { t } = useTranslation('assistant');
  const fixed = question.template === 'trace';
  const text = fixed ? t(question.params?.direction === 'forward' ? 'question.trace.forward' : 'question.trace.back', { ...question.params, count: Number(question.params?.done) }) : question.text;
  const labelOf = (id: string, label: string) => (fixed && (id === 'more' || id === 'until_found' || id === 'stop') ? t(`question.trace.${id}`, { ...question.params, ...(id === 'more' ? { count: Number(question.params?.n) } : {}) }) : label);
  const chosen = answering?.label ?? (question.answer && labelOf(question.answer.option_id, question.answer.label));
  const state = answering ? 'answered' : question.status;
  const open = state === 'pending';
  // The check pops in only when the reader answers here, not when an answered card loads.
  const wasOpen = useRef(open);
  if (open) wasOpen.current = true;
  const cardRef = useRef<HTMLElement>(null);

  let icon;
  let line;
  if (state === 'pending') {
    icon = <CircleHelp size={14} aria-hidden className="text-accent-fg" />;
    line = <p className="m-0 min-w-0 flex-1 whitespace-pre-wrap break-words text-[13px] leading-5 text-fg">{text}</p>;
  } else if (state === 'answered') {
    icon = <CircleCheck size={14} aria-hidden className={`text-ok ${wasOpen.current ? 'chat-pop' : ''}`} />;
    line = (
      <p className="m-0 flex min-w-0 flex-1 flex-wrap items-baseline gap-x-2 text-[13px] leading-5">
        <span className="min-w-0 break-words text-fg">{t('question.chosen', { label: chosen })}</span>
        <span className="min-w-0 max-w-full truncate text-dim">{text}</span>
      </p>
    );
  } else {
    icon = <CircleSlash size={14} aria-hidden className="text-dim" />;
    line = (
      <p className="m-0 flex min-w-0 flex-1 flex-wrap items-baseline gap-x-2 text-[13px] leading-5">
        <span className="min-w-0 max-w-full truncate text-muted">{text}</span>
        <span className="shrink-0 text-dim">{t(state === 'expired' ? 'question.expired' : 'question.skipped')}</span>
      </p>
    );
  }

  return (
    <section
      ref={cardRef}
      tabIndex={-1}
      data-quiet-focus
      aria-label={t('question.label')}
      className={open
        ? 'ui-reveal overflow-hidden rounded-xl border border-line bg-panel outline-none'
        : 'ui-reveal outline-none'}
    >
      {/* The line says what became of the question; a reader hears it change. */}
      <div aria-live="polite" aria-atomic="true" className={open ? 'flex items-start gap-2.5 px-3 py-2' : 'flex items-center gap-2 px-1 py-0.5'}>
        <span className="grid h-5 w-4 shrink-0 place-items-center">{icon}</span>
        {line}
      </div>
      <div className="chat-fold" data-open={open} inert={!open}>
        <div>
          <div role="group" aria-label={text} className="flex flex-wrap gap-2 px-3 pb-3 pl-[38px]">
            {question.options.map(option => (
              <Button key={option.id} size="sm" disabled={disabled || !onAnswer} onClick={() => {
                onAnswer?.(option.id, labelOf(option.id, option.label));
                // The options turn inert once answered: focus that would fall to the page stays on the card.
                const card = cardRef.current;
                if (card?.contains(document.activeElement)) card.focus({ preventScroll: true });
              }} className="h-auto min-h-7 max-w-full whitespace-normal py-1 text-left">
                {labelOf(option.id, option.label)}
              </Button>
            ))}
          </div>
        </div>
      </div>
    </section>
  );
});
