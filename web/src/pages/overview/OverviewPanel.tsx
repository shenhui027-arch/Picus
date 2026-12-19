import type { ComponentProps } from 'react';
import { useTranslation } from 'react-i18next';
import { BlockError, ChartSkeleton, type ChartSkeletonVariant, type PanelHeightBreak } from '../../ui';
import { HomePanel, SkeletonRows } from '../home/parts';

type OverviewPanelProps = Omit<ComponentProps<typeof HomePanel>, 'scrollHeight' | 'scrollAt' | 'warning'> & {
  scrollHeight?: ComponentProps<typeof HomePanel>['scrollHeight'] | false;
  scrollAt?: PanelHeightBreak;
  skeletonVariant?: ChartSkeletonVariant;
  skeletonHeight?: number;
  loading?: boolean;
  error?: boolean;
  empty?: boolean;
  partial?: boolean;
  onRetry?: () => void;
};

/** Keep a panel's navigation available while its body is pending, empty or unavailable. */
export function OverviewPanel({
  scrollHeight = false,
  scrollAt,
  skeletonVariant,
  skeletonHeight = 200,
  loading,
  error,
  empty,
  partial,
  onRetry,
  children,
  ...props
}: OverviewPanelProps) {
  const { t } = useTranslation(['common', 'home']);
  const warning = error && !empty ? t('home:refresh.failed') : partial ? t('home:notes.partial') : undefined;
  return (
    <HomePanel
      {...props}
      warning={warning}
      scrollHeight={scrollHeight || undefined}
      scrollAt={scrollAt ?? (scrollHeight === 'fill' ? 'always' : scrollHeight ? 'max' : undefined)}
    >
      {loading && empty ? (
        skeletonVariant ? (
          <div className="p-4"><ChartSkeleton variant={skeletonVariant} height={skeletonHeight} /></div>
        ) : (
          <SkeletonRows rows={3} />
        )
      ) : error && empty ? (
        <BlockError message={t('home:loadFailed')} onRetry={onRetry} />
      ) : empty ? (
        <p role="status" className="overview-empty">{t('overview.defaultEmptyHint')}</p>
      ) : children}
    </HomePanel>
  );
}
