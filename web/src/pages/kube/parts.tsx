import type { UseQueryResult } from '@tanstack/react-query';
import { Check, ChevronRight, Copy, TriangleAlert, X } from 'lucide-react';
import { useEffect, useRef, useState, type ReactNode } from 'react';
import { useTranslation } from 'react-i18next';
import { ApiError } from '../../lib/api';
import { formatAgo, formatDateTime, formatNumber } from '../../lib/format';
import { Badge, Button, IconButton, Pagination, Tooltip, type Tone } from '../../ui';
import { cx } from '../../ui/cx';
import { useTimezone } from '../incidents/time';
import { Expand, SearchBox } from '../mcp/parts';
import { pageSize, type Condition, type KubeEvent, type Page, type Pod, type PodHealth, type Reason } from './api';

/* Status colours */

const dotFills: Record<Tone, string> = { ok: 'bg-ok', warn: 'bg-warn', bad: 'bg-bad', info: 'bg-info', accent: 'bg-accent-fg', neutral: 'bg-line-strong' };

export function Dot({ tone, className = '' }: { tone: Tone; className?: string }) {
  return <span aria-hidden className={cx('inline-block size-2 shrink-0 rounded-full motion-base transition-colors', dotFills[tone], className)} />;
}

export const podTone: Record<PodHealth, Tone> = { ok: 'ok', done: 'neutral', warn: 'warn', error: 'bad' };

const workloadTones: Record<string, Tone> = {
  healthy: 'ok', complete: 'ok', scheduled: 'ok', running: 'info', idle: 'neutral', suspended: 'neutral', pending: 'warn', degraded: 'warn', down: 'bad', failed: 'bad',
};
export const workloadTone = (status: string): Tone => workloadTones[status] ?? 'neutral';

export const nodeTone = (status: string): Tone => (status === 'ready' ? 'ok' : status === 'not_ready' ? 'bad' : 'warn');

/** A pod's status as kubectl prints it (never translated), coloured by its health. */
export function PodStatus({ pod }: { pod: Pick<Pod, 'status' | 'health'> }) {
  return <Badge tone={podTone[pod.health] ?? 'neutral'}>{pod.status || '—'}</Badge>;
}

export function WorkloadStatus({ status }: { status: string }) {
  const { t } = useTranslation('kube');
  return <Badge tone={workloadTone(status)}>{t(`workloadStatus.${status}`, { defaultValue: status })}</Badge>;
}

export function NodeStatus({ status, unschedulable }: { status: string; unschedulable?: boolean }) {
  const { t } = useTranslation('kube');
  return (
    <span className="inline-flex items-center gap-1.5 whitespace-nowrap">
      <Dot tone={nodeTone(status)} />
      <span>{t(`nodeStatus.${status}`, { defaultValue: status })}</span>
      {unschedulable && <Badge tone="warn">{t('nodes.cordoned')}</Badge>}
    </span>
  );
}

/* Reasons */

/** The reason inside a failed view request (kube.unavailable carries one in its params), or null for any other error. */
export function reasonOf(error: Error | null | undefined): Reason | null {
  if (!(error instanceof ApiError) || error.code !== 'kube.unavailable') return null;
  const { reason, ...params } = error.details ?? {};
  return typeof reason === 'string' ? { code: reason, params } : null;
}

/** A reason in one sentence; the technical detail of unreachable / tls / failed is left for `ReasonDetail`. */
export function useReasonText() {
  const { t } = useTranslation('errors');
  return (reason: Reason | null | undefined): string => {
    if (!reason) return '';
    return t(`kube.reason.${reason.code}`, { ...reason.params, defaultValue: t('kube.reason.failed') });
  };
}

/** An error in words: a view's reason when it has one, otherwise the error's own (translated) message. */
export function useErrorText() {
  const { t } = useTranslation('errors');
  const reasonText = useReasonText();
  return (error: Error | null | undefined) => {
    if (error instanceof ApiError && error.code === 'kube.invalid_query' && error.details?.param === 'namespace') return t('kube.invalid_namespace');
    const reason = reasonOf(error);
    return reason ? reasonText(reason) : error?.message ?? '';
  };
}

