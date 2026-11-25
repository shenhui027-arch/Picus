import { CaseSensitive, ChevronDown, ChevronUp, Regex, X } from 'lucide-react';
import { useEffect, useRef, useState } from 'react';
import { useTranslation } from 'react-i18next';
import { formatNumber } from '../../../lib/format';
import { cx } from '../../../ui/cx';
import { BarButton } from './bits';

export interface SearchTarget {
  find(term: string, options: { caseSensitive: boolean; regex: boolean }, backwards?: boolean): boolean;
  onSearchResults(listener: (result: { resultIndex: number; resultCount: number }) => void): { dispose(): void };
  clearSearch(): void;
}

/** Find in the focused pane's scrollback. Enter / Shift+Enter step through hits, Esc closes. */
export function FindBar({ pane, focusKey, seed, ns = 'terminalWorkspace', className, onClose }: {
  pane: SearchTarget | undefined;
  focusKey: number;
  seed?: { text: string; key: number } | null;
  ns?: 'terminalWorkspace' | 'terminal';
  className?: string;
  onClose: () => void;
}) {
  const { t } = useTranslation(ns);
  const input = useRef<HTMLInputElement>(null);
  const [query, setQuery] = useState('');
  const [caseSensitive, setCaseSensitive] = useState(false);
  const [regex, setRegex] = useState(false);
  const [result, setResult] = useState<{ index: number; count: number } | null>(null);
  const [miss, setMiss] = useState(false);

  // Each find command takes the keyboard; moving to another pane leaves it there.
  useEffect(() => {
    input.current?.focus();
    input.current?.select();
  }, [focusKey]);

  useEffect(() => {
    if (!seed) return;
    setQuery(seed.text);
    requestAnimationFrame(() => {
      input.current?.focus();
      input.current?.select();
    });
  }, [seed]);

  useEffect(() => {
    if (!pane) return;
    const subscription = pane.onSearchResults(({ resultIndex, resultCount }) => setResult({ index: resultIndex, count: resultCount }));
    return () => {
      subscription.dispose();
      pane.clearSearch();
    };
  }, [pane]);

  // Typing searches as it goes, from the current position.
  useEffect(() => {
    if (!pane) return;
    if (!query) {
      pane.clearSearch();
      setResult(null);
      setMiss(false);
      return;
    }
    // A search that runs reports its count right away; one that cannot (an unfinished expression) leaves none.
    setResult(null);
    setMiss(!pane.find(query, { caseSensitive, regex }));
  }, [pane, query, caseSensitive, regex]);

  const step = (backwards: boolean) => {
    if (!pane || !query) return;
    setMiss(!pane.find(query, { caseSensitive, regex }, backwards));
  };

  const count = result && query
    ? result.count === 0 ? t('find.none') : result.index >= 0 ? `${formatNumber(result.index + 1)}/${formatNumber(result.count)}` : formatNumber(result.count)
    : '';

  return (
    <div
      role="search"
      className={cx('ui-reveal absolute right-3 top-8 z-30 flex h-9 items-center gap-0.5 rounded-lg border border-line-strong bg-panel pl-2 pr-1 shadow-xl shadow-black/50', className)}
      onKeyDown={event => {
        if (event.key === 'Escape') { event.preventDefault(); onClose(); }
      }}
    >
      <input
        ref={input}
        value={query}
        onChange={event => setQuery(event.target.value)}
        onKeyDown={event => {
          if (event.key === 'Enter') { event.preventDefault(); step(event.shiftKey); }
        }}
        aria-label={t('find.label')}
        placeholder={t('find.placeholder')}
        spellCheck={false}
        data-quiet-focus
        className={cx('h-7 w-48 bg-transparent font-mono text-xs text-fg outline-none placeholder:font-sans placeholder:text-dim', miss && query && 'text-bad-text')}
      />
      <span aria-live="polite" className="min-w-10 px-1 text-right text-[11px] tabular-nums text-dim">{count}</span>
      <BarButton label={t('find.case')} active={caseSensitive} onClick={() => setCaseSensitive(value => !value)}><CaseSensitive size={15} aria-hidden /></BarButton>
      <BarButton label={t('find.regex')} active={regex} onClick={() => setRegex(value => !value)}><Regex size={14} aria-hidden /></BarButton>
      <span aria-hidden className="mx-0.5 h-4 w-px bg-line" />
      <BarButton label={t('find.previous')} disabled={!query} onClick={() => step(true)}><ChevronUp size={15} aria-hidden /></BarButton>
      <BarButton label={t('find.next')} disabled={!query} onClick={() => step(false)}><ChevronDown size={15} aria-hidden /></BarButton>
      <BarButton label={t('find.close')} onClick={onClose}><X size={14} aria-hidden /></BarButton>
    </div>
  );
}
