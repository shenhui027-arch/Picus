import { ChevronLeft } from 'lucide-react';
import { useMemo, useState } from 'react';
import { useTranslation } from 'react-i18next';
import { Link } from 'react-router';
import { formatNumber } from '../../lib/format';
import { Button, InfoTip, Input } from '../../ui';
import { useDocumentSymbols, useSymbolLookup, type CodeSymbol, type DocumentDetail, type SymbolKind, type SymbolReference } from './api';
import { Mark } from './common';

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
function symbolLink(documentId: number, start: number, end: number, name: string) {
  const lines = end > start ? `${start}-${end}` : `${start}`;
  return `/knowledge/documents/${documentId}?lines=${lines}&symbol=${encodeURIComponent(name)}`;
}

function KindMark({ kind }: { kind: SymbolKind }) {
  const { t } = useTranslation('knowledge');
  return (
    <span title={t(`symbols.kind.${kind}`)} className="grid size-4 shrink-0 place-items-center rounded bg-panel-2 font-mono text-[10px] font-semibold leading-none text-accent-fg">
      {kindMark[kind]}
    </span>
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

const symbolPath = (s: CodeSymbol) => (s.container ? `${s.container} › ${s.name}` : s.name);

/**
 * The symbols in outline order: each under its container when the container is declared in the
 * file too (a Go method under its type, wherever the method sits), otherwise at the top.
 */
function outline(symbols: CodeSymbol[]) {
  const known = new Set(symbols.map(symbolPath));
  const children = new Map<string, CodeSymbol[]>();
  for (const s of symbols) {
    const parent = s.container && known.has(s.container) ? s.container : '';
    children.set(parent, [...(children.get(parent) ?? []), s]);
  }
  const out: { symbol: CodeSymbol; depth: number }[] = [];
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
function Outline({ doc, symbols }: { doc: DocumentDetail; symbols: CodeSymbol[] }) {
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
      {symbols.length > 8 && <Input value={filter} onChange={event => setFilter(event.target.value)} placeholder={t('symbols.filter')} aria-label={t('symbols.filter')} />}
      <ul className="m-0 flex list-none flex-col p-0">
        {shown.map(({ symbol: s, depth }) => (
          <li key={`${s.start_line}:${s.name}`}>
            <Link to={symbolLink(doc.id, s.start_line, s.end_line, s.name)} replace className={row} style={{ paddingLeft: 8 + depth * 14 }}>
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
  const { t } = useTranslation('knowledge');
  if (query.isPending) return <PaneSkeleton />;
  if (query.isError) {
    return (
      <div className="flex items-center gap-2 px-2 text-[13px] text-bad-text">
        <span className="min-w-0 flex-1">{query.error?.message}</span>
        <Button size="sm" onClick={() => query.refetch()}>{t('retry')}</Button>
      </div>
    );
  }
  return empty ? <p className="m-0 px-2 text-[13px] text-dim">{empty}</p> : null;
}

/** The files using a name, each with the lines that do, in the order the server returns them. */
function groupByFile(references: SymbolReference[]) {
  const files: { key: string; first: SymbolReference; lines: SymbolReference[] }[] = [];
  for (const ref of references) {
    const last = files[files.length - 1];
    if (last && last.first.document_id === ref.document_id) last.lines.push(ref);
    else files.push({ key: `${ref.document_id}`, first: ref, lines: [ref] });
  }
  return files;
}

/** One name: where it is declared and where it is used, in this source, each a link to the lines. */
function Lookup({ doc, name, onBack }: { doc: DocumentDetail; name: string; onBack: () => void }) {
  const { t } = useTranslation('knowledge');
  const { definitions, references } = useSymbolLookup(name, doc.repo_id);
  const files = useMemo(() => groupByFile(references.data?.items ?? []), [references.data]);
  const defs = definitions.data?.items ?? [];
  const refTotal = references.data?.total ?? 0;
  const refShown = references.data?.items.length ?? 0;
  return (
    <div key={name} className="ui-reveal flex flex-col gap-1">
      <div className="flex items-center gap-1">
        <button type="button" onClick={onBack} aria-label={t('symbols.back')} className="motion-fast grid size-7 shrink-0 place-items-center rounded-md text-dim transition-colors hover:bg-panel-2 hover:text-fg">
          <ChevronLeft size={16} aria-hidden />
        </button>
        <span className="min-w-0 flex-1 truncate font-mono text-sm font-semibold" title={name}>{name}</span>
        <InfoTip side="left">{t('symbols.byName')}</InfoTip>
      </div>

      <SectionTitle title={t('symbols.definitions')} count={definitions.data?.total} />
      {(definitions.data?.total ?? 0) > 1 && <p className="m-0 px-2 text-xs text-dim">{t('symbols.sameNameNote')}</p>}
      <LookupState query={definitions} empty={defs.length === 0 ? t('symbols.noDefinitions') : null} />
      <ul className="m-0 flex list-none flex-col p-0">
        {defs.map(def => (
          <li key={`${def.document_id}:${def.start_line}`}>
            <Link to={symbolLink(def.document_id, def.start_line, def.end_line, name)} className={`${row} flex-col items-stretch gap-0.5`}>
              <span className="flex min-w-0 items-center gap-2">
                <KindMark kind={def.kind} />
                <span className="min-w-0 flex-1 truncate text-left text-xs text-muted" dir="rtl" title={def.path}>
                  <bdi>{def.path}</bdi>
                </span>
                <span className="shrink-0 font-mono text-[11px] tabular-nums text-dim">L{def.start_line}</span>
              </span>
              <span className="truncate pl-6 font-mono text-xs text-code-fg">
                <IdentifierHighlighted text={def.signature} name={name} />
              </span>
            </Link>
          </li>
        ))}
      </ul>

      <SectionTitle title={t('symbols.references')} count={references.data?.total} />
      {refTotal > 0 && <p className="m-0 px-2 text-xs text-dim">{t('symbols.sameNameNote')}</p>}
      <LookupState query={references} empty={refTotal === 0 ? t('symbols.noReferences') : null} />
      <div className="flex flex-col gap-1.5">
        {files.map(file => (
          <div key={file.key} className="flex flex-col">
            <span className="truncate px-2 text-left text-xs text-muted" dir="rtl" title={file.first.path}>
              <bdi>{file.first.path}</bdi>
            </span>
            {file.lines.map(ref => (
              <Link key={ref.line} to={symbolLink(ref.document_id, ref.line, ref.line, name)} className={`${row} items-baseline py-0.5`}>
                <span className="w-9 shrink-0 text-right font-mono text-[11px] tabular-nums text-dim">{ref.line}</span>
                <span className="min-w-0 flex-1 truncate font-mono text-xs text-code-fg" title={ref.in || undefined}>
                  <IdentifierHighlighted text={ref.text} name={name} />
                </span>
              </Link>
            ))}
          </div>
        ))}
      </div>
      {refTotal > refShown && <p className="m-0 px-2 text-xs text-dim">{t('symbols.moreReferences', { count: refTotal - refShown })}</p>}
    </div>
  );
}

/**
 * The code navigation pane of a repository file, after GitHub's symbols pane: the file's
 * declarations, and for a chosen name (from the list or a click in the code) its definitions and
 * references in the same source. `symbol` lives in the URL so it stays open across files.
 */
export function SymbolsPane({ doc, symbol, onSymbol }: { doc: DocumentDetail; symbol: string | null; onSymbol: (name: string | null) => void }) {
  const symbols = useDocumentSymbols(doc.id);
  const items = symbols.data?.items ?? [];
  if (symbol === null && symbols.isSuccess && items.length === 0) return null;
  return (
    <aside className="flex min-w-0 flex-col gap-1.5 rounded-lg border border-line bg-panel p-2 lg:sticky lg:top-4 lg:max-h-[calc(100vh-2rem)] lg:overflow-y-auto">
      {symbol !== null ? (
        <Lookup doc={doc} name={symbol} onBack={() => onSymbol(null)} />
      ) : symbols.isPending ? (
        <PaneSkeleton />
      ) : symbols.isError ? (
        // A failed request is not a file without symbols: say so, with a retry.
        <LookupState query={symbols} empty={null} />
      ) : (
        <Outline doc={doc} symbols={items} />
      )}
    </aside>
  );
}