function detailOf(reason: Reason | null | undefined): string {
  const detail = reason?.params?.detail;
  return typeof detail === 'string' ? detail : '';
}

/** The raw detail of a reason (the dial or certificate error), folded away under a toggle. */
export function ReasonDetail({ reason }: { reason: Reason | null | undefined }) {
  const { t } = useTranslation('kube');
  const [open, setOpen] = useState(false);
  const detail = detailOf(reason);
  if (!detail) return null;
  return (
    <div className="flex flex-col gap-1">
      <button type="button" aria-expanded={open} onClick={() => setOpen(value => !value)} className="motion-fast inline-flex w-fit items-center gap-1 text-xs text-muted transition-colors hover:text-fg">
        <ChevronRight size={13} aria-hidden className={cx('motion-fast transition-transform', open && 'rotate-90')} />
        {t('reason.detail')}
      </button>
      <Expand open={open}>
        <pre className="max-h-40 overflow-auto whitespace-pre-wrap break-all rounded-md bg-code-bg px-3 py-2 font-mono text-xs leading-5 text-code-fg">{detail}</pre>
      </Expand>
    </div>
  );
}

/** A view that could not be read: why, and a retry. */
export function ViewError({ error, onRetry }: { error: Error; onRetry: () => void }) {
  const { t } = useTranslation('kube');
  const errorText = useErrorText();
  const reason = reasonOf(error);
  return (
    <div className="page-enter flex flex-col items-start gap-2 px-4 py-6" role="alert">
      <p className="flex items-center gap-2 text-sm font-semibold text-bad"><Dot tone="bad" />{errorText(error)}</p>
      <ReasonDetail reason={reason} />
      <Button size="sm" onClick={onRetry}>{t('retry')}</Button>
    </div>
  );
}

/* Lists */

/** Placeholder rows in the rhythm of a table. */
export function SkeletonTable({ rows = 6, label }: { rows?: number; label: string }) {
  return (
    <div role="status" aria-label={label} className="flex flex-col">
      {Array.from({ length: rows }, (_, row) => (
        <div key={row} className="flex h-[45px] items-center gap-5 border-t border-panel-2 px-4 first:border-t-0">
          <span className="ui-skeleton size-2 rounded-full" />
          <span className="ui-skeleton h-3.5 rounded" style={{ width: `${16 + ((row * 7) % 11)}%` }} />
          <span className="ui-skeleton h-3 w-20 rounded" />
          <span className="ui-skeleton h-3 flex-1 rounded" />
          <span className="ui-skeleton h-3 w-14 rounded" />
        </div>
      ))}
    </div>
  );
}

/** The thin line above a list that is cut at the platform's read limit. */
export function TruncatedNote() {
  const { t } = useTranslation('kube');
  return <p className="ui-reveal border-b border-panel-2 bg-warn-soft px-4 py-1.5 text-xs text-warn">{t('list.truncated')}</p>;
}

/** The kinds a workloads list could not read, each with its reason; same style as the truncated note. */
function MissingNote({ missing }: { missing: Record<string, Reason> }) {
  const { t } = useTranslation('kube');
  const reasonText = useReasonText();
  const items = Object.entries(missing).map(([kind, reason]) => `${kind}（${reasonText(reason)}）`).join('；');
  return <p className="ui-reveal border-b border-panel-2 bg-warn-soft px-4 py-1.5 text-xs text-warn">{t('list.missing', { items })}</p>;
}

