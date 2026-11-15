import { ChevronRight, Search } from 'lucide-react';
import { useEffect, useMemo, useRef, useState, type ReactNode } from 'react';
import { useTranslation } from 'react-i18next';
import { Link, useSearchParams } from 'react-router';
import { Button, EmptyState, InfoTip, Page, PageHeader, Switch, Tooltip } from '../../ui';
import { Expand, IconButton } from '../mcp/parts';
import { docTypes, documentLink, fileUrl, useDocument, useKnowledgeStats, useRepos, useSearch, useVectorIndex, type AttrFilter, type DocType, type SearchHit, type SearchNeighbor, type SearchSemantic } from './api';
import { AttrFilters, readAttrFilter } from './AttrFilters';
import { actionLink, AttrTags, Highlighted, Revision, RowsSkeleton, TypeBadge, useDateFormat, useKnowledgeAccess, withParams } from './common';
import { RepoFilter } from './RepoFilter';
import { DocumentBody } from './DocumentBody';
import { ImportDialog } from './ImportDialog';
import { percent, useReasonText } from './VectorIndexPanel';

const semanticKey = 'picus.docs.semantic';

/** The remembered choice of the semantic switch; on unless it was turned off. */
function readSemanticWanted(): boolean {
  try {
    return localStorage.getItem(semanticKey) !== 'off';
  } catch {
    return true;
  }
}

function rememberSemanticWanted(value: boolean) {
  try {
    localStorage.setItem(semanticKey, value ? 'on' : 'off');
  } catch {
    // Not remembered; the choice still holds for this visit.
  }
}

function isDocType(value: string | null): value is DocType {
  return docTypes.some(type => type === value);
}

