import { Search } from 'lucide-react';
import { useEffect, useState } from 'react';
import { Link } from 'react-router';
import { Button, EmptyState, FilterBox, Page, PageHeader, StatusPill } from '../../ui';
import { docTypeLabel, docTypes, listPageSize, useDocumentList, useKnowledgeStats, type DocType, type KnowledgeDocument } from './api';
import { actionLink, TypeBadge, useDateFormat, useKnowledgeAccess } from './common';
import { DeleteDialog } from './DeleteDialog';
import { ImportDialog } from './ImportDialog';

function StatCard({ label, value, note }: { label: string; value: string; note?: string }) {
  return (
    <div className="rounded-[10px] border border-line bg-panel px-3.5 py-3">
      <span className="text-xs text-muted">{label}</span>
      <p className="mt-0.5 text-xl font-semibold leading-7 tabular-nums">
        {value}
        {note && <span className="ml-2 text-xs font-normal text-muted">{note}</span>}
      </p>
    </div>
  );
}

/** The knowledge base page: totals, and the table of imported documents. */
export function KnowledgeListPage() {
  const date = useDateFormat();
  const { canImport, canDelete } = useKnowledgeAccess();
  const stats = useKnowledgeStats();
  const [type, setType] = useState<DocType | ''>('');
  const [input, setInput] = useState('');
  const [q, setQ] = useState('');
  const [page, setPage] = useState(1);
  const [importing, setImporting] = useState(false);
  const [deleting, setDeleting] = useState<KnowledgeDocument | null>(null);
  const list = useDocumentList({ type, q, page });

  useEffect(() => {
    const handle = setTimeout(() => {
      setQ(input.trim());
      setPage(1);
    }, 300);
    return () => clearTimeout(handle);
  }, [input]);

  const s = stats.data;
  const total = list.data?.total ?? 0;
  const items = list.data?.items ?? [];
  const filtered = type !== '' || q !== '';

  return (
    <Page>
      <PageHeader
        title="知识库"
        description="Runbook、SOP、历史案例和产品手册都在这里管理；要按关键词查内容，去文档检索。"
        actions={
          <>
            <Link to="/docs" className={`${actionLink} h-[34px]`}>去文档检索</Link>
            {canImport && <Button variant="primary" onClick={() => setImporting(true)}>导入文档</Button>}
          </>
        }
      />

      <div className="grid grid-cols-[repeat(auto-fit,minmax(180px,1fr))] gap-3">
        <StatCard label="文档" value={s ? String(s.documents) : '—'} note={s ? `本周新增 ${s.added_this_week}` : undefined} />
        <StatCard label="章节片段" value={s ? String(s.chunks) : '—'} note="已建立关键词索引" />
        <StatCard label="待复核" value={s ? String(s.needs_review) : '—'} note="超过 180 天没有更新" />
        <StatCard label="最近导入" value={s?.last_imported_at ? date.dateTime(s.last_imported_at) : '—'} />
      </div>

      <nav aria-label="知识类型" className="flex flex-wrap gap-1 border-b border-panel-2">
        <span aria-current="page" className="inline-flex min-h-10 items-center gap-1.5 border-b-2 border-accent-fg px-3 text-sm font-semibold">
          文档 {s && <span className="font-normal text-dim">{s.documents}</span>}
        </span>
      </nav>

      <div className="flex flex-wrap items-center gap-2">
        <FilterBox label="类型">
          <select
            aria-label="类型"
            value={type}
            onChange={event => {
              setType(event.target.value as DocType | '');
              setPage(1);
            }}
            className="border-0 bg-transparent text-[13px] text-fg outline-none"
          >
            <option value="">全部</option>
            {docTypes.map(value => <option key={value} value={value}>{docTypeLabel[value]}</option>)}
          </select>
        </FilterBox>
        <span className="inline-flex h-8 min-w-[240px] items-center gap-2 rounded-lg border border-line bg-panel px-3 text-[13px]">
          <Search size={14} className="shrink-0 text-dim" aria-hidden />
          <input
            type="search"
            aria-label="按标题、路径或维护人筛选"
            placeholder="标题、路径或维护人"
            value={input}
            onChange={event => setInput(event.target.value)}
            className="min-w-0 flex-1 border-0 bg-transparent text-[13px] text-fg outline-none placeholder:text-dim"
          />
        </span>
      </div>

      <section aria-label="文档列表" className={`overflow-x-auto rounded-[10px] border border-line bg-panel ${list.isPlaceholderData ? 'opacity-60' : ''}`}>
        {list.isError ? (
          <EmptyState tone="bad" title={list.error.message} action={<Button onClick={() => list.refetch()}>重试</Button>} />
        ) : list.isPending ? (
          <EmptyState title="正在载入文档" />
        ) : items.length === 0 ? (
          filtered ? (
            <EmptyState title="没有符合条件的文档">换个关键词，或者把类型改回「全部」试试。</EmptyState>
          ) : (
            <EmptyState title="还没有导入文档" action={canImport ? <Button onClick={() => setImporting(true)}>导入文档</Button> : undefined}>
              {canImport ? '导入 Markdown、纯文本、Word 或 PDF 文件后，会列在这里。' : '请联系有操作权限的同事导入。'}
            </EmptyState>
          )
        ) : (
          <table className="w-full min-w-[820px] border-collapse text-[13px] leading-5">
            <thead>
              <tr className="text-left text-xs text-dim">
                <th className="px-4 py-2.5 font-medium">标题</th>
                <th className="px-2 py-2.5 font-medium">类型</th>
                <th className="px-2 py-2.5 font-medium">来源</th>
                <th className="px-2 py-2.5 font-medium">维护人</th>
                <th className="px-2 py-2.5 font-medium">更新</th>
                <th className="px-4 py-2.5 font-medium">状态</th>
                {canDelete && <th className="px-4 py-2.5 font-medium">操作</th>}
              </tr>
            </thead>
            <tbody>
              {items.map(doc => (
                <tr key={doc.id} className="border-t border-panel-2">
                  <td className="px-4 py-2">
                    <Link to={`/knowledge/documents/${doc.id}`} className="font-medium text-fg no-underline hover:text-accent-fg">{doc.title}</Link>
                    <span className="block break-all font-mono text-xs leading-[18px] text-dim">{doc.path}</span>
                  </td>
                  <td className="px-2 py-2"><TypeBadge type={doc.type} /></td>
                  <td className="px-2 py-2 text-muted">{doc.source}</td>
                  <td className="px-2 py-2 text-muted">{doc.owner || '—'}</td>
                  <td className="whitespace-nowrap px-2 py-2 text-muted">{date.day(doc.updated_at)}</td>
                  <td className="px-4 py-2"><StatusPill tone={doc.needs_review ? 'warn' : 'ok'}>{doc.needs_review ? '待复核' : '已索引'}</StatusPill></td>
                  {canDelete && (
                    <td className="px-4 py-2">
                      <Button size="sm" aria-label={`删除 ${doc.title}`} onClick={() => setDeleting(doc)}>删除</Button>
                    </td>
                  )}
                </tr>
              ))}
            </tbody>
          </table>
        )}
      </section>

      {total > 0 && (
        <div className="flex flex-wrap items-center gap-2 text-[13px] text-muted">
          <span>第 {(page - 1) * listPageSize + 1}–{Math.min(page * listPageSize, total)} 条，共 {total} 条</span>
          <span className="ml-auto flex gap-2">
            <Button disabled={page <= 1} onClick={() => setPage(page - 1)}>上一页</Button>
            <Button disabled={page * listPageSize >= total} onClick={() => setPage(page + 1)}>下一页</Button>
          </span>
        </div>
      )}

      <p className="text-xs leading-[18px] text-dim">支持 Markdown、纯文本、Word（.docx）和 PDF。导入后在本机建立关键词索引，不需要外网。超过 180 天没有更新的文档会标为待复核。</p>

      {importing && <ImportDialog onClose={() => setImporting(false)} />}
      {deleting && <DeleteDialog doc={deleting} onClose={() => setDeleting(null)} />}
    </Page>
  );
}
