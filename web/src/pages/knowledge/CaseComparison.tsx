import { useTranslation } from 'react-i18next';
import { Link } from 'react-router';
import { usePageDetail } from '../reports/api';
import { investigationVerdictKey, useEvidenceFinding, usePageLabels } from '../reports/labels';
import { ReportVersionSelect } from '../reports/ReportVersionSelect';
import type { EvidenceBlockData, PageSummary } from '../reports/types';
import { SkeletonRows } from '../../ui';
import { actionLink } from './common';

/** A case and its source can evolve independently. Never infer a page revision from a document version. */
export function CaseComparison({ report, version, onChange, returnState }: {
  report: PageSummary;
  version: number;
  onChange: (version: number) => void;
  returnState: { caseDocument: number; caseSearch: string };
}) {
  const { t } = useTranslation('knowledge');
  const { t: tr } = useTranslation('reports');
  const { resolveLabel } = usePageLabels();
  const finding = useEvidenceFinding();
  const query = usePageDetail(report.id, version);
  const data = query.isSuccess ? query.data : undefined;
  const page = data && data.id === report.id && data.version === version &&
    data.source_type === report.source_type && data.source_id === report.source_id ? data : undefined;
  const header = page?.snapshot.header;
  const verdict = investigationVerdictKey(header?.verdict, page?.status);
  const evidence = page?.snapshot.blocks.flatMap(block =>
    block.type === 'evidence' && block.state === 'ok' ? (block.data as EvidenceBlockData | undefined)?.rows ?? [] : [],
  ).filter(row => row.ref && !row.ref.startsWith('workflow_step:')).slice(0, 3);
  const path = `/reports/${report.id}/v/${version}`;
  return (
    <aside aria-label={t('document.compareSource')}
      className="ui-reveal min-w-0 space-y-3 self-start border-b border-line pb-4 text-[13px] leading-5 @min-[820px]/case:sticky @min-[820px]/case:top-4 @min-[820px]/case:col-start-2 @min-[820px]/case:row-start-1 @min-[820px]/case:border-b-0 @min-[820px]/case:border-s @min-[820px]/case:ps-5">
      <div className="flex flex-wrap items-center justify-between gap-2">
        <h2 className="m-0 text-sm font-semibold">{t('document.sourceSnapshot')}</h2>
        <ReportVersionSelect latest={report.current_version} value={version} label={tr('detail.versionLabel')}
          onChange={onChange} className="h-8 w-auto max-w-full text-xs" />
      </div>
      {query.isPending ? <SkeletonRows rows={3} label={t('common:loading')} /> : !page || !header ? (
        <p role="status" className="text-muted">
          {t('document.sourceUnavailable')}{' '}
          {query.isError && <button className={actionLink} type="button" onClick={() => void query.refetch()}>{t('retry')}</button>}
        </p>
      ) : (
        <>
          <div>
            <h3 className="m-0 text-sm font-semibold">{page.display_title || resolveLabel(page.title_key, page.title)}</h3>
            <div className="flex flex-wrap gap-x-3 text-xs text-muted">
              {verdict ? <span>{tr(verdict)}</span> : header.review && <span>{tr(`doc.cover.review.${header.review}`, { defaultValue: header.review })}</span>}
              {page.partial && <span>{tr('gallery.partialBadge')}</span>}
            </div>
          </div>
          <p className="whitespace-pre-wrap">{resolveLabel(header.summary_key, header.summary) || t('document.noSummary')}</p>
          {header.impact && <p>{tr('doc.summary.impact')} · {header.impact}</p>}
          {!!evidence?.length && <ul className="m-0 list-none divide-y divide-line p-0">
            {evidence.map((row, index) => (
              <li key={`${row.ref}-${index}`}>
                <Link className="block py-2 hover:underline" to={`${path}?evidence=${encodeURIComponent(row.ref)}`} state={returnState}>
                  <span className="me-2 font-medium text-accent-fg">{row.ref}</span>
                  {finding(row) || row.summary || tr('blocks.clickToInspectRef')}
                </Link>
              </li>
            ))}
          </ul>}
          <Link className={actionLink} to={`${path}?read=1`} state={returnState}>{t('document.readReport', { version })}</Link>
        </>
      )}
    </aside>
  );
}
