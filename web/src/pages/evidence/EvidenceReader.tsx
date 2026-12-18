import { ChevronDown, ChevronUp, Search, TextSearch, WrapText, X } from 'lucide-react';
import { useDeferredValue, useEffect, useMemo, useRef, useState, type ReactNode } from 'react';
import { useTranslation } from 'react-i18next';
import { CopyButton, IconButton, Input, Pagination } from '../../ui';
import { cx } from '../../ui/cx';
import { escapeRegex, supportingLines } from './sourceLink';

const PAGE_SIZE = 64;

// Cumulative counts keep memory proportional to lines even for a very common one-character search.
export function indexMatches(lines: string[], query: string) {
  const counts = new Uint32Array(lines.length + 1);
  const pattern = new RegExp(escapeRegex(query), 'giu');
  for (let i = 0; i < lines.length; i++) {
    let hits = 0;
    while (query && pattern.test(lines[i])) hits++;
    counts[i + 1] = counts[i] + hits;
  }
  return counts;
}

export function lineOfMatch(counts: Uint32Array, index: number) {
  let low = 0;
  let high = counts.length - 1;
  while (low < high) {
    const middle = (low + high) >>> 1;
    if (counts[middle + 1] <= index) low = middle + 1;
    else high = middle;
  }
  return low;
}

function highlight(line: string, query: string, active: number) {
  const pattern = new RegExp(escapeRegex(query), 'giu');
  const nodes: ReactNode[] = [];
  let start = 0;
  // Limit secondary marks on dense lines, always keep the selected occurrence.
  for (let i = 0; i < 8 || i <= active; i++) {
    const hit = pattern.exec(line);
    if (!hit) break;
    if (i >= 8 && i !== active) continue;
    nodes.push(line.slice(start, hit.index));
    nodes.push(
      <mark key={hit.index} data-current={i === active || undefined}
        className={i === active ? 'bg-accent text-on-accent' : 'bg-mark text-fg'}>
        {hit[0]}
      </mark>,
    );
    start = pattern.lastIndex;
  }
  nodes.push(line.slice(start));
  return nodes;
}

