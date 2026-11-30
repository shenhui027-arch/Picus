import { Check, ChevronDown, ChevronUp, Copy, ExternalLink, RotateCcw, Search, Sparkles, X } from 'lucide-react';
import { useEffect, useId, useMemo, useRef, useState, type ReactNode } from 'react';
import { useTranslation } from 'react-i18next';
import { Link } from 'react-router';
import { copyToClipboard } from '../../lib/clipboard';
import { formatClock } from '../../lib/format';
import { Badge, Button, Drawer, Input, Spinner, buttonClass, toast, useKept, type Tone } from '../../ui';
import { cx } from '../../ui/cx';
import { useToolDisplayName } from '../assistant/toolDisplay';
import { useTimezone } from '../incidents/time';
import { formatSpan } from '../investigate/format';
import {
  extractPrimaryQuery,
  extractResultFacts,
  sourceLinkFor,
  stripStepHeader,
  supportingLines,
} from './sourceLink';
import { useTelemetryConfig } from '../telemetry/common';

/** What the drawer shows for one citation; the caller resolves the step (assistant or investigation). */
export interface EvidenceItem {
  ref: string; // the citation code shown on the chip, e.g. "E4"
  tool: string; // tool name; the drawer shows its display name
  args: unknown;
  at: string; // RFC 3339
  durationMs: number;
  status: string; // ok, error, denied ...
  summary: string;
  /** The full result when known; otherwise the drawer calls loadFull once on open. */
  result?: string;
  loadFull?: () => Promise<string>;
  /** Execution details when the result carries them (device, component version, exit code). */
  facts?: { label: string; value: string }[];
  /** The sentence the citation sits in, used to highlight supporting lines. */
  citedText?: string;
}

const statusTone: Record<string, Tone> = {
  ok: 'ok',
  error: 'bad',
  denied: 'neutral',
  running: 'info',
};

const PRIMARY_ARG_KEYS = new Set(['query', 'expr', 'logql', 'promql', 'traceql', 'sql', 'q', 'command', 'cmd']);

function asPlainObject(args: unknown): Record<string, unknown> | null {
  if (typeof args === 'string') {
    const trimmed = args.trim();
    if (!trimmed.startsWith('{')) return null;
    try {
      const parsed: unknown = JSON.parse(trimmed);
      return parsed && typeof parsed === 'object' && !Array.isArray(parsed)
        ? (parsed as Record<string, unknown>)
        : null;
    } catch {
      return null;
    }
  }
  if (args && typeof args === 'object' && !Array.isArray(args)) {
    return args as Record<string, unknown>;
  }
  return null;
}

function prettyJson(value: unknown): string {
  if (value === null || value === undefined) return '';
  if (typeof value === 'string') return value;
  try {
    return JSON.stringify(value, null, 2);
  } catch {
    return String(value);
  }
}

function formatDrawerDuration(ms: number): string {
  if (!Number.isFinite(ms) || ms <= 0) return '';
  if (ms < 1000) return `${Math.round(ms)} ms`;
  return formatSpan(ms);
}

interface FindMatch {
  lineIdx: number;
  start: number;
  end: number;
}

function renderHighlightedLine(
  line: string,
  matches: { start: number; end: number; globalIdx: number }[] | undefined,
  activeGlobalIdx: number,
): ReactNode {
  if (!matches || matches.length === 0) return line || ' ';
  const parts: ReactNode[] = [];
  let cursor = 0;
  for (const match of matches) {
    if (match.start > cursor) {
      parts.push(line.slice(cursor, match.start));
    }
    const isActive = match.globalIdx === activeGlobalIdx;
    parts.push(
      <mark
        key={`${match.start}-${match.globalIdx}`}
        className={cx(
          'rounded-xs px-0.5',
          isActive ? 'bg-accent text-on-accent ring-1 ring-accent-fg' : 'bg-mark text-fg',
        )}
      >
        {line.slice(match.start, match.end)}
      </mark>,
    );
    cursor = match.end;
  }
  if (cursor < line.length) {
    parts.push(line.slice(cursor));
  }
  return parts;
}

