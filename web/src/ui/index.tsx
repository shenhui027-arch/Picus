import { useEffect, useRef, type ReactNode } from 'react';
import { Badge, type BadgeProps } from './Badge';
import { cx } from './cx';
import { panelHeightClass, ScrollFade, type PanelHeight, type PanelHeightBreak } from './ScrollFade';

/**
 * The shared interface parts. Pages build from these so the console reads as one product;
 * add a part here the second time a page needs it, not the first.
 * Parts that wrap a Radix primitive (behavior) live in their own files; styling is ours.
 */

export { AskAssistant } from './AskAssistant';
export { Badge, type BadgeProps, type Tone } from './Badge';
export { BlockError, StaleStrip } from './BlockError';
export {
  ChartSelectionProvider,
  useChartMark,
  useChartPick,
  type ChartControls,
  type ChartItem,
} from '../../packages/ui/src/chartSelection.js';
export {
  DataState,
  FilterBar,
  MissingValue,
  Notice,
  StatusLabel,
  TimeLabel,
  type DataStateProps,
  type FilterBarProps,
  type MissingValueProps,
  type NoticeProps,
  type StatusLabelProps,
  type TimeLabelProps,
} from '../../packages/ui/src/data.js';
export {
  DetailGrid,
  DetailHeader,
  Disclosure,
  FactList,
  type DetailField,
  type DetailGridProps,
  type DetailHeaderProps,
  type DisclosureProps,
  type EvidenceFact,
  type FactListProps,
} from '../../packages/ui/src/detail.js';
export {
  CountFilter,
  DetailTable,
  StateTimeline,
  TrendLine,
  type CountFilterProps,
  type DetailColumn,
  type DetailTableProps,
  type StateChange,
  type TrendLineProps,
  type TrendPoint,
} from '../../packages/ui/src/history.js';
export { Donut, Gauge, LegendItem, Meter, StackBar, toneInk, type ChartSegment } from './MiniCharts';
export {
  BubbleScatterChart,
  ChartSkeleton,
  FunnelChart,
  HierarchyTreemapChart,
  HorizontalBarChart,
  InteractiveChartFrame,
  KpiSparkCard,
  MatrixHeatmapChart,
  MetricGauge,
  QuadrantScatterChart,
  RadarCompareChart,
  SankeyFlowChart,
  StatusHeatmapChart,
  TimelineWaterfallChart,
  TrendComboChart,
  aggregateTrendRange,
  resolveTrendAggregate,
  type BubblePoint,
  type ChartSkeletonVariant,
  type FunnelChartProps,
  type FunnelStage,
  type GaugeBand,
  type HeatmapCell,
  type HierarchyNode,
  type HierarchyTreemapChartProps,
  type HorizontalBarItem,
  type HorizontalBarSeries,
  type KpiDelta,
  type KpiSparkCardProps,
  type KpiVisualSlot,
  type MatrixHeatmapCell,
  type MatrixHeatmapChartProps,
  type MetricGaugeProps,
  type QuadrantLabels,
  type QuadrantScatterChartProps,
  type QuadrantTones,
  type RadarCompareChartProps,
  type RadarDimension,
  type RadarSeries,
  type SankeyLink,
  type SankeyNode,
  type ScatterThreshold,
  type TrendAggregate,
  type TrendAxisOption,
  type TrendMarkArea,
  type TrendMarkLine,
  type TrendRibbon,
  type TrendSeries,
  type WaterfallRow,
} from './chart/SummaryCharts';
export { gridRow, TagCell } from './ListGrid';
export { Button, buttonClass } from './Button';
export { HScrollStrip, type HScrollStripProps } from './HScrollStrip';
export { ToggleChips } from './Chips';
export { CopyButton } from './CopyButton';
export { Count } from './Count';
export { ConfirmDialog, Dialog, DialogClose, DialogContent, DialogFooter, DialogTrigger } from './Dialog';
export { Drawer, useKept } from './Drawer';
export { DropdownMenu, DropdownMenuContent, DropdownMenuItem, DropdownMenuLabel, DropdownMenuRadioGroup, DropdownMenuRadioItem, DropdownMenuSeparator, DropdownMenuTrigger } from './DropdownMenu';
export { Expand } from './Expand';
export { FilterBox, FilterSelect } from './FilterSelect';
export { IconButton } from './IconButton';
export { InfoTip } from './InfoTip';
export { Labels } from './Labels';
export { Field, Input, Textarea } from './Input';
export { Monogram } from './Monogram';
export { useArrivals, useLeaving } from './motion';
export { Pagination } from './Pagination';
export { Popover, PopoverContent, PopoverTrigger } from './Popover';
export { panelHeightClass, ScrollFade, type PanelHeight, type PanelHeightBreak } from './ScrollFade';
export { SearchBox } from './SearchBox';
export { Segmented } from './Segmented';
export { Select, SelectContent, SelectGroup, SelectItem, SelectLabel, SelectSeparator, SelectTrigger, SelectValue } from './Select';
export { SkeletonRows } from './SkeletonRows';
export { Spinner } from './Spinner';
export { StatusDot } from './StatusDot';
export { Switch } from './Switch';
export { Table, TableScroll, TBody, Td, Th, THead, Tr } from './Table';
export { Tabs, TabsContent, TabsList, TabsTrigger } from './Tabs';
export { TagInput } from './TagInput';
export { Ago, Swap } from './Time';
export { toast, Toaster } from './Toast';
export { Tooltip, TooltipProvider } from './Tooltip';

