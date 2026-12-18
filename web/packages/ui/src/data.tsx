import type { ComponentProps, CSSProperties, ReactNode } from 'react';
import { cx } from './cx.js';
import type { PicusDensity } from './theme.js';

export type Tone = 'ok' | 'warn' | 'bad' | 'info' | 'accent' | 'neutral';

export type BadgeProps = ComponentProps<'span'> & { tone?: Tone; children: ReactNode };

export function Badge({ tone = 'neutral', className, ...props }: BadgeProps) {
  return <span {...props} className={cx('picus-badge', className)} data-tone={tone} />;
}

export type StatusDotProps = ComponentProps<'span'> & {
  tone?: Tone;
  pulse?: boolean;
  size?: 'xs' | 'sm';
  /** Omit when adjacent text already conveys the status. */
  label?: string;
};

export function StatusDot({ tone = 'neutral', pulse, size = 'sm', label, className, ...props }: StatusDotProps) {
  const labelled = label || props['aria-label'] || props['aria-labelledby'];
  return (
    <span
      role={labelled ? 'img' : undefined}
      aria-label={label}
      aria-hidden={labelled ? undefined : true}
      {...props}
      className={cx('picus-dot', className)}
      data-tone={tone}
      data-size={size}
      data-pulse={pulse || undefined}
    />
  );
}

export type StatusLabelProps = ComponentProps<'span'> & { tone?: Tone; pulse?: boolean; children: ReactNode };

export function StatusLabel({ tone, pulse, children, className, ...props }: StatusLabelProps) {
  return (
    <span {...props} className={cx('picus-status-label', className)}>
      <StatusDot size="xs" tone={tone} pulse={pulse} />
      <span>{children}</span>
    </span>
  );
}

export type TimeLabelProps = ComponentProps<'time'> & { dateTime: string; children: ReactNode; secondary?: ReactNode };

/** The host formats times in the user's locale and the site's time zone. */
export function TimeLabel({ children, secondary, className, ...props }: TimeLabelProps) {
  return (
    <time {...props} className={cx('picus-time-label', className)}>
      {children}
      {secondary != null && <span className="picus-time-secondary">{secondary}</span>}
    </time>
  );
}

export type MissingValueProps = ComponentProps<'span'> & { label: string };

export function MissingValue({ label, children = '—', className, ...props }: MissingValueProps) {
  return (
    <span title={label} {...props} className={cx('picus-missing', className)}>
      <span aria-hidden="true">{children}</span>
      <span className="picus-visually-hidden">{label}</span>
    </span>
  );
}

export type FilterBarProps = ComponentProps<'div'> & { label: string; actions?: ReactNode };

export function FilterBar({ label, actions, children, className, ...props }: FilterBarProps) {
  return (
    <div {...props} role="group" aria-label={label} className={cx('picus-filter-bar', className)}>
      {children}
      {actions != null && <div className="picus-filter-actions">{actions}</div>}
    </div>
  );
}

export type TableScrollProps = ComponentProps<'div'>;

/** Use around a wide table when its parent doesn't already provide keyboard-accessible scrolling. */
export function TableScroll({ className, ...props }: TableScrollProps) {
  const named = props['aria-label'] || props['aria-labelledby'];
  return <div role={named ? 'region' : undefined} tabIndex={0} {...props} className={cx('picus-table-scroll', className)} />;
}

export type TableProps = ComponentProps<'table'> & { busy?: boolean; density?: PicusDensity };
export type THeadProps = ComponentProps<'thead'>;
export type TBodyProps = ComponentProps<'tbody'>;
export type TrProps = ComponentProps<'tr'> & { selected?: boolean };
export type TdProps = ComponentProps<'td'>;
export type SortDirection = 'ascending' | 'descending';
export type ThProps = ComponentProps<'th'> & {
  sort?: SortDirection | 'none';
  /** Controlled sort. Only the active column should receive a direction. */
  onSort?: (next: SortDirection) => void;
};

export function Table({ busy, density, className, ...props }: TableProps) {
  return <table aria-busy={busy} {...props} data-picus-density={density} className={cx('picus-table', className)} />;
}

export function THead({ className, ...props }: THeadProps) {
  return <thead {...props} className={cx('picus-thead', className)} />;
}

