import { Search } from 'lucide-react';
import { useEffect, useMemo, useRef, useState, type ReactNode } from 'react';
import { Link, useSearchParams } from 'react-router';
import { Button, EmptyState, Page, PageHeader } from '../../ui';
import { docTypeLabel, docTypes, fileUrl, useDocument, useKnowledgeStats, useSearch, type DocType, type SearchHit } from './api';
import { actionLink, Highlighted, TypeBadge, useDateFormat, useKnowledgeAccess } from './common';
import { DocumentBody } from './DocumentBody';
import { ImportDialog } from './ImportDialog';

function isDocType(value: string | null): value is DocType {
  return docTypes.some(type => type === value);
}

/** The URL's query string with some keys changed; an empty value removes the key. */
function withParams(current: URLSearchParams, changes: Record<string, string>): URLSearchParams {
  const next = new URLSearchParams(current);
  for (const [key, value] of Object.entries(changes)) {
    if (value === '') next.delete(key);
    else next.set(key, value);
  }
  return next;
}

/** The document search page: keyword box, type filter, result list and a preview of the chosen document. */
export function DocsPage() {
  const [params, setParams] = useSearchParams();
  const q = params.get('q') ?? '';
  const typeParam = params.get('type');
  const type: DocType | '' = isDocType(typeParam) ? typeParam : '';
  const docParam = Number(params.get('doc'));

  const [input, setInput] = useState(q);
  const [semanticWanted, setSemanticWanted] = useState(true);
  const [importing, setImporting] = useState(false);
  const inputRef = useRef<HTMLInputElement>(null);
  const currentQ = useRef(q);
  currentQ.current = q;

  const stats = useKnowledgeStats();
  const { canImport } = useKnowledgeAccess();
  const semanticAvailable = stats.data?.semantic.available === true;
  const semantic = semanticAvailable && semanticWanted;
  const search = useSearch({ q, type, semantic });
  const first = search.data?.pages[0];

  useEffect(() => inputRef.current?.focus(), []);

  // The box follows the URL when it changes from outside (back button, a shared link).
  useEffect(() => setInput(current => (current.trim() === q ? current : q)), [q]);

  function commit(text: string) {
    const trimmed = text.trim();
    if (trimmed === currentQ.current) return;
    setParams(current => withParams(current, { q: trimmed, doc: '' }), { replace: true });
  }

  // Search once typing pauses.
  useEffect(() => {
    const handle = setTimeout(() => commit(input), 300);
    return () => clearTimeout(handle);
  }, [input]);

  function chooseType(next: DocType | '') {
    setParams(current => withParams(current, { type: next, doc: '' }), { replace: true });
  }

  const items = useMemo(() => {
    const seen = new Set<number>();
    return (search.data?.pages ?? []).flatMap(page => page.items).filter(hit => !seen.has(hit.document.id) && seen.add(hit.document.id));
  }, [search.data]);

  const selectedId = Number.isInteger(docParam) && docParam > 0 ? docParam : (items[0]?.document.id ?? null);
  const selectedHit = items.find(hit => hit.document.id === selectedId);
  const hasQuery = q !== '';
  const total = first ? first.facets.sop + first.facets.runbook + first.facets.case + first.facets.manual : null;
  const empty = stats.data?.documents === 0;
  const loadMoreError = search.isFetchNextPageError ? search.error : null;

  return (
    <Page>
      <PageHeader
        title="文档检索"
        description={`提前导入的 SOP、Runbook 和手册，没有外网也能按关键词查到。${stats.data ? `已导入 ${stats.data.documents} 篇。` : ''}`}
        actions={canImport && <Button variant="primary" onClick={() => setImporting(true)}>导入文档</Button>}
      />

      <div className="flex min-h-12 items-center gap-2.5 rounded-[10px] border border-accent bg-panel px-3.5">
        <Search size={18} className="shrink-0 text-accent-fg" aria-hidden />
        <input
          ref={inputRef}
          type="search"
          aria-label="关键词"
          value={input}
          placeholder="输入关键词，多个词用空格隔开"
          onChange={event => setInput(event.target.value)}
          onKeyDown={event => event.key === 'Enter' && commit(input)}
          className="min-w-0 flex-1 border-0 bg-transparent py-2 text-base text-fg outline-none placeholder:text-dim"
        />
        {hasQuery && first && <span className="shrink-0 text-[13px] text-muted">{first.total} 条结果 · 用时 {first.took_ms} 毫秒</span>}
      </div>

      <div className="flex flex-wrap items-center gap-2">
        <TypePill pressed={type === ''} onClick={() => chooseType('')}>全部{total !== null && ` ${total}`}</TypePill>
        {docTypes.map(value => (
          <TypePill key={value} pressed={type === value} onClick={() => chooseType(value)}>
            {docTypeLabel[value]}{first && ` ${first.facets[value]}`}
          </TypePill>
        ))}
        <label className="ml-auto flex min-h-8 items-center gap-2 text-[13px] text-muted">
          <input type="checkbox" checked={semantic} disabled={!semanticAvailable} onChange={event => setSemanticWanted(event.target.checked)} className="size-4 accent-accent" />
          同时按语义找相近内容
          {stats.data && !semanticAvailable && <span className="text-xs text-dim">未配置向量模型，只做关键词检索</span>}
        </label>
      </div>

      {first?.match === 'any' && hasQuery && (
        <p role="status" className="text-[13px] text-warn">没有同时包含全部关键词的文档，下面是包含其中一部分关键词的结果。</p>
      )}
      {first && first.ignored_keywords > 0 && hasQuery && (
        <p role="status" className="text-[13px] text-warn">关键词太多，只用了前 8 个，后面的 {first.ignored_keywords} 个没有参与检索。</p>
      )}

      {!hasQuery ? (
        <div className="rounded-[10px] border border-line bg-panel">
          {empty ? (
            <EmptyState title="还没有导入文档" action={canImport ? <Button variant="secondary" onClick={() => setImporting(true)}>导入文档</Button> : undefined}>
              {canImport ? '导入 Markdown、纯文本、Word 或 PDF 文件后，就能在这里按关键词查找。' : '请联系有操作权限的同事导入。'}
            </EmptyState>
          ) : (
            <EmptyState title="输入关键词开始查找">
              可以搜中文词，也可以搜英文标识符，例如 max_connections。多个词用空格隔开，表示同时包含。
            </EmptyState>
          )}
        </div>
      ) : search.isError ? (
        <div className="rounded-[10px] border border-line bg-panel">
          <EmptyState tone="bad" title={search.error.message} action={<Button onClick={() => search.refetch()}>重试</Button>} />
        </div>
      ) : search.isPending ? (
        <div className="rounded-[10px] border border-line bg-panel">
          <EmptyState title="正在检索" />
        </div>
      ) : items.length === 0 ? (
        <div className="rounded-[10px] border border-line bg-panel">
          <EmptyState title={`没有找到包含「${q}」的文档`}>
            换个说法，或者减少关键词试试；多个关键词之间是「同时包含」的关系。目前只能查到已导入的文档。
            {type !== '' && '当前选了类型筛选，也可以去掉筛选再试。'}
          </EmptyState>
          {type !== '' && <div className="px-4 pb-4"><Button onClick={() => chooseType('')}>去掉类型筛选</Button></div>}
        </div>
      ) : (
        <div className="flex flex-wrap items-start gap-4">
          <section aria-label="检索结果" className={`flex min-w-0 flex-[1_1_420px] flex-col overflow-hidden rounded-[10px] border border-line bg-panel ${search.isPlaceholderData ? 'opacity-60' : ''}`}>
            {items.map((hit, index) => (
              <ResultRow key={hit.document.id} hit={hit} selected={hit.document.id === selectedId} first={index === 0} to={`?${withParams(params, { doc: String(hit.document.id) })}`} />
            ))}
            {search.hasNextPage && first && (
              <button type="button" disabled={search.isFetchingNextPage} onClick={() => search.fetchNextPage()} className="border-t border-panel-2 px-4 py-3 text-left text-[13px] font-semibold hover:bg-panel-2 disabled:opacity-60">
                {search.isFetchingNextPage ? '正在加载' : `查看其余 ${Math.max(first.total - items.length, 0)} 条`}
              </button>
            )}
            {loadMoreError && <p role="alert" className="border-t border-panel-2 px-4 py-3 text-[13px] text-bad">{loadMoreError.message}</p>}
          </section>
          <Preview id={selectedId} hit={selectedHit} terms={first?.terms ?? []} />
        </div>
      )}

      {importing && <ImportDialog onClose={() => setImporting(false)} />}
    </Page>
  );
}

