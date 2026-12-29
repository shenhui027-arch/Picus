import { ChevronRight, Search } from 'lucide-react';
import { useEffect, useMemo, useRef, useState } from 'react';
import { useTranslation } from 'react-i18next';
import { Link, useLocation, useNavigate, useSearchParams } from 'react-router';
import { formatNumber } from '../../lib/format';
import { Badge, Button, EmptyState, Expand, FilterSelect, gridRow, IconButton, InfoTip, PageHeader, PinnedPage, Switch, TagCell, ToggleChips, Tooltip } from '../../ui';
import { docTypes, documentLink, fileUrl, hitLink, linkedSearchModels, searchLinkParams, searchModelChoices, searchModelParams, useDocument, useKnowledgeStats, useSearch, useVectorIndex, type AttrFilter, type DocType, type SearchHit, type SearchModels, type SearchNeighbor, type SearchSemantic } from './api';
import { AttrFilters, readAttrFilter } from './AttrFilters';
import { actionLink, AttrTags, Highlighted, needsReview, RowsSkeleton, TypeBadge, useDateFormat, useKnowledgeAccess, withParams } from './common';
import { DocumentBody } from './DocumentBody';
import { ImportDialog } from './ImportDialog';
import { KnowledgeTabs } from './KnowledgeTabs';
import { percent, useReasonText } from './VectorIndexPanel';

const modelsKey = 'picus.docs.searchModels';

function readSearchModels(): SearchModels {
  try {
    const saved = localStorage.getItem(modelsKey);
    // The former semantic switch controlled vectors only.
    return searchModelChoices.find(value => value === saved) ?? (localStorage.getItem('picus.docs.semantic') === 'off' ? 'rerank' : 'site');
  } catch {
    return 'site';
  }
}

