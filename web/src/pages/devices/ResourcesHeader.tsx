import { RefreshCw } from 'lucide-react';
import type { ReactNode } from 'react';
import { useTranslation } from 'react-i18next';
import { NavLink, useLocation, useNavigate } from 'react-router';
import { useNavCounts } from '../../app/navApi';
import { canAnimateRouteChange, usePreloadHandlers, useReducedMotion } from '../../app/routeNavigation';
import { formatNumber } from '../../lib/format';
import { useIsAdmin } from '../../lib/session';
import { Button, PageHeader, Swap } from '../../ui';
import { cx } from '../../ui/cx';
import { SnapshotTime } from './blocks';

function Tab({
  to,
  label,
  count,
  end = true,
  pathname,
  reducedMotion,
}: {
  to: string;
  label: string;
  count?: number;
  end?: boolean;
  pathname: string;
  reducedMotion: boolean;
}) {
  const preload = usePreloadHandlers(to);
  const useVt = canAnimateRouteChange(to, pathname, reducedMotion);
  return (
    <NavLink
      to={to}
      end={end}
      viewTransition={useVt}
      {...preload}
      className={({ isActive }) => cx(
        'motion-fast inline-flex min-h-[34px] items-center gap-1.5 whitespace-nowrap border-b-2 px-3 transition-colors',
        isActive ? 'border-accent-fg font-semibold text-fg' : 'border-transparent font-medium text-muted hover:text-fg',
      )}
    >
      {label}
      {count !== undefined && <Swap token={String(count)} className="text-[13px] font-normal tabular-nums text-muted">{formatNumber(count)}</Swap>}
    </NavLink>
  );
}

/** Unified Asset Center header across overview, hosts, middleware and Kubernetes clusters. */
export function ResourcesHeader({
  hideEnroll = false,
  now,
  hosts,
  middleware,
  clusters,
  actions,
  onRefresh,
  refreshing = false,
}: {
  hideEnroll?: boolean;
  now?: string;
  hosts?: number;
  middleware?: number;
  clusters?: number;
  actions?: ReactNode;
  onRefresh?: () => void;
  refreshing?: boolean;
}) {
  const { t } = useTranslation(['devices', 'common']);
  const navigate = useNavigate();
  const { pathname } = useLocation();
  const reducedMotion = useReducedMotion();
  const isAdmin = useIsAdmin();
  // On narrow screens the sidebar only subscribes while its drawer is open.
  const navCounts = useNavCounts().data?.items;
  const entry = navCounts?.devices;
  const counts = entry?.state === 'ok' ? entry.counts : undefined;
  const kubeEntry = navCounts?.kube;
  const kubeCount = kubeEntry?.state === 'ok' ? kubeEntry.counts?.total : undefined;
  return (
    <>
      <PageHeader title={t('hubTitle')} actions={<div className="flex flex-wrap items-center gap-x-3 gap-y-2 max-sm:w-full max-sm:justify-between">
        {actions}
        <SnapshotTime now={now} />
        {onRefresh && (
          <Button variant="secondary" onClick={onRefresh} disabled={refreshing} aria-busy={refreshing}>
            <RefreshCw size={14} aria-hidden className={refreshing ? 'animate-spin' : undefined} />
            {t('common:overview.refresh', { defaultValue: 'Refresh' })}
          </Button>
        )}
        {isAdmin && !hideEnroll && <Button variant="primary" onClick={() => navigate('/settings/edge')}>{t('enroll')}</Button>}
      </div>} />
      <nav aria-label={t('tabs.label')} className="flex gap-1 overflow-x-auto overflow-y-hidden shadow-[inset_0_-1px_0_var(--color-line)] [scrollbar-width:none] [&::-webkit-scrollbar]:hidden">
        <Tab to="/assets" label={t('tabs.overview')} pathname={pathname} reducedMotion={reducedMotion} />
        <Tab to="/devices" label={t('tabs.hosts')} count={counts?.hosts ?? hosts} pathname={pathname} reducedMotion={reducedMotion} />
        <Tab to="/devices/middleware" label={t('tabs.middleware')} count={counts?.middleware ?? middleware} pathname={pathname} reducedMotion={reducedMotion} />
        <Tab to="/kube" end={false} label={t('tabs.clusters')} count={kubeCount ?? clusters} pathname={pathname} reducedMotion={reducedMotion} />
      </nav>
    </>
  );
}