function TypePill({ pressed, onClick, children }: { pressed: boolean; onClick: () => void; children: ReactNode }) {
  return (
    <button
      type="button"
      aria-pressed={pressed}
      onClick={onClick}
      className={`min-h-8 rounded-full border px-3 text-[13px] font-medium ${pressed ? 'border-accent bg-accent-soft text-accent-fg' : 'border-line-strong text-muted hover:bg-panel'}`}
    >
      {children}
    </button>
  );
}

function ResultRow({ hit, selected, first, to }: { hit: SearchHit; selected: boolean; first: boolean; to: string }) {
  const date = useDateFormat();
  const { document } = hit;
  return (
    <Link
      to={to}
      aria-current={selected ? 'true' : undefined}
      className={`flex flex-col gap-1 px-4 py-3.5 text-fg no-underline ${first ? '' : 'border-t border-panel-2'} ${selected ? 'bg-selected shadow-[inset_3px_0_0_var(--color-accent-fg)]' : 'hover:bg-panel-2/50'}`}
    >
      <span className="flex items-center gap-2 text-xs leading-[18px]">
        <TypeBadge type={document.type} strong={selected} />
        <span className="text-muted">{[document.owner, `${date.day(document.updated_at)}更新`].filter(Boolean).join(' · ')}</span>
      </span>
      <span className="text-base font-semibold leading-6"><Highlighted text={document.title} ranges={hit.title_highlights} /></span>
      <span className="text-[13px] leading-5 text-muted"><Highlighted text={hit.snippet} ranges={hit.highlights} /></span>
      <span className="break-all font-mono text-xs leading-[18px] text-dim">
        {document.path}
        {hit.chunk.heading && <> · <Highlighted text={hit.chunk.heading} ranges={hit.heading_highlights} /></>}
      </span>
      {hit.more_hits > 0 && <span className="text-xs text-dim">本篇另有 {hit.more_hits} 处命中</span>}
    </Link>
  );
}