/** The document search page: keyword box, type filter, result list and a preview of the chosen document. */
export function DocsPage() {
  const { t } = useTranslation('knowledge');
  const [params, setParams] = useSearchParams();
  const q = params.get('q') ?? '';
  const typeParam = params.get('type');
  const type: DocType | '' = isDocType(typeParam) ? typeParam : '';
  const docParam = Number(params.get('doc'));
  const repoParam = Number(params.get('repo'));
  const repo: number | '' = Number.isInteger(repoParam) && repoParam > 0 ? repoParam : '';
  const attrs = readAttrFilter(params);

  const [input, setInput] = useState(q);
  const [semanticWanted, setSemanticWanted] = useState(readSemanticWanted);
  const [importing, setImporting] = useState(false);
  const inputRef = useRef<HTMLInputElement>(null);
  const currentQ = useRef(q);
  currentQ.current = q;

  const stats = useKnowledgeStats();
  const { canImport } = useKnowledgeAccess();
  const index = useVectorIndex();
  const repos = useRepos();
  // The switch is dead while there is nothing to search with; the search then says why.
  const indexState = index.data?.state;
  const semanticAvailable = indexState !== undefined && indexState !== 'off' && indexState !== 'unavailable';
  const semantic = semanticAvailable && semanticWanted;
  const neighbors = params.get('neighbors') === '1';
  const search = useSearch({ q, type, repo, ...attrs, semantic: semanticAvailable ? semanticWanted : true, neighbors });
  const first = search.data?.pages[0];
  const reasonText = useReasonText();
  const unavailableReason = reasonText(index.data?.reason || (indexState === 'off' ? 'not_configured' : ''));
  const chooseSemantic = (value: boolean) => {
    setSemanticWanted(value);
    rememberSemanticWanted(value);
  };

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

  function chooseRepo(next: number | '') {
    setParams(current => withParams(current, { repo: String(next), doc: '' }), { replace: true });
  }

  function chooseAttrs(change: Partial<AttrFilter>) {
    setParams(current => withParams(current, { ...change, doc: '' }), { replace: true });
  }

  const items = useMemo(() => {
    const seen = new Set<number>();
    return (search.data?.pages ?? []).flatMap(page => page.items).filter(hit => !seen.has(hit.document.id) && seen.add(hit.document.id));
  }, [search.data]);
  // The server leaves out the first page's hits; a page loaded later can still hold one of them.
  const neighborItems = useMemo(() => {
    const hits = new Set(items.map(hit => hit.document.id));
    return neighbors ? (first?.neighbors ?? []).filter(item => !hits.has(item.document.id)) : [];
  }, [neighbors, first, items]);

  const selectedId = Number.isInteger(docParam) && docParam > 0 ? docParam : (items[0]?.document.id ?? null);
  const selectedHit = items.find(hit => hit.document.id === selectedId);
  const hasQuery = q !== '';
  const total = first ? docTypes.reduce((sum, value) => sum + (first.facets[value] ?? 0), 0) : null;
  const empty = stats.data?.documents === 0;
  const loadMoreError = search.isFetchNextPageError ? search.error : null;

  return (
    <Page>
      <PageHeader
        title={t('docs.title')}
        actions={canImport && <Button variant="primary" onClick={() => setImporting(true)}>{t('docs.import')}</Button>}
      />

      <div className="flex min-h-12 items-center gap-2.5 rounded-[10px] border border-accent bg-panel px-3.5">
        <Search size={18} className="shrink-0 text-accent-fg" aria-hidden />
        <input
          ref={inputRef}
          type="search"
          data-quiet-focus
          aria-label={t('docs.search.label')}
          value={input}
          placeholder={t('docs.search.placeholder')}
          onChange={event => setInput(event.target.value)}
          onKeyDown={event => event.key === 'Enter' && commit(input)}
          className="min-w-0 flex-1 border-0 bg-transparent py-2 text-base text-fg outline-none placeholder:text-dim"
        />
        {hasQuery && first && <span className="shrink-0 text-[13px] text-muted">{t('docs.resultCount', { count: first.total, ms: first.took_ms })}</span>}
        <InfoTip>{t('docs.search.tip')}</InfoTip>
      </div>

      <div className="flex flex-wrap items-center gap-2">
        <TypePill pressed={type === ''} onClick={() => chooseType('')}>{t('docs.all')}{total !== null && ` ${total}`}</TypePill>
        {docTypes.map(value => (
          <TypePill key={value} pressed={type === value} onClick={() => chooseType(value)}>
            {t(`type.${value}`)}{first && ` ${first.facets[value] ?? 0}`}
          </TypePill>
        ))}
        {repos.data && repos.data.items.length > 0 && <RepoFilter repos={repos.data.items} value={repo} onChange={chooseRepo} />}
        <AttrFilters value={attrs} onChange={chooseAttrs} />
        <div className="ml-auto flex min-h-8 items-center gap-2 text-[13px] text-muted">
          {hasQuery && first && <SemanticStatus semantic={first.semantic} wanted={semanticWanted} />}
          <Switch id="docs-semantic" checked={semantic} disabled={!semanticAvailable} onCheckedChange={chooseSemantic} />
          <label htmlFor="docs-semantic">{t('docs.semantic.label')}</label>
          {index.data && !semanticAvailable && <InfoTip>{unavailableReason || t('docs.semantic.unavailable')}</InfoTip>}
          <Switch id="docs-neighbors" className="ml-2" checked={neighbors} onCheckedChange={value => setParams(current => withParams(current, { neighbors: value ? '1' : '' }), { replace: true })} />
          <label htmlFor="docs-neighbors">{t('docs.neighbors.label')}</label>
        </div>
      </div>

      {first && first.match !== 'all' && hasQuery && (
        <p role="status" className="text-[13px] text-warn">{t(first.match === 'any' ? 'docs.matchAny' : 'docs.matchFuzzy')}</p>
      )}
      {first && first.ignored_keywords > 0 && hasQuery && (
        <p role="status" className="text-[13px] text-warn">{t('docs.ignoredKeywords', { limit: 8, ignored: first.ignored_keywords })}</p>
      )}

      {!hasQuery ? (
        <div className="rounded-[10px] border border-line bg-panel">
          {empty ? (
            <EmptyState title={canImport ? t('docs.empty.none') : t('docs.empty.noneNoAccess')} action={canImport ? <Button variant="secondary" onClick={() => setImporting(true)}>{t('docs.import')}</Button> : undefined} />
          ) : (
            <EmptyState title={t('docs.empty.start')} />
          )}
        </div>
      ) : search.isError ? (
        <div className="rounded-[10px] border border-line bg-panel">
          <EmptyState tone="bad" title={search.error.message} action={<Button onClick={() => search.refetch()}>{t('retry')}</Button>} />
        </div>
      ) : search.isPending ? (
        <div className="rounded-[10px] border border-line bg-panel">
          <RowsSkeleton />
        </div>
      ) : items.length === 0 ? (
        <div className="rounded-[10px] border border-line bg-panel">
          <EmptyState title={t('docs.empty.noResults', { q })} action={type !== '' || repo !== '' || attrs.service !== '' || attrs.environment !== '' ? <Button onClick={() => setParams(current => withParams(current, { type: '', repo: '', service: '', environment: '', doc: '' }), { replace: true })}>{t('docs.empty.clearType')}</Button> : undefined}>
            {first && !first.semantic.used && (first.semantic.reason === 'timeout' || first.semantic.reason === 'query_failed') && t(`docs.empty.semantic.${first.semantic.reason}`)}
          </EmptyState>
        </div>
      ) : (
        <div className="flex flex-wrap items-start gap-4">
          <section aria-label={t('docs.results')} className={`flex min-w-0 flex-[1_1_420px] flex-col overflow-hidden rounded-[10px] border border-line bg-panel ${search.isPlaceholderData ? 'opacity-60' : ''}`}>
            {items.map((hit, index) => (
              <ResultRow key={hit.document.id} hit={hit} selected={hit.document.id === selectedId} first={index === 0} to={`?${withParams(params, { doc: String(hit.document.id) })}`} />
            ))}
            {search.hasNextPage && first && (
              <button type="button" disabled={search.isFetchingNextPage} onClick={() => search.fetchNextPage()} className="motion-fast border-t border-panel-2 px-4 py-3 text-left text-[13px] font-semibold transition-colors hover:bg-panel-2 disabled:opacity-60">
                {search.isFetchingNextPage ? t('common:loading') : t('docs.loadMore', { count: Math.max(first.total - items.length, 0) })}
              </button>
            )}
            {loadMoreError && <p role="alert" className="border-t border-panel-2 px-4 py-3 text-[13px] text-bad">{loadMoreError.message}</p>}
            {neighborItems.length > 0 && <Neighbors items={neighborItems} />}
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
      className={`motion-fast min-h-8 rounded-full border px-3 text-[13px] font-medium transition-colors ${pressed ? 'border-accent bg-accent-soft text-accent-fg' : 'border-line-strong text-muted hover:bg-panel'}`}
    >
      {children}
    </button>
  );
}

function ResultRow({ hit, selected, first, to }: { hit: SearchHit; selected: boolean; first: boolean; to: string }) {
  const { t } = useTranslation('knowledge');
  const date = useDateFormat();
  const [expanded, setExpanded] = useState(false);
  const { document } = hit;
  const code = document.type === 'code';
  const onlyVector = (hit.via?.length ?? 0) > 0 && !hit.via.includes('keyword');
  const section = hit.section_body;
  const expandable = section && (section.chunks > 1 || section.content.length > hit.snippet.length);
  const chars = Array.from(section?.content ?? '');
  const sectionId = `knowledge-section-${document.id}-${hit.chunk.ordinal}`;
  const fullText = hit.chunk.section >= 0 ? `/knowledge/documents/${document.id}?section=${hit.chunk.section}` : documentLink(document.id);
  // heading_path is "A › B › heading"; the parents lead in, the heading keeps its highlights.
  const { heading, heading_path: headingPath = '' } = hit.chunk;
  const parents = heading && headingPath.endsWith(heading) ? headingPath.slice(0, -heading.length) : '';
  return (
    <div
      className={`motion-fast flex flex-col gap-1 px-4 py-3.5 text-fg no-underline transition-colors ${first ? '' : 'border-t border-panel-2'} ${selected ? 'bg-selected shadow-[inset_3px_0_0_var(--color-accent-fg)]' : 'hover:bg-panel-2/50'}`}
    >
      <div className="flex items-start gap-2">
        <Link to={to} aria-current={selected ? 'true' : undefined} className="flex min-w-0 flex-1 flex-col gap-1 text-fg no-underline">
          <span className="flex items-center gap-2 text-xs leading-[18px]">
            <TypeBadge type={document.type} strong={selected} />
            {document.needs_review && <span className="shrink-0 rounded bg-warn-soft px-1.5 text-xs font-semibold text-warn">{t('list.status.needsReview')}</span>}
            {onlyVector && <span className="shrink-0 rounded bg-info-soft px-1.5 text-xs font-semibold text-info">{t('docs.semantic.related')}</span>}
            <span className="text-muted">{code ? document.source : [document.owner, t('updatedOn', { date: date.day(document.updated_at) })].filter(Boolean).join(' · ')}</span>
          </span>
          <span className={code ? 'break-all font-mono text-sm font-semibold leading-6' : 'text-base font-semibold leading-6'}><Highlighted text={document.title} ranges={hit.title_highlights} /></span>
          <span className={code ? 'line-clamp-3 whitespace-pre-wrap break-all font-mono text-xs leading-[18px] text-muted' : 'text-[13px] leading-5 text-muted'}><Highlighted text={hit.snippet} ranges={hit.highlights} /></span>
        </Link>
        {expandable && (
          <IconButton label={t(expanded ? 'docs.collapseSection' : 'docs.expandSection')} aria-expanded={expanded} aria-controls={sectionId} onClick={() => setExpanded(open => !open)}>
            <ChevronRight size={14} aria-hidden className={`motion-base transition-transform ${expanded ? 'rotate-90' : ''}`} />
          </IconButton>
        )}
      </div>
      {section && expandable && (
        <Expand open={expanded} id={sectionId}>
          <div className="my-2 max-h-80 overflow-y-auto overscroll-contain rounded-lg border border-line bg-panel-2/40 px-3 py-2.5 text-[13px] leading-[22px] text-muted">
            <p className="m-0 whitespace-pre-wrap break-words">
              {section.hit_end < chars.length || section.hit_start > 0 ? chars.slice(0, section.hit_start).join('') : null}
              {section.hit_start === 0 && section.hit_end >= chars.length
                ? chars.join('')
                : <mark className="rounded-[3px] bg-mark/40 text-inherit">{chars.slice(section.hit_start, section.hit_end).join('')}</mark>}
              {chars.slice(section.hit_end).join('')}
            </p>
            {section.truncated && <Link to={fullText} className="mt-2 inline-block text-accent-fg no-underline hover:underline">{t('docs.openOriginal')}</Link>}
          </div>
        </Expand>
      )}
      {code ? (
        <span className="break-all font-mono text-xs leading-[18px] text-dim">
          {hit.chunk.heading && (
            <span className="text-muted">
              <Highlighted text={hit.chunk.heading} ranges={hit.heading_highlights} /> ·{' '}
            </span>
          )}
          {hit.chunk.start_line != null && <>{t('docs.lineRange', { start: hit.chunk.start_line, end: hit.chunk.end_line ?? hit.chunk.start_line })} · </>}
          <Revision repoId={document.repo_id} commit={document.repo_commit} />
        </span>
      ) : (
        <span className="break-all font-mono text-xs leading-[18px] text-dim">
          {document.path}
          <AttrTags doc={document} />
          {heading && <> · {parents}<Highlighted text={heading} ranges={hit.heading_highlights} /></>}
        </span>
      )}
      {hit.more_hits > 0 && <span className="text-xs text-dim">{t('docs.moreHits', { count: hit.more_hits })}</span>}
    </div>
  );
}

/** Documents one link away from the top hits; not results, so they open the document page instead of the preview. */
function Neighbors({ items }: { items: SearchNeighbor[] }) {
  const { t } = useTranslation('knowledge');
  return (
    <section aria-labelledby="docs-neighbors-title" className="border-t border-line">
      <h3 id="docs-neighbors-title" className="px-4 pb-1 pt-3 text-xs text-muted">{t('docs.neighbors.title')}</h3>
      <ul className="m-0 list-none p-0 pb-1.5">
        {items.map(item => (
          <li key={item.document.id}>
            <Link to={`/knowledge/documents/${item.document.id}`} className="motion-fast flex flex-col gap-0.5 px-4 py-2 text-fg no-underline transition-colors hover:bg-panel-2/50">
              <span className="flex min-w-0 items-center gap-2">
                <TypeBadge type={item.document.type} />
                <span className={`min-w-0 truncate font-semibold ${item.document.type === 'code' ? 'font-mono text-[13px]' : 'text-sm'}`}>{item.document.title}</span>
              </span>
              <span className="truncate text-xs text-dim">{t(item.direction === 'out' ? 'docs.neighbors.linkedFrom' : 'docs.neighbors.linksTo', { title: item.via_document.title })}</span>
            </Link>
          </li>
        ))}
      </ul>
    </section>
  );
}

/** The chosen document, scrolled to the passage that matched. */
function Preview({ id, hit, terms }: { id: number | null; hit: SearchHit | undefined; terms: string[] }) {
  const { t } = useTranslation('knowledge');
  const doc = useDocument(id);
  const date = useDateFormat();
  const scroller = useRef<HTMLDivElement>(null);
  const startLine = hit?.chunk.start_line ?? null;
  const endLine = hit?.chunk.end_line ?? null;
  const target = useMemo(
    () => (hit ? { section: hit.chunk.section, ordinal: hit.chunk.ordinal, lines: startLine === null ? null : { start: startLine, end: endLine ?? startLine } } : undefined),
    [hit?.chunk.section, hit?.chunk.ordinal, startLine, endLine],
  );
  const data = doc.data;

  let content;
  if (id === null) {
    content = <EmptyState title={t('docs.empty.pickOne')} />;
  } else if (doc.isError) {
    content = <EmptyState tone="bad" title={doc.error.message} action={<Button onClick={() => doc.refetch()}>{t('retry')}</Button>} />;
  } else if (!data) {
    content = <RowsSkeleton />;
  } else {
    const code = data.type === 'code';
    const fullText = code ? documentLink(data.id, hit && { start: startLine, end: endLine }) : hit && hit.chunk.section >= 0 ? `/knowledge/documents/${data.id}?section=${hit.chunk.section}` : `/knowledge/documents/${data.id}`;
    content = (
      <>
        <div className="flex shrink-0 flex-wrap items-center gap-2 px-5 pt-[18px]">
          <h2 className={`min-w-[240px] flex-1 font-semibold ${code ? 'break-all font-mono text-sm leading-6' : 'text-base leading-6'}`}>{data.title}</h2>
          <Link to={fullText} className={actionLink}>{t('document.openFull')}</Link>
          <a href={fileUrl(data.id)} className={actionLink}>{t('document.downloadOriginal')}</a>
        </div>
        {code ? (
          <p className="shrink-0 break-all px-5 pt-3 text-[13px] leading-5 text-muted">
            {data.source} · <Revision repoId={data.repo_id} commit={data.repo_commit} className="font-mono text-xs text-dim" /> · {t('document.indexedAt', { time: date.dateTime(data.imported_at) })}
          </p>
        ) : (
          <p className="shrink-0 break-all px-5 pt-3 text-[13px] leading-5 text-muted">
            {[data.owner && t('document.owner', { owner: data.owner }), t('updatedOn', { date: date.day(data.updated_at) })].filter(Boolean).join(' · ')} · <span className="font-mono text-xs text-dim">{data.path}</span>
          </p>
        )}
        <div ref={scroller} key={data.id} className="min-h-0 flex-1 overflow-y-auto px-5 pb-[18px] pt-3">
          <DocumentBody doc={data} terms={terms} target={target} scroller={scroller} />
        </div>
      </>
    );
  }

  return (
    <article aria-label={t('docs.preview')} className="sticky top-5 flex max-h-[calc(100vh-2.5rem)] min-w-0 flex-[1.3_1_480px] flex-col overflow-hidden rounded-[10px] border border-line bg-panel">
      {content}
    </article>
  );
}

/** One small mark above the results: how the semantic route took part, with the reason or the coverage on hover. */
function SemanticStatus({ semantic, wanted }: { semantic: SearchSemantic; wanted: boolean }) {
  const { t } = useTranslation('knowledge');
  const reasonText = useReasonText();
  const used = semantic.used;
  const unreliable = semantic.unreliable === true;
  const lines: string[] = [];
  if (unreliable) {
    lines.push(reasonText('fingerprint_mismatch'));
  } else if (!used) {
    lines.push(reasonText(semantic.reason || (wanted ? '' : 'disabled_by_request')));
  } else if (semantic.state === 'partial' || semantic.state === 'building') {
    lines.push(t('docs.semantic.partialTip', { n: semantic.pending }));
  } else if (semantic.coverage !== null) {
    lines.push(t('docs.semantic.coverageTip', { percent: percent(semantic.coverage) }));
  }
  if (!semantic.reranked && semantic.rerank_reason && semantic.rerank_reason !== 'not_configured') {
    lines.push(t(`docs.semantic.rerank.${semantic.rerank_reason}`, { defaultValue: semantic.rerank_reason }));
  }
  const label = used ? (semantic.coverage !== null ? t('docs.semantic.on', { percent: percent(semantic.coverage) }) : t('docs.semantic.onPlain')) : t('docs.semantic.keywordOnly');
  const content = lines.filter(Boolean);
  const mark = (
    <span tabIndex={0} className={`motion-fast inline-flex h-6 items-center gap-1.5 rounded-full border px-2.5 text-xs transition-colors ${unreliable ? 'border-warn/50 text-warn' : used ? 'border-accent/50 text-accent-fg' : 'border-line-strong text-muted'}`}>
      {label}
      {semantic.reranked && <span className="text-dim">· {t('docs.semantic.reranked')}</span>}
    </span>
  );
  return content.length === 0 ? mark : (
    <Tooltip content={<span className="flex flex-col gap-0.5">{content.map(line => <span key={line}>{line}</span>)}</span>}>{mark}</Tooltip>
  );
}
