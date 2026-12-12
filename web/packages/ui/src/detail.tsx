import { useId, useState, type ComponentProps, type ReactNode } from 'react';
import { cx } from './cx.js';

export type DetailHeaderProps = Omit<ComponentProps<'header'>, 'title'> & {
  title: ReactNode;
  headingLevel?: 1 | 2 | 3;
  back?: ReactNode;
  metadata?: ReactNode;
  actions?: ReactNode;
};

/** Actions follow the title and its identifying context, also on narrow screens. */
export function DetailHeader({ title, headingLevel = 1, back, metadata, actions, className, ...props }: DetailHeaderProps) {
  const Heading = `h${headingLevel}` as const;
  return (
    <header {...props} className={cx('picus-detail-header', className)}>
      {back && <div className="picus-detail-back">{back}</div>}
      <div className="picus-detail-heading">
        <Heading>{title}</Heading>
        {metadata != null && <div className="picus-detail-meta">{metadata}</div>}
      </div>
      {actions && <div className="picus-detail-actions">{actions}</div>}
    </header>
  );
}

export type DisclosureProps = Omit<ComponentProps<'div'>, 'title'> & {
  title: ReactNode;
  summary?: ReactNode;
  open?: boolean;
  defaultOpen?: boolean;
  onOpenChange?: (open: boolean) => void;
};

/** Content stays mounted so form values and scroll positions survive a collapse. */
export function Disclosure({ title, summary, open, defaultOpen = false, onOpenChange, className, children, ...props }: DisclosureProps) {
  const id = useId();
  const [localOpen, setLocalOpen] = useState(defaultOpen);
  const expanded = open ?? localOpen;
  function toggle() {
    if (open === undefined) setLocalOpen(!expanded);
    onOpenChange?.(!expanded);
  }
  return (
    <div {...props} className={cx('picus-disclosure', className)}>
      <button className="picus-disclosure-toggle" type="button" aria-expanded={expanded} aria-controls={id} onClick={toggle}>
        <svg aria-hidden width="14" height="14" viewBox="0 0 16 16" fill="none" stroke="currentColor" strokeWidth="1.6"><path d="m4 6 4 4 4-4" /></svg>
        <span>{title}</span>
        {summary != null && <span className="picus-disclosure-summary">{summary}</span>}
      </button>
      <div hidden={!expanded} id={id} className="picus-disclosure-body">{children}</div>
    </div>
  );
}

export type TimelineProps = ComponentProps<'ol'>;
export type TimelineItemProps = ComponentProps<'li'> & { icon?: ReactNode; time?: ReactNode };

export function Timeline({ className, ...props }: TimelineProps) {
  return <ol role="list" {...props} className={cx('picus-timeline', className)} />;
}

export function TimelineItem({ className, icon, time, children, ...props }: TimelineItemProps) {
  return (
    <li {...props} className={cx('picus-timeline-item', className)}>
      <span aria-hidden="true" className="picus-timeline-symbol">{icon}</span>
      <div className="picus-timeline-content">{children}</div>
      {time != null && <span className="picus-timeline-time">{time}</span>}
    </li>
  );
}

export type SeriesLegendProps<T extends string> = Omit<ComponentProps<'div'>, 'onChange' | 'children'> & {
  label: string;
  items: readonly { value: T; label: ReactNode; color: string }[];
  /** null shows all series. Press the isolated series again to restore them. */
  value: T | null;
  onChange: (value: T | null) => void;
};

export function SeriesLegend<T extends string>({ label, items, value, onChange, className, ...props }: SeriesLegendProps<T>) {
  return (
    <div {...props} className={cx('picus-series-legend', className)} role="group" aria-label={label}>
      {items.map(item => (
        <button key={item.value} type="button" aria-pressed={value === item.value}
          onClick={() => onChange(value === item.value ? null : item.value)}>
          <span aria-hidden style={{ backgroundColor: item.color }} />
          {item.label}
        </button>
      ))}
    </div>
  );
}