/** Warning marks for a connection that is not safe: certificate not verified, or plain http. */
export function InsecureMarks({ tls, plain }: { tls: boolean; plain: boolean }) {
  const { t } = useTranslation('kube');
  const kinds = [tls && 'tls', plain && 'plain'].filter((kind): kind is 'tls' | 'plain' => !!kind);
  if (kinds.length === 0) return null;
  return (
    <span className="inline-flex flex-wrap items-center gap-1">
      {kinds.map(kind => (
        <Tooltip key={kind} content={t(`insecure.${kind}Tip`)}>
          <span tabIndex={0} className="inline-flex rounded-sm outline-offset-2">
            <Badge tone="warn"><span className="inline-flex items-center gap-1"><TriangleAlert size={11} aria-hidden />{t(`insecure.${kind}`)}</span></Badge>
          </span>
        </Tooltip>
      ))}
    </span>
  );
}

export const isPlainHTTP = (address: string | null | undefined) => /^http:\/\//i.test((address ?? '').trim());

/**
 * A paged list from a view query: skeleton while it first loads, the reason and a retry when it
 * fails, one sentence when it is empty, and the rows with the pager otherwise. A refetch keeps the
 * rows on screen.
 */
export function ListFrame<T>({ query, page, onPage, empty, label, children }: {
  query: UseQueryResult<Page<T>>;
  page: number;
  onPage: (page: number) => void;
  empty: ReactNode;
  label: string;
  children: (items: T[]) => ReactNode;
}) {
  const { t } = useTranslation('kube');
  const { data } = query;
  return (
    <section aria-label={label} aria-busy={query.isFetching} className="overflow-hidden rounded-[10px] border border-line bg-panel">
      {query.isPending && <SkeletonTable label={t('loading')} />}
      {query.isError && !data && <ViewError error={query.error} onRetry={() => void query.refetch()} />}
      {data && (
        <div className={cx('motion-base transition-opacity', query.isPlaceholderData && 'opacity-60')}>
          {data.truncated && <TruncatedNote />}
          {data.missing && Object.keys(data.missing).length > 0 && <MissingNote missing={data.missing} />}
          {query.isError && <p role="alert" className="ui-reveal border-b border-panel-2 bg-bad-soft px-4 py-1.5 text-xs text-bad-text">{t('list.stale')}</p>}
          {(data.items ?? []).length === 0 ? (
            <p role="status" className="page-enter px-4 py-8 text-center text-[13px] text-muted">{empty}</p>
          ) : (
            <div className="overflow-x-auto">{children(data.items ?? [])}</div>
          )}
          {data.total > pageSize && <Pagination page={page} pageSize={pageSize} total={data.total} onPage={onPage} />}
        </div>
      )}
    </section>
  );
}

/** One choice of a few, as a row of joined buttons. */
export function Segmented<T extends string>({ value, options, onChange, label }: { value: T; options: { value: T; label: ReactNode }[]; onChange: (value: T) => void; label: string }) {
  return (
    <div role="radiogroup" aria-label={label} className="inline-flex h-8 w-fit items-center gap-0.5 rounded-lg border border-line bg-panel p-0.5">
      {options.map(option => (
        <button
          key={option.value}
          type="button"
          role="radio"
          aria-checked={value === option.value}
          onClick={() => onChange(option.value)}
          className={cx(
            'motion-fast h-full whitespace-nowrap rounded-md px-2.5 text-[13px] transition-[background-color,color]',
            value === option.value ? 'bg-panel-2 font-medium text-fg shadow-[inset_0_0_0_1px_var(--color-line-strong)]' : 'text-muted hover:text-fg',
          )}
        >
          {option.label}
        </button>
      ))}
    </div>
  );
}

/** A search box that tells the URL only after typing pauses. */
export function DebouncedSearch({ value, onChange, label, placeholder }: { value: string; onChange: (value: string) => void; label: string; placeholder: string }) {
  const [text, setText] = useState(value);
  const latest = useRef(onChange);
  latest.current = onChange;
  const [seen, setSeen] = useState(value);
  // The URL changed under us (Back, a cleared filter): follow it.
  if (value !== seen) {
    setSeen(value);
    if (value !== text.trim()) setText(value);
  }
  useEffect(() => {
    if (text.trim() === value) return;
    const timer = window.setTimeout(() => latest.current(text.trim()), 300);
    return () => window.clearTimeout(timer);
  }, [text, value]);
  return <SearchBox value={text} onChange={setText} label={label} placeholder={placeholder} className="w-[min(260px,100%)]" />;
}

