import { useMemo, useState } from 'react';
import { useTranslation } from 'react-i18next';
import { Link, useNavigate, useParams, useSearchParams } from 'react-router';
import { ApiError } from '../../lib/api';
import { Button, EmptyState, Page, PageHeader, Panel } from '../../ui';
import { fileUrl, shortCommit, useDocument } from './api';
import { parseLines } from './CodeView';
import { actionLink, RowsSkeleton, useDateFormat, useKnowledgeAccess } from './common';
import { DeleteDialog } from './DeleteDialog';
import { DocumentBody } from './DocumentBody';
import { SymbolsPane } from './SymbolsPane';

/**
 * The full text of one document. `?section=N` scrolls to the Nth heading (or the Nth block of a
 * plain-text file); for a repository file, `?lines=10-48` marks those lines and scrolls to them,
 * and `?symbol=Name` opens that name in the symbols pane.
 */
export function DocumentPage() {
  const { t } = useTranslation('knowledge');
  const id = Number(useParams().id);
  const validId = Number.isInteger(id) && id > 0;
  const doc = useDocument(validId ? id : null);
  const [params, setParams] = useSearchParams();
  const date = useDateFormat();
  const { canDelete } = useKnowledgeAccess();
  const navigate = useNavigate();
  const [deleting, setDeleting] = useState(false);

  const sectionParam = params.get('section');
  const section = sectionParam !== null && /^\d+$/.test(sectionParam) ? Number(sectionParam) : null;
  const linesParam = params.get('lines');
  const target = useMemo(() => {
    const lines = parseLines(linesParam);
    if (lines) return { section: -1, ordinal: -1, lines };
    return section === null ? undefined : { section, ordinal: section };
  }, [linesParam, section]);

  const symbol = params.get('symbol');
  const openSymbol = (name: string | null) =>
    setParams(
      current => {
        const next = new URLSearchParams(current);
        if (name === null) next.delete('symbol');
        else next.set('symbol', name);
        return next;
      },
      { replace: true },
    );

  const back = <Link to="/knowledge" className={actionLink}>{t('document.backToList')}</Link>;
  if (!validId || (doc.error instanceof ApiError && doc.error.status === 404)) {
    return (
      <Page>
        <Panel><EmptyState title={t('document.notFound')} action={back} /></Panel>
      </Page>
    );
  }
  if (doc.isError) {
    return (
      <Page>
        <Panel><EmptyState tone="bad" title={doc.error.message} action={<div className="flex gap-2"><Button onClick={() => doc.refetch()}>{t('retry')}</Button>{back}</div>} /></Panel>
      </Page>
    );
  }
  const data = doc.data;
  if (!data) {
    return (
      <Page>
        <Panel><RowsSkeleton /></Panel>
      </Page>
    );
  }
  const code = data.type === 'code';

  return (
    <Page>
      <PageHeader
        title={data.title}
        actions={
          <div className="flex flex-wrap items-center gap-2">
            {back}
            {data.incident_id != null && (
              <Link to={`/incidents/${data.incident_id}?tab=postmortem`} className={actionLink}>{t('document.fromIncident', { id: data.incident_id })}</Link>
            )}
            <a href={fileUrl(data.id)} className={actionLink}>{t('document.downloadOriginal')}</a>
            {canDelete && !code && <Button onClick={() => setDeleting(true)}>{t('document.delete')}</Button>}
          </div>
        }
      />
      <Panel className="px-5 py-[18px]">
        {/* Document metadata: facts about this file, not explanation. */}
        {code ? (
          <p className="mb-3 break-all border-b border-panel-2 pb-3 text-[13px] leading-5 text-muted">
            {data.source} · <span className="font-mono text-xs">{data.repo_path}</span> · <span title={data.repo_commit} className="font-mono text-xs">{shortCommit(data.repo_commit)}</span> · {t('document.indexedAt', { time: date.dateTime(data.imported_at) })}
          </p>
        ) : (
          <p className="mb-3 break-all border-b border-panel-2 pb-3 text-[13px] leading-5 text-muted">
            {[t(`type.${data.type}`), data.owner && t('document.owner', { owner: data.owner }), t('updatedOn', { date: date.day(data.updated_at) })].filter(Boolean).join(' · ')} · <span className="font-mono text-xs">{data.path}</span> · {t('document.importedBy', { user: data.imported_by, time: date.dateTime(data.imported_at) })}
          </p>
        )}
        {code ? (
          <div className="grid gap-4 lg:items-start lg:has-[>aside]:grid-cols-[minmax(0,1fr)_300px]">
            <DocumentBody doc={data} target={target} onWord={openSymbol} />
            <SymbolsPane doc={data} symbol={symbol} onSymbol={openSymbol} />
          </div>
        ) : (
          <DocumentBody doc={data} target={target} />
        )}
      </Panel>
      {deleting && <DeleteDialog doc={data} onClose={() => setDeleting(false)} onDeleted={() => navigate('/knowledge')} />}
    </Page>
  );
}
