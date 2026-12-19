import type { ReactNode } from 'react';
import { cx } from './cx';
import { panelHeightClass, ScrollFade, type PanelHeight, type PanelHeightBreak } from './ScrollFade';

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
