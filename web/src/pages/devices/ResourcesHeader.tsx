import { useTranslation } from 'react-i18next';
import { NavLink, useNavigate } from 'react-router';
import { useMe } from '../../lib/session';
import { Button, Count, PageHeader } from '../../ui';
import { cx } from '../../ui/cx';
import { useDevices, useMiddlewareCount } from './api';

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
      {count !== undefined && <Count value={count} className="font-normal text-muted" />}
    </NavLink>
  );
}

/** The top of the resource lists: the title, enrolling a machine, and one tab per kind of resource with its count. */
export function ResourcesHeader({ hideEnroll = false }: { hideEnroll?: boolean } = {}) {
  const { t } = useTranslation('devices');
  const navigate = useNavigate();
  const isAdmin = useMe().data?.role === 'admin';
  const devices = useDevices();
  const middleware = useMiddlewareCount();
  return (
    <>
      <PageHeader title={t('title')} actions={isAdmin && !hideEnroll && <Button variant="primary" onClick={() => navigate('/settings/edge')}>{t('enroll')}</Button>} />
      <nav aria-label={t('tabs.label')} className="flex gap-1 overflow-x-auto overflow-y-hidden shadow-[inset_0_-1px_0_var(--color-line)] [scrollbar-width:none] [&::-webkit-scrollbar]:hidden">
        <Tab to="/devices" label={t('tabs.hosts')} count={devices.data?.total} />
        <Tab to="/devices/middleware" label={t('tabs.middleware')} count={middleware.data} />
      </nav>
    </>
  );
}
