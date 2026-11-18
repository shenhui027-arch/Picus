import { useMemo, useState } from 'react';
import { useTranslation } from 'react-i18next';
import { Link, useNavigate, useParams, useSearchParams } from 'react-router';
import { ApiError } from '../../lib/api';
import { Button, EmptyState, Page, PageHeader, Panel, StatusPill } from '../../ui';
import { fileUrl, useDocument, type KnowledgeDocument } from './api';
import { AttrsDialog } from './AttrsDialog';
import { parseLines } from './CodeView';
import { actionLink, Revision, RowsSkeleton, useDateFormat, useKnowledgeAccess } from './common';
import { DeleteDialog } from './DeleteDialog';
import { DocumentBody } from './DocumentBody';
import { DocumentLinks } from './DocumentLinks';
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
  const { canDelete, canEdit } = useKnowledgeAccess();
  const navigate = useNavigate();
  // A dialog belongs to the document it was opened on: the route keeps this page mounted when the
  // id changes (back and forward), and a dialog left open would then act on the other document.
  const [dialog, setDialog] = useState<{ kind: 'edit' | 'delete'; id: number } | null>(null);
  if (dialog && dialog.id !== id) setDialog(null);

  const sectionParam = params.get('section');
  const section = sectionParam !== null && /^\d+$/.test(sectionParam) ? Number(sectionParam) : null;
  const linesParam = params.get('lines');
  const ordinalParam = params.get('ordinal');
  const ordinal = ordinalParam !== null && /^\d+$/.test(ordinalParam) ? Number(ordinalParam) : null;
  const citedVersion = params.get('version');
  const target = useMemo(() => {
    const lines = parseLines(linesParam);
    if (lines) return { section: -1, ordinal: -1, lines };
    if (ordinal !== null) return { section: -1, ordinal };
    return section === null ? undefined : { section, ordinal: section };
  }, [linesParam, section, ordinal]);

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
            {data.incident_id != null && (data.report_id
              ? <Link to={`/incidents/${data.incident_id}`} className={actionLink}>{t('document.fromReport', { id: data.report_id })}</Link>
              : <Link to={`/incidents/${data.incident_id}?tab=postmortem`} className={actionLink}>{t('document.fromIncident', { id: data.incident_id })}</Link>)}
            <a href={fileUrl(data.id)} className={actionLink}>{t('document.downloadOriginal')}</a>
            {canDelete && !code && <Button onClick={() => setDialog({ kind: 'delete', id: data.id })}>{t('document.delete')}</Button>}
          </div>
        }
      />
      <Panel className="px-5 py-[18px]">
        {stale && (
          <p role="status" className="ui-reveal mb-3 rounded-lg border border-warn/40 bg-warn-soft px-3 py-2 text-[13px] leading-5 text-warn">{t('document.staleCitation')}</p>
        )}
        {data.repo_id == null && <Attributes doc={data} onEdit={editable ? () => setDialog({ kind: 'edit', id: data.id }) : undefined} />}
        {/* Document metadata: facts about this file, not explanation. */}
        {code ? (
          <p className="mb-3 break-all border-b border-panel-2 pb-3 text-[13px] leading-5 text-muted">
            {data.source} · <span className="font-mono text-xs">{data.repo_path}</span> · <Revision repoId={data.repo_id} commit={data.repo_commit} className="font-mono text-xs" /> · {t('document.indexedAt', { time: date.dateTime(data.imported_at) })}
          </p>
        ) : (
          <p className="mb-3 break-all border-b border-panel-2 pb-3 text-[13px] leading-5 text-muted">
            {t('updatedOn', { date: date.day(data.updated_at) })} · <span className="font-mono text-xs">{data.path}</span> · {t('document.importedBy', { user: data.imported_by, time: date.dateTime(data.imported_at) })}
          </p>
        )}
        {code ? (
          <div className="grid gap-4 lg:items-start lg:has-[>aside]:grid-cols-[minmax(0,1fr)_300px]">
            <DocumentBody doc={data} target={stale ? undefined : target} onWord={openSymbol} />
            <SymbolsPane doc={data} symbol={symbol} onSymbol={openSymbol} />
          </div>
        ) : (
          <DocumentBody doc={data} target={stale ? undefined : target} />
        )}
      </Panel>
      <DocumentLinks key={data.id} doc={data} />
      {dialog?.id === data.id && dialog.kind === 'edit' && <AttrsDialog doc={data} onClose={() => setDialog(null)} />}
      {dialog?.id === data.id && dialog.kind === 'delete' && <DeleteDialog doc={data} onClose={() => setDialog(null)} onDeleted={() => navigate('/knowledge')} />}
    </Page>
  );
}

/** The document's attributes in one line; an unset one is a faint dash. */
function Attributes({ doc, onEdit }: { doc: KnowledgeDocument; onEdit?: () => void }) {
  const { t } = useTranslation('knowledge');
  const date = useDateFormat();
  const none = <span className="text-dim">—</span>;
  const items = [
    { key: 'service', value: doc.service || none },
    { key: 'environment', value: doc.environment || none },
    { key: 'type', value: t(`type.${doc.type}`) },
    { key: 'owner', value: doc.owner || none },
    {
      key: 'verified_at',
      value: doc.verified_at ? (
        <span className="inline-flex items-center gap-1.5">
          {date.calendarDay(doc.verified_at)}
          {doc.needs_verification && <StatusPill tone="warn">{t('attrs.needsVerification')}</StatusPill>}
        </span>
      ) : none,
    },
  ];
  return (
    <div className="mb-2 flex flex-wrap items-center gap-x-5 gap-y-1.5">
      <dl className="m-0 flex flex-wrap items-center gap-x-5 gap-y-1.5 text-[13px] leading-5">
        {items.map(item => (
          <div key={item.key} className="flex items-center gap-1.5">
            <dt className="text-dim">{t(`attrs.${item.key}`)}</dt>
            <dd className="m-0 text-fg">{item.value}</dd>
          </div>
        ))}
      </dl>
      {onEdit && <Button size="sm" className="ml-auto" onClick={onEdit}>{t('attrs.edit')}</Button>}
    </div>
  );
}