function CopyCodeButton({ text, label }: { text: string; label: string }) {
  const { t } = useTranslation('evidence', { useSuspense: false });
  const [copied, setCopied] = useState(false);
  const timerRef = useRef<number | undefined>(undefined);
  useEffect(() => () => window.clearTimeout(timerRef.current), []);

  const handleCopy = async () => {
    if (!text) return;
    if (!(await copyToClipboard(text))) {
      toast({ title: t('common:copyFailed'), tone: 'bad' });
      return;
    }
    setCopied(true);
    window.clearTimeout(timerRef.current);
    timerRef.current = window.setTimeout(() => setCopied(false), 1800);
  };

  return (
    <button
      type="button"
      onClick={handleCopy}
      aria-label={copied ? t('drawer.copied') : label}
      className="motion-fast inline-flex h-6 shrink-0 items-center gap-1 rounded border border-line bg-panel px-2 text-[11px] font-medium text-muted transition-colors hover:border-line-strong hover:text-fg"
    >
      {copied ? <Check size={12} className="text-ok" aria-hidden /> : <Copy size={12} aria-hidden />}
      <span>{copied ? t('drawer.copied') : t('drawer.copy')}</span>
    </button>
  );
}

/**
 * A right-side drawer: header (ref, tool display name, status, time, duration); "how it was
 * queried" (arguments, with the query or command in a code block and a copy button); facts;
 * the full result in a monospace viewer with supportingLines highlighted and a find box;
 * "open in console" from sourceLinkFor. Uses the existing ui Sheet/Drawer primitive and tokens.
 */