/** A chip for a filter that came from elsewhere (a node from its drawer), with a way to drop it. */
export function FilterChip({ label, onClear, clearLabel }: { label: ReactNode; onClear: () => void; clearLabel: string }) {
  return (
    <span className="ui-reveal inline-flex h-8 items-center gap-1 rounded-lg border border-accent-fg/50 bg-accent-soft pl-2.5 pr-1 text-[13px] text-accent-text">
      {label}
      <IconButton label={clearLabel} onClick={onClear} className="size-6 text-accent-text hover:bg-transparent">
        <X size={13} aria-hidden />
      </IconButton>
    </span>
  );
}

/* Values */

/** "3 小时前" with the moment on hover; a missing time is a dash. */
export function Age({ at }: { at: string | null | undefined }) {
  const timezone = useTimezone();
  if (!at) return <span className="text-dim">—</span>;
  return (
    <Tooltip content={formatDateTime(at, timezone ?? Intl.DateTimeFormat().resolvedOptions().timeZone)}>
      <time dateTime={at} tabIndex={0} className="whitespace-nowrap rounded-sm tabular-nums text-muted outline-offset-2">{formatAgo(at)}</time>
    </Tooltip>
  );
}

/** A count that may be unknown: null is a dash, never 0. */
export function Count({ value, className = '' }: { value: number | null | undefined; className?: string }) {
  if (value === null || value === undefined) return <span className="text-dim">—</span>;
  return <span className={cx('tabular-nums', className)}>{formatNumber(value)}</span>;
}

export function Restarts({ value }: { value: number | null | undefined }) {
  if (value === null || value === undefined) return <span className="text-dim">—</span>;
  return <span className={cx('tabular-nums', value > 0 ? 'font-semibold text-warn' : 'text-muted')}>{formatNumber(value)}</span>;
}

/** "3/5", the first part highlighted when it falls short. */
export function Ratio({ ready, total }: { ready: number; total: number }) {
  return (
    <span className="whitespace-nowrap tabular-nums">
      <span className={ready < total ? 'font-semibold text-warn' : ''}>{formatNumber(ready)}</span>
      <span className="text-dim">/{formatNumber(total)}</span>
    </span>
  );
}

/** The first image of a workload, with the count of the others. */
export function Images({ images }: { images: string[] | null | undefined }) {
  const { t } = useTranslation('kube');
  const list = images ?? [];
  if (list.length === 0) return <span className="text-dim">—</span>;
  const first = <span className="block max-w-[280px] truncate font-mono text-xs text-code-fg">{list[0]}</span>;
  return (
    <Tooltip content={<span className="flex flex-col gap-0.5 font-mono">{list.map(image => <span key={image} className="break-all">{image}</span>)}</span>}>
      <span tabIndex={0} className="inline-flex max-w-full items-center gap-1.5 rounded-sm outline-offset-2">
        {first}
        {list.length > 1 && <span className="shrink-0 text-xs text-dim">{t('images.more', { count: list.length - 1 })}</span>}
      </span>
    </Tooltip>
  );
}

