import { useTranslation } from 'react-i18next';
import { MissingValue } from '../../packages/ui/src/data.js';

/** Key=value labels as small mono chips; a long one is cut short and shown whole on hover. Plain text, never markup. */
export function Labels({ labels, missingLabel }: { labels: Record<string, string> | null | undefined; missingLabel?: string }) {
  const { t } = useTranslation('common');
  const entries = Object.entries(labels ?? {});
  if (entries.length === 0) return <MissingValue label={missingLabel ?? t('overview.states.empty')} />;
  return (
    <span className="flex flex-wrap gap-1">
      {entries.map(([key, value]) => (
        <span key={key} className="max-w-full truncate rounded bg-panel-2 px-1.5 font-mono text-xs leading-5 text-code-fg" title={`${key}=${value}`}>
          {key}<span className="text-dim">=</span>{value}
        </span>
      ))}
    </span>
  );
}
