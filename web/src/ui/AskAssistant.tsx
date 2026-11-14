import type { MouseEvent } from 'react';
import { Sparkles } from 'lucide-react';
import { useTranslation } from 'react-i18next';
import { askAssistant, type PageSubject } from '../lib/assistantDock';
import { Button } from './Button';
import { IconButton } from './IconButton';

/** The quiet "ask the assistant about this" button: opens the assistant drawer about `subject`. */
export function AskAssistant({ subject, question, variant = 'icon', onAsk }: { subject: PageSubject; question?: string; variant?: 'icon' | 'button'; onAsk?: () => void }) {
  const { t } = useTranslation('ui');
  const label = t('assistant.ask');
  const about = t('assistant.askAbout', { name: subject.name });
  const onClick = (event: MouseEvent) => {
    // Used inside clickable rows: asking must not also open the row.
    event.stopPropagation();
    onAsk?.();
    askAssistant({ subject, question });
  };
  if (variant === 'button') {
    return (
      <Button size="sm" aria-label={about} onClick={onClick}>
        <Sparkles size={14} aria-hidden />
        {label}
      </Button>
    );
  }
  return (
    <IconButton label={about} onClick={onClick}>
      <Sparkles size={15} aria-hidden />
    </IconButton>
  );
}
