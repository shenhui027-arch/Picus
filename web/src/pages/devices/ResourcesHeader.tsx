import { useTranslation } from 'react-i18next';
import { NavLink, useNavigate } from 'react-router';
import { useNavCounts } from '../../app/navApi';
import { formatNumber } from '../../lib/format';
import { useIsAdmin } from '../../lib/session';
import { Button, PageHeader, Swap } from '../../ui';
import { cx } from '../../ui/cx';
import { SnapshotTime } from './blocks';

function Tab({ to, label, count }: { to: string; label: string; count: number | undefined }) {
  return (
    <NavLink
      to={to}
      end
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

/** The top of the resource lists: the title, enrolling a machine, and one tab per kind of resource with its count. */
export function ResourcesHeader({ hideEnroll = false, now, hosts, middleware }: {
  hideEnroll?: boolean;
  now?: string;
  hosts?: number;
  middleware?: number;
}) {
  const { t } = useTranslation('devices');
  const navigate = useNavigate();
  const isAdmin = useIsAdmin();
  // On narrow screens the sidebar only subscribes while its drawer is open.
  const entry = useNavCounts().data?.items.devices;
  const counts = entry?.state === 'ok' ? entry.counts : undefined;
  return (
    <>
      <PageHeader title={t('title')} actions={<div className="flex flex-wrap items-center gap-x-3 gap-y-2 max-sm:w-full max-sm:justify-between">
        <SnapshotTime now={now} />
        {isAdmin && !hideEnroll && <Button variant="primary" onClick={() => navigate('/settings/edge')}>{t('enroll')}</Button>}
      </div>} />
      <nav aria-label={t('tabs.label')} className="flex gap-1 overflow-x-auto overflow-y-hidden shadow-[inset_0_-1px_0_var(--color-line)] [scrollbar-width:none] [&::-webkit-scrollbar]:hidden">
        <Tab to="/devices" label={t('tabs.hosts')} count={counts?.hosts ?? hosts} />
        <Tab to="/devices/middleware" label={t('tabs.middleware')} count={counts?.middleware ?? middleware} />
      </nav>
    </>
  );
}