export function TBody({ className, ...props }: TBodyProps) {
  return <tbody {...props} className={cx('picus-tbody', className)} />;
}

// A control in the row owns its click, including clicks on its icon, label or portalled menu.
const rowBoundary = [
  'tr', 'a[href]', 'button', 'input', 'select', 'textarea', 'label', 'summary', 'audio[controls]', 'video[controls]',
  '[contenteditable]:not([contenteditable="false"])', '[tabindex]:not([data-row-tooltip])', '[role="button"]', '[role="link"]',
  '[role="checkbox"]', '[role="switch"]', '[role="menuitem"]', '[role="radio"]',
].join(',');

export function Tr({ selected, className, onClick, onKeyDown, tabIndex, ...props }: TrProps) {
  return (
    <tr
      aria-selected={selected}
      tabIndex={tabIndex ?? (onClick ? 0 : undefined)}
      {...props}
      className={cx('picus-tr', onClick && 'picus-tr-action', className)}
      onClick={onClick && (event => {
        if (event.defaultPrevented) return;
        const target = event.target as Element;
        const row = event.currentTarget;
        if (target !== row && target.closest(rowBoundary) !== row) return;
        onClick(event);
      })}
      onKeyDown={onClick ? event => {
        onKeyDown?.(event);
        if (event.defaultPrevented || event.target !== event.currentTarget || event.altKey || event.ctrlKey || event.metaKey) return;
        if (event.key === 'Enter' || event.key === ' ') {
          event.preventDefault();
          if (!event.repeat) event.currentTarget.click();
        }
      } : onKeyDown}
    />
  );
}

export function Th({ sort, onSort, className, children, ...props }: ThProps) {
  const direction = props['aria-sort'] ?? sort;
  return (
    <th scope="col" aria-sort={sort === 'none' ? undefined : sort} {...props} className={cx('picus-th', className)}>
      {onSort ? (
        <button
          type="button"
          className="picus-sort"
          onClick={() => onSort(direction === 'ascending' ? 'descending' : 'ascending')}
        >
          {children}
          <svg className="picus-sort-mark" viewBox="0 0 16 16" width="16" height="16" aria-hidden="true" fill="none" stroke="currentColor" strokeWidth="1.5" strokeLinecap="round" strokeLinejoin="round">
            <path d="M5 6 8 3l3 3" />
            <path d="M5 10l3 3 3-3" />
          </svg>
        </button>
      ) : children}
    </th>
  );
}

export function Td({ className, ...props }: TdProps) {
  return <td {...props} className={cx('picus-td', className)} />;
}

export type SkeletonProps = ComponentProps<'span'> & {
  width?: CSSProperties['width'];
  height?: CSSProperties['height'];
};

/** Decorative placeholder. Put the loading announcement on the containing region. */
export function Skeleton({ width, height, style, className, ...props }: SkeletonProps) {
  return <span aria-hidden="true" {...props} className={cx('picus-skeleton', className)} style={{ width, height, ...style }} />;
}

export type SkeletonRowsProps = Omit<ComponentProps<'div'>, 'children'> & {
  label: string;
  rows?: number;
};

/** Match the surrounding table density and announce the whole region once. */
export function SkeletonRows({ label, rows = 3, className, ...props }: SkeletonRowsProps) {
  return (
    <div {...props} role="status" aria-label={label} className={cx('picus-skeleton-rows', className)}>
      {Array.from({ length: rows }, (_, i) => (
        <div key={i} aria-hidden="true">
          <Skeleton width={['78%', '61%', '70%'][i % 3]} />
          <Skeleton width="72%" />
          <Skeleton width="86%" />
          <Skeleton width="100%" />
        </div>
      ))}
    </div>
  );
}

export type NoticeProps = Omit<ComponentProps<'div'>, 'title'> & {
  tone?: Tone;
  title?: ReactNode;
  action?: ReactNode;
};

export type DataStateProps = Omit<NoticeProps, 'tone' | 'children' | 'title'> & {
  state: 'loading' | 'empty' | 'error' | 'stale' | 'missing';
  title: ReactNode;
  description?: ReactNode;
};

const stateTone = { loading: 'accent', empty: 'neutral', error: 'bad', stale: 'warn', missing: 'warn' } as const;