/** Copies text, and says so for a moment. */
export function CopyButton({ text, label, withText }: { text: string; label: string; withText?: boolean }) {
  const { t } = useTranslation('kube');
  const [state, setState] = useState<'idle' | 'done' | 'failed'>('idle');
  const timer = useRef<number>(undefined);
  useEffect(() => () => window.clearTimeout(timer.current), []);
  const copy = async () => {
    try {
      await navigator.clipboard.writeText(text);
      setState('done');
    } catch {
      setState('failed');
    }
    window.clearTimeout(timer.current);
    timer.current = window.setTimeout(() => setState('idle'), 1600);
  };
  const icon = (
    <span key={state} className="ui-swap grid place-items-center">
      {state === 'done' ? <Check size={14} aria-hidden className="text-ok" /> : <Copy size={14} aria-hidden />}
    </span>
  );
  const name = state === 'done' ? t('copy.done') : state === 'failed' ? t('copy.failed') : label;
  if (!withText) return <IconButton label={name} onClick={() => void copy()}>{icon}</IconButton>;
  return <Button size="sm" onClick={() => void copy()}>{icon}{name}</Button>;
}

/* Detail blocks */

/** A titled block in a drawer. */
export function Section({ title, count, actions, children }: { title: ReactNode; count?: number; actions?: ReactNode; children: ReactNode }) {
  return (
    <section className="flex flex-col gap-2 border-t border-panel-2 px-5 py-4 first:border-t-0">
      <div className="flex min-h-6 items-center gap-2">
        <h3 className="text-[13px] font-semibold">{title}</h3>
        {count !== undefined && <span className="text-xs tabular-nums text-dim">{formatNumber(count)}</span>}
        {actions && <div className="ml-auto flex items-center gap-1">{actions}</div>}
      </div>
      {children}
    </section>
  );
}

/** Label / value pairs in two columns. A null value is a dash. */
export function Facts({ rows }: { rows: [string, ReactNode][] }) {
  return (
    <dl className="grid grid-cols-[minmax(96px,auto)_1fr] gap-x-6 gap-y-1.5 text-[13px] leading-5">
      {rows.map(([label, value]) => (
        <div key={label} className="contents">
          <dt className="text-muted">{label}</dt>
          <dd className="min-w-0 break-words">{value === null || value === undefined || value === '' ? <span className="text-dim">—</span> : value}</dd>
        </div>
      ))}
    </dl>
  );
}

export function Labels({ labels }: { labels: Record<string, string> | null | undefined }) {
  const entries = Object.entries(labels ?? {});
  if (entries.length === 0) return <span className="text-dim">—</span>;
  return (
    <span className="flex flex-wrap gap-1">
      {entries.map(([key, value]) => (
        <span key={key} className="max-w-full truncate rounded bg-panel-2 px-1.5 font-mono text-[11.5px] leading-5 text-code-fg" title={`${key}=${value}`}>
          {key}<span className="text-dim">=</span>{value}
        </span>
      ))}
    </span>
  );
}

export function Conditions({ conditions }: { conditions: Condition[] | null | undefined }) {
  const { t } = useTranslation('kube');
  const list = conditions ?? [];
  if (list.length === 0) return <p className="text-[13px] text-dim">{t('detail.none')}</p>;
  return (
    <ul className="flex flex-col divide-y divide-panel-2 rounded-lg border border-panel-2">
      {list.map(condition => {
        const tone: Tone = condition.status === 'True' ? 'ok' : condition.status === 'False' ? 'neutral' : 'warn';
        return (
          <li key={condition.type} className="flex items-start gap-2.5 px-3 py-2 text-[13px] leading-5">
            <Dot tone={tone} className="mt-1.5" />
            <div className="min-w-0 flex-1">
              <p className="flex flex-wrap items-baseline gap-x-2">
                <span className="font-medium">{condition.type}</span>
                <span className="text-xs text-muted">{condition.status}</span>
                {condition.reason && <span className="font-mono text-xs text-dim">{condition.reason}</span>}
              </p>
              {condition.message && <p className="break-words text-xs text-muted">{condition.message}</p>}
            </div>
            {condition.since && <span className="shrink-0 text-xs"><Age at={condition.since} /></span>}
          </li>
        );
      })}
    </ul>
  );
}

