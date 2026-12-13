import { ChevronDown, ChevronRight } from 'lucide-react';
import { createContext, useContext, useEffect, useId, useLayoutEffect, useRef, useState, type ReactNode, type RefObject } from 'react';
import { useTranslation } from 'react-i18next';
import { Link } from 'react-router';
import { Expand, Popover, PopoverContent, PopoverTrigger, Tooltip } from '../../../ui';
import { cx } from '../../../ui/cx';
import { formatMetricValue, parseSafeInlineMarkdown, sliceByUtf8Bytes } from '../format';
import { useEvidenceFinding, useEvidenceToolLabel } from '../labels';
import type { EvidenceRowData, Interpolation, PanelExportMeta, SnapshotSource, TimelineEvent } from '../types';
import type { PrerenderedChart } from './chart/ssrChart';

export interface RefSourceMeta {
  kind: string;
  finding?: string;
  state?: string;
  inspect?: (origin?: HTMLElement) => void;
  openRecord?: () => void;
  chart?: { key: string; title: string; open: () => void };
  summaryOnly?: boolean;
  evidence?: EvidenceRowData;
  meta?: SnapshotSource['meta'];
}

export interface TimelineLink {
  id: number;
  chartKeys: string[];
  showChart: () => void;
  showEvent: (key: string) => void;
}

export interface PageRenderContextValue {
  sources: Map<string, RefSourceMeta>;
  refIndexMap?: Map<string, number>;
  investigation?: boolean;
  period?: { start: string; end: string };
  timezone?: string;
  onInspectRef?: (ref: string) => void;
  highlightedEvidence?: { row: EvidenceRowData };
  citation?: { row: EvidenceRowData; origin: HTMLElement };
  eventLinks?: Map<TimelineEvent, TimelineLink>;
  selectedEvent?: TimelineEvent;
  staticMode?: boolean;
  reading?: boolean;
  exportTheme?: 'light' | 'dark';
  prerenderedCharts?: Map<string, PrerenderedChart>;
  exportMeta?: PanelExportMeta;
}

export const PageRenderContext = createContext<PageRenderContextValue>({
  sources: new Map(),
});

export function usePageRenderContext(): PageRenderContextValue {
  return useContext(PageRenderContext);
}

/** Renders text with backend-resolved numeric interpolations highlighted with tabular numerals. */
export function InterpolatedText({
  text,
  interpolations,
  at,
}: {
  text: string;
  interpolations?: Interpolation[];
  at?: string;
}) {
  const { t } = useTranslation('reports');
  const { staticMode, reading } = usePageRenderContext();
  const segments = sliceByUtf8Bytes(text, interpolations, at);
  if (segments.length === 0) return null;

  return (
    <>
      {segments.map((segment, index) => {
        if (!segment.interpolation) {
          return <span key={index}>{segment.text}</span>;
        }
        const meta = segment.interpolation;
        const tip = `${meta.ref} · ${meta.pick} = ${formatMetricValue(meta.value, meta.unit)}`;
        const valueNode = (
          <span
            tabIndex={staticMode || reading ? undefined : 0}
            aria-label={t('blocks.interpolatedValue', { value: segment.text })}
            className="mx-0.5 inline-block rounded bg-panel-2/85 px-1 py-px font-semibold tabular-nums lining-nums text-fg outline-offset-2"
          >
            {segment.text}
          </span>
        );
        if (staticMode || reading) {
          return <span key={index}>{valueNode}</span>;
        }
        return (
          <Tooltip key={index} content={<span className="font-mono text-[11px]">{tip}</span>}>
            {valueNode}
          </Tooltip>
        );
      })}
    </>
  );
}

/** A snapshot source can outlive the corresponding evidence, including on the incident page. */
export function referenceAction(ref: string, meta?: RefSourceMeta, onInspectRef?: (ref: string) => void, origin?: RefObject<HTMLElement | null>) {
  if (onInspectRef && (meta?.evidence || meta?.finding !== undefined)) return () => onInspectRef(ref);
  const inspect = meta?.inspect;
  return inspect && (() => inspect(origin?.current ?? undefined));
}

