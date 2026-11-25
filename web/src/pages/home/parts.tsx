import { CircleCheck, TriangleAlert } from 'lucide-react';
import { useState, type ReactNode } from 'react';
import { useTranslation } from 'react-i18next';
import { Button, Count, InfoTip, panelHeightClass, ScrollFade, Tooltip, type PanelHeight, type PanelHeightBreak, type Tone } from '../../ui';
import { cx } from '../../ui/cx';

/**
 * The words for an audit action in a change-feed sentence ("llm.provider.create" → "添加了模型提供方");
 * undefined when there are none, so the caller shows the code itself rather than a made-up name.
 */
export function useAuditActionName(): (action: string) => string | undefined {
  const { t } = useTranslation('home');
  return action => {
    const key = action.startsWith('edge.') ? `changes.edge.${action.slice('edge.'.length)}` : `changes.config.${action.replaceAll('.', '_')}`;
    // `changes.edge.grants` is a group of words, not a name.
    const words: unknown = t(key, { returnObjects: true, defaultValue: '' });
    return typeof words === 'string' && words !== '' ? words : undefined;
  };
}

const dotFills: Record<Tone, string> ={ ok: 'bg-ok', warn: 'bg-warn', bad: 'bg-bad', info: 'bg-info', accent: 'bg-accent-fg', neutral: 'bg-line-strong' };

export function Dot({ tone, className }: { tone: Tone; className?: string }) {
  return <span aria-hidden className={cx('inline-block size-1.5 shrink-0 rounded-full motion-base transition-colors', dotFills[tone], className)} />;
}

/** One block of the page: a title row with an optional count, a quiet warning and a link, then the content. */
export function HomePanel({ title, hint, count, warning, action, footer, scrollHeight, scrollAt = 'always', className, children, id }: {
  title: string;
  /** What the block covers, behind an info mark beside the title. */
  hint?: string;
  count?: number;
  /** Something in this block could not be read; the rest is shown as usual. */
  warning?: string;
  action?: ReactNode;
  footer?: ReactNode;
  scrollHeight?: PanelHeight;
  scrollAt?: PanelHeightBreak;
  className?: string;
  id?: string;
  children: ReactNode;
}) {
  return (
    <section
      id={id}
      aria-label={title}
      className={cx(
        '@container flex min-w-0 scroll-mt-4 flex-col rounded-[10px] border border-line bg-panel',
        scrollHeight && 'overflow-hidden',
        scrollHeight && panelHeightClass(scrollHeight, scrollAt),
        className,
      )}
    >
      <div className={cx('flex min-h-[46px] flex-wrap items-center gap-x-2 gap-y-1.5 border-b border-panel-2 px-4 py-2', scrollHeight && 'shrink-0')}>
        <h2 className="text-sm font-semibold">{title}</h2>
        {hint && <InfoTip>{hint}</InfoTip>}
        {count !== undefined && count > 0 && <Count value={count} className="text-xs text-dim" />}
        {warning && (
          <Tooltip content={warning}>
            <span tabIndex={0} aria-label={warning} className="ui-reveal grid size-5 place-items-center rounded text-warn">
              <TriangleAlert size={13} aria-hidden />
            </span>
          </Tooltip>
        )}
        {action && <div className="ml-auto flex items-center">{action}</div>}
      </div>
      {scrollHeight ? <ScrollFade>{children}</ScrollFade> : children}
      {footer && <div className="shrink-0">{footer}</div>}
    </section>
  );
}

/** Footer bar pinned to the bottom of a HomePanel when its list is capped. */
export function PanelFooter({ children, className }: { children: ReactNode; className?: string }) {
  return (
    <div className={cx('mt-auto flex items-center justify-between gap-2 border-t border-panel-2 px-4 py-2 text-xs', className)}>
      {children}
    </div>
  );
}

/** Compact summary strip anchored to the bottom of a fixed-height card when data is sparse or capped. */
export function CardSummary({ children, className }: { children: ReactNode; className?: string }) {
  return (
    <div className={cx('mt-auto flex flex-wrap items-center justify-between gap-x-3 gap-y-1 border-t border-panel-2/70 bg-bg/25 px-4 py-2 text-xs text-dim', className)}>
      {children}
    </div>
  );
}