function rememberSearchModels(value: SearchModels) {
  try {
    localStorage.setItem(modelsKey, value);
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
  const location = useLocation();
  const navigate = useNavigate();
  const [incoming, setParams] = useSearchParams();
  const [preferredModels, setPreferredModels] = useState(readSearchModels);
  const models = linkedSearchModels(preferredModels, incoming);
  const params = useMemo(() => searchLinkParams(incoming, models), [incoming, models]);
  const lastLocation = useRef<string | null>(null);
  useEffect(() => {
    // An explicit choice already navigates. Only normalize newly arrived links, once per visit.
    if (lastLocation.current === location.key) return;
    lastLocation.current = location.key;
    if (params !== incoming) {
      void navigate({ search: params.toString(), hash: location.hash }, { replace: true, state: location.state, preventScrollReset: true });
    }
  }, [incoming, params, location, navigate]);

  function updateParams(changes: Record<string, string | undefined>) {
    setParams(withParams(params, changes), { replace: true });
  }

  const q = params.get('q') ?? '';
  const typeParam = params.get('type');
  const type: DocType | '' = isDocType(typeParam) ? typeParam : '';
  const docParam = Number(params.get('doc'));
  const attrs = readAttrFilter(params);

  const [input, setInput] = useState(q);
  const [importing, setImporting] = useState(false);
  const inputRef = useRef<HTMLInputElement>(null);
  const listRef = useRef<HTMLElement>(null);
  const currentQ = useRef(q);
  currentQ.current = q;

  const stats = useKnowledgeStats();
  const { canImport } = useKnowledgeAccess();
  const index = useVectorIndex();
  const neighbors = params.get('neighbors') === '1';
  const search = useSearch({ q, type, ...attrs, neighbors }, models);
  const first = search.data?.pages[0];
  const reasonText = useReasonText();
  const vectorUnavailable = (models === 'site' || models === 'vector') && (index.data?.state === 'off' || index.data?.state === 'unavailable');
  const modelTip = [t(`docs.models.tip.${models}`), vectorUnavailable && reasonText(index.data?.reason || 'not_configured')].filter(Boolean).join(' ');
  const chooseModels = (value: SearchModels) => {
    setPreferredModels(value);
    rememberSearchModels(value);
    updateParams({ ...searchModelParams(value), doc: '' });
  };

  useEffect(() => {
    if (document.activeElement === document.body) inputRef.current?.focus();
  }, []);

  // The box follows the URL when it changes from outside (back button, a shared link).
  useEffect(() => setInput(current => (current.trim() === q ? current : q)), [q]);

  function commit(text: string) {
    const trimmed = text.trim();
    if (trimmed === currentQ.current) return;
    updateParams({ q: trimmed, ...searchModelParams(models), doc: '' });
  }

  // Search once typing pauses.
  useEffect(() => {
    const handle = setTimeout(() => commit(input), 300);
    return () => clearTimeout(handle);
  }, [input, models, params]);

  function chooseType(next: DocType | '') {
    updateParams({ type: next, doc: '' });
  }

  function chooseAttrs(change: Partial<AttrFilter>) {
    updateParams({ ...change, doc: '' });
  }

  // A new search or filter shows its results from the top.
  useEffect(() => {
    listRef.current?.scrollTo({ top: 0 });
  }, [q, type, attrs.service, attrs.environment, models, neighbors]);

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
  // A failed later page (or refresh) keeps what is already shown; only a first page that failed takes the whole panel.
  const loadMoreError = search.data && search.isError ? search.error : null;

  return (
    <PinnedPage
      scroll="none"
      header={
        <>
          <PageHeader
            title={t('hubTitle')}
            actions={canImport && <Button variant="primary" onClick={() => setImporting(true)}>{t('docs.import')}</Button>}
          />
          <KnowledgeTabs activeTab="search" />

          <div className="motion-fast flex min-h-12 items-center gap-2.5 rounded-[10px] border border-line-strong bg-panel px-3.5 transition-[border-color,box-shadow] focus-within:border-accent-fg/45 focus-within:shadow-[0_0_0_3px_color-mix(in_srgb,var(--color-accent)_14%,transparent)]">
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
            <ToggleChips<DocType | ''>
              single
              aria-label={t('list.filter.type')}
              value={[type]}
              onChange={([next]) => chooseType(next ?? '')}
              options={[
                { value: '', label: `${t('docs.all')}${total !== null ? ` ${formatNumber(total)}` : ''}` },
                ...docTypes.map(value => ({
                  value,
                  label: `${t(`type.${value}`)}${first ? ` ${formatNumber(first.facets[value] ?? 0)}` : ''}`,
                })),
              ]}
            />
            <AttrFilters value={attrs} onChange={chooseAttrs} />
            <div className="ml-auto flex min-h-8 flex-wrap items-center gap-x-4 gap-y-2 text-[13px] text-muted">
              {hasQuery && first && <SemanticStatus semantic={first.semantic} />}
              <div className="flex min-w-0 items-center gap-1">
                <FilterSelect<SearchModels>
                  label={t('docs.models.label')}
                  value={models}
                  onChange={chooseModels}
                  options={searchModelChoices.map(value => ({ value, label: t(`docs.models.${value}`) }))}
                />
                <InfoTip>{modelTip}</InfoTip>
              </div>
              <div className="flex items-center gap-2">
                <Switch id="docs-neighbors" checked={neighbors} onCheckedChange={value => updateParams({ neighbors: value ? '1' : '' })} />
                <label htmlFor="docs-neighbors">{t('docs.neighbors.label')}</label>
              </div>
            </div>
          </div>

          {first && first.match !== 'all' && hasQuery && (
            <p role="status" className="text-[13px] text-warn">{t(first.match === 'any' ? 'docs.matchAny' : 'docs.matchFuzzy')}</p>
          )}
          {first && first.ignored_keywords > 0 && hasQuery && (
            <p role="status" className="text-[13px] text-warn">{t('docs.ignoredKeywords', { limit: 8, ignored: first.ignored_keywords })}</p>
          )}
        </>
      }
    >

      {!hasQuery ? (
        <div className="flex flex-1 items-center justify-center rounded-[10px] border border-line bg-panel">
          {empty ? (
            <EmptyState title={canImport ? t('docs.empty.none') : t('docs.empty.noneNoAccess')} action={canImport ? <Button variant="secondary" onClick={() => setImporting(true)}>{t('docs.import')}</Button> : undefined} />
          ) : (
            // The filters narrow a search; before one, they lead to the same documents in the list.
            <EmptyState
              icon={<Search size={18} strokeWidth={1.8} />}
              title={t('docs.empty.start')}
              action={type !== '' || attrs.service !== '' || attrs.environment !== '' ? <Link to={`/knowledge?${withParams(new URLSearchParams(), { tab: 'documents', type, service: attrs.service, environment: attrs.environment })}`} className={actionLink}>{t('docs.empty.browse')}</Link> : undefined}
            />
          )}
        </div>
      ) : search.isError && !search.data ? (
        <div className="rounded-[10px] border border-line bg-panel">
          <EmptyState tone="bad" title={search.error.message} action={<Button size="sm" onClick={() => search.refetch()}>{t('retry')}</Button>} />
        </div>
      ) : search.isPending ? (
        <div className="rounded-[10px] border border-line bg-panel">
          <RowsSkeleton />
        </div>
      ) : items.length === 0 ? (
        <div className="rounded-[10px] border border-line bg-panel">
          <EmptyState title={t('docs.empty.noResults', { q })} action={type !== '' || attrs.service !== '' || attrs.environment !== '' ? <Button onClick={() => updateParams({ type: '', service: '', environment: '', doc: '' })}>{t('docs.empty.clearType')}</Button> : undefined}>
            {first && !first.semantic.used && (first.semantic.reason === 'timeout' || first.semantic.reason === 'query_failed') && t(`docs.empty.semantic.${first.semantic.reason}`)}
          </EmptyState>
        </div>
      ) : (
        <div className="flex flex-col gap-4 md:min-h-0 md:flex-1 md:flex-row">
          <section ref={listRef} aria-label={t('docs.results')} className={`min-w-0 rounded-[10px] border border-line bg-panel md:min-h-0 md:max-h-full md:flex-[1_1_420px] md:self-start md:overflow-y-auto md:overscroll-contain ${search.isPlaceholderData ? 'opacity-60' : ''}`}>
            {items.map((hit, index) => (
              <ResultRow key={hit.document.id} hit={hit} selected={hit.document.id === selectedId} first={index === 0} to={`?${withParams(params, { doc: String(hit.document.id) })}`} />
            ))}
            {search.hasNextPage && first && (
              <button type="button" disabled={search.isFetchingNextPage} onClick={() => search.fetchNextPage()} className="motion-fast block w-full border-t border-panel-2 px-4 py-3 text-left text-[13px] font-semibold transition-colors hover:bg-panel-2 disabled:opacity-60">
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
    </PinnedPage>
  );
}

function ResultRow({ hit, selected, first, to }: { hit: SearchHit; selected: boolean; first: boolean; to: string }) {
  const { search } = useLocation();
  const { t } = useTranslation('knowledge');
  const date = useDateFormat();
  const [expanded, setExpanded] = useState(false);
  const { document } = hit;
  const onlyVector = (hit.via?.length ?? 0) > 0 && !hit.via.includes('keyword');
  const section = hit.section_body;
  const expandable = section && (section.chunks > 1 || section.content.length > hit.snippet.length);
  const chars = Array.from(section?.content ?? '');
  const sectionId = `knowledge-section-${document.id}-${hit.chunk.ordinal}`;
  const fullText = hitLink(hit);
  // heading_path is "A › B › heading"; the parents lead in, the heading keeps its highlights.
  const { heading, heading_path: headingPath = '' } = hit.chunk;
  const parents = heading && headingPath.endsWith(heading) ? headingPath.slice(0, -heading.length) : '';
  return (
    <div
      className={`motion-fast flex flex-col gap-1 px-4 py-3.5 text-fg no-underline transition-colors ${first ? '' : 'border-t border-panel-2'} ${selected ? 'bg-selected shadow-[inset_3px_0_0_var(--color-accent-fg)]' : 'hover:bg-panel-2/50'}`}
    >
      <div className="flex items-start gap-2">
        <Link to={to} aria-current={selected ? 'true' : undefined} className="flex min-w-0 flex-1 flex-col gap-1 text-fg no-underline [overflow-wrap:anywhere]">
          <span className="flex items-center gap-2 text-xs leading-[18px]">
            <TypeBadge type={document.type} strong={selected} />
            {needsReview(document) && <Badge tone="warn">{t('list.status.needsReview')}</Badge>}
            {onlyVector && <Badge tone="info">{t('docs.semantic.related')}</Badge>}
            <span className="text-muted">{[document.owner, t('updatedOn', { date: date.day(document.updated_at) })].filter(Boolean).join(' · ')}</span>
          </span>
          <span className="text-base font-semibold leading-6"><Highlighted text={document.title} ranges={hit.title_highlights} /></span>
          <span className="text-[13px] leading-5 text-muted"><Highlighted text={hit.snippet} ranges={hit.highlights} /></span>
        </Link>
        {expandable && (
          <IconButton label={t(expanded ? 'docs.collapseSection' : 'docs.expandSection')} aria-expanded={expanded} aria-controls={sectionId} onClick={() => setExpanded(open => !open)}>
            <ChevronRight size={14} aria-hidden className={`motion-base transition-transform ${expanded ? 'rotate-90' : ''}`} />
          </IconButton>
        )}
      </div>
      {section && expandable && (
        <Expand open={expanded} id={sectionId}>
          <div className="my-2 rounded-lg border border-line bg-panel-2/40 px-3 py-2.5 text-[13px] leading-[22px] text-muted">
            <p className="m-0 whitespace-pre-wrap break-words">
              {section.hit_end < chars.length || section.hit_start > 0 ? chars.slice(0, section.hit_start).join('') : null}
              {section.hit_start === 0 && section.hit_end >= chars.length
                ? chars.join('')
                : <mark className="rounded-[3px] bg-mark/40 text-inherit">{chars.slice(section.hit_start, section.hit_end).join('')}</mark>}
              {chars.slice(section.hit_end).join('')}
            </p>
            {section.truncated && <Link to={fullText} state={{ knowledgeSearch: search }} className="mt-2 inline-block text-accent-fg no-underline hover:underline">{t('docs.openOriginal')}</Link>}
          </div>
        </Expand>
      )}
        <span className="break-words font-mono text-xs leading-[18px] text-dim">
          <span className="break-all">{document.path}</span>
          <AttrTags doc={document} />
          {heading && <> · {parents}<Highlighted text={heading} ranges={hit.heading_highlights} /></>}
        </span>
      {hit.more_hits > 0 && <span className="text-xs text-dim">{t('docs.moreHits', { count: hit.more_hits })}</span>}
    </div>
  );
}

/** Documents one link away from the top hits; not results, so they open the document page instead of the preview. */
function Neighbors({ items }: { items: SearchNeighbor[] }) {
  const { search } = useLocation();
  const { t } = useTranslation('knowledge');
  return (
    <section aria-labelledby="docs-neighbors-title" className="border-t border-line">
      <h3 id="docs-neighbors-title" className="px-4 pb-1 pt-3 text-xs text-muted">{t('docs.neighbors.title')}</h3>
      <ul className="m-0 grid list-none grid-cols-[auto_minmax(0,1fr)] gap-x-2 p-0 pb-1.5">
        {items.map(item => (
          <li key={item.document.id} className={gridRow}>
            <Link to={`/knowledge/documents/${item.document.id}`} state={{ knowledgeSearch: search }} className={`${gridRow} motion-fast gap-y-0.5 px-4 py-2 text-fg no-underline transition-colors hover:bg-panel-2/50`}>
              <TagCell>
                <TypeBadge type={item.document.type} />
              </TagCell>
              <span className="min-w-0 truncate text-sm font-semibold">{item.document.title}</span>
              <span className="col-start-2 truncate text-xs text-dim">{t(item.direction === 'out' ? 'docs.neighbors.linkedFrom' : 'docs.neighbors.linksTo', { title: item.via_document.title })}</span>
            </Link>
          </li>
        ))}
      </ul>
    </section>
  );
}

/** The chosen document, scrolled to the passage that matched. */
function Preview({ id, hit, terms }: { id: number | null; hit: SearchHit | undefined; terms: string[] }) {
  const { search } = useLocation();
  const { t } = useTranslation('knowledge');
  const doc = useDocument(id);
  const date = useDateFormat();
  const scroller = useRef<HTMLDivElement>(null);
  const target = useMemo(
    () => (hit ? { section: hit.chunk.section, ordinal: hit.chunk.ordinal } : undefined),
    [hit?.chunk.section, hit?.chunk.ordinal],
  );
  const data = doc.data;

  let content;
  if (id === null) {
    content = <EmptyState title={t('docs.empty.pickOne')} />;
  } else if (doc.isError) {
    content = <EmptyState tone="bad" title={doc.error.message} action={<Button size="sm" onClick={() => doc.refetch()}>{t('retry')}</Button>} />;
  } else if (!data) {
    content = <RowsSkeleton />;
  } else {
    const fullText = hit && hit.document.id === data.id ? hitLink(hit) : documentLink(data.id);
    content = (
      <>
        <div className="flex shrink-0 flex-wrap items-center gap-2 px-4 pt-3.5">
          <h2 className="min-w-0 flex-[1_1_240px] text-base font-semibold leading-6 [overflow-wrap:anywhere]">{data.title}</h2>
          <Link to={fullText} state={{ knowledgeSearch: search }} className={actionLink}>{t('document.openFull')}</Link>
          <a href={fileUrl(data.id)} className={actionLink}>{t('document.downloadOriginal')}</a>
        </div>
        <p className="shrink-0 break-words border-b border-line px-4 pb-3 pt-1.5 text-xs leading-5 text-muted">
          {[data.owner && t('document.owner', { owner: data.owner }), t('updatedOn', { date: date.day(data.updated_at) })].filter(Boolean).join(' · ')} · <span className="break-all font-mono text-xs text-dim">{data.path}</span>
        </p>
        <div ref={scroller} key={data.id} className="ui-swap min-h-0 flex-1 overflow-y-auto overscroll-contain px-4 py-3">
          <DocumentBody doc={data} terms={terms} target={target} scroller={scroller} />
        </div>
      </>
    );
  }

  return (
    <article aria-label={t('docs.preview')} className="flex min-w-0 flex-col overflow-hidden rounded-[10px] border border-line bg-panel md:min-h-0 md:flex-[1.3_1_480px]">
      {content}
    </article>
  );
}

/** One small mark above the results: how the semantic route took part, with the reason or the coverage on hover. */
function SemanticStatus({ semantic }: { semantic: SearchSemantic }) {
  const { t } = useTranslation('knowledge');
  const reasonText = useReasonText();
  const used = semantic.used;
  const unreliable = semantic.unreliable === true;
  const lines: string[] = [];
  if (unreliable) {
    lines.push(reasonText('fingerprint_mismatch'));
  } else if (!used) {
    lines.push(reasonText(semantic.reason));
  } else if (semantic.state === 'partial' || semantic.state === 'building') {
    lines.push(t('docs.semantic.partialTip', { count: semantic.pending }));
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
