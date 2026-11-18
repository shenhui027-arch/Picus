import { useTranslation } from 'react-i18next';
import { formatDateTime } from '../../lib/format';
import { useSystemInfo } from '../../lib/session';
import { Button, EmptyState, Panel } from '../../ui';

/** What this installation is: product version, site name and the time zone times are shown in. */
export function AboutSection() {
  const { t } = useTranslation('settings', { keyPrefix: 'about' });
  const info = useSystemInfo();
  return (
    <Panel title={t('title')} className="max-w-[560px]">
      {info.isPending && <EmptyState title={t('loading')} />}
      {info.isError && (
        <EmptyState tone="bad" title={t('failed')} action={<Button size="sm" disabled={info.isFetching} onClick={() => void info.refetch()}>{t('retry')}</Button>}>{info.error.message}</EmptyState>
      )}
      {info.data && (
        <dl className="grid grid-cols-[max-content_minmax(0,1fr)] gap-x-6 gap-y-2 px-4 py-3.5 text-[13px]">
          <dt className="text-muted">{t('product')}</dt><dd>{info.data.name}</dd>
          <dt className="text-muted">{t('version')}</dt><dd className="font-mono text-xs leading-[22px]">{info.data.version}</dd>
          <dt className="text-muted">{t('site')}</dt><dd>{info.data.site.name}</dd>
          <dt className="text-muted">{t('timezone')}</dt><dd>{info.data.site.timezone}</dd>
          <dt className="text-muted">{t('siteTime')}</dt><dd>{formatDateTime(new Date(), info.data.site.timezone)}</dd>
        </dl>
      )}
    </Panel>
  );
}