const marks = {
  ok: 'M10 2a8 8 0 1 0 0 16 8 8 0 1 0 0-16ZM6.5 10l2.2 2.3 4.8-5',
  warn: 'M8.6 3.6a1.6 1.6 0 0 1 2.8 0l6.5 11A1.6 1.6 0 0 1 16.5 17h-13a1.6 1.6 0 0 1-1.4-2.4ZM10 8v3.4M10 14h.01',
  bad: 'M10 2a8 8 0 1 0 0 16 8 8 0 1 0 0-16ZM10 6v5M10 14h.01',
  info: 'M10 2a8 8 0 1 0 0 16 8 8 0 1 0 0-16ZM10 9v5M10 6h.01',
  stale: 'M10 2a8 8 0 1 0 0 16 8 8 0 1 0 0-16ZM10 5.5V10l3 2',
  loading: 'M18 10a8 8 0 1 1-8-8',
  empty: 'M2 11l3-7h10l3 7v5H2ZM2 11h5l1 2h4l1-2h5',
  missing: 'M10 2a8 8 0 1 0 0 16 8 8 0 1 0 0-16ZM6.5 10h7',
};

function Feedback({ tone = 'info', state, title, children, action, className, ...props }: NoticeProps & { state?: DataStateProps['state'] }) {
  const mark = state === 'error' ? 'bad' : state ?? (tone === 'neutral' || tone === 'accent' ? 'info' : tone);
  return (
    <div
      role={tone === 'bad' ? 'alert' : 'status'}
      {...props}
      className={cx('picus-feedback', state ? 'picus-data-state' : 'picus-notice', className)}
      data-tone={tone}
      data-state={state}
    >
      <svg className="picus-feedback-icon" width="20" height="20" aria-hidden="true" viewBox="0 0 20 20" fill="none" stroke="currentColor" strokeWidth="1.6" strokeLinecap="round" strokeLinejoin="round">
        <path d={marks[mark]} />
      </svg>
      <div className="picus-feedback-content">
        {title != null && <div className="picus-feedback-title">{title}</div>}
        {children}
      </div>
      {action != null && <div className="picus-feedback-action">{action}</div>}
    </div>
  );
}

export function Notice(props: NoticeProps) {
  return <Feedback {...props} />;
}

/** Keep previously loaded rows visible alongside a stale notice during a failed refresh. */
export function DataState({ state, description, ...props }: DataStateProps) {
  return <Feedback {...props} state={state} tone={stateTone[state]}>{description}</Feedback>;
}

export type PaginationProps = ComponentProps<'nav'> & {
  'aria-label': string;
  page: number;
  pageCount: number;
  onPageChange: (page: number) => void;
  previousLabel: string;
  nextLabel: string;
  disabled?: boolean;
};

/** One-based, controlled pagination. Children hold the caller's localized range or summary. */
export function Pagination({
  page, pageCount, onPageChange, previousLabel, nextLabel, disabled, children, className, ...props
}: PaginationProps) {
  const current = Math.min(Math.max(1, page), pageCount);
  return (
    <nav {...props} className={cx('picus-pagination', className)}>
      {children != null && <div className="picus-page-summary">{children}</div>}
      <div className="picus-page-controls">
        <button type="button" aria-label={previousLabel} title={previousLabel} disabled={disabled || current <= 1} onClick={() => onPageChange(current - 1)}>
          <svg width="16" height="16" viewBox="0 0 16 16" aria-hidden="true" fill="none" stroke="currentColor" strokeWidth="1.6" strokeLinecap="round" strokeLinejoin="round"><path d="m10 3-5 5 5 5" /></svg>
        </button>
        <span aria-live="polite" aria-atomic="true"><strong>{current}</strong> / {pageCount}</span>
        <button type="button" aria-label={nextLabel} title={nextLabel} disabled={disabled || current >= pageCount} onClick={() => onPageChange(current + 1)}>
          <svg width="16" height="16" viewBox="0 0 16 16" aria-hidden="true" fill="none" stroke="currentColor" strokeWidth="1.6" strokeLinecap="round" strokeLinejoin="round"><path d="m6 3 5 5-5 5" /></svg>
        </button>
      </div>
    </nav>
  );
}
