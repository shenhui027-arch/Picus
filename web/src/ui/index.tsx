import { useEffect, useRef, type ReactNode } from 'react';
import { Badge, type Tone } from './Badge';
import { cx } from './cx';
import { panelHeightClass, ScrollFade, type PanelHeight, type PanelHeightBreak } from './ScrollFade';

/**
 * The shared interface parts. Pages build from these so the console reads as one product;
 * add a part here the second time a page needs it, not the first.
 * Parts that wrap a Radix primitive (behavior) live in their own files; styling is ours.
 */

export { AskAssistant } from './AskAssistant';
export { Badge, type Tone } from './Badge';
export { Donut, Gauge, LegendItem, Meter, StackBar, toneInk, type ChartSegment } from './MiniCharts';
export { gridRow, TagCell } from './ListGrid';
export { Button, buttonClass } from './Button';
export { ChartSkeleton } from './ChartSkeleton';
export { ToggleChips } from './Chips';
export { Count } from './Count';
export { ConfirmDialog, Dialog, DialogClose, DialogContent, DialogFooter, DialogTrigger } from './Dialog';
export { Drawer, useKept } from './Drawer';
export { DropdownMenu, DropdownMenuContent, DropdownMenuItem, DropdownMenuLabel, DropdownMenuRadioGroup, DropdownMenuRadioItem, DropdownMenuSeparator, DropdownMenuTrigger } from './DropdownMenu';
export { IconButton } from './IconButton';
export { InfoTip } from './InfoTip';
export { Labels } from './Labels';
export { Field, Input, Textarea } from './Input';
export { Monogram } from './Monogram';
export { useArrivals, useLeaving } from './motion';
export { Pagination } from './Pagination';
export { Popover, PopoverContent, PopoverTrigger } from './Popover';
export { panelHeightClass, ScrollFade, type PanelHeight, type PanelHeightBreak } from './ScrollFade';
export { Segmented } from './Segmented';
export { Select, SelectContent, SelectGroup, SelectItem, SelectLabel, SelectSeparator, SelectTrigger, SelectValue } from './Select';
export { Spinner } from './Spinner';
export { Switch } from './Switch';
export { Table, TBody, Td, Th, THead, Tr } from './Table';
export { Tabs, TabsContent, TabsList, TabsTrigger } from './Tabs';
export { TagInput } from './TagInput';
export { Ago, Swap } from './Time';
export { toast, Toaster } from './Toast';
export { Tooltip, TooltipProvider } from './Tooltip';

/** The top of a page: its name and the page's actions on the right. `description` is for the rare page whose name cannot say what it is; the default is none. */
export function PageHeader({ title, description, actions, className = '' }: { title: ReactNode; description?: ReactNode; actions?: ReactNode; className?: string }) {
  return (
    <header className={`flex flex-wrap items-center gap-x-3 gap-y-2.5 ${className}`}>
      <div className="min-w-0 flex-[1_1_240px]">
        <h1 className="text-xl font-semibold leading-7">{title}</h1>
        {description && <p className="mt-0.5 text-[13px] leading-5 text-muted">{description}</p>}
      </div>
      {actions}
    </header>
  );
}

/** The standard page body: padding and vertical rhythm under the shell. */
export function Page({ children, className = '' }: { children: ReactNode; className?: string }) {
  return <div className={`cascade flex flex-col gap-4 px-4 py-5 md:px-7 ${className}`}>{children}</div>;
}

/**
 * A page whose header (title, actions, search, filters, tabs) stays put while only the content scrolls; the page itself
 * never scrolls. `scroll` says how the content does:
 * - `page` (default): the content area scrolls as one region — card grids, lists, several panels.
 * - `card`: the content sits in one bordered card that scrolls inside, so a table's head sticks to the card's top. The card
 *   hugs short content; with `fill` (a paged list) it always fills the height. `footer` (the Pagination) is pinned to the
 *   card's bottom.
 * - `none`: the content gets the remaining height and its own children scroll (each with `min-h-0` and an overflow).
 * On a narrow screen a pinned header would eat the viewport, so the page pins from `md` up and scrolls as a whole below
 * it (in `none`, the children's own scrolling should likewise start at `md`). `flush` leaves the gutters to the page, for full-bleed layouts. A change of `scrollKey`
 * (the page number, the open tab) brings the content back to its top.
 */
