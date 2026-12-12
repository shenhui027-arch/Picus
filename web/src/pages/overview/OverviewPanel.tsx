import type { ComponentProps } from 'react';
import { useTranslation } from 'react-i18next';
import { BlockError } from '../../ui';
import { HomePanel, SkeletonRows } from '../home/parts';

type OverviewPanelProps = Omit<ComponentProps<typeof HomePanel>, 'scrollHeight' | 'scrollAt' | 'warning'> & {
  loading?: boolean;
  error?: boolean;
  empty?: boolean;
  partial?: boolean;
  onRetry?: () => void;
};

/** Keep a panel's navigation available while its body is pending, empty or unavailable. */
export function OverviewPanel({ loading, error, empty, partial, onRetry, children, ...props }: OverviewPanelProps) {
  const { t } = useTranslation(['common', 'home']);
  const warning = error && !empty ? t('home:refresh.failed') : partial ? t('home:notes.partial') : undefined;
  return (
    <HomePanel {...props} warning={warning} scrollHeight="lg" scrollAt="max">
      {loading && empty ? (
        <SkeletonRows rows={3} />
      ) : error && empty ? (
        <BlockError message={t('home:loadFailed')} onRetry={onRetry} />
      ) : empty ? (
        <p role="status" className="overview-empty">{t('overview.defaultEmptyHint')}</p>
      ) : children}
    </HomePanel>
  );
}
