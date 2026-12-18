import { useTranslation } from 'react-i18next';
import { Tooltip } from '../../../ui';
import { statusDotClass, type MapHealthSummary } from './visual';

export function HealthFocus({ summary, name, onClick }: { summary: MapHealthSummary; name: string; onClick: () => void }) {
  const { t } = useTranslation('topology');
  const { tone, abnormalCompCount, abnormalLinkCount, unobservedLinkCount } = summary;
  const label = abnormalCompCount > 0
    ? t('map.abnormalCapsule', { count: abnormalCompCount })
    : abnormalLinkCount > 0
      ? t('map.abnormalLinkCapsule', { count: abnormalLinkCount })
      : t('map.unobservedLinkCapsule', { count: unobservedLinkCount });
  const colors = tone === 'bad'
    ? 'border-bad-line bg-bad-soft/75 text-bad-text hover:bg-bad-soft'
    : tone === 'warn'
      ? 'border-warn/40 bg-warn-soft/60 text-warn hover:bg-warn-soft'
      : 'border-line bg-panel text-muted hover:bg-panel-2 hover:text-fg';
  return (
    <Tooltip content={tone === 'unknown' ? t('canvas.locate') : t('summaryBar.focusRoot')}>
      <button
        type="button"
        onClick={onClick}
        className={`motion-fast inline-flex h-8 min-w-0 items-center gap-1.5 whitespace-nowrap rounded-full border px-3 text-xs font-medium transition-colors max-sm:order-1 max-sm:flex-[1_1_120px] ${colors}`}
      >
        <span aria-hidden className={statusDotClass(tone)} />
        <span className="truncate">{label}</span>
        <span className="text-dim">·</span>
        <span className="max-w-[160px] truncate font-mono">{name}</span>
      </button>
    </Tooltip>
  );
}