/** Keep a single reading target per citation group, including on narrow screens. */
export function RefChips({
  refs,
  sourceRow = false,
  direct = false,
  compact = false,
  className,
}: {
  refs?: string[] | null;
  sourceRow?: boolean;
  direct?: boolean;
  compact?: boolean;
  className?: string;
}) {
  const { t } = useTranslation('reports');
  const { sources, refIndexMap, onInspectRef, staticMode, investigation, reading } = usePageRenderContext();
  const formatFinding = useEvidenceFinding();
  const toolLabel = useEvidenceToolLabel();
  const [open, setOpen] = useState(false);
  const trigger = useRef<HTMLButtonElement>(null);
  const selection = useRef<(() => void) | undefined>(undefined);
  if (!refs?.length || staticMode) return null;
  const unique = [...new Set(refs.filter(ref => ref && !ref.startsWith('workflow_step:')))];
  if (!unique.length) return null;

  const inspectLabel = t(sourceRow ? 'blocks.openRecord' : 'blocks.clickToInspectRef');
  const actionFor = (ref: string) => sourceRow ? sources.get(ref)?.openRecord
    : referenceAction(ref, sources.get(ref), onInspectRef, trigger);
  const inline = investigation && !sourceRow && !direct && !onInspectRef && unique.some(ref => sources.get(ref)?.evidence);
  const first = unique[0];
  const index = refIndexMap ? refIndexMap.get(first) : /^(?:m\d+:)?E(\d+)$/.exec(first)?.[1];
  const single = unique.length === 1;
  const label = single
    ? index ? t('blocks.refIndex', { index }) : t('blocks.reference')
    : t('blocks.refCount', { count: unique.length });
  const caption = compact && single && index ? `[${index}]` : label;
  const triggerClass = cx(
    'motion-fast inline-flex min-h-6 cursor-pointer items-center gap-0.5 whitespace-nowrap rounded px-1.5 align-baseline text-[12px] font-medium leading-4 tabular-nums transition-colors hover:bg-selected focus-visible:outline-2 focus-visible:outline-accent-fg data-[state=open]:bg-selected pointer-coarse:min-h-9 print:hidden',
    sourceRow ? 'text-muted' : 'ms-1 text-accent-fg',
    className,
  );

  const inspect = single && actionFor(first);
  if (reading && !inline && single) {
    return inspect ? (
      <button type="button" className={triggerClass} ref={trigger} onClick={inspect} aria-label={`${label} · ${inspectLabel}`}>
        {caption}
      </button>
    ) : <span className="ms-1 text-xs tabular-nums text-muted">{caption}</span>;
  }
  if (inspect && !inline) {
    const meta = sources.get(first);
    const finding = meta?.evidence ? formatFinding(meta.evidence) : meta?.finding;
    return (
      <Tooltip content={
        <span className="flex flex-col gap-1">
          <span className="break-all font-mono">{first}{meta?.kind && ` · ${toolLabel(meta.kind)}`}</span>
          {finding && <span className="line-clamp-3">{finding}</span>}
          <span className="text-accent-fg">{inspectLabel}</span>
        </span>
      }>
        <button ref={trigger} type="button" data-export-hide="" className={triggerClass} onClick={inspect}
          aria-label={`${label} · ${first} · ${inspectLabel}`}>
          {sourceRow && investigation
            ? <span className="text-accent-fg">{index && `[${index}] `}{inspectLabel}</span>
            : caption}
        </button>
      </Tooltip>
    );
  }

  const title = inline && single ? t('blocks.previewEvidence') : t('blocks.allRefs', { count: unique.length });
  return (
    <Popover open={open} onOpenChange={setOpen}>
      <PopoverTrigger asChild>
        <button ref={trigger} type="button" data-export-hide="" className={cx(triggerClass, 'group/ref')}
          aria-label={single ? [label, !reading && first, inline && t('blocks.previewEvidence')].filter(Boolean).join(' · ') : label}>
          {caption}
          <ChevronDown size={12} aria-hidden className="motion-fast transition-transform group-data-[state=open]/ref:rotate-180" />
        </button>
      </PopoverTrigger>
      <PopoverContent
        aria-label={title}
        data-inline-evidence={inline || undefined}
        className="flex max-h-[min(26rem,var(--radix-popover-content-available-height))] w-80 max-w-[calc(100vw-1rem)] flex-col p-1.5 [overflow-wrap:anywhere]"
        onCloseAutoFocus={event => {
          if (!selection.current) return;
          event.preventDefault();
          selection.current();
          selection.current = undefined;
        }}
      >
        <div className="flex items-center justify-between gap-2 border-b border-line px-2 py-1.5 text-xs font-medium text-muted">
          {title}
          {inline && (
            <button type="button" data-return-citation="" onClick={() => setOpen(false)}
              className="min-h-7 text-accent-fg hover:underline focus-visible:outline-accent-fg">
              {t('blocks.returnCitation')}
            </button>
          )}
        </div>
        <ul className="m-0 min-h-0 list-none divide-y divide-line overflow-y-auto overscroll-contain p-0">
          {unique.map(ref => {
            const meta = sources.get(ref);
            const refIndex = refIndexMap?.get(ref);
            const action = actionFor(ref);
            const finding = meta?.evidence ? formatFinding(meta.evidence) : meta?.finding;
            const content = (
              <>
                <span className="flex flex-wrap items-center gap-x-2">
                  {refIndex && <span className="font-semibold tabular-nums text-accent-fg">[{refIndex}]</span>}
                  {!reading && <code className="break-all text-[12px] text-fg">{ref}</code>}
                  {!reading && meta?.kind && <span className="break-words text-muted">{toolLabel(meta.kind)}</span>}
                </span>
                {inline && meta?.evidence && (
                  <span className="font-medium text-muted">{t(`evidence.state.${meta.evidence.state}`, { defaultValue: meta.evidence.state })}</span>
                )}
                {finding && <span className={inline ? 'whitespace-pre-wrap text-[13px] leading-5 text-fg' : 'line-clamp-3 break-words text-muted'}>{finding}</span>}
                {inline && meta?.evidence?.summary && meta.evidence.summary !== finding && (
                  <span className="my-1 whitespace-pre-wrap text-muted">{meta.evidence.summary}</span>
                )}
                {meta?.summaryOnly && <span className="text-muted">{t('blocks.summaryOnly')}</span>}
                {action ? (
                  <span className="inline-flex items-center gap-1 text-accent-fg">
                    {inspectLabel} <ChevronRight size={12} aria-hidden />
                  </span>
                ) : !meta?.evidence && <span className="text-muted">{t('blocks.refUnavailable')}</span>}
              </>
            );
            const rowClass = 'flex w-full flex-col gap-0.5 px-2 py-2 text-left text-[12px] leading-4';
            return (
              <li key={ref}>
                {action ? (
                  <button
                    type="button"
                    data-open-evidence={inline ? ref : undefined}
                    className={cx(rowClass, 'cursor-pointer rounded hover:bg-panel-2 focus-visible:bg-selected focus-visible:outline-2 focus-visible:-outline-offset-2 focus-visible:outline-accent-fg')}
                    onClick={() => {
                      selection.current = action;
                      setOpen(false);
                    }}
                  >
                    {content}
                  </button>
                ) : <div className={rowClass}>{content}</div>}
              </li>
            );
          })}
        </ul>
      </PopoverContent>
    </Popover>
  );
}

