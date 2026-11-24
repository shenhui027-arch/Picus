import { useTranslation } from 'react-i18next';
import { formatDateTime } from '../../lib/format';
import { Badge, type Tone } from '../../ui';
import { PageView } from './blocks/PageView';
import { usePageLabels } from './labels';
import type { VersionExport } from './types';

function exportStatusTone(status: string): Tone {
  switch (status) {
    case 'confirmed':
    case 'done':
    case 'passed':
    case 'ok':
      return 'ok';
    case 'awaiting_review':
    case 'inconclusive':
    case 'partial':
    case 'warn':
      return 'warn';
    case 'failed':
    case 'bad':
      return 'bad';
    default:
      return 'neutral';
  }
}

export function ReportExportDocument({ data }: { data: VersionExport }) {
  const { t } = useTranslation('reports');
  const { resolveLabel } = usePageLabels();

  const headerTitle =
    resolveLabel(data.snapshot.header.title_key, data.snapshot.header.title) ||
    t('detail.loadingTitle', { id: data.id });
  const hasTitleInterp = Boolean(
    data.snapshot.header.interpolations?.some(item => item.at === 'header.title'),
  );
  const hideSnapshotTitle = !hasTitleInterp;

  const exportedAtText = formatDateTime(data.exported_at, data.timezone, {
    year: 'numeric',
    month: '2-digit',
    day: '2-digit',
    hour: '2-digit',
    minute: '2-digit',
    second: '2-digit',
    hourCycle: 'h23',
  });

  return (
    <article className="report-static flex flex-col gap-5">
      <header className="flex flex-col gap-2.5 border-b border-line pb-4">
        <div className="flex flex-wrap items-center gap-2 text-xs">
          <span className="font-mono text-[11px] font-semibold tracking-wide text-accent-fg">
            Picus
          </span>
          {data.status && (
            <Badge tone={exportStatusTone(data.status)}>
              {t(`table.values.${data.status}`, { defaultValue: data.status })}
            </Badge>
          )}
          {data.object && (
            <span className="rounded border border-panel-2 bg-panel px-2 py-0.5 font-mono text-[11px] text-muted">
              {data.object}
            </span>
          )}
        </div>

        <h1 className="m-0 break-words text-[22px] font-semibold leading-snug tracking-tight text-fg">
          {headerTitle}
        </h1>

        <dl className="m-0 flex flex-wrap items-center gap-x-5 gap-y-1 text-xs font-mono text-muted">
          <div className="inline-flex items-center gap-1.5">
            <dt className="text-dim">{t('export.versionLabel')}</dt>
            <dd className="m-0 font-semibold text-fg">{`v${data.version}`}</dd>
          </div>
          <div className="inline-flex items-center gap-1.5">
            <dt className="text-dim">{t('export.exportedAtLabel')}</dt>
            <dd className="m-0 tabular-nums text-fg">{exportedAtText}</dd>
          </div>
          <div className="inline-flex items-center gap-1.5">
            <dt className="text-dim">{t('export.timezoneLabel')}</dt>
            <dd className="m-0 text-fg">{data.timezone}</dd>
          </div>
        </dl>
      </header>

      <PageView
        snapshot={data.snapshot}
        showHeader
        hideTitle={hideSnapshotTitle}
        staticMode
      />
    </article>
  );
}
