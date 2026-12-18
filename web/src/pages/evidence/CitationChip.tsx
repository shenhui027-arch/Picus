import * as TooltipPrimitive from '@radix-ui/react-tooltip';
import { Server } from 'lucide-react';
import { useRef, useState, type ReactNode } from 'react';
import { useTranslation } from 'react-i18next';
import { formatRecent } from '../../lib/format';
import { useTimezone } from '../../lib/session';
import { Popover, PopoverContent, PopoverTrigger } from '../../ui';
import { cx } from '../../ui/cx';
import { useToolDisplayName } from '../assistant/toolDisplay';
import { EvidenceDrawer, type EvidenceItem } from './EvidenceDrawer';
import { extractPrimaryQuery, extractTargetObject, firstSupportingLine } from './sourceLink';

const CHIP_CLASS =
  'motion-fast mx-0.5 inline-flex h-[18px] cursor-pointer items-center rounded border border-line bg-panel-2/85 px-1.5 align-baseline font-mono text-[10.5px] font-medium leading-none text-muted transition-[color,border-color,background-color] hover:border-accent-fg/70 hover:bg-accent-soft/45 hover:text-accent-text focus-visible:outline-none focus-visible:ring-1 focus-visible:ring-accent-fg';

/**
 * The one citation chip of the console (assistant answers and investigation reports use it).
 * Hover: a card with the tool, the main argument (query/command, one line), the time and the first
 * supporting line of the result. Click: opens the evidence record. Keyboard focusable; Enter opens.
 * resolve returns null when the citation points at nothing known; the chip then shows the code only.
 */
export function CitationChip({ code, resolve, viewer: Viewer = EvidenceDrawer }: { code: string; resolve: () => EvidenceItem | null; viewer?: typeof EvidenceDrawer }): ReactNode {
  const { t } = useTranslation('evidence', { useSuspense: false });
  const toolDisplay = useToolDisplayName();
  const timezone = useTimezone();
  const [tipOpen, setTipOpen] = useState(false);
  const [drawerItem, setDrawerItem] = useState<EvidenceItem | null>(null);

  const item = resolve();
  if (!item) {
    return (
      <span className="mx-0.5 inline-flex h-[18px] items-center rounded border border-line bg-panel-2/60 px-1.5 align-baseline font-mono text-[10.5px] leading-none text-dim">
        {code}
      </span>
    );
  }

  const toolLabel = toolDisplay(item.tool, false);
  const targetObject = extractTargetObject(item.args, item.facts);
  const primaryQuery = tipOpen ? extractPrimaryQuery(item.tool, item.args, null) : null;
  const timeText = item.at && !Number.isNaN(Date.parse(item.at)) ? formatRecent(item.at, timezone) : '';
  const previewLine = tipOpen ? firstSupportingLine(item.result, item.citedText, item.summary)?.slice(0, 350) : null;
  const isError = item.status === 'error' || item.status === 'denied';

  const openDrawer = () => {
    setTipOpen(false);
    setDrawerItem(item);
  };

  return (
    <>
      <CitationPreview open={tipOpen && drawerItem === null} onOpenChange={setTipOpen}>
        <TooltipPrimitive.Trigger asChild>
          <button
            type="button"
            aria-haspopup="dialog"
            onClick={openDrawer}
            aria-label={t('chip.inspectAria', { code })}
            className={CHIP_CLASS}
          >
            {code}
          </button>
        </TooltipPrimitive.Trigger>
        <TooltipPrimitive.Portal>
          <TooltipPrimitive.Content
            side="top"
            sideOffset={6}
            collisionPadding={10}
            className="ui-pop z-50 w-[320px] max-w-[calc(100vw-24px)] rounded-xl border border-line-strong bg-panel p-3 text-left shadow-xl shadow-black/50"
          >
            <div className="flex flex-col gap-2">
              <div className="flex items-center justify-between gap-2">
                <span className="flex min-w-0 items-center gap-1.5">
                  {isError && (
                    <span
                      aria-hidden
                      className={cx('size-1.5 shrink-0 rounded-full', item.status === 'error' ? 'bg-bad' : 'bg-dim')}
                    />
                  )}
                  <span className="truncate text-xs font-semibold text-fg">{toolLabel}</span>
                </span>
                {timeText && (
                  <span className="shrink-0 font-mono text-[11px] tabular-nums text-dim">{timeText}</span>
                )}
              </div>

              {targetObject && (
                <div className="flex items-center gap-1.5 text-[11px] text-muted">
                  <Server size={11} aria-hidden className="shrink-0 text-dim" />
                  <span className="min-w-0 truncate font-mono">{targetObject}</span>
                </div>
              )}

              {primaryQuery && (
                <div className="truncate rounded-md border border-line/80 bg-code-bg px-2 py-1 font-mono text-[11px] leading-4 text-code-fg">
                  {primaryQuery.text}
                </div>
              )}

              {previewLine && (
                <p className="m-0 line-clamp-2 break-words border-l-2 border-accent-fg/60 pl-2 text-[11.5px] leading-4 text-muted">
                  {previewLine}
                </p>
              )}

              <button
                type="button"
                className="min-h-6 cursor-pointer self-start rounded text-xs font-medium text-accent-fg hover:underline focus-visible:ring-1 focus-visible:ring-accent-fg"
                onMouseDown={event => event.preventDefault()}
                onClick={openDrawer}
              >
                {t('chip.clickToInspect')}
              </button>
            </div>
          </TooltipPrimitive.Content>
        </TooltipPrimitive.Portal>
      </CitationPreview>

      <Viewer item={drawerItem} onClose={() => setDrawerItem(null)} />
    </>
  );
}

