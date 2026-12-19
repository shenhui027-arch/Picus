import { ChevronLeft } from 'lucide-react';
import { useMemo, useState } from 'react';
import { useTranslation } from 'react-i18next';
import { Link } from 'react-router';
import { ApiError } from '../../lib/api';
import { formatNumber } from '../../lib/format';
import { BlockError, IconButton, InfoTip, SearchBox, Tooltip } from '../../ui';
import { codeLink, useFileSymbols, useGraphLookup, type GraphSymbol, type SymbolKind } from './api';
import { Mark, RepoReason } from './common';

/** A character that can continue an identifier: letters and digits of any script, combining marks, `_` and `$`. */
const identChar = '[\\p{L}\\p{N}\\p{M}\\p{Pc}$]';

/** `text` with each occurrence of the identifier `name` marked: whole identifiers only, case as written. */
function IdentifierHighlighted({ text, name }: { text: string; name: string }) {
  const pieces = useMemo(() => {
    const pattern = new RegExp(`(?<!${identChar})${name.replace(/[.*+?^${}()|[\]\\]/g, '\\$&')}(?!${identChar})`, 'gu');
    const out: { text: string; hit: boolean }[] = [];
    let cursor = 0;
    for (const match of text.matchAll(pattern)) {
      if (match.index > cursor) out.push({ text: text.slice(cursor, match.index), hit: false });
      out.push({ text: match[0], hit: true });
      cursor = match.index + match[0].length;
    }
    if (cursor < text.length) out.push({ text: text.slice(cursor), hit: false });
    return out;
  }, [text, name]);
  return <>{pieces.map((piece, index) => (piece.hit ? <Mark key={index}>{piece.text}</Mark> : piece.text))}</>;
}

const kindMark: Record<SymbolKind, string> = { function: 'f', method: 'm', class: 'C', interface: 'I', struct: 'S', type: 'T', enum: 'E', const: 'K', var: 'v' };

/** Where a symbol's lines are, keeping the symbol open in the pane. */
function symbolLink(at: CodeAt, path: string, start: number, end: number, name: string) {
  return `${codeLink(at.repo, at.rev || at.commit, path, start, end)}&symbol=${encodeURIComponent(name)}`;
}

/**
 * The file a pane is about: a source, the commit it was read at (what the graph is asked about), a
 * path, and the page's rev as written (a tag stays a tag in the links; '' takes the commit).
 */
interface CodeAt {
  repo: number;
  commit: string;
  rev: string;
  path: string;
}

function KindMark({ kind }: { kind: SymbolKind }) {
  const { t } = useTranslation('knowledge');
  return (
    <Tooltip content={t(`symbols.kind.${kind}`)}>
      <span className="grid size-4 shrink-0 place-items-center rounded bg-panel-2 font-mono text-[10px] font-semibold leading-none text-accent-fg">
        {kindMark[kind]}
      </span>
    </Tooltip>
  );
}

const row = 'motion-fast flex min-w-0 items-center gap-2 rounded-md px-2 py-1 text-[13px] text-fg no-underline transition-colors hover:bg-panel-2';

function PaneSkeleton() {
  return (
    <div className="flex flex-col gap-2 px-2 py-1" aria-hidden>
      {[70, 55, 80, 45].map(width => <div key={width} className="ui-skeleton h-4 rounded" style={{ width: `${width}%` }} />)}
    </div>
  );
}

const symbolPath = (s: GraphSymbol) => (s.container ? `${s.container} › ${s.name}` : s.name);

/**
 * The symbols in outline order: each under its container when the container is declared in the
 * file too (a Go method under its type, wherever the method sits), otherwise at the top.
 */
function outline(symbols: GraphSymbol[]) {
  const known = new Set(symbols.map(symbolPath));
  const children = new Map<string, GraphSymbol[]>();
  for (const s of symbols) {
    const parent = s.container && known.has(s.container) ? s.container : '';
    children.set(parent, [...(children.get(parent) ?? []), s]);
  }
  const out: { symbol: GraphSymbol; depth: number }[] = [];
  const seen = new Set<string>();
  const visit = (parent: string, depth: number) => {
    if (seen.has(parent)) return;
    seen.add(parent);
    for (const symbol of children.get(parent) ?? []) {
      out.push({ symbol, depth });
      visit(symbolPath(symbol), depth + 1);
    }
  };
  visit('', 0);
  return out;
}

