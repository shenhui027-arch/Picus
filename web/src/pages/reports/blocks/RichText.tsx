import { ChevronRight } from 'lucide-react';
import { createContext, useContext, useEffect, useId, useRef, useState, type ReactNode } from 'react';
import { useTranslation } from 'react-i18next';
import { Link } from 'react-router';
import { Popover, PopoverContent, PopoverTrigger, Tooltip } from '../../../ui';
import { cx } from '../../../ui/cx';
import { Expand } from '../../mcp/parts';
import { formatMetricValue, parseSafeInlineMarkdown, sliceByUtf8Bytes } from '../format';
import { useEvidenceFinding, useEvidenceToolLabel } from '../labels';
import type { EvidenceRowData, Interpolation, PanelExportMeta, SnapshotSource } from '../types';
import type { PrerenderedChart } from './chart/ssrChart';

export interface RefSourceMeta {
  kind: string;
  finding?: string;
  state?: string;
  evidence?: EvidenceRowData;
  meta?: SnapshotSource['meta'];
}

export interface PageRenderContextValue {
  sources: Map<string, RefSourceMeta>;
  refIndexMap?: Map<string, number>;
  period?: { start: string; end: string };
  timezone?: string;
  onInspectRef?: (ref: string) => void;
  highlightedRef?: string | null;
  staticMode?: boolean;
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
  const { staticMode } = usePageRenderContext();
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
            tabIndex={staticMode ? undefined : 0}
            aria-label={t('blocks.interpolatedValue', { value: segment.text })}
            className="mx-0.5 inline-block rounded bg-panel-2/85 px-1 py-px font-semibold tabular-nums lining-nums text-fg outline-offset-2"
          >
            {segment.text}
          </span>
        );
        if (staticMode) {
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

function citationIndexNumber(
  refId: string,
  refIndexMap: Map<string, number> | undefined,
  fallbackIndex: number,
): string {
  const mapped = refIndexMap?.get(refId);
  if (mapped !== undefined) return String(mapped);
  const match = /^(?:m\d+:)?E(\d+)$/.exec(refId);
  if (match) return match[1];
  return String(fallbackIndex + 1);
}

function RefBadge({
  refId,
  indexLabel,
  meta,
  onInspect,
  variant = 'sup',
}: {
  refId: string;
  indexLabel: string;
  meta?: RefSourceMeta;
  onInspect?: (ref: string) => void;
  variant?: 'sup' | 'label';
}) {
  const { t } = useTranslation('reports');
  const formatFinding = useEvidenceFinding();
  const toolLabel = useEvidenceToolLabel();
  const detail = meta?.evidence ? formatFinding(meta.evidence) : meta?.finding;
  const tooltip = (
    <span className="flex flex-col gap-0.5">
      <span className="flex items-center gap-1.5 font-mono text-[11px] font-semibold text-fg">
        <span>{`[${indexLabel}] ${refId}`}</span>
        {meta?.kind && <span className="font-sans font-normal text-muted">· {toolLabel(meta.kind)}</span>}
      </span>
      {detail && <span className="line-clamp-3 text-[11px] leading-4 text-muted">{detail}</span>}
      {onInspect && <span className="text-[11px] text-accent-fg">{t('blocks.clickToInspectRef')}</span>}
    </span>
  );

  const badgeClass =
    variant === 'label'
      ? 'motion-fast inline-flex items-center rounded-xs px-0.5 text-[11px] font-medium leading-none tabular-nums lining-nums text-dim transition-colors hover:text-fg focus-visible:outline-2 focus-visible:outline-offset-1 focus-visible:outline-accent-fg'
      : 'motion-fast inline-flex items-baseline rounded-xs px-0.5 text-[11px] font-medium leading-none tabular-nums lining-nums text-accent-fg transition-colors hover:underline focus-visible:outline-2 focus-visible:outline-offset-1 focus-visible:outline-accent-fg';

  const display = variant === 'label' ? `[${indexLabel}]` : indexLabel;

  if (onInspect) {
    return (
      <Tooltip content={tooltip}>
        <button type="button" aria-label={refId} onClick={() => onInspect(refId)} className={cx(badgeClass, 'cursor-pointer')}>
          {display}
        </button>
      </Tooltip>
    );
  }
  return (
    <Tooltip content={tooltip}>
      <span tabIndex={0} aria-label={refId} className={badgeClass}>
        {display}
      </span>
    </Tooltip>
  );
}

/** Shows up to 2 compact superscript citation indices and folds the rest into a `+N` popover. */
export function RefChips({
  refs,
  maxVisible = 2,
  variant = 'sup',
  className = '',
}: {
  refs?: string[] | null;
  maxVisible?: number;
  variant?: 'sup' | 'label';
  className?: string;
}) {
  const { t } = useTranslation('reports');
  const { sources, refIndexMap, onInspectRef, staticMode } = usePageRenderContext();
  const formatFinding = useEvidenceFinding();
  const toolLabel = useEvidenceToolLabel();
  if (!refs || refs.length === 0 || staticMode) return null;
  const unique = [...new Set(refs.filter(ref => ref && !ref.startsWith('workflow_step:')))];
  if (unique.length === 0) return null;

  const shown = unique.slice(0, maxVisible);
  const rest = unique.slice(maxVisible);
  const Wrapper = variant === 'label' ? 'span' : 'sup';

  return (
    <Wrapper
      data-export-hide=""
      className={cx(
        variant === 'label'
          ? 'inline-flex flex-wrap items-center gap-1 align-middle print:hidden'
          : 'ml-0.5 inline-flex flex-wrap items-baseline gap-1 align-super font-normal leading-none print:hidden',
        className,
      )}
    >
      {shown.map((ref, idx) => (
        <RefBadge
          key={ref}
          refId={ref}
          indexLabel={citationIndexNumber(ref, refIndexMap, idx)}
          meta={sources.get(ref)}
          onInspect={onInspectRef}
          variant={variant}
        />
      ))}
      {rest.length > 0 && (
        <Popover>
          <PopoverTrigger asChild>
            <button
              type="button"
              aria-label={t('blocks.moreRefs', { count: rest.length })}
              className="motion-fast inline-flex cursor-pointer items-baseline rounded-xs px-0.5 text-[11px] font-medium leading-none tabular-nums text-dim transition-colors hover:text-fg"
            >
              +{rest.length}
            </button>
          </PopoverTrigger>
          <PopoverContent className="w-72 p-2.5">
            <p className="mb-1.5 text-[11px] font-medium text-dim">{t('blocks.allRefs', { count: unique.length })}</p>
            <ul className="m-0 flex max-h-56 list-none flex-col divide-y divide-line overflow-y-auto p-0">
              {unique.map((ref, idx) => {
                const meta = sources.get(ref);
                const indexLabel = citationIndexNumber(ref, refIndexMap, idx);
                const content = (
                  <>
                    <span className="flex items-center gap-1.5">
                      <span className="text-[11px] font-semibold tabular-nums text-accent-fg">{`[${indexLabel}]`}</span>
                      <span className="font-mono text-[11px] text-fg">{ref}</span>
                      {meta?.kind && <span className="text-[11px] text-dim">{toolLabel(meta.kind)}</span>}
                    </span>
                    {(meta?.evidence || meta?.finding) && (
                      <span className="line-clamp-2 text-[12px] leading-4 text-muted">
                        {meta.evidence ? formatFinding(meta.evidence) : meta.finding}
                      </span>
                    )}
                  </>
                );
                return (
                  <li key={ref} className="py-1.5 first:pt-0 last:pb-0">
                    {onInspectRef ? (
                      <button
                        type="button"
                        onClick={() => onInspectRef(ref)}
                        className="flex w-full flex-col items-start gap-0.5 text-left hover:text-accent-fg"
                      >
                        {content}
                      </button>
                    ) : (
                      <div className="flex flex-col items-start gap-0.5">{content}</div>
                    )}
                  </li>
                );
              })}
            </ul>
          </PopoverContent>
        </Popover>
      )}
    </Wrapper>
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
  const { staticMode } = usePageRenderContext();
  const [expanded, setExpanded] = useState(false);
  const [clipped, setClipped] = useState(false);
  const textRef = useRef<HTMLDivElement>(null);
  const isCollapsible = collapsible && !staticMode;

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
              if (staticMode) {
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
  tone = 'neutral',
  borderless = false,
  children,
}: {
  title: ReactNode;
  count?: number;
  badge?: ReactNode;
  defaultOpen?: boolean;
  tone?: 'neutral' | 'warn' | 'ok';
  borderless?: boolean;
  children: ReactNode;
}) {
  const { staticMode } = usePageRenderContext();
  const [open, setOpen] = useState(defaultOpen);
  const panelId = useId();
  useEffect(() => {
    if (defaultOpen) setOpen(true);
  }, [defaultOpen]);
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