/** A link in a panel's title row. */
export const panelLink = 'motion-fast rounded text-[13px] text-accent-fg transition-colors hover:text-accent-text';

/** The block could not be read at all: say so, and offer to try again. */
export function PanelError({ onRetry }: { onRetry: () => void }) {
  const { t } = useTranslation('home');
  return (
    <div role="alert" className="flex items-center gap-3 px-4 py-5 text-[13px]">
      <TriangleAlert size={15} aria-hidden className="shrink-0 text-bad" />
      <span className="min-w-0 flex-1 text-muted">{t('loadFailed')}</span>
      <Button size="sm" onClick={onRetry}>{t('retry')}</Button>
    </div>
  );
}

/** Nothing to show, and that is good news. */
export function Quiet({ children }: { children: ReactNode }) {
  return (
    <p role="status" className="flex flex-1 items-center gap-2.5 px-4 py-6 text-[13px] text-muted">
      <CircleCheck size={16} aria-hidden className="shrink-0 text-ok" />
      {children}
    </p>
  );
}

/**
 * The share of ok / warn / bad in one bar, unknown and idle as the neutral rest. Each layer is a full
 * bar scaled to its running total, so a change slides the boundaries with a transform alone.
 */
export function HealthBar({ ok, warn, bad, total, className }: { ok: number; warn: number; bad: number; total: number; className?: string }) {
  const share = (value: number) => (total > 0 ? Math.min(1, value / total) : 0);
  const layers: [string, number][] = [
    ['bg-line-strong', total > 0 ? 1 : 0],
    ['bg-bad', share(ok + warn + bad)],
    ['bg-warn', share(ok + warn)],
    ['bg-ok', share(ok)],
  ];
  return (
    <span aria-hidden className={cx('relative block h-1.5 overflow-hidden rounded-full bg-panel-2', className)}>
      {layers.map(([fill, scale]) => (
        <span key={fill} className={cx('motion-slow absolute inset-0 origin-left transition-transform', fill)} style={{ transform: `scaleX(${scale})` }} />
      ))}
    </span>
  );
}

/**
 * The list as shown: the current items, plus the ones a refresh just dropped, kept at their old
 * place while they fade out (`gone`). `done(key)` takes a faded row away.
 */
export function useDepartures<T>(items: T[] | undefined, key: (item: T) => string) {
  const [previous, setPrevious] = useState(items);
  const [leaving, setLeaving] = useState<Map<string, { item: T; index: number }>>(new Map());
  // Adjusting state while rendering (not in an effect), so a dropped row never vanishes for a frame.
  // Compared by keys: callers derive the list on every render.
  const signature = (list: T[] | undefined) => (list ? list.map(key).join('\n') : null);
  if (signature(items) !== signature(previous)) {
    setPrevious(items);
    if (previous && items) {
      const now = new Set(items.map(key));
      const next = new Map(leaving);
      previous.forEach((item, index) => { if (!now.has(key(item))) next.set(key(item), { item, index }); });
      for (const id of now) next.delete(id);
      setLeaving(next);
    }
  }
  const rows = (items ?? []).map(item => ({ item, key: key(item), gone: false }));
  for (const [id, { item, index }] of [...leaving].sort((a, b) => a[1].index - b[1].index)) rows.splice(Math.min(index, rows.length), 0, { item, key: id, gone: true });
  const done = (id: string) => setLeaving(current => { const next = new Map(current); next.delete(id); return next; });
  return { rows, done };
}

/** Placeholder lines in the shape of a two-line row. */
export function SkeletonRows({ rows, lead = false }: { rows: number; lead?: boolean }) {
  return (
    <div aria-hidden className="flex flex-col">
      {Array.from({ length: rows }, (_, row) => (
        <div key={row} className="flex h-[58px] items-center gap-3 border-t border-panel-2 px-4 first:border-t-0">
          {lead && <span className="ui-skeleton h-5 w-7 shrink-0 rounded" />}
          <span className="flex min-w-0 flex-1 flex-col gap-2">
            <span className="ui-skeleton h-3.5 rounded" style={{ width: `${46 + ((row * 17) % 30)}%` }} />
            <span className="ui-skeleton h-3 rounded" style={{ width: `${24 + ((row * 11) % 20)}%` }} />
          </span>
        </div>
      ))}
    </div>
  );
}
