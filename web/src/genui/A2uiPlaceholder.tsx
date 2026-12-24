import { TriangleAlert } from 'lucide-react';
import { useTranslation } from 'react-i18next';
import { Button } from '../ui/Button';
import { uiText, type UiArgs } from './format';

const CHART_BAR_HEIGHTS = ['38%', '62%', '48%', '84%', '56%', '72%'] as const;

function SkeletonBody({ shape }: { shape: string }) {
  if (shape === 'Chart') {
    return (
      <div aria-hidden className="flex flex-col gap-2.5 pt-0.5">
        <div className="flex items-center justify-between gap-2">
          <span className="picus-shimmer h-3 w-28 rounded" />
          <div className="flex items-center gap-1.5">
            <span className="picus-shimmer h-2.5 w-10 rounded-full" />
            <span className="picus-shimmer h-2.5 w-10 rounded-full" />
          </div>
        </div>
        <div className="flex h-36 items-end gap-2 rounded-lg border border-line/60 bg-bg/40 px-3 pb-2.5 pt-4">
          {CHART_BAR_HEIGHTS.map((height, i) => (
            <span key={i} className="picus-shimmer flex-1 rounded-t" style={{ height }} />
          ))}
        </div>
      </div>
    );
  }
  if (shape === 'Diagram' || shape === 'Topology') {
    return (
      <div aria-hidden className="flex h-40 flex-col justify-center gap-3 rounded-lg border border-line/60 bg-bg/40 px-4 py-3">
        <div className="flex items-center justify-between gap-2">
          <span className="picus-shimmer h-10 flex-1 rounded-lg border border-line/50" />
          <span className="h-px w-6 shrink-0 bg-line-strong/60" />
          <span className="picus-shimmer h-10 flex-1 rounded-lg border border-line/50" />
          <span className="h-px w-6 shrink-0 bg-line-strong/60" />
          <span className="picus-shimmer h-10 flex-1 rounded-lg border border-line/50" />
        </div>
        <div className="flex items-center justify-center gap-8 px-8">
          <span className="picus-shimmer h-8 w-28 rounded-lg border border-line/50" />
          <span className="picus-shimmer h-8 w-28 rounded-lg border border-line/50" />
        </div>
      </div>
    );
  }
  if (shape === 'VisualCanvas') {
    return (
      <div aria-hidden className="flex flex-col gap-2.5 pt-0.5">
        <div className="flex items-center justify-between gap-2">
          <span className="picus-shimmer h-3.5 w-36 rounded" />
          <span className="picus-shimmer h-4 w-16 rounded-full" />
        </div>
        <div className="picus-shimmer h-44 rounded-lg border border-line/60" />
      </div>
    );
  }
  if (shape === 'WhatIf') {
    return (
      <div aria-hidden className="grid grid-cols-1 gap-3 pt-0.5 sm:grid-cols-[minmax(0,1fr)_minmax(0,1.15fr)]">
        <div className="flex flex-col gap-3 rounded-lg border border-line/60 bg-bg/40 p-3">
          {[0, 1, 2].map(i => (
            <div key={i} className="flex flex-col gap-1.5">
              <div className="flex items-center justify-between gap-2">
                <span className="picus-shimmer h-2.5 rounded" style={{ width: `${52 - i * 8}%` }} />
                <span className="picus-shimmer h-2.5 w-10 rounded" />
              </div>
              <span className="picus-shimmer h-1.5 w-full rounded-full" />
            </div>
          ))}
        </div>
        <div className="grid grid-cols-2 gap-2">
          {[0, 1, 2, 3].map(i => (
            <div key={i} className="flex flex-col gap-2 rounded-lg border border-line/60 bg-bg/40 p-2.5">
              <span className="picus-shimmer h-2.5 w-16 rounded" />
              <span className="picus-shimmer h-5 w-14 rounded" />
              <span className="picus-shimmer h-1.5 w-full rounded-full" />
            </div>
          ))}
        </div>
      </div>
    );
  }
  if (shape === 'ActionBar') {
    return (
      <div aria-hidden className="flex flex-wrap items-center gap-2 pt-0.5">
        {['w-20', 'w-24', 'w-16'].map((width, i) => (
          <div
            key={i}
            className="inline-flex items-center gap-2 rounded-full border border-line/60 bg-bg/40 px-3 py-1.5"
          >
            <span className="picus-shimmer h-3.5 w-3.5 shrink-0 rounded-full" />
            <span className={`picus-shimmer h-3 ${width} rounded`} />
          </div>
        ))}
      </div>
    );
  }
  if (shape === 'Image' || shape === 'Video') {
    return <span aria-hidden className="picus-shimmer block h-44 rounded-lg" />;
  }
  if (['Table', 'Timeline', 'Steps', 'KeyValue', 'OpsView', 'IncidentCard', 'BarList', 'CompareCard'].includes(shape)) {
    return (
      <div aria-hidden className="flex flex-col gap-2 pt-0.5">
        <div className="grid grid-cols-[2fr_1fr_1fr] gap-2 border-b border-line/60 pb-2">
          <span className="picus-shimmer h-2.5 w-20 rounded" />
          <span className="picus-shimmer h-2.5 w-14 rounded" />
          <span className="picus-shimmer ml-auto h-2.5 w-12 rounded" />
        </div>
        {[0, 1, 2].map(i => (
          <div key={i} className="grid grid-cols-[2fr_1fr_1fr] items-center gap-2 py-0.5">
            <span className="picus-shimmer h-3.5 rounded" style={{ width: `${82 - i * 12}%` }} />
            <span className="picus-shimmer h-3 w-3/4 rounded" />
            <span className="picus-shimmer ml-auto h-4 w-14 rounded-full" />
          </div>
        ))}
      </div>
    );
  }
  return (
    <div aria-hidden className="flex flex-col gap-2 pt-0.5">
      <span className="picus-shimmer h-3.5 w-2/5 rounded" />
      <span className="picus-shimmer h-3 w-4/5 rounded" />
      <span className="picus-shimmer h-3 w-3/5 rounded" />
    </div>
  );
}