export function PinnedPage({ header, children, scroll = 'page', fill = false, footer, flush = false, scrollKey }: {
  header: ReactNode;
  children: ReactNode;
  scroll?: 'page' | 'card' | 'none';
  fill?: boolean;
  footer?: ReactNode;
  flush?: boolean;
  scrollKey?: unknown;
}) {
  const scroller = useRef<HTMLDivElement>(null);
  useEffect(() => {
    // Not an expression body: scrollTo returns a promise in current browsers, and an effect may only return a cleanup.
    scroller.current?.scrollTo({ top: 0 });
  }, [scrollKey]);
  const gutter = flush ? '' : 'px-4 md:px-7';
  return (
    // Positioned, so absolutely placed descendants (sr-only labels in rows) are clipped by the scroller, not spilled into the page.
    <div className="relative flex min-w-0 flex-col md:h-full md:overflow-hidden">
      <div className={`cascade flex shrink-0 flex-col ${flush ? '' : `gap-4 pb-4 pt-5 ${gutter}`}`}>{header}</div>
      {scroll === 'card' ? (
        <div className={`cascade flex flex-col [--cascade-base:70ms] md:min-h-0 md:flex-1 ${flush ? '' : `pb-5 ${gutter}`}`}>
          <section className={`flex flex-col overflow-hidden rounded-[10px] border border-line bg-panel md:min-h-0 ${fill ? 'md:flex-1' : ''}`}>
            <div ref={scroller} className="relative overflow-x-auto md:min-h-0 md:flex-1 md:overflow-auto [&_thead]:sticky [&_thead]:top-0 [&_thead]:z-[1] [&_thead]:bg-panel [&_thead]:shadow-[inset_0_-1px_0_var(--color-panel-2)]">{children}</div>
            {footer && <div className="shrink-0">{footer}</div>}
          </section>
        </div>
      ) : (
        <div ref={scroller} className={`cascade relative flex flex-col [--cascade-base:70ms] ${scroll === 'page' ? 'md:min-h-0 md:flex-1 md:overflow-y-auto [&>*]:shrink-0' : 'md:min-h-0 md:flex-1'} ${flush ? '' : `gap-4 pb-5 ${gutter}`}`}>{children}</div>
      )}
    </div>
  );
}

/** A bordered surface, optionally with a title row and fixed-height inner scroll. Panels do not nest. */
export function Panel({
  title,
  actions,
  footer,
  scrollHeight,
  scrollAt = 'always',
  children,
  className = '',
}: {
  title?: ReactNode;
  actions?: ReactNode;
  footer?: ReactNode;
  scrollHeight?: PanelHeight;
  scrollAt?: PanelHeightBreak;
  children: ReactNode;
  className?: string;
}) {
  return (
    <section
      className={cx(
        'ui-panel rounded-[10px] border border-line bg-panel',
        scrollHeight && 'flex flex-col overflow-hidden',
        scrollHeight && panelHeightClass(scrollHeight, scrollAt),
        className,
      )}
    >
      {title && (
        <div className={cx('flex items-center gap-3 border-b border-panel-2 px-4 py-3', scrollHeight && 'shrink-0')}>
          <h2 className="min-w-0 flex-1 text-sm font-semibold">{title}</h2>
          {actions}
        </div>
      )}
      {scrollHeight ? <ScrollFade>{children}</ScrollFade> : children}
      {footer && <div className="shrink-0">{footer}</div>}
    </section>
  );
}

/** A status label: a Badge under the name the pages already use. */
export function StatusPill({ tone, children }: { tone: Tone; children: ReactNode }) {
  return <Badge tone={tone}>{children}</Badge>;
}

/** Shown in place of content that is empty, loading or failed: say why, and what to do next. */
export function EmptyState({
  title,
  children,
  action,
  icon,
  tone = 'neutral',
  compact = false,
}: {
  title: string;
  children?: ReactNode;
  action?: ReactNode;
  icon?: ReactNode;
  tone?: 'neutral' | 'bad';
  compact?: boolean;
}) {
  return (
    <div
      role={tone === 'bad' ? 'alert' : 'status'}
      className={
        compact
          ? 'flex flex-col items-start gap-2 px-4 py-6'
          : 'flex min-h-[260px] flex-col items-center justify-center gap-2.5 px-6 py-12 text-center'
      }
    >
      {icon && (
        <span
          aria-hidden
          className={
            tone === 'bad'
              ? 'grid size-10 place-items-center rounded-xl border border-bad/30 bg-bad-soft text-bad'
              : 'grid size-10 place-items-center rounded-xl border border-line bg-panel-2/70 text-muted'
          }
        >
          {icon}
        </span>
      )}
      <p className={`text-sm font-semibold ${tone === 'bad' ? 'text-bad' : 'text-fg'}`}>{title}</p>
      {children && (
        <div className={compact ? 'text-[13px] leading-5 text-muted' : 'max-w-md text-[13px] leading-5 text-muted'}>
          {children}
        </div>
      )}
      {action && <div className={compact ? '' : 'mt-1 flex flex-wrap items-center justify-center gap-2'}>{action}</div>}
    </div>
  );
}

/** A labelled value in a filter bar, such as 时间 / 最近 1 小时. */
export function FilterBox({ label, children }: { label: string; children: ReactNode }) {
  return (
    <span className="inline-flex h-8 items-center gap-2 rounded-lg border border-line bg-panel px-3 text-[13px]">
      <span className="shrink-0 whitespace-nowrap text-dim">{label}</span>
      {children}
    </span>
  );
}

/** A prominent warning above the content it affects; for a state the user must fix, not a passing error. */
export function WarningBanner({ title, children, actions }: { title: string; children?: ReactNode; actions?: ReactNode }) {
  return (
    <div role="alert" className="flex flex-wrap items-center gap-x-4 gap-y-2 rounded-[10px] border border-warn/40 bg-warn-soft px-4 py-3">
      <div className="flex min-w-0 flex-1 flex-col gap-0.5">
        <p className="text-sm font-semibold text-warn">{title}</p>
        {children && <p className="text-[13px] leading-5 text-fg">{children}</p>}
      </div>
      {actions && <div className="flex shrink-0 flex-wrap items-center gap-2">{actions}</div>}
    </div>
  );
}