/** The declarations of the file, nested by their container, with a filter. */
function Outline({ at, symbols }: { at: CodeAt; symbols: GraphSymbol[] }) {
  const { t } = useTranslation('knowledge');
  const [filter, setFilter] = useState('');
  const shown = useMemo(() => {
    const needle = filter.trim().toLowerCase();
    return needle ? symbols.filter(s => s.name.toLowerCase().includes(needle)).map(symbol => ({ symbol, depth: 0 })) : outline(symbols);
  }, [symbols, filter]);
  return (
    <>
      <div className="flex items-center justify-between gap-2 px-2">
        <h2 className="m-0 text-sm font-semibold">{t('symbols.title')}</h2>
        <span className="text-xs tabular-nums text-dim">{formatNumber(symbols.length)}</span>
      </div>
      {symbols.length > 8 && <SearchBox value={filter} onChange={setFilter} label={t('symbols.filter')} placeholder={t('symbols.filter')} />}
      <ul className="m-0 flex list-none flex-col p-0">
        {shown.map(({ symbol: s, depth }) => (
          <li key={`${s.start_line}:${s.name}`}>
            <Link to={symbolLink(at, at.path, s.start_line, s.end_line, s.name)} replace className={row} style={{ paddingLeft: 8 + depth * 14 }}>
              <KindMark kind={s.kind} />
              <span className="truncate font-mono text-xs">
                {depth === 0 && s.container && <span className="text-dim">{s.container} › </span>}
                {s.name}
              </span>
            </Link>
          </li>
        ))}
      </ul>
      {shown.length === 0 && <p className="m-0 px-2 text-[13px] text-dim">{t('symbols.noMatch')}</p>}
    </>
  );
}

function SectionTitle({ title, count }: { title: string; count?: number }) {
  return (
    <h3 className="m-0 mt-2 flex items-center justify-between px-2 text-xs font-semibold uppercase tracking-wide text-muted">
      {title}
      {count !== undefined && <span className="tabular-nums text-dim">{formatNumber(count)}</span>}
    </h3>
  );
}

/** What a lookup is still doing, or why it failed, in one line with a retry. */
function LookupState({ query, empty }: { query: { isPending: boolean; isError: boolean; error: Error | null; refetch: () => void }; empty: string | null }) {
  if (query.isPending) return <PaneSkeleton />;
  // A version without a code graph is ordinary (any commit but the source's code version): a fact, not a failure.
  if (query.error instanceof ApiError && (query.error.code === 'knowledge.graph_not_built' || query.error.code === 'knowledge.graph_stale')) {
    return <p className="m-0 px-2 text-[13px] text-dim">{query.error.message}</p>;
  }
  if (query.isError) {
    return <BlockError message={query.error?.message ?? ''} onRetry={() => query.refetch()} className="mx-2" />;
  }
  return empty ? <p className="m-0 px-2 text-[13px] text-dim">{empty}</p> : null;
}