/** Where an interface block will be, while it is written (or its renderer loads). */
export function A2uiPlaceholder({ shape = '' }: { shape?: string }) {
  const { t } = useTranslation('assistant');
  const label = shape ? t(`a2ui.buildingShape.${shape}`, { defaultValue: t('a2ui.building') }) : t('a2ui.building');
  return (
    <div role="status" data-draft-shape={shape || undefined} className="picus-a2ui-skeleton flex flex-col gap-2.5 picus-a2ui-card picus-a2ui-card--subtle p-3.5">
      <span className="flex items-center gap-2 text-xs text-dim">
        <span aria-hidden className="home-pulse inline-block h-1.5 w-1.5 shrink-0 rounded-full bg-accent-fg" />
        {label}
      </span>
      <SkeletonBody shape={shape} />
    </div>
  );
}

export function MetricScopeWarning({ args }: { args: UiArgs }) {
  const { t } = useTranslation('assistant');
  const ids = args.presentation?.scope_conflicts;
  if (!ids?.length) return null;
  const labels = args.components.filter(c => ids.includes(String(c.id))).map(c => c.title ?? c.label)
    .filter((text): text is string => typeof text === 'string' && !!text.trim());
  if (!labels.length) return null;
  return <span className="block text-xs leading-5 text-warn [overflow-wrap:anywhere]">{t('a2ui.scopeMismatch', { metrics: [...new Set(labels)].join(' · ') })}</span>;
}

export function A2uiFallback({ args, retry }: { args: UiArgs; retry?: () => void }) {
  const { t } = useTranslation('assistant');
  const text = uiText(args);
  return (
    <div className="flex flex-col gap-1.5 picus-a2ui-card px-3 py-2 text-[13px] leading-5">
      <span className="flex items-center gap-1.5 text-xs text-dim">
        <TriangleAlert size={12} aria-hidden className="shrink-0 text-warn" />
        {t('a2ui.failed')}
        {retry && <Button size="sm" variant="ghost" onClick={retry}>{t('common:retry')}</Button>}
      </span>
      <MetricScopeWarning args={args} />
      {!!args.presentation?.ranking_conflicts?.length && <span className="text-warn">{t('a2ui.rankingMismatch')}</span>}
      {text && <span className="whitespace-pre-wrap break-words text-muted">{text}</span>}
    </div>
  );
}
