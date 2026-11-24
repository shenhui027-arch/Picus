import { ChevronRight } from 'lucide-react';
import { createContext, useContext, useEffect, useId, useRef, useState, type ReactNode } from 'react';
import { useTranslation } from 'react-i18next';
import { Link } from 'react-router';
import { Popover, PopoverContent, PopoverTrigger, Tooltip } from '../../../ui';
import { cx } from '../../../ui/cx';
import { Expand } from '../../mcp/parts';
import { formatMetricValue, parseSafeInlineMarkdown, sliceByUtf8Bytes } from '../format';
import { useEvidenceFinding, useEvidenceToolLabel } from '../labels';
import type { EvidenceRowData, Interpolation } from '../types';

export interface RefSourceMeta {
  kind: string;
  finding?: string;
  state?: string;
  evidence?: EvidenceRowData;
}

export interface PageRenderContextValue {
  sources: Map<string, RefSourceMeta>;
  timezone?: string;
  onInspectRef?: (ref: string) => void;
  staticMode?: boolean;
}

export const PageRenderContext = createContext<PageRenderContextValue>({
  sources: new Map(),
});

export function usePageRenderContext(): PageRenderContextValue {
  return useContext(PageRenderContext);
}

/** Renders text with backend-resolved numeric interpolations highlighted in bold monospace. */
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
            className="mx-0.5 inline-block rounded border border-line/70 bg-panel-2/90 px-1 py-px font-mono text-[0.92em] font-semibold tabular-nums text-fg outline-offset-2"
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

function RefBadge({
  refId,
  meta,
  onInspect,
}: {
  refId: string;
  meta?: RefSourceMeta;
  onInspect?: (ref: string) => void;
}) {
  const { t } = useTranslation('reports');
  const formatFinding = useEvidenceFinding();
  const toolLabel = useEvidenceToolLabel();
  const detail = meta?.evidence ? formatFinding(meta.evidence) : meta?.finding;
  const tooltip = (
    <span className="flex flex-col gap-0.5">
      <span className="flex items-center gap-1.5 font-mono text-[11px] font-semibold text-fg">
        <span>{refId}</span>
        {meta?.kind && <span className="font-sans font-normal text-muted">· {toolLabel(meta.kind)}</span>}
      </span>
      {detail && <span className="line-clamp-3 text-[11px] leading-4 text-muted">{detail}</span>}
      {onInspect && <span className="text-[10px] text-accent-fg">{t('blocks.clickToInspectRef')}</span>}
    </span>
  );

  const chipClass =
    'motion-fast inline-flex h-[18px] items-center rounded border border-line bg-panel-2/80 px-1.5 font-mono text-[10.5px] leading-none text-muted transition-colors hover:border-line-strong hover:text-fg focus-visible:outline-2 focus-visible:outline-offset-1 focus-visible:outline-accent-fg';

  if (onInspect) {
    return (
      <Tooltip content={tooltip}>
        <button type="button" onClick={() => onInspect(refId)} className={cx(chipClass, 'cursor-pointer hover:text-accent-fg')}>
          {refId}
        </button>
      </Tooltip>
    );
  }
  return (
    <Tooltip content={tooltip}>
      <span tabIndex={0} className={chipClass}>
        {refId}
      </span>
    </Tooltip>
  );
}

