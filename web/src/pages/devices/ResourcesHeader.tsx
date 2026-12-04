import { useTranslation } from 'react-i18next';
import { useLocation, useNavigate } from 'react-router';
import { useIsAdmin } from '../../lib/session';
import { Button, Count, PageHeader, Tabs, TabsList, TabsTrigger } from '../../ui';
import { useDevices, useMiddlewareCount } from './api';

/** The top of the resource lists: the title, enrolling a machine, and one tab per kind of resource with its count. */
export function ResourcesHeader({ hideEnroll = false }: { hideEnroll?: boolean } = {}) {
  const { t } = useTranslation('devices');
  const navigate = useNavigate();
  const { pathname } = useLocation();
  const isAdmin = useIsAdmin();
  const devices = useDevices();
  const middleware = useMiddlewareCount();
  const tab = pathname.startsWith('/devices/middleware') ? '/devices/middleware' : '/devices';
  return (
    <>
      <PageHeader title={t('title')} actions={isAdmin && !hideEnroll && <Button variant="primary" onClick={() => navigate('/settings/edge')}>{t('enroll')}</Button>} />
      <Tabs activationMode="manual" value={tab} onValueChange={next => navigate(next)}>
        <TabsList aria-label={t('tabs.label')}>
          <TabsTrigger value="/devices">
            {t('tabs.hosts')}
            {devices.data?.total !== undefined && <Count value={devices.data.total} className="font-normal text-muted" />}
          </TabsTrigger>
          <TabsTrigger value="/devices/middleware">
            {t('tabs.middleware')}
            {middleware.data !== undefined && <Count value={middleware.data} className="font-normal text-muted" />}
          </TabsTrigger>
        </TabsList>
      </Tabs>
    </>
  );
}
