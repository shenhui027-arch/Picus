import { useTranslation } from 'react-i18next';
import { formatDateTime } from '../../lib/format';
import { useSystemInfo } from '../../lib/session';
import { Button, EmptyState, Panel, SkeletonRows } from '../../ui';

/** What this installation is: product version, site name and the time zone times are shown in. */
export function AboutSection() {
  const { t } = useTranslation('settings', { keyPrefix: 'about' });
  const info = useSystemInfo();
  return (
    <Panel title={t('title')} className="max-w-[720px]">
      {info.isPending && <SkeletonRows rows={4} label={t('loading')} />}
      {info.isError && !info.data && (
        <EmptyState compact tone="bad" title={t('failed')} action={<Button size="sm" disabled={info.isFetching} onClick={() => void info.refetch()}>{t('retry')}</Button>}>{info.error.message}</EmptyState>
      )}
      {info.data && (
        <dl className="grid grid-cols-[max-content_minmax(0,1fr)] items-baseline gap-x-6 gap-y-2 px-[var(--panel-gutter)] py-3.5 text-[13px]">
          <dt className="text-muted">{t('product')}</dt><dd>{info.data.name}</dd>
          <dt className="text-muted">{t('version')}</dt>
          <dd className="font-mono text-xs leading-[22px]">
            {info.data.version?.trim() || <span className="font-sans text-muted">{t('unknown')}</span>}
          </dd>
          {'build' in info.data && (
            <>
              <dt className="text-muted">{t('build')}</dt>
              <dd className="font-mono text-xs leading-[22px]">
                {buildLabel(info.data.build) || <span className="font-sans text-muted">{t('buildUnknown')}</span>}
              </dd>
            </>
          )}
          <dt className="text-muted">{t('site')}</dt><dd>{info.data.site.name?.trim() || <span className="text-muted">{t('notSet')}</span>}</dd>
          <dt className="text-muted">{t('timezone')}</dt><dd>{info.data.site.timezone?.trim() || <span className="text-muted">{t('notSet')}</span>}</dd>
          <dt className="text-muted">{t('siteTime')}</dt><dd>{formatDateTime(new Date(), info.data.site.timezone)}</dd>
        </dl>
      )}
    </Panel>
  );
}

function buildLabel(build: { commit?: string; time?: string } | string | undefined): string {
  if (!build) return '';
  if (typeof build === 'string') return build.trim();
  return [build.commit?.trim().slice(0, 12), build.time?.trim()].filter(Boolean).join(' · ');
}