/** Restricted safe Markdown (`**bold**`, `` `code` ``, `[label](/internal)`) with optional 2-line collapse. */
export function SafeMarkdown({
  body,
  interpolations,
  at = 'body',
  collapsible = false,
  className = '',
}: {
  body: string;
  interpolations?: Interpolation[];
  at?: string;
  collapsible?: boolean;
  className?: string;
}) {
  const { t } = useTranslation('reports');
  const { staticMode, reading } = usePageRenderContext();
  const [expanded, setExpanded] = useState(false);
  const [clipped, setClipped] = useState(false);
  const textRef = useRef<HTMLDivElement>(null);
  const isCollapsible = collapsible && !staticMode && !reading;

  useEffect(() => {
    const el = textRef.current;
    if (!isCollapsible || !el || expanded) return;
    const check = () => setClipped(el.scrollHeight > el.clientHeight + 2);
    check();
    const observer = new ResizeObserver(check);
    observer.observe(el);
    return () => observer.disconnect();
  }, [body, isCollapsible, expanded]);

  if (!body.trim()) return null;

  const lines = body.split('\n');
  const renderLine = (line: string, lineIdx: number) => {
    // Only apply byte-offset interpolation on single-span body when there are interpolations and no multiline shift ambiguity.
    if (interpolations && interpolations.some(i => !at || i.at === at) && lines.length === 1) {
      return <InterpolatedText key={lineIdx} text={line} interpolations={interpolations} at={at} />;
    }
    const tokens = parseSafeInlineMarkdown(line);
    return (
      <span key={lineIdx} className="block">
        {tokens.map((token, idx) => {
          switch (token.kind) {
            case 'bold':
              return <strong key={idx} className="font-semibold text-fg">{token.text}</strong>;
            case 'code':
              return (
                <code key={idx} className="rounded bg-code-bg px-1 py-px font-mono text-[12px] text-code-fg">
                  {token.text}
                </code>
              );
            case 'link':
              if (staticMode || reading) {
                return (
                  <span key={idx} className="font-medium text-accent-fg">
                    {token.label}
                  </span>
                );
              }
              return (
                <Link key={idx} to={token.to} className="text-accent-fg underline decoration-accent-fg/40 underline-offset-2 hover:decoration-accent-fg">
                  {token.label}
                </Link>
              );
            default:
              return <span key={idx}>{token.text}</span>;
          }
        })}
      </span>
    );
  };

  return (
    <div className={cx('flex flex-col gap-1', className)}>
      <div
        ref={textRef}
        className={cx(
          'space-y-1 break-words text-[13px] leading-5 text-muted',
          isCollapsible && !expanded && 'line-clamp-2',
        )}
      >
        {lines.map(renderLine)}
      </div>
      {isCollapsible && (clipped || expanded) && (
        <button
          type="button"
          aria-expanded={expanded}
          onClick={() => setExpanded(prev => !prev)}
          className="motion-fast inline-flex w-fit items-center gap-1 text-xs font-medium text-accent-fg hover:underline"
        >
          <ChevronRight size={13} aria-hidden className={cx('motion-base transition-transform', expanded && 'rotate-90')} />
          {expanded ? t('blocks.collapse') : t('blocks.expandFull')}
        </button>
      )}
    </div>
  );
}

