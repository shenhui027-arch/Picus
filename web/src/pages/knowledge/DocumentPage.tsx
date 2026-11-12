import { useState } from 'react';
import { Link, useNavigate, useParams, useSearchParams } from 'react-router';
import { ApiError } from '../../lib/api';
import { Button, EmptyState, Page, PageHeader, Panel } from '../../ui';
import { docTypeLabel, fileUrl, useDocument } from './api';
import { actionLink, useDateFormat, useKnowledgeAccess } from './common';
import { DeleteDialog } from './DeleteDialog';
import { DocumentBody } from './DocumentBody';

/** The full text of one document. `?section=N` scrolls to the Nth heading (or the Nth block of a plain-text file). */
export function DocumentPage() {
  const id = Number(useParams().id);
  const validId = Number.isInteger(id) && id > 0;
  const doc = useDocument(validId ? id : null);
  const [params] = useSearchParams();
  const date = useDateFormat();
  const { canDelete } = useKnowledgeAccess();
  const navigate = useNavigate();
  const [deleting, setDeleting] = useState(false);

  const sectionParam = params.get('section');
  const section = sectionParam !== null && /^\d+$/.test(sectionParam) ? Number(sectionParam) : null;

  const back = <Link to="/knowledge" className={actionLink}>返回知识库</Link>;
  if (!validId || (doc.error instanceof ApiError && doc.error.status === 404)) {
    return (
      <Page>
        <Panel><EmptyState title="文档不存在，可能已被删除" action={back} /></Panel>
      </Page>
    );
  }
  if (doc.isError) {
    return (
      <Page>
        <Panel><EmptyState tone="bad" title={doc.error.message} action={<div className="flex gap-2"><Button onClick={() => doc.refetch()}>重试</Button>{back}</div>} /></Panel>
      </Page>
    );
  }
  const data = doc.data;
  if (!data) {
    return (
      <Page>
        <Panel><EmptyState title="正在载入文档" /></Panel>
      </Page>
    );
  }

  return (
    <Page>
      <PageHeader
        title={data.title}
        description={
          <>
            {[docTypeLabel[data.type], data.owner && `维护人 ${data.owner}`, `${date.day(data.updated_at)}更新`].filter(Boolean).join(' · ')} · <span className="break-all font-mono text-xs">{data.path}</span> · 由 {data.imported_by} 于 {date.dateTime(data.imported_at)} 导入
          </>
        }
        actions={
          <div className="flex flex-wrap items-center gap-2">
            {back}
            <a href={fileUrl(data.id)} className={actionLink}>下载原文件</a>
            {canDelete && <Button onClick={() => setDeleting(true)}>删除</Button>}
          </div>
        }
      />
      <Panel className="px-5 py-[18px]">
        <DocumentBody doc={data} target={section === null ? undefined : { section, ordinal: section }} />
      </Panel>
      {deleting && <DeleteDialog doc={data} onClose={() => setDeleting(false)} onDeleted={() => navigate('/knowledge')} />}
    </Page>
  );
}