/** The chosen document, scrolled to the passage that matched. */
function Preview({ id, hit, terms }: { id: number | null; hit: SearchHit | undefined; terms: string[] }) {
  const doc = useDocument(id);
  const date = useDateFormat();
  const scroller = useRef<HTMLDivElement>(null);
  const target = useMemo(() => (hit ? { section: hit.chunk.section, ordinal: hit.chunk.ordinal } : undefined), [hit?.chunk.section, hit?.chunk.ordinal]);
  const data = doc.data;

  let content;
  if (id === null) {
    content = <EmptyState title="选一篇文档">在左侧点一条结果，这里显示它的内容。</EmptyState>;
  } else if (doc.isError) {
    content = <EmptyState tone="bad" title={doc.error.message} action={<Button onClick={() => doc.refetch()}>重试</Button>} />;
  } else if (!data) {
    content = <EmptyState title="正在载入文档" />;
  } else {
    const fullText = hit && hit.chunk.section >= 0 ? `/knowledge/documents/${data.id}?section=${hit.chunk.section}` : `/knowledge/documents/${data.id}`;
    content = (
      <>
        <div className="flex shrink-0 flex-wrap items-center gap-2 px-5 pt-[18px]">
          <h2 className="min-w-[240px] flex-1 text-base font-semibold leading-6">{data.title}</h2>
          <Link to={fullText} className={actionLink}>打开全文</Link>
          <a href={fileUrl(data.id)} className={actionLink}>下载原文件</a>
        </div>
        <p className="shrink-0 break-all px-5 pt-3 text-[13px] leading-5 text-muted">
          {[data.owner && `维护人 ${data.owner}`, `${date.day(data.updated_at)}更新`].filter(Boolean).join(' · ')} · <span className="font-mono text-xs text-dim">{data.path}</span>
        </p>
        <div ref={scroller} key={data.id} className="min-h-0 flex-1 overflow-y-auto px-5 pb-[18px] pt-3">
          <DocumentBody doc={data} terms={terms} target={target} scroller={scroller} />
        </div>
      </>
    );
  }

  return (
    <article aria-label="文档预览" className="sticky top-5 flex max-h-[calc(100vh-2.5rem)] min-w-0 flex-[1.3_1_480px] flex-col overflow-hidden rounded-[10px] border border-line bg-panel">
      {content}
    </article>
  );
}