/** One name: where it is declared and where it occurs, in the code graph of this commit, each a link to the lines. */
function Lookup({ at, name, onBack }: { at: CodeAt; name: string; onBack: () => void }) {
  const { t } = useTranslation('knowledge');
  const { definitions, references } = useGraphLookup(at.repo, at.commit, name);
  const defs = definitions.data?.definitions ?? [];
  const files = references.data?.references ?? [];
  const refCount = files.reduce((sum, file) => sum + file.lines.length, 0);
  // The lines come from the Git server; when it could not be read, the places are still listed.
  const sourceError = definitions.data?.source_error || references.data?.source_error;
  return (
    <div key={name} className="ui-reveal flex flex-col gap-1">
      <div className="flex items-center gap-1">
        <IconButton label={t('symbols.back')} onClick={onBack}>
          <ChevronLeft size={16} aria-hidden />
        </IconButton>
        <Tooltip content={name}><span tabIndex={0} className="min-w-0 flex-1 truncate rounded-sm font-mono text-sm font-semibold">{name}</span></Tooltip>
        <InfoTip side="left">{t('symbols.byName')}</InfoTip>
      </div>
      {sourceError && <p className="m-0 px-2 text-xs text-warn"><RepoReason code={sourceError} /></p>}

      <SectionTitle title={t('symbols.definitions')} count={definitions.data ? defs.length : undefined} />
      {defs.length > 1 && <p className="m-0 px-2 text-xs text-dim">{t('symbols.sameNameNote')}</p>}
      <LookupState query={definitions} empty={definitions.isSuccess && defs.length === 0 ? t('symbols.noDefinitions') : null} />
      <ul className="m-0 flex list-none flex-col p-0">
        {defs.map(def => (
          <li key={`${def.path}:${def.start_line}`}>
            <Link to={symbolLink(at, def.path, def.start_line, def.end_line, name)} className={`${row} flex-col items-stretch gap-0.5`}>
              <span className="flex min-w-0 items-center gap-2">
                <KindMark kind={def.kind} />
                <Tooltip content={def.path}>
                  <span className="min-w-0 flex-1 truncate text-left text-xs text-muted" dir="rtl">
                    <bdi>{def.path}</bdi>
                  </span>
                </Tooltip>
                <span className="shrink-0 font-mono text-[11px] tabular-nums text-dim">L{def.start_line}</span>
              </span>
              {def.signature && (
                <span className="truncate pl-6 font-mono text-xs text-code-fg">
                  <IdentifierHighlighted text={def.signature} name={name} />
                </span>
              )}
            </Link>
          </li>
        ))}
      </ul>
      {definitions.data?.truncated && <p className="m-0 px-2 text-xs text-dim">{t('symbols.moreReferences')}</p>}

      <SectionTitle title={t('symbols.references')} count={references.data ? refCount : undefined} />
      {refCount > 0 && <p className="m-0 px-2 text-xs text-dim">{t('symbols.sameNameNote')}</p>}
      <LookupState query={references} empty={references.isSuccess && refCount === 0 ? t('symbols.noReferences') : null} />
      <div className="flex flex-col gap-1.5">
        {files.map(file => (
          <div key={file.path} className="flex flex-col">
            <Tooltip content={file.path}>
              <span tabIndex={0} className="truncate rounded-sm px-2 text-left text-xs text-muted" dir="rtl">
                <bdi>{file.path}</bdi>
              </span>
            </Tooltip>
            {file.lines.map(ref => (
              <Link key={ref.line} to={symbolLink(at, file.path, ref.line, ref.line, name)} className={`${row} items-baseline py-0.5`}>
                <span className="w-9 shrink-0 text-right font-mono text-[11px] tabular-nums text-dim">{ref.line}</span>
                <Tooltip content={ref.symbol} disabled={!ref.symbol}>
                  <span className="min-w-0 flex-1 truncate font-mono text-xs text-code-fg">
                    {ref.text ? <IdentifierHighlighted text={ref.text} name={name} /> : <span className="text-dim">{ref.symbol}</span>}
                  </span>
                </Tooltip>
              </Link>
            ))}
          </div>
        ))}
      </div>
      {references.data?.truncated && <p className="m-0 px-2 text-xs text-dim">{t('symbols.moreReferences')}</p>}
    </div>
  );
}

/**
 * The code navigation pane of a file at a commit, after GitHub's symbols pane: the file's
 * declarations in the code graph, and for a chosen name (from the list or a click in the code) its
 * definitions and occurrences in the same source. `symbol` lives in the URL, so following one of
 * its definitions or occurrences keeps it open. A commit without a graph says so instead of an outline.
 */
export function SymbolsPane({ at, symbol, onSymbol }: { at: CodeAt; symbol: string | null; onSymbol: (name: string | null) => void }) {
  const symbols = useFileSymbols(at.repo, at.commit, at.path);
  const items = symbols.data?.symbols ?? [];
  const noGraph = symbols.error instanceof ApiError && (symbols.error.code === 'knowledge.graph_not_built' || symbols.error.code === 'knowledge.graph_stale');
  if (symbol === null && ((symbols.isSuccess && items.length === 0) || noGraph)) return null;
  return (
    <aside className="flex min-w-0 flex-col gap-1.5 rounded-lg border border-line bg-panel p-2 lg:max-h-full lg:overflow-y-auto lg:overscroll-contain">
      {symbol !== null ? (
        <Lookup at={at} name={symbol} onBack={() => onSymbol(null)} />
      ) : symbols.isPending ? (
        <PaneSkeleton />
      ) : symbols.isError ? (
        // A failed request (or a commit without a graph) is not a file without symbols: say so.
        <LookupState query={symbols} empty={null} />
      ) : (
        // Another file starts with an empty filter: its list may be too short to show the box.
        <Outline key={`${at.commit}:${at.path}`} at={at} symbols={items} />
      )}
    </aside>
  );
}