/** Accessible collapsible section header + smooth grid-rows body. */
export function BlockFold({
  title,
  count,
  badge,
  defaultOpen = false,
  openRequest,
  tone = 'neutral',
  borderless = false,
  children,
}: {
  title: ReactNode;
  count?: number;
  badge?: ReactNode;
  defaultOpen?: boolean;
  openRequest?: object | null;
  tone?: 'neutral' | 'warn' | 'ok';
  borderless?: boolean;
  children: ReactNode;
}) {
  const { staticMode, highlightedEvidence } = usePageRenderContext();
  const [open, setOpen] = useState(defaultOpen || Boolean(openRequest));
  const panelId = useId();
  useLayoutEffect(() => {
    if (defaultOpen || openRequest) setOpen(true);
  }, [defaultOpen, highlightedEvidence, openRequest]);
  const titleColor = tone === 'warn' ? 'text-warn' : tone === 'ok' ? 'text-ok' : 'text-muted';
  const wrapClass = borderless ? 'border-t border-line pt-2' : 'rounded-lg border border-panel-2 bg-bg/40';
  const headStaticClass = borderless
    ? 'flex w-full items-center gap-2 py-1.5 text-left text-[13px]'
    : 'flex w-full items-center gap-2 px-3 py-2 text-left text-[13px]';
  const headBtnClass = borderless
    ? 'motion-fast flex w-full items-center gap-2 rounded py-1.5 text-left text-[13px] transition-colors hover:bg-panel-2/40'
    : 'motion-fast flex w-full items-center gap-2 px-3 py-2 text-left text-[13px] transition-colors hover:bg-panel-2/50';
  const bodyClass = borderless ? 'pt-2' : 'border-t border-panel-2 px-3 py-2.5';

  if (staticMode) {
    return (
      <div className={wrapClass}>
        <div className={headStaticClass}>
          <span className={cx('min-w-0 flex-1 truncate font-medium', titleColor)}>{title}</span>
          {badge}
          {count !== undefined && <span className="shrink-0 text-[12px] tabular-nums lining-nums text-dim">{count}</span>}
        </div>
        <div className={bodyClass}>{children}</div>
      </div>
    );
  }
  return (
    <div className={wrapClass}>
      <button
        type="button"
        aria-expanded={open}
        aria-controls={panelId}
        onClick={() => setOpen(prev => !prev)}
        className={headBtnClass}
      >
        <ChevronRight size={14} aria-hidden className={cx('motion-base shrink-0 text-dim transition-transform', open && 'rotate-90')} />
        <span className={cx('min-w-0 flex-1 truncate font-medium', titleColor)}>{title}</span>
        {badge}
        {count !== undefined && <span className="shrink-0 text-[12px] tabular-nums lining-nums text-dim">{count}</span>}
      </button>
      <Expand open={open} id={panelId}>
        <div className={bodyClass}>{children}</div>
      </Expand>
    </div>
  );
}