export function EvidenceDrawer({ item, onClose }: { item: EvidenceItem | null; onClose: () => void }): ReactNode {
  const { t } = useTranslation('evidence', { useSuspense: false });
  const toolDisplay = useToolDisplayName();
  const timezone = useTimezone();
  const shown = useKept(item);

  const currentKey = item ? `${item.ref}\0${item.tool}\0${item.at}` : null;
  const hasInlineResult = Boolean(item?.result && item.result !== '');
  const hasLoader = Boolean(item?.loadFull);
  const loadFullRef = useRef(item?.loadFull);
  loadFullRef.current = item?.loadFull;

  const [retrySeq, setRetrySeq] = useState(0);
  const [loaded, setLoaded] = useState<{
    key: string | null;
    loading: boolean;
    error: string | null;
    text: string | null;
  }>({ key: null, loading: false, error: null, text: null });

  const [findText, setFindText] = useState('');
  const [activeMatchIdx, setActiveMatchIdx] = useState(0);
  const [supportCursor, setSupportCursor] = useState(0);
  const viewerRef = useRef<HTMLDivElement>(null);

  // Reset find state when switching to a different citation.
  const [lastOpenKey, setLastOpenKey] = useState<string | null>(null);
  if (currentKey !== null && currentKey !== lastOpenKey) {
    setLastOpenKey(currentKey);
    if (findText !== '') setFindText('');
    if (activeMatchIdx !== 0) setActiveMatchIdx(0);
    if (supportCursor !== 0) setSupportCursor(0);
  }

  useEffect(() => {
    if (!currentKey || hasInlineResult || !hasLoader || !loadFullRef.current) return;
    let cancelled = false;
    setLoaded({ key: currentKey, loading: true, error: null, text: null });
    loadFullRef.current()
      .then(text => {
        if (!cancelled) {
          setLoaded({ key: currentKey, loading: false, error: null, text });
        }
      })
      .catch((error: unknown) => {
        if (!cancelled) {
          const message = error instanceof Error ? error.message : String(error);
          setLoaded({ key: currentKey, loading: false, error: message, text: null });
        }
      });
    return () => {
      cancelled = true;
    };
  }, [currentKey, hasInlineResult, hasLoader, retrySeq]);

  const activeLoaded = currentKey !== null && loaded.key === currentKey ? loaded : null;
  const effectiveRaw =
    shown?.result && shown.result !== ''
      ? shown.result
      : activeLoaded?.text ?? '';
  const isLoading = Boolean(currentKey && !hasInlineResult && activeLoaded?.loading);
  const loadError = currentKey && !hasInlineResult ? activeLoaded?.error ?? null : null;

  const displayResult = useMemo(() => stripStepHeader(effectiveRaw), [effectiveRaw]);
  const lines = useMemo(() => (displayResult ? displayResult.split(/\r?\n/) : []), [displayResult]);

  const supportSet = useMemo(
    () => (displayResult && shown?.citedText ? supportingLines(displayResult, shown.citedText) : new Set<number>()),
    [displayResult, shown?.citedText],
  );
  const supportIndices = useMemo(() => [...supportSet].sort((a, b) => a - b), [supportSet]);

  const { flatMatches, matchesByLine } = useMemo(() => {
    const query = findText.trim().toLowerCase();
    const flat: FindMatch[] = [];
    const byLine = new Map<number, { start: number; end: number; globalIdx: number }[]>();
    if (!query || lines.length === 0) {
      return { flatMatches: flat, matchesByLine: byLine };
    }
    for (let lineIdx = 0; lineIdx < lines.length; lineIdx += 1) {
      const lower = lines[lineIdx].toLowerCase();
      let from = 0;
      let hit = lower.indexOf(query, from);
      while (hit !== -1) {
        const globalIdx = flat.length;
        flat.push({ lineIdx, start: hit, end: hit + query.length });
        const list = byLine.get(lineIdx) ?? [];
        list.push({ start: hit, end: hit + query.length, globalIdx });
        byLine.set(lineIdx, list);
        from = hit + Math.max(1, query.length);
        hit = lower.indexOf(query, from);
      }
    }
    return { flatMatches: flat, matchesByLine: byLine };
  }, [findText, lines]);

  const clampedMatchIdx = flatMatches.length > 0 ? Math.min(activeMatchIdx, flatMatches.length - 1) : 0;

  const scrollToLine = (lineIdx: number) => {
    const container = viewerRef.current;
    if (!container) return;
    const target = container.querySelector<HTMLElement>(`[data-line="${lineIdx}"]`);
    if (!target) return;
    const reduced = window.matchMedia('(prefers-reduced-motion: reduce)').matches;
    target.scrollIntoView({ behavior: reduced ? 'auto' : 'smooth', block: 'center' });
  };

  useEffect(() => {
    if (flatMatches.length === 0) return;
    const match = flatMatches[clampedMatchIdx];
    if (match) scrollToLine(match.lineIdx);
  }, [clampedMatchIdx, flatMatches]);

  const stepMatch = (delta: number) => {
    if (flatMatches.length === 0) return;
    setActiveMatchIdx(prev => (prev + delta + flatMatches.length) % flatMatches.length);
  };

  const jumpToSupporting = () => {
    if (supportIndices.length === 0) return;
    const idx = supportIndices[supportCursor % supportIndices.length];
    setSupportCursor(c => (c + 1) % supportIndices.length);
    scrollToLine(idx);
  };

  const config = useTelemetryConfig();
  const serviceLabel = config.data?.loki_service_label ?? (config.isPending ? null : undefined);
  const primaryQuery = useMemo(
    () => (shown ? extractPrimaryQuery(shown.tool, shown.args, serviceLabel) : null),
    [shown, serviceLabel],
  );

  const argsObj = useMemo(() => (shown ? asPlainObject(shown.args) : null), [shown]);
  const extraArgEntries = useMemo(() => {
    if (!argsObj || !primaryQuery) return [];
    return Object.entries(argsObj).filter(([key, val]) => {
      if (PRIMARY_ARG_KEYS.has(key)) return false;
      return val !== undefined && val !== null && val !== '';
    });
  }, [argsObj, primaryQuery]);
  const fullArgsJson = useMemo(() => {
    if (!shown?.args) return '';
    if (argsObj && Object.keys(argsObj).length === 0) return '';
    return prettyJson(shown.args);
  }, [shown?.args, argsObj]);

  const mergedFacts = useMemo(() => {
    if (!shown) return [];
    const list: { label: string; value: string }[] = [];
    const seen = new Set<string>();
    for (const fact of shown.facts ?? []) {
      const label = fact.label.trim();
      const value = fact.value.trim();
      if (!label || !value || seen.has(label)) continue;
      seen.add(label);
      list.push({ label, value });
    }
    if (effectiveRaw) {
      for (const extracted of extractResultFacts(shown.tool, effectiveRaw)) {
        const label = t(`drawer.factLabels.${extracted.key}`);
        if (seen.has(label)) continue;
        seen.add(label);
        list.push({ label, value: extracted.value });
      }
    }
    return list;
  }, [shown, effectiveRaw, t]);

  const sourceLink = useMemo(
    () => (shown ? sourceLinkFor({ tool: shown.tool, args: shown.args, at: shown.at }, serviceLabel) : null),
    [shown, serviceLabel],
  );
  const sourceNoteId = useId();

  if (!shown) return null;

  const toolLabel = toolDisplay(shown.tool, false);
  const formattedAt = shown.at && !Number.isNaN(Date.parse(shown.at)) ? formatClock(shown.at, timezone, true) : '';
  const formattedDuration = formatDrawerDuration(shown.durationMs);
  const statusLabel = t(`status.${shown.status}`, { defaultValue: shown.status });

  return (
    <Drawer
      open={item !== null}
      onClose={onClose}
      width="w-[min(720px,100vw)]"
      title={
        <span className="flex flex-wrap items-center gap-2">
          <span className="inline-flex h-5 items-center rounded border border-accent-fg/40 bg-accent-soft/70 px-1.5 font-mono text-xs font-semibold text-accent-text">
            {shown.ref}
          </span>
          <span className="min-w-0 break-words">{toolLabel}</span>
          {toolLabel !== shown.tool && (
            <span className="font-mono text-xs font-normal text-dim">{shown.tool}</span>
          )}
        </span>
      }
      meta={
        <div className="flex flex-wrap items-center gap-x-2.5 gap-y-1 text-xs text-muted">
          <Badge tone={statusTone[shown.status] ?? 'neutral'}>{statusLabel}</Badge>
          {formattedAt && <span className="font-mono tabular-nums text-dim">{formattedAt}</span>}
          {formattedDuration && <span className="font-mono tabular-nums text-dim">· {formattedDuration}</span>}
        </div>
      }
      footer={
        sourceLink ? (
          <div className="flex w-full flex-wrap items-center justify-end gap-2">
            {sourceLink.approximate && (
              <div id={sourceNoteId} className="flex min-w-0 flex-wrap items-center gap-1.5">
                <Badge tone="warn">{t('drawer.approximateQuery')}</Badge>
                <span className="break-words text-xs text-muted">
                  {t('drawer.droppedConditions', { conditions: sourceLink.dropped.join(', ') })}
                </span>
              </div>
            )}
            <Link
              to={sourceLink.href}
              onClick={onClose}
              aria-describedby={sourceLink.approximate ? sourceNoteId : undefined}
              className={buttonClass({ variant: 'primary', size: 'sm' })}
            >
              <span>{t(`source.${sourceLink.labelKey}`)}</span>
              <ExternalLink size={13} aria-hidden />
            </Link>
          </div>
        ) : undefined
      }
    >
      <div className="flex flex-col gap-5 p-5">
        {(primaryQuery || fullArgsJson) && (
          <section className="flex flex-col gap-2">
            <h3 className="m-0 text-xs font-semibold uppercase tracking-wide text-dim">
              {t('drawer.howQueried')}
            </h3>
            {primaryQuery ? (
              <div className="overflow-hidden rounded-lg border border-line bg-code-bg">
                <div className="flex items-center justify-between gap-2 border-b border-line/80 bg-panel/70 px-3 py-1.5">
                  <span className="text-[11px] font-medium text-muted">
                    {t(primaryQuery.kind === 'command' ? 'drawer.command' : 'drawer.query')}
                  </span>
                  <CopyCodeButton
                    text={primaryQuery.text}
                    label={t(primaryQuery.kind === 'command' ? 'drawer.command' : 'drawer.query')}
                  />
                </div>
                <pre className="ui-scroll m-0 max-h-40 overflow-auto whitespace-pre-wrap break-all px-3 py-2.5 font-mono text-xs leading-[18px] text-code-fg">
                  {primaryQuery.text}
                </pre>
              </div>
            ) : (
              <div className="overflow-hidden rounded-lg border border-line bg-code-bg">
                <div className="flex items-center justify-between gap-2 border-b border-line/80 bg-panel/70 px-3 py-1.5">
                  <span className="text-[11px] font-medium text-muted">{t('drawer.arguments')}</span>
                  <CopyCodeButton text={fullArgsJson} label={t('drawer.arguments')} />
                </div>
                <pre className="ui-scroll m-0 max-h-44 overflow-auto whitespace-pre-wrap break-all px-3 py-2.5 font-mono text-xs leading-[18px] text-code-fg">
                  {fullArgsJson}
                </pre>
              </div>
            )}

            {extraArgEntries.length > 0 && (
              <div className="flex flex-wrap gap-1.5">
                {extraArgEntries.map(([key, val]) => {
                  const text = typeof val === 'string' || typeof val === 'number' || typeof val === 'boolean'
                    ? String(val)
                    : JSON.stringify(val);
                  return (
                    <span
                      key={key}
                      className="inline-flex max-w-full items-center gap-1.5 rounded-md border border-panel-2 bg-bg/60 px-2 py-0.5 text-[11px]"
                    >
                      <span className="shrink-0 text-dim">{key}</span>
                      <span className="truncate font-mono text-code-fg" title={text}>{text}</span>
                    </span>
                  );
                })}
              </div>
            )}
          </section>
        )}

        {mergedFacts.length > 0 && (
          <section className="flex flex-col gap-2">
            <h3 className="m-0 text-xs font-semibold uppercase tracking-wide text-dim">
              {t('drawer.facts')}
            </h3>
            <dl className="m-0 grid grid-cols-1 gap-x-4 gap-y-2 rounded-lg border border-panel-2 bg-bg/50 px-3.5 py-2.5 text-xs sm:grid-cols-2">
              {mergedFacts.map(fact => (
                <div key={fact.label} className="flex min-w-0 items-baseline justify-between gap-2">
                  <dt className="shrink-0 text-dim">{fact.label}</dt>
                  <dd className="m-0 min-w-0 truncate font-mono text-fg" title={fact.value}>
                    {fact.value}
                  </dd>
                </div>
              ))}
            </dl>
          </section>
        )}

        <section className="flex flex-col gap-2">
          <div className="flex flex-wrap items-center justify-between gap-2">
            <div className="flex flex-wrap items-center gap-2">
              <h3 className="m-0 text-xs font-semibold uppercase tracking-wide text-dim">
                {t('drawer.rawResult')}
              </h3>
              {lines.length > 0 && (
                <span className="font-mono text-[11px] tabular-nums text-dim">
                  {t('drawer.lineCount', { count: lines.length })}
                </span>
              )}
              {supportIndices.length > 0 && (
                <button
                  type="button"
                  onClick={jumpToSupporting}
                  title={t('drawer.jumpSupporting')}
                  className="motion-fast inline-flex items-center gap-1 rounded-full border border-accent-fg/40 bg-accent-soft/70 px-2 py-0.5 text-[11px] font-medium text-accent-text transition-colors hover:border-accent-fg hover:bg-accent-soft"
                >
                  <Sparkles size={11} aria-hidden />
                  <span>{t('drawer.supportingLines', { count: supportIndices.length })}</span>
                </button>
              )}
            </div>
            {displayResult && <CopyCodeButton text={displayResult} label={t('drawer.rawResult')} />}
          </div>

          {isLoading ? (
            <div role="status" className="flex items-center gap-2 rounded-lg border border-line bg-bg/50 px-3.5 py-4 text-xs text-muted">
              <Spinner />
              <span>{t('drawer.loading')}</span>
            </div>
          ) : loadError ? (
            <div role="alert" className="flex flex-wrap items-center justify-between gap-2 rounded-lg border border-bad-line bg-bad-soft/40 px-3.5 py-3 text-xs text-bad-text">
              <span className="min-w-0 flex-1 break-words">{t('drawer.loadFailed', { error: loadError })}</span>
              <Button size="sm" variant="secondary" onClick={() => setRetrySeq(n => n + 1)}>
                <RotateCcw size={12} aria-hidden />
                <span>{t('drawer.retry')}</span>
              </Button>
            </div>
          ) : !displayResult ? (
            <p className="m-0 rounded-lg border border-panel-2 bg-bg/40 px-3.5 py-3 text-xs text-dim">
              {t('drawer.emptyResult')}
            </p>
          ) : (
            <div className="flex flex-col gap-2">
              <div className="flex items-center gap-1.5">
                <div className="relative min-w-0 flex-1">
                  <Search size={13} aria-hidden className="pointer-events-none absolute left-2.5 top-1/2 -translate-y-1/2 text-dim" />
                  <Input
                    value={findText}
                    onChange={event => {
                      setFindText(event.target.value);
                      setActiveMatchIdx(0);
                    }}
                    onKeyDown={event => {
                      if (event.key === 'Enter') {
                        event.preventDefault();
                        stepMatch(event.shiftKey ? -1 : 1);
                      }
                    }}
                    placeholder={t('drawer.findPlaceholder')}
                    aria-label={t('drawer.findPlaceholder')}
                    className="h-8 pl-8 pr-8 font-mono text-xs"
                  />
                  {findText && (
                    <button
                      type="button"
                      onClick={() => {
                        setFindText('');
                        setActiveMatchIdx(0);
                      }}
                      aria-label={t('drawer.findClear')}
                      className="motion-fast absolute right-2 top-1/2 -translate-y-1/2 rounded p-0.5 text-dim transition-colors hover:text-fg"
                    >
                      <X size={13} aria-hidden />
                    </button>
                  )}
                </div>

                {findText.trim() !== '' && (
                  <div className="flex shrink-0 items-center gap-1">
                    <span className="min-w-[52px] text-center font-mono text-[11px] tabular-nums text-muted">
                      {flatMatches.length > 0
                        ? t('drawer.findCount', { current: clampedMatchIdx + 1, total: flatMatches.length })
                        : t('drawer.findNone')}
                    </span>
                    <button
                      type="button"
                      disabled={flatMatches.length === 0}
                      onClick={() => stepMatch(-1)}
                      aria-label={t('drawer.findPrev')}
                      className="motion-fast inline-flex size-7 items-center justify-center rounded-md border border-line bg-panel text-muted transition-colors hover:border-line-strong hover:text-fg disabled:cursor-not-allowed disabled:opacity-45"
                    >
                      <ChevronUp size={14} aria-hidden />
                    </button>
                    <button
                      type="button"
                      disabled={flatMatches.length === 0}
                      onClick={() => stepMatch(1)}
                      aria-label={t('drawer.findNext')}
                      className="motion-fast inline-flex size-7 items-center justify-center rounded-md border border-line bg-panel text-muted transition-colors hover:border-line-strong hover:text-fg disabled:cursor-not-allowed disabled:opacity-45"
                    >
                      <ChevronDown size={14} aria-hidden />
                    </button>
                  </div>
                )}
              </div>

              <div
                ref={viewerRef}
                className="ui-scroll max-h-[48vh] overflow-auto rounded-lg border border-line bg-code-bg py-1.5 font-mono text-xs leading-[19px] text-code-fg"
              >
                {lines.map((line, idx) => {
                  const isSupporting = supportSet.has(idx);
                  const lineMatches = matchesByLine.get(idx);
                  return (
                    <div
                      key={idx}
                      data-line={idx}
                      className={cx(
                        'flex items-start px-2',
                        isSupporting && 'border-l-2 border-l-accent-fg bg-accent-soft/55',
                      )}
                    >
                      <span
                        aria-hidden
                        className={cx(
                          'w-10 shrink-0 select-none pr-3 text-right text-[11px] tabular-nums',
                          isSupporting ? 'font-semibold text-accent-fg' : 'text-dim/70',
                        )}
                      >
                        {idx + 1}
                      </span>
                      <span className="min-w-0 flex-1 whitespace-pre-wrap break-all pr-2">
                        {renderHighlightedLine(line, lineMatches, clampedMatchIdx)}
                      </span>
                    </div>
                  );
                })}
              </div>
            </div>
          )}
        </section>
      </div>
    </Drawer>
  );
}
