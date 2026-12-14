import { useEffect, useId, useMemo, useRef, useState, type ComponentProps, type ReactNode } from 'react';
import { Pagination } from './data.js';
import { Button } from './controls.js';
import { cx } from './cx.js';

export type EvidenceFact = { key?: string; label: ReactNode; value: ReactNode };

export type FactListProps = Omit<ComponentProps<'dl'>, 'children'> & {
  facts: readonly EvidenceFact[];
  layout?: 'aligned' | 'inline';
};

/** Keep each term with its value when a compact row wraps. */
export function FactList({ facts, layout = 'aligned', className, ...props }: FactListProps) {
  if (!facts.length) return null;
  return (
    <dl {...props} className={cx('picus-evidence-facts', className)} data-layout={layout}>
      {facts.map(({ key, label, value }, index) => (
        <div key={key ?? index}><dt>{label}</dt><dd>{value}</dd></div>
      ))}
    </dl>
  );
}

export type ComparisonTableProps = Omit<ComponentProps<'table'>, 'children'> & {
  metric: ReactNode;
  before: ReactNode;
  after: ReactNode;
  change?: ReactNode;
  missing: ReactNode;
  rows: readonly { key: string; label: ReactNode; before: ReactNode; after: ReactNode; change?: ReactNode }[];
};

/** The host supplies units and comparable periods. Never interpret a missing value as zero. */
export function ComparisonTable({ metric, before, after, change, rows, missing, className, ...props }: ComparisonTableProps) {
  if (!rows.length) return null;
  return (
    <div className="picus-comparison-wrap">
      <table {...props} className={cx('picus-comparison', className)}>
        <thead>
          <tr>
            <th scope="col">{metric}</th>
            <th scope="col">{before}</th>
            <th scope="col">{after}</th>
            {change != null && <th scope="col">{change}</th>}
          </tr>
        </thead>
        <tbody>
          {rows.map(row => (
            <tr key={row.key}>
              <th scope="row">{row.label}</th>
              <td>{row.before ?? missing}</td>
              <td>{row.after ?? missing}</td>
              {change != null && <td>{row.change ?? missing}</td>}
            </tr>
          ))}
        </tbody>
      </table>
    </div>
  );
}

export type PropagationGraphProps = Omit<ComponentProps<'div'>, 'children'> & {
  'aria-label': string;
  paths: readonly { key: string; nodes: readonly { key: string; label: ReactNode }[] }[];
  /** One-based path number. */
  pathLabel: (index: number) => string;
  sharedLabel: (count: number) => string;
  /** Maximum mounted paths. Sharing is always calculated across all paths. */
  pageSize?: number;
  previousLabel?: string;
  nextLabel?: string;
};

/** Each lane keeps its original direction, including loops and links supplied by the host. */
export function PropagationGraph({
  paths, pathLabel, sharedLabel, pageSize = 8, previousLabel = 'Previous page', nextLabel = 'Next page', className, ...props
}: PropagationGraphProps) {
  const [selected, setSelected] = useState<string | null>(null);
  const [requested, setRequested] = useState(1);
  const first = useRef<HTMLButtonElement>(null);
  const { lanes, counts, indices } = useMemo(() => {
    const lanes = paths.filter(path => path.nodes.length);
    const counts = new Map<string, number>();
    const indices = new Map<string, number>();
    lanes.forEach((path, index) => {
      indices.set(path.key, index);
      for (const key of new Set(path.nodes.map(node => node.key))) {
        counts.set(key, (counts.get(key) ?? 0) + 1);
      }
    });
    return { lanes, counts, indices };
  }, [paths]);
  const size = Number.isSafeInteger(pageSize) && pageSize > 0 ? pageSize : 8;
  const pages = Math.ceil(lanes.length / size);
  const page = Math.min(requested, pages);
  const start = (page - 1) * size;
  const selectedIndex = selected == null ? undefined : indices.get(selected);
  const highlighted = new Set(selectedIndex == null ? [] : lanes[selectedIndex].nodes.map(node => node.key));
  const focusPath = useRef(false);
  useEffect(() => {
    if (focusPath.current) first.current?.focus();
    focusPath.current = false;
  }, [requested, selected]);
  if (!lanes.length) return null;
  return (
    <div role="group" {...props} className={cx('picus-propagation', className)}>
      {pages > 1 && (
        <Pagination aria-label={props['aria-label']} page={page} pageCount={pages}
          previousLabel={previousLabel} nextLabel={nextLabel}
          onPageChange={next => { focusPath.current = true; setRequested(next); }}>
          {selectedIndex != null && (selectedIndex < start || selectedIndex >= start + size)
            ? <Button size="sm" aria-pressed variant="primary"
                onClick={() => { focusPath.current = true; setSelected(null); }}>{pathLabel(selectedIndex + 1)}</Button>
            : <span>{start + 1}–{Math.min(start + size, lanes.length)} / {lanes.length}</span>}
        </Pagination>
      )}
      {lanes.slice(start, start + size).map(({ key, nodes }, index) => {
        const active = selected === key;
        const name = pathLabel(start + index + 1);
        return (
          <div key={key} className="picus-propagation-path" data-active={active || undefined}>
            <Button ref={index === 0 ? first : undefined} size="sm" variant={active ? 'primary' : 'secondary'} aria-pressed={active}
              onClick={() => setSelected(active ? null : key)}>{name}</Button>
            <ol role="list" aria-label={name}>
              {nodes.map((node, step) => {
                const count = counts.get(node.key)!;
                return (
                  <li key={step} className="picus-propagation-node" data-shared={count > 1 || undefined}
                    data-highlighted={highlighted.has(node.key) || undefined}>
                    {step > 0 && <svg aria-hidden="true" width="20" height="14" viewBox="0 0 20 14" fill="none"
                      stroke="currentColor" strokeWidth="1.5"><path d="M1 7h17m-5-5 5 5-5 5" /></svg>}
                    <span>{node.label}{count > 1 && <small>{sharedLabel(count)}</small>}</span>
                  </li>
                );
              })}
            </ol>
          </div>
        );
      })}
    </div>
  );
}

