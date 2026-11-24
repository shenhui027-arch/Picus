import { ArrowRight, BarChart2 } from 'lucide-react';
import { useTranslation } from 'react-i18next';
import { Link } from 'react-router';
import { useNavCounts } from '../../app/navApi';
import { Page, PageHeader, Panel, buttonClass } from '../../ui';

export function ReportsPage() {
  const { t } = useTranslation('common');
  const { data } = useNavCounts();
  const reportCount = data?.items?.reports?.state === 'ok' ? (data.items.reports.counts?.total ?? 0) : undefined;

  return (
    <Page>
      <PageHeader title={t('nav.reports')} />
      <Panel>
        <div role="status" className="flex flex-col items-start gap-3 px-6 py-8">
          <span className="grid size-10 place-items-center rounded-xl border border-line bg-panel-2/70 text-accent-fg">
            <BarChart2 size={18} strokeWidth={1.8} aria-hidden />
          </span>
          <div className="flex max-w-lg flex-col gap-1">
            <p className="text-sm font-semibold text-fg">{t('reportsPlaceholder.title')}</p>
            <p className="text-[13px] leading-5 text-muted">
              {reportCount && reportCount > 0
                ? t('reportsPlaceholder.descriptionWithCount', { count: reportCount })
                : t('reportsPlaceholder.description')}
            </p>
          </div>
          <Link to="/incidents" className={buttonClass({ variant: 'primary', size: 'sm' })}>
            <span>{t('reportsPlaceholder.action')}</span>
            <ArrowRight size={13} aria-hidden />
          </Link>
        </div>
      </Panel>
    </Page>
  );
}