/** Radix shares the pointer transit area across a provider. A wide preview
 * overlaps adjacent chips' approach paths, so each citation owns its own
 * transit area. Radix still closes the previous tooltip on the next open. */
function CitationPreview({ open, onOpenChange, children }: {
  open: boolean;
  onOpenChange: (open: boolean) => void;
  children: ReactNode;
}) {
  return (
    <TooltipPrimitive.Provider delayDuration={0}>
      <TooltipPrimitive.Root open={open} onOpenChange={onOpenChange}>
        {children}
      </TooltipPrimitive.Root>
    </TooltipPrimitive.Provider>
  );
}

/**
 * Renders up to `maxVisible` CitationChips inline and folds remaining citations into a `+N` popover.
 * Keep the viewer outside the popover so closing it never unmounts the record.
 */
export function CitationChipGroup({
  refs,
  resolve,
  maxVisible = 2,
  viewer: Viewer = EvidenceDrawer,
  as = 'span',
  className = '',
}: {
  refs: string[];
  resolve: (code: string) => EvidenceItem | null;
  maxVisible?: number;
  viewer?: typeof EvidenceDrawer;
  as?: 'span' | 'sup';
  className?: string;
}): ReactNode {
  const { t } = useTranslation('evidence', { useSuspense: false });
  const toolDisplay = useToolDisplayName();
  const more = useRef<HTMLButtonElement>(null);
  const [popoverOpen, setPopoverOpen] = useState(false);
  const [activeItem, setActiveItem] = useState<EvidenceItem | null>(null);

  const unique = [...new Set(refs.filter(ref => ref && !ref.startsWith('workflow_step:')))];
  if (unique.length === 0) return null;

  const visible = unique.slice(0, maxVisible);
  const extra = unique.slice(maxVisible);
  const Container = as;

  return (
    <Container className={className}>
      {visible.map(ref => (
        <CitationChip key={ref} viewer={Viewer} code={ref} resolve={() => resolve(ref)} />
      ))}
      {extra.length > 0 && (
        <Popover open={popoverOpen} onOpenChange={setPopoverOpen}>
          <PopoverTrigger
            ref={more}
            type="button"
            aria-label={t('chip.moreAria', { count: extra.length })}
            className="motion-fast mx-0.5 inline-flex h-[18px] cursor-pointer items-center rounded border border-line bg-panel px-1.5 align-baseline font-mono text-[10.5px] leading-none text-dim transition-colors hover:border-accent-fg/70 hover:text-fg"
          >
            +{extra.length}
          </PopoverTrigger>
          <PopoverContent className="w-80 max-w-[calc(100vw-24px)] p-2.5 text-xs">
            <p className="m-0 mb-1.5 font-medium text-fg">
              {t('chip.popoverTitle', { count: unique.length })}
            </p>
            <ul className="ui-scroll m-0 flex max-h-60 list-none flex-col gap-1.5 overflow-y-auto p-0">
              {unique.map(ref => {
                const item = resolve(ref);
                if (!item) {
                  return (
                    <li key={ref} className="flex items-start gap-2 rounded-md bg-panel-2/60 px-2 py-1.5">
                      <span className="shrink-0 font-mono text-[11px] font-semibold text-dim">{ref}</span>
                      <span className="min-w-0 flex-1 break-words text-muted">
                        {t('chip.unknownRef', { code: ref })}
                      </span>
                    </li>
                  );
                }
                const toolLabel = toolDisplay(item.tool, false);
                const target = extractTargetObject(item.args, item.facts);
                const line = popoverOpen ? firstSupportingLine(item.result, item.citedText, item.summary)?.slice(0, 350) : null;
                return (
                  <li key={ref} className="rounded-md border border-panel-2 bg-bg/50 transition-colors hover:border-line-strong">
                    <button
                      type="button"
                      onClick={() => {
                        more.current?.focus({ preventScroll: true });
                        setPopoverOpen(false);
                        setActiveItem(item);
                      }}
                      className="flex w-full cursor-pointer flex-col items-start gap-1 px-2.5 py-1.5 text-left"
                    >
                      <span className="flex w-full items-center gap-1.5">
                        <span className="shrink-0 rounded bg-panel-2 px-1.5 py-0.5 font-mono text-[11px] font-semibold text-accent-fg">
                          {ref}
                        </span>
                        <span className="min-w-0 truncate text-[11.5px] font-medium text-fg">{toolLabel}</span>
                        {target && (
                          <span className="ml-auto shrink-0 truncate font-mono text-[10.5px] text-dim">{target}</span>
                        )}
                      </span>
                      {line && <span className="line-clamp-2 w-full break-words text-[11px] leading-4 text-muted">{line}</span>}
                    </button>
                  </li>
                );
              })}
            </ul>
          </PopoverContent>
        </Popover>
      )}
      <Viewer item={activeItem} onClose={() => setActiveItem(null)} />
    </Container>
  );
}