/** The top of a page: its name and the page's actions on the right. `description` is for the rare page whose name cannot say what it is; the default is none. */
export function PageHeader({ title, description, actions, className = '' }: { title: ReactNode; description?: ReactNode; actions?: ReactNode; className?: string }) {
  return (
    <header className={`ui-page-header flex flex-wrap items-center gap-x-2.5 gap-y-2 ${className}`}>
      <div className="min-w-0 flex-[1_1_200px]">
        <h1 className="ui-page-heading">{title}</h1>
        {description && <p className="mt-1 max-w-prose text-[13px] leading-5 text-muted">{description}</p>}
      </div>
      {actions}
    </header>
  );
}

/** The standard page body: padding and vertical rhythm under the shell. */
export function Page({ children, className = '' }: { children: ReactNode; className?: string }) {
  return <div className={`ui-page cascade ${className}`}>{children}</div>;
}

/**
 * A page whose header (title, actions, search, filters, tabs) stays put while only the content scrolls; the page itself
 * never scrolls. `scroll` says how the content does:
 * - `page` (default): the content area scrolls as one region — card grids, lists, several panels.
 * - `card`: the list scrolls inside its own surface, so its heading stays in view. The surface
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
  const previousKey = useRef(scrollKey);
  useEffect(() => {
    // A new scroller already starts at the top. Only force layout when navigating inside the same one.
    if (Object.is(previousKey.current, scrollKey)) return;
    previousKey.current = scrollKey;
    scroller.current?.scrollTo({ top: 0 });
  }, [scrollKey]);
  return (
    // Positioned, so absolutely placed descendants (sr-only labels in rows) are clipped by the scroller, not spilled into the page.
    <div className="relative flex min-w-0 flex-col md:h-full md:overflow-hidden">
      <div className={cx('flex shrink-0 flex-col', !flush && 'ui-pinned-head')}>{header}</div>
      {scroll === 'card' ? (
        <div className={cx('cascade flex flex-col md:min-h-0 md:flex-1', !flush && 'ui-pinned-body')}>
          <section className={`ui-list flex flex-col overflow-hidden md:min-h-0 ${fill ? 'md:flex-1' : ''}`}>
            <div ref={scroller} className="ui-list-scroll relative overflow-x-auto md:min-h-0 md:flex-1 md:overflow-auto">{children}</div>
            {footer && <div className="shrink-0">{footer}</div>}
          </section>
        </div>
      ) : (
        <div ref={scroller} className={cx(
          'cascade relative flex flex-col md:min-h-0 md:flex-1',
          scroll === 'page' && 'md:overflow-y-auto [&>*]:shrink-0',
          !flush && 'ui-pinned-body',
        )}>{children}</div>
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
        'ui-panel',
        scrollHeight && 'flex flex-col overflow-hidden',
        scrollHeight && panelHeightClass(scrollHeight, scrollAt),
        className,
      )}
    >
      {title && (
        <div className={cx('ui-panel-heading', scrollHeight && 'shrink-0')}>
          <h2>{title}</h2>
          {actions}
        </div>
      )}
      {scrollHeight ? <ScrollFade>{children}</ScrollFade> : children}
      {footer && <div className="shrink-0">{footer}</div>}
    </section>
  );
}

/** A status label: a Badge under the name the pages already use. */
export function StatusPill({ tone, className, ...props }: BadgeProps) {
  return <Badge tone={tone} className={className} {...props} />;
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
          ? 'flex min-w-0 flex-col items-start gap-1.5 px-[var(--panel-gutter)] py-5 [overflow-wrap:anywhere]'
          : 'flex min-h-[144px] min-w-0 flex-col items-center justify-center gap-1.5 px-5 py-7 text-center [overflow-wrap:anywhere] sm:min-h-[168px] sm:py-9'
      }
    >
      {icon && (
        <span
          aria-hidden
          className={
            tone === 'bad'
              ? 'mb-1 grid size-8 place-items-center text-bad'
              : 'mb-1 grid size-8 place-items-center text-dim'
          }
        >
          {icon}
        </span>
      )}
      <p className={`text-[15px] font-semibold leading-[22px] ${tone === 'bad' ? 'text-bad' : 'text-fg'}`}>{title}</p>
      {children && (
        <div className={compact ? 'text-[13px] leading-5 text-muted' : 'max-w-[44ch] text-pretty text-[13px] leading-[21px] text-muted'}>
          {children}
        </div>
      )}
      {action && <div className={`flex max-w-full flex-wrap items-center gap-2 ${compact ? '' : 'mt-1 justify-center'}`}>{action}</div>}
    </div>
  );
}

/** A prominent warning above the content it affects; for a state the user must fix, not a passing error. */
export function WarningBanner({ title, children, actions }: { title: string; children?: ReactNode; actions?: ReactNode }) {
  return (
    <div role="alert" className="flex flex-wrap items-center gap-x-4 gap-y-2 rounded-[var(--radius-panel)] border border-warn/25 bg-warn-soft px-[var(--panel-gutter)] py-3">
      <div className="flex min-w-0 flex-1 flex-col gap-0.5">
        <p className="text-sm font-semibold text-warn">{title}</p>
        {children && <p className="text-[13px] leading-5 text-fg">{children}</p>}
      </div>
      {actions && <div className="flex shrink-0 flex-wrap items-center gap-2">{actions}</div>}
    </div>
  );
}
