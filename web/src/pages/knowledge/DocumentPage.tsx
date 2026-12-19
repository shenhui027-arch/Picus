import { useMemo, useState } from 'react';
import { useTranslation } from 'react-i18next';
import { Link, useLocation, useNavigate, useParams, useSearchParams } from 'react-router';
import { ApiError } from '../../lib/api';
import { Button, EmptyState, Page, PageHeader, Panel, StatusPill } from '../../ui';
import { usePagesGallery } from '../reports/api';
import { positiveId } from '../reports/format';
import { CaseComparison } from './CaseComparison';
import { useReviewReturn } from '../postmortem/ReviewReturn';
import { postmortemPath } from '../postmortem/api';
import { fileUrl, useDocument, type KnowledgeDocument } from './api';
import { AttrsDialog } from './AttrsDialog';
import { actionLink, RowsSkeleton, useDateFormat, useKnowledgeAccess } from './common';
import { DeleteDialog } from './DeleteDialog';
import { DocumentBody } from './DocumentBody';
import { DocumentLinks } from './DocumentLinks';

/**
 * The full text of one document. `?section=N` scrolls to the Nth heading (or the Nth block of a
 * plain-text file); `?ordinal=N` to the block of that chunk. A release note is shown like any document.
 */
export function DocumentPage() {
  const { t } = useTranslation('knowledge');
  const id = positiveId(useParams().id);
  const doc = useDocument(id);
  const [params, setParams] = useSearchParams();
  const { state, search } = useLocation();
  const sourceId = doc.data?.report_id ?? doc.data?.postmortem_id;
  const source = doc.data?.report_id ? 'report' : 'postmortem';
  const pages = usePagesGallery({ source, sourceId }, !!sourceId && doc.isSuccess && doc.data.incident_id != null);
  // Only the gallery can resolve a visible page. Its ID differs from the report's source ID.
  const report = doc.isSuccess && pages.isSuccess && !pages.isPlaceholderData && sourceId
    ? pages.data.items.find(item => item.source_type === source && item.source_id === sourceId &&
      Number.isSafeInteger(item.id) && item.id > 0 && Number.isSafeInteger(item.current_version) && item.current_version > 0)
    : undefined;
  const comparing = params.has('comparePage') || params.has('compareVersion');
  const selected = positiveId(params.get('compareVersion'));
  const pinned = report && positiveId(params.get('comparePage')) === report.id && selected && selected <= report.current_version
    ? selected : null;
  const compare = (version: number | null) => {
    const next = new URLSearchParams(params);
    if (report && version) {
      next.set('comparePage', String(report.id));
      next.set('compareVersion', String(version));
    } else {
      next.delete('comparePage');
      next.delete('compareVersion');
    }
    setParams(next, { state, replace: true });
  };
  const date = useDateFormat();
  const { canDelete, canEdit } = useKnowledgeAccess();
  const navigate = useNavigate();
  // A dialog belongs to the document it was opened on: the route keeps this page mounted when the
  // id changes (back and forward), and a dialog left open would then act on the other document.
  const [dialog, setDialog] = useState<{ kind: 'edit' | 'delete'; id: number } | null>(null);

  const sectionParam = params.get('section');
  const section = sectionParam !== null && /^\d+$/.test(sectionParam) ? Number(sectionParam) : null;
  const ordinalParam = params.get('ordinal');
  const ordinal = ordinalParam !== null && /^\d+$/.test(ordinalParam) ? Number(ordinalParam) : null;
  const citedVersion = params.get('version');
  const target = useMemo(() => {
    if (ordinal !== null) return { section: -1, ordinal };
    return section === null ? undefined : { section, ordinal: section };
  }, [section, ordinal]);

  const list = { pathname: '/knowledge', search: state?.knowledgeSearch || '?tab=documents' };
  const isSearch = new URLSearchParams(list.search).get('tab') === 'search';
  const back = useReviewReturn() ?? (
    <Link to={list} className={actionLink}>{t(isSearch ? 'document.backToSearch' : 'document.backToList')}</Link>
  );
  if (!id || (doc.error instanceof ApiError && doc.error.status === 404)) {
    return (
      <Page>
        <PageHeader title={t('document.notFound')} actions={back} />
        <Panel><EmptyState title={t('document.notFound')} action={back} /></Panel>
      </Page>
    );
  }
  if (doc.isError) {
    return (
      <Page>
        <PageHeader title={t('tabs.documents')} actions={back} />
        <Panel><EmptyState tone="bad" title={doc.error.message} action={<div className="flex gap-2"><Button size="sm" onClick={() => doc.refetch()}>{t('retry')}</Button>{back}</div>} /></Panel>
      </Page>
    );
  }
  const data = doc.data;
  if (!data) {
    return (
      <Page>
        <PageHeader title={t('tabs.documents')} actions={back} />
        <Panel><RowsSkeleton /></Panel>
      </Page>
    );
  }
  // A citation of an older version: say so, and do not jump to a place that may now hold other text.
  const stale = !!citedVersion && citedVersion !== data.version;
  // Repository files follow their source and cases follow their incident, so neither is edited here.
  const editable = canEdit && data.repo_id == null && data.incident_id == null;

  return (
    <Page>
      <PageHeader
        title={data.title}
        actions={
          <div className="flex flex-wrap items-center gap-2">
            {back}
            <a href={fileUrl(data.id)} className={actionLink}>{t('document.downloadOriginal')}</a>
            {canDelete && data.repo_id == null && <Button variant="danger" onClick={() => setDialog({ kind: 'delete', id: data.id })}>{t('document.delete')}</Button>}
          </div>
        }
      />
      <Panel className="@container/case px-5 py-[18px] [overflow-wrap:anywhere]">
        {stale && (
          <p role="status" className="ui-reveal mb-3 rounded-lg border border-warn/40 bg-warn-soft px-3 py-2 text-[13px] leading-5 text-warn">{t('document.staleCitation')}</p>
        )}
        {data.repo_id == null && <Attributes doc={data} onEdit={editable ? () => setDialog({ kind: 'edit', id: data.id }) : undefined} />}
        {data.incident_id != null && (
          <div className="mb-2 flex flex-wrap items-center gap-x-4 gap-y-1 text-[13px]">
            <Link
              to={data.report_id ? `/incidents/${data.incident_id}?report=${data.report_id}#investigation` : postmortemPath(data.incident_id, data.postmortem_id)}
              className="font-medium text-accent-fg hover:underline"
            >
              {data.report_id ? t('document.fromReport', { id: data.report_id }) : t('document.fromIncident', { id: data.incident_id })}
            </Link>
            {report && !comparing && (
              <Link
                to={`/reports/${report.id}/v/${report.current_version}?read=1`}
                state={{ ...state, caseDocument: data.id, caseSearch: search }}
                className="font-medium text-accent-fg hover:underline"
              >
                {t('document.readReport', { version: report.current_version })}
              </Link>
            )}
            {report && !comparing && <button type="button" className={actionLink} onClick={() => compare(report.current_version)}>
              {t('document.compareSource')}
            </button>}
            {comparing && <button type="button" className={actionLink} onClick={() => compare(null)}>
              {t('document.endComparison')}
            </button>}
            {(!sourceId || pages.isError || (pages.isSuccess && !pages.isPlaceholderData && (!report || (comparing && !pinned)))) && (
              <span role="status" className="text-muted">
                {t('document.sourceUnavailable')}{' '}
                {pages.isError && <button type="button" className={actionLink} onClick={() => void pages.refetch()}>{t('retry')}</button>}
              </span>
            )}
          </div>
        )}
        {/* Document metadata: facts about this file, not explanation. */}
        <p className="mb-3 break-words border-b border-panel-2 pb-2.5 text-xs leading-5 text-muted">
          {t('updatedOn', { date: date.day(data.updated_at) })} · <span className="break-all font-mono">{data.path}</span> · {t('document.importedBy', { user: data.imported_by, time: date.dateTime(data.imported_at) })}
        </p>
        <div className={comparing && report && pinned ? 'grid gap-5 @min-[820px]/case:grid-cols-[minmax(0,1fr)_minmax(18rem,38%)]' : undefined}>
          {comparing && report && pinned && data.incident_id != null && (
            <CaseComparison report={report} version={pinned} onChange={compare}
              returnState={{ ...state, caseDocument: data.id, caseSearch: search }} />
          )}
          <div className={`min-w-0 ${comparing && report && pinned ? '' : 'max-w-[68rem]'}`}><DocumentBody doc={data} target={stale ? undefined : target} /></div>
        </div>
        <DocumentLinks key={data.id} doc={data} />
      </Panel>
      {dialog?.id === data.id && dialog.kind === 'edit' && <AttrsDialog doc={data} onClose={() => setDialog(null)} />}
      {dialog?.id === data.id && dialog.kind === 'delete' && <DeleteDialog doc={data} onClose={() => setDialog(null)} onDeleted={() => navigate(list)} />}
    </Page>
  );
}

