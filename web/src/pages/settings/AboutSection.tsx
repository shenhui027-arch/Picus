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
        <dl className="grid grid-cols-1 gap-x-8 gap-y-3 px-[var(--panel-gutter)] py-4 text-[13px] sm:grid-cols-2">
          <div className="flex flex-col gap-0.5">
            <dt className="text-xs text-muted">{t('product')}</dt>
            <dd className="m-0 font-medium text-fg">{info.data.name}</dd>
          </div>
          <div className="flex flex-col gap-0.5">
            <dt className="text-xs text-muted">{t('site')}</dt>
            <dd className="m-0 text-fg">{info.data.site.name?.trim() || <span className="text-muted">{t('notSet')}</span>}</dd>
          </div>
          <div className="flex flex-col gap-0.5">
            <dt className="text-xs text-muted">{t('version')}</dt>
            <dd className="m-0 font-mono text-xs leading-[22px] text-fg">
              {info.data.version?.trim() || <span className="font-sans text-muted">{t('unknown')}</span>}
            </dd>
          </div>
          <div className="flex flex-col gap-0.5">
            <dt className="text-xs text-muted">{t('timezone')}</dt>
            <dd className="m-0 text-fg">{info.data.site.timezone?.trim() || <span className="text-muted">{t('notSet')}</span>}</dd>
          </div>
          {'build' in info.data && (
            <div className="flex flex-col gap-0.5">
              <dt className="text-xs text-muted">{t('build')}</dt>
              <dd className="m-0 font-mono text-xs leading-[22px] text-fg">
                {buildLabel(info.data.build) || <span className="font-sans text-muted">{t('buildUnknown')}</span>}
              </dd>
            </div>
          )}
          <div className="flex flex-col gap-0.5">
            <dt className="text-xs text-muted">{t('siteTime')}</dt>
            <dd className="m-0 tabular-nums text-fg">{formatDateTime(new Date(), info.data.site.timezone)}</dd>
          </div>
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