export type DetailField = EvidenceFact & {
  /** Supporting context such as a source, scope or timestamp. */
  note?: ReactNode;
  fullWidth?: boolean;
};

export type DetailGridProps = Omit<ComponentProps<'dl'>, 'children'> & {
  fields: readonly DetailField[];
  /** Used only for null and undefined. An observed zero remains visible. */
  missing: ReactNode;
};

/** A record's labelled fields, arranged by available width rather than viewport size. */
export function DetailGrid({ fields, missing, className, ...props }: DetailGridProps) {
  if (!fields.length) return null;
  return (
    <dl {...props} className={cx('picus-detail-grid', className)}>
      {fields.map(({ key, label, value, note, fullWidth }, index) => (
        <div key={key ?? index} data-wide={fullWidth || undefined}>
          <dt>{label}</dt>
          <dd data-missing={value == null || undefined}>
            {value ?? missing}
            {note != null && <div className="picus-detail-note">{note}</div>}
          </dd>
        </div>
      ))}
    </dl>
  );
}

export type CheckItem = {
  key: string;
  label: ReactNode;
  status: ReactNode;
  detail?: ReactNode;
};

export type CheckListProps = Omit<ComponentProps<'ul'>, 'children'> & {
  items: readonly CheckItem[];
};

/** Keep each result beside its subject, with the underlying observations below it. */
export function CheckList({ items, className, ...props }: CheckListProps) {
  if (!items.length) return null;
  return (
    <ul role="list" {...props} className={cx('picus-check-list', className)}>
      {items.map(({ key, label, status, detail }) => (
        <li key={key}>
          <div className="picus-check-heading"><span>{label}</span><span>{status}</span></div>
          {detail != null && <div className="picus-check-detail">{detail}</div>}
        </li>
      ))}
    </ul>
  );
}

export type EvidencePanelProps = Omit<ComponentProps<'section'>, 'title'> & {
  title: ReactNode;
  headingLevel?: 2 | 3 | 4;
  metadata?: ReactNode;
  subject?: ReactNode;
  facts?: readonly EvidenceFact[];
  actions?: ReactNode;
};

/** Facts are supplied by the host. Keep zero readings and mark unavailable ones explicitly. */
export function EvidencePanel({
  title, headingLevel = 3, metadata, subject, facts, actions, children, className, ...props
}: EvidencePanelProps) {
  const id = useId();
  const Heading = `h${headingLevel}` as const;
  return (
    <section aria-labelledby={props['aria-label'] ? undefined : id} {...props} className={cx('picus-evidence', className)}>
      <div className="picus-evidence-header">
        <Heading id={id}>{title}</Heading>
        {metadata != null && <div className="picus-evidence-meta">{metadata}</div>}
      </div>
      {subject != null && <div className="picus-evidence-subject">{subject}</div>}
      {facts && <FactList facts={facts} />}
      {children != null && <div className="picus-evidence-body">{children}</div>}
      {actions != null && <div className="picus-evidence-actions">{actions}</div>}
    </section>
  );
}

export type GroupSummaryProps = Omit<ComponentProps<'div'>, 'title'> & {
  title: ReactNode;
  severity?: ReactNode;
  status?: ReactNode;
  count?: ReactNode;
  metadata?: ReactNode;
  actions?: ReactNode;
};

/** Use a link for the primary incident and a separate control for member details. */
export function GroupSummary({
  title, severity, status, count, metadata, actions, className, children, ...props
}: GroupSummaryProps) {
  return (
    <div {...props} className={cx('picus-group-summary', className)}>
      <div className="picus-group-row">
        {severity != null && <div className="picus-group-severity">{severity}</div>}
        <div className="picus-group-main">
          <div className="picus-group-title">
            {title}
            {count != null && <span className="picus-group-count">{count}</span>}
          </div>
          {metadata != null && <div className="picus-group-meta">{metadata}</div>}
        </div>
        {(status != null || actions != null) && <div className="picus-group-end">{status}{actions}</div>}
      </div>
      {children}
    </div>
  );
}

export type DetailHeaderProps = Omit<ComponentProps<'header'>, 'title'> & {
  title: ReactNode;
  headingLevel?: 1 | 2 | 3;
  back?: ReactNode;
  status?: ReactNode;
  metadata?: ReactNode;
  actions?: ReactNode;
};

/** Actions follow the title and its identifying context, also on narrow screens. */
export function DetailHeader({ title, headingLevel = 1, back, status, metadata, actions, className, ...props }: DetailHeaderProps) {
  const Heading = `h${headingLevel}` as const;
  return (
    <header {...props} className={cx('picus-detail-header', className)}>
      {back && <div className="picus-detail-back">{back}</div>}
      <div className="picus-detail-heading">
        <div className="picus-detail-title">
          <Heading>{title}</Heading>
          {status}
        </div>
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