/** The document's set attributes in one compact line (unset fields are omitted). */
function Attributes({ doc, onEdit }: { doc: KnowledgeDocument; onEdit?: () => void }) {
  const { t } = useTranslation('knowledge');
  const date = useDateFormat();
  const items = [
    ...(doc.service ? [{ key: 'service', value: doc.service }] : []),
    ...(doc.environment ? [{ key: 'environment', value: doc.environment }] : []),
    { key: 'type', value: t(`type.${doc.type}`) },
    ...(doc.owner ? [{ key: 'owner', value: doc.owner }] : []),
    ...(doc.verified_at ? [{
      key: 'verified_at',
      value: (
        <span className="inline-flex items-center gap-1.5">
          {date.calendarDay(doc.verified_at)}
          {doc.needs_verification && <StatusPill tone="warn">{t('attrs.needsVerification')}</StatusPill>}
        </span>
      ),
    }] : []),
  ];
  return (
    // The button keeps the top right corner however the attributes wrap.
    <div className="mb-1.5 flex items-center justify-between gap-3">
      <dl className="m-0 flex min-w-0 flex-1 flex-wrap items-center gap-x-4 gap-y-1 text-[13px] leading-5">
        {items.map(item => (
          <div key={item.key} className="flex items-center gap-1.5">
            <dt className="text-dim">{t(`attrs.${item.key}`)}</dt>
            <dd className="m-0 text-fg">{item.value}</dd>
          </div>
        ))}
      </dl>
      {onEdit && <Button size="sm" className="shrink-0" onClick={onEdit}>{t('attrs.edit')}</Button>}
    </div>
  );
}