/** Search the complete stored text, mounting only the current page. Copy uses the complete text, including its original line endings. */
export function EvidenceReader({ text, title, citedText, compact = false }: {
  text: string; title: string; citedText?: string; compact?: boolean;
}) {
  const { t } = useTranslation('evidence', { keyPrefix: 'drawer', useSuspense: false });
  const [find, setFind] = useState('');
  const query = useDeferredValue(find);
  const [match, setMatch] = useState(0);
  const [manualPage, setManualPage] = useState<number | null>(null);
  const [support, setSupport] = useState<number | null>(null);
  const [wrap, setWrap] = useState(true);
  const viewer = useRef<HTMLDivElement>(null);
  const lines = useMemo(() => text.split(/\r?\n/), [text]);
  const supports = useMemo(() => citedText ? supportingLines(lines, citedText) : new Set<number>(), [lines, citedText]);
  const supporting = useMemo(() => [...supports], [supports]);
  const counts = useMemo(() => query ? indexMatches(lines, query) : null, [lines, query]);
  const total = counts?.[lines.length] ?? 0;
  const current = Math.min(match, Math.max(0, total - 1));
  const selected = counts && total ? lineOfMatch(counts, current) : null;
  const target = support === null ? selected : supporting[support];
  const page = Math.min(manualPage ?? Math.floor((target ?? 0) / PAGE_SIZE) + 1, Math.ceil(lines.length / PAGE_SIZE));
  const first = (page - 1) * PAGE_SIZE;
  const canSearch = !compact || lines.length > 6 || text.length > 360;

  useEffect(() => {
    const box = viewer.current;
    if (!box) return;
    const node = manualPage === null && target != null
      ? box.querySelector<HTMLElement>(support === null ? '[data-current]' : '[data-support]')
      : null;
    if (!node) {
      box.scrollTop = box.scrollLeft = 0;
      return;
    }
    const bounds = node.getBoundingClientRect();
    const scroll = box.closest('.investigation-dialog-body') ?? box;
    const rect = box.getBoundingClientRect();
    scroll.scrollTop += bounds.top - scroll.getBoundingClientRect().top - scroll.clientHeight / 2 + Math.min(bounds.height, 20) / 2;
    box.scrollLeft += bounds.left - rect.left - box.clientWidth / 2;
  }, [current, query, target, manualPage, support, wrap]);

  const changeFind = (value: string) => {
    setFind(value);
    setSupport(null);
    setMatch(0);
    setManualPage(null);
  };
  const move = (delta: number) => {
    if (!counts || !total || find !== query) return;
    const next = manualPage === null ? current + delta
      : delta > 0 ? counts[first] : counts[Math.min(first + PAGE_SIZE, lines.length)] - 1;
    setManualPage(null);
    setSupport(null);
    setMatch((next + total) % total);
  };

  return (
    <section aria-label={title} className="min-w-0">
      <div className="evidence-controls">
        <div className="mb-1 flex flex-wrap items-center gap-x-2 gap-y-1 text-xs text-muted">
          <span className="font-medium text-fg">{title}</span>
          {canSearch && <span className="tabular-nums">{t('lineCount', { count: lines.length })}</span>}
          {supporting.length > 0 && (
            <button type="button" title={t('jumpSupporting')}
              onClick={() => { setManualPage(null); setSupport(n => ((n ?? -1) + 1) % supporting.length); }}
              className="inline-flex min-h-7 items-center gap-1 rounded text-accent-fg hover:underline">
              <TextSearch size={14} aria-hidden />
              {t('supportingLines', { count: supporting.length })}
            </button>
          )}
          <div className="ml-auto flex items-center gap-1">
            <IconButton label={t('wrap')} aria-pressed={wrap} onClick={() => setWrap(value => !value)}
              className="aria-pressed:bg-accent-soft aria-pressed:text-accent-text"><WrapText size={14} aria-hidden /></IconButton>
            <CopyButton text={text} label={t('copyText', { title })} showText={false} />
          </div>
        </div>
        {canSearch && (
          <div className="mb-2 flex flex-wrap items-center gap-1">
            <div className="relative min-w-0 flex-[1_1_130px]">
              <Search size={14} aria-hidden className="pointer-events-none absolute left-2 top-1/2 -translate-y-1/2 text-dim" />
              <Input value={find} onChange={event => changeFind(event.target.value)} size="sm"
                onKeyDown={event => {
                  if (event.key === 'Enter' && !event.nativeEvent.isComposing) {
                    event.preventDefault();
                    move(event.shiftKey ? -1 : 1);
                  }
                }}
                placeholder={t('findPlaceholder')} aria-label={t('findPlaceholder')} className="w-full !px-8" />
              {find && <IconButton label={t('findClear')} onClick={() => changeFind('')}
                className="absolute right-0.5 top-1/2 -translate-y-1/2"><X size={14} aria-hidden /></IconButton>}
            </div>
            {find && (
              <div className="ml-auto flex shrink-0 items-center gap-0.5">
                <span role="status" className="px-1 text-xs tabular-nums text-muted">
                  {query !== find ? '…' : total ? t('findCount', { current: current + 1, total }) : t('findNone')}
                </span>
                <IconButton label={t('findPrev')} disabled={!total || find !== query} onClick={() => move(-1)}><ChevronUp size={14} aria-hidden /></IconButton>
                <IconButton label={t('findNext')} disabled={!total || find !== query} onClick={() => move(1)}><ChevronDown size={14} aria-hidden /></IconButton>
              </div>
            )}
          </div>
        )}
      </div>
      <div className="overflow-hidden rounded-lg border border-line">
        <div ref={viewer} role="region" tabIndex={0} aria-label={title}
          className={cx('evidence-reader ui-scroll overflow-auto bg-code-bg py-1.5 font-mono text-xs leading-5 text-code-fg focus-visible:outline-offset-[-2px]',
            compact ? 'max-h-60' : 'max-h-[48dvh]')}>
          {lines.slice(first, first + PAGE_SIZE).map((line, offset) => {
            const index = first + offset;
            const related = supports.has(index);
            return (
              <div key={index} data-line={index} data-support={support !== null && target === index || undefined}
                className={cx('flex items-start px-2', !wrap && 'w-max min-w-full', related && 'bg-accent-soft/60')}>
                {(canSearch || lines.length > 1) && (
                  <span aria-hidden className={cx('shrink-0 select-none pr-3 text-right text-[11px] tabular-nums',
                    related ? 'font-semibold text-accent-fg' : 'text-muted')}
                    style={{ minWidth: (String(lines.length).length + 2) + 'ch' }}>{index + 1}</span>
                )}
                <span className={wrap ? 'min-w-0 whitespace-pre-wrap [overflow-wrap:anywhere]' : 'whitespace-pre'}>
                  {counts && counts[index + 1] > counts[index]
                    ? highlight(line, query, selected === index ? current - counts[index] : -1) : line || ' '}
                </span>
              </div>
            );
          })}
        </div>
        {lines.length > PAGE_SIZE && (
          <Pagination page={page} total={lines.length} pageSize={PAGE_SIZE} jump onPage={setManualPage} />
        )}
      </div>
    </section>
  );
}
