import { ChevronRight } from 'lucide-react';
import { useTranslation } from 'react-i18next';
import type { ChecklistBlockData, EvidenceBlockData, RankingBlockData, ResolvedBlock } from '../reports/types';

/** A verification prompt for an inconclusive run. Never infer a cause from free-form findings. */
export function NextCheck({ blocks, onReadOnly }: { blocks: ResolvedBlock[]; onReadOnly?: () => void }) {
  const { t } = useTranslation('reports', { keyPrefix: 'detail.nextCheck' });
  const { t: metric } = useTranslation('investigate', { keyPrefix: 'rca.metricName' });
  const ranking = blocks.find(b => b.type === 'ranking' && b.key === 'candidates')?.data as RankingBlockData | undefined;
  const gaps = blocks.find(b => b.type === 'checklist' && b.key === 'gaps')?.data as ChecklistBlockData | undefined;
  const evidence = blocks.find(b => b.type === 'evidence')?.data as EvidenceBlockData | undefined;
  const missing = (['error_rate', 'latency'] as const).filter(key => ranking?.missing_metrics?.includes(key));
  const hint = missing.length ? t('metrics', { metric: metric(missing.length === 2 ? 'both' : missing[0]) })
    : evidence?.rows?.some(row => row.state === 'error') ? t('source')
    : gaps?.items?.some(item => item.result !== 'pass' && item.label_key === 'pages.gaps.topology_unavailable') ? t('topology')
    : evidence?.rows?.some(row => row.state === 'abnormal') ? t('compare')
    : t('collect');

  return (
    <div className="flex flex-wrap items-baseline gap-x-2 gap-y-1 text-[13px] leading-5">
      <strong className="font-semibold text-fg">{t('title')}</strong>
      <span className="min-w-0 max-w-[72ch] flex-[1_1_16rem] text-muted">{hint}</span>
      {onReadOnly && (
        <button type="button" onClick={onReadOnly} className="inline-flex items-center text-accent-fg hover:underline">
          {t('readOnly')}<ChevronRight size={14} aria-hidden />
        </button>
      )}
    </div>
  );
}