/** Shows up to 2 compact citation chips and folds the rest into a keyboard-accessible `+N` popover. */
export function RefChips({
  refs,
  maxVisible = 2,
  className = '',
}: {
  refs?: string[] | null;
  maxVisible?: number;
  className?: string;
}) {
  const { t } = useTranslation('reports');
  const { sources, onInspectRef, staticMode } = usePageRenderContext();
  const formatFinding = useEvidenceFinding();
  const toolLabel = useEvidenceToolLabel();
  if (!refs || refs.length === 0) return null;
  const unique = [...new Set(refs.filter(ref => ref && !ref.startsWith('workflow_step:')))];
  if (unique.length === 0) return null;

  if (staticMode) {
    const visibleLimit = Math.max(maxVisible, 4);
    const shown = unique.slice(0, visibleLimit);
    const restCount = unique.length - shown.length;
    return (
      <span className={cx('inline-flex flex-wrap items-center gap-1 align-middle', className)}>
        {shown.map(ref => (
          <span
            key={ref}
            className="inline-flex h-[18px] items-center rounded border border-line bg-panel-2/80 px-1.5 font-mono text-[10.5px] leading-none text-muted"
          >
            {ref}
          </span>
        ))}
        {restCount > 0 && (
          <span className="inline-flex h-[18px] items-center rounded border border-line bg-panel-2/60 px-1.5 font-mono text-[10.5px] leading-none text-dim">
            +{restCount}
          </span>
        )}
      </span>
    );
  }

  const shown = unique.slice(0, maxVisible);
  const rest = unique.slice(maxVisible);

  return (
    <span className={cx('inline-flex flex-wrap items-center gap-1 align-middle', className)}>
      {shown.map(ref => (
        <RefBadge key={ref} refId={ref} meta={sources.get(ref)} onInspect={onInspectRef} />
      ))}
      {rest.length > 0 && (
        <Popover>
          <PopoverTrigger asChild>
            <button
              type="button"
              aria-label={t('blocks.moreRefs', { count: rest.length })}
              className="motion-fast inline-flex h-[18px] cursor-pointer items-center rounded border border-line bg-panel-2/60 px-1.5 font-mono text-[10.5px] leading-none text-dim transition-colors hover:border-line-strong hover:text-fg"
            >
              +{rest.length}
            </button>
          </PopoverTrigger>
          <PopoverContent className="w-72 p-2">
            <p className="mb-1.5 text-[11px] font-medium text-dim">{t('blocks.allRefs', { count: unique.length })}</p>
            <ul className="m-0 flex max-h-56 list-none flex-col gap-1.5 overflow-y-auto p-0">
              {unique.map(ref => {
                const meta = sources.get(ref);
                const content = (
                  <>
                    <span className="flex items-center gap-1.5">
                      <span className="rounded bg-panel-2 px-1.5 py-0.5 font-mono text-[11px] font-semibold text-fg">{ref}</span>
                      {meta?.kind && <span className="text-[11px] text-dim">{toolLabel(meta.kind)}</span>}
                    </span>
                    {(meta?.evidence || meta?.finding) && (
                      <span className="line-clamp-2 text-xs leading-4 text-muted">{meta.evidence ? formatFinding(meta.evidence) : meta.finding}</span>
                    )}
                  </>
                );
                return (
                  <li key={ref} className="rounded-md border border-panel-2 bg-bg/50 px-2 py-1.5">
                    {onInspectRef ? (
                      <button
                        type="button"
                        onClick={() => onInspectRef(ref)}
                        className="flex w-full flex-col items-start gap-1 text-left hover:text-accent-fg"
                      >
                        {content}
                      </button>
                    ) : (
                      <div className="flex flex-col items-start gap-1">{content}</div>
                    )}
                  </li>
                );
              })}
            </ul>
          </PopoverContent>
        </Popover>
      )}
    </span>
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
  children,
}: {
  title: ReactNode;
  count?: number;
  badge?: ReactNode;
  defaultOpen?: boolean;
  tone?: 'neutral' | 'warn' | 'ok';
  children: ReactNode;
}) {
  const { staticMode } = usePageRenderContext();
  const [open, setOpen] = useState(defaultOpen);
  const panelId = useId();
  const titleColor = tone === 'warn' ? 'text-warn' : tone === 'ok' ? 'text-ok' : 'text-muted';
  if (staticMode) {
    return (
      <div className="rounded-lg border border-panel-2 bg-bg/40">
        <div className="flex w-full items-center gap-2 px-3 py-2 text-left text-[13px]">
          <span className={cx('min-w-0 flex-1 truncate font-medium', titleColor)}>{title}</span>
          {badge}
          {count !== undefined && <span className="shrink-0 font-mono text-xs tabular-nums text-dim">{count}</span>}
        </div>
        <div className="border-t border-panel-2 px-3 py-2.5">{children}</div>
      </div>
    );
  }
  return (
    <div className="rounded-lg border border-panel-2 bg-bg/40">
      <button
        type="button"
        aria-expanded={open}
        aria-controls={panelId}
        onClick={() => setOpen(prev => !prev)}
        className="motion-fast flex w-full items-center gap-2 px-3 py-2 text-left text-[13px] transition-colors hover:bg-panel-2/50"
      >
        <ChevronRight size={14} aria-hidden className={cx('motion-base shrink-0 text-dim transition-transform', open && 'rotate-90')} />
        <span className={cx('min-w-0 flex-1 truncate font-medium', titleColor)}>{title}</span>
        {badge}
        {count !== undefined && <span className="shrink-0 font-mono text-xs tabular-nums text-dim">{count}</span>}
      </button>
      <Expand open={open} id={panelId}>
        <div className="border-t border-panel-2 px-3 py-2.5">{children}</div>
      </Expand>
    </div>
  );
}