/** Events about an object, newest first, as compact rows. */
export function EventList({ events, onObject }: { events: KubeEvent[] | null | undefined; onObject?: (event: KubeEvent) => void }) {
  const { t } = useTranslation('kube');
  const list = events ?? [];
  if (list.length === 0) return <p className="text-[13px] text-dim">{t('events.none')}</p>;
  return (
    <ul className="flex flex-col divide-y divide-panel-2 rounded-lg border border-panel-2">
      {list.map((event, index) => (
        <li key={`${event.reason}-${event.object.name}-${event.last_seen ?? index}-${index}`} className="flex items-start gap-2.5 px-3 py-2 text-[13px] leading-5">
          <Dot tone={event.type === 'Warning' ? 'warn' : 'neutral'} className="mt-1.5" />
          <div className="min-w-0 flex-1">
            <p className="flex flex-wrap items-baseline gap-x-2">
              <span className={cx('font-medium', event.type === 'Warning' && 'text-warn')}>{event.reason}</span>
              {onObject ? (
                <button type="button" onClick={() => onObject(event)} className="motion-fast font-mono text-xs text-muted transition-colors hover:text-accent-fg">{event.object.kind}/{event.object.name}</button>
              ) : (
                <span className="font-mono text-xs text-dim">{event.object.kind}/{event.object.name}</span>
              )}
              {event.count > 1 && <span className="text-xs tabular-nums text-dim">×{formatNumber(event.count)}</span>}
            </p>
            <p className="break-words text-xs text-muted">{event.message}</p>
          </div>
          <span className="shrink-0 text-xs"><Age at={event.last_seen ?? event.first_seen} /></span>
        </li>
      ))}
    </ul>
  );
}

/** Pods in a drawer: status, name, readiness, restarts; a row opens the pod. */
export function PodRows({ pods, onOpen, showNode }: { pods: Pod[] | null | undefined; onOpen: (pod: Pod) => void; showNode?: boolean }) {
  const { t } = useTranslation('kube');
  const list = pods ?? [];
  if (list.length === 0) return <p className="text-[13px] text-dim">{t('pods.empty')}</p>;
  return (
    <ul className="flex flex-col divide-y divide-panel-2 rounded-lg border border-panel-2">
      {list.map(pod => (
        <li key={`${pod.namespace}/${pod.name}`}>
          <button type="button" onClick={() => onOpen(pod)} className="motion-fast group flex w-full items-center gap-3 px-3 py-2 text-left text-[13px] transition-colors hover:bg-panel-2">
            <PodStatus pod={pod} />
            <span className="min-w-0 flex-1 truncate font-mono text-xs">{pod.name}</span>
            {showNode && <span className="hidden max-w-[140px] truncate text-xs text-dim sm:block">{pod.node || '—'}</span>}
            <Ratio ready={pod.ready} total={pod.total} />
            <span className="w-10 text-right"><Restarts value={pod.restarts} /></span>
            <ChevronRight size={14} aria-hidden className="motion-fast shrink-0 text-dim transition-transform group-hover:translate-x-0.5" />
          </button>
        </li>
      ))}
    </ul>
  );
}

/** Content that eases in when its key changes after the first render: a drawer moving to another object. */
export function SwapIn({ token, children, className = '' }: { token: string; children: ReactNode; className?: string }) {
  const first = useRef(token);
  return <div key={token} className={cx(token !== first.current && 'ui-swap', className)}>{children}</div>;
}

/** Placeholder blocks while a drawer's object loads. */
export function DetailSkeleton() {
  const { t } = useTranslation('kube');
  return (
    <div role="status" aria-label={t('loading')} className="flex flex-col gap-3 px-5 py-5">
      {[0, 1, 2, 3, 4, 5, 6].map(row => (
        <div key={row} className="flex items-center gap-6">
          <span className="ui-skeleton h-3 w-20 rounded" />
          <span className="ui-skeleton h-3 rounded" style={{ width: `${30 + ((row * 19) % 45)}%` }} />
        </div>
      ))}
    </div>
  );
}
