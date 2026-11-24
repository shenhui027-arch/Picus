import {
  ArrowDownRight,
  ArrowLeft,
  ArrowLeftRight,
  ArrowRight,
  ArrowUpRight,
  CheckCircle2,
  GitCompare,
  Minus,
  MoveVertical,
} from 'lucide-react';
import { useEffect, useMemo, useState } from 'react';
import { useTranslation } from 'react-i18next';
import { Link, useParams, useSearchParams } from 'react-router';
import { ApiError } from '../../lib/api';
import {
  Badge,
  Button,
  buttonClass,
  EmptyState,
  IconButton,
  Page,
  PageHeader,
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
  ToggleChips,
  type Tone,
} from '../../ui';
import { cx } from '../../ui/cx';
import { useTimezone } from '../incidents/time';
import { describeError, usePageDetail, usePageDiff } from './api';
import { localizeSnapshotBlocks, PageBlockCard } from './blocks/PageView';
import { PageRenderContext } from './blocks/RichText';
import { extractBlockMetricDeltas, extractHeaderMetricDeltas, type MetricDelta } from './diffMetrics';
import { formatMetricValue } from './format';
import { usePageLabels } from './labels';
import type { BlockChange, BlockChangeKind, DiffHeader, HeaderDiff, ResolvedBlock } from './types';

type DiffViewMode = 'side-by-side' | 'unified';
type ChangeFilter = 'all' | BlockChangeKind;

const changeBadgeTone: Record<BlockChangeKind, Tone> = {
  added: 'ok',
  removed: 'bad',
  changed: 'warn',
  moved: 'info',
};

const changeStripeClass: Record<BlockChangeKind, string> = {
  added: 'border-l-[3px] border-l-ok',
  removed: 'border-l-[3px] border-l-bad',
  changed: 'border-l-[3px] border-l-warn',
  moved: 'border-l-[3px] border-l-info',
};

function primaryChangeKind(changes: BlockChangeKind[]): BlockChangeKind {
  if (changes.includes('added')) return 'added';
  if (changes.includes('removed')) return 'removed';
  if (changes.includes('changed')) return 'changed';
  return 'moved';
}

function DeltaPillStrip({ deltas }: { deltas: MetricDelta[] }) {
  const { t } = useTranslation('reports');
  if (deltas.length === 0) return null;

  return (
    <div className="border-b border-panel-2 bg-bg/45 px-4 py-2.5">
      <p className="m-0 mb-2 text-[11px] font-medium text-dim">{t('diff.numericChanges')}</p>
      <div className="grid grid-cols-1 gap-2 sm:grid-cols-2 lg:grid-cols-3">
        {deltas.map(d => {
          const Arrow =
            d.direction === 'up'
              ? ArrowUpRight
              : d.direction === 'down'
                ? ArrowDownRight
                : Minus;
          const deltaTone =
            d.direction === 'up'
              ? 'text-warn'
              : d.direction === 'down'
                ? 'text-info'
                : 'text-muted';
          return (
            <div
              key={d.key}
              className="flex min-w-0 flex-col gap-1 rounded-lg border border-panel-2 bg-panel px-2.5 py-2"
            >
              <div className="flex items-center justify-between gap-2">
                <span className="truncate text-[11.5px] font-medium text-muted" title={d.label}>
                  {d.label}
                </span>
                {d.deltaText && (
                  <span className={cx('inline-flex shrink-0 items-center gap-0.5 font-mono text-[11.5px] font-semibold tabular-nums', deltaTone)}>
                    <Arrow size={12} aria-hidden />
                    <span>{d.deltaText}</span>
                    {d.percentText && <span className="text-[10.5px] opacity-85">({d.percentText})</span>}
                  </span>
                )}
              </div>
              <div className="flex flex-wrap items-center gap-1.5 font-mono text-xs tabular-nums">
                <span className="text-muted">{d.beforeText}</span>
                <ArrowRight size={11} aria-hidden className="shrink-0 text-dim" />
                <span className="font-semibold text-fg">{d.afterText}</span>
              </div>
            </div>
          );
        })}
      </div>
    </div>
  );
}

function HeaderSnapshotCard({
  header,
  label,
  tint,
}: {
  header: DiffHeader;
  label: string;
  tint: 'before' | 'after';
}) {
  const { t } = useTranslation('reports');
  const { resolveLabel } = usePageLabels();
  const title = resolveLabel(header.title_key, header.title);
  const summary = resolveLabel(header.summary_key, header.summary);

  return (
    <div
      className={cx(
        'flex flex-col gap-2 rounded-lg border p-3',
        tint === 'before'
          ? 'border-bad-line/50 bg-bad-soft/15'
          : 'border-ok-line/50 bg-ok-soft/15',
      )}
    >
      <div className="flex items-center justify-between gap-2">
        <span className="font-mono text-[11px] font-semibold text-muted">{label}</span>
        <div className="flex flex-wrap items-center gap-1.5">
          {header.object && (
            <span className="rounded bg-panel-2 px-1.5 py-px font-mono text-[10.5px] text-muted">
              {header.object}
            </span>
          )}
          {header.status && (
            <Badge tone="neutral">
              {t(`table.values.${header.status}`, { defaultValue: header.status })}
            </Badge>
          )}
        </div>
      </div>

      {title && (
        <div>
          <span className="text-[10.5px] text-dim">{t('diff.fieldTitle')}</span>
          <p className="m-0 break-words text-sm font-semibold text-fg">{title}</p>
        </div>
      )}

      {summary && (
        <div>
          <span className="text-[10.5px] text-dim">{t('diff.fieldSummary')}</span>
          <p className="m-0 break-words text-xs leading-5 text-muted">{summary}</p>
        </div>
      )}

      {header.points && header.points.length > 0 && (
        <ul className="m-0 flex list-disc flex-col gap-1 pl-4 text-xs leading-5 text-muted">
          {header.points.map((pt, idx) => (
            <li key={idx} className="break-words">{pt}</li>
          ))}
        </ul>
      )}

      {header.badges && header.badges.length > 0 && (
        <div className="flex flex-wrap items-center gap-1.5 pt-1">
          {header.badges.map((badge, idx) => (
            <span
              key={`${badge.ref}-${badge.pick}-${idx}`}
              className="inline-flex items-center gap-1.5 rounded border border-panel-2 bg-bg/60 px-2 py-0.5 text-[11.5px]"
            >
              <span className="text-dim">{resolveLabel(badge.label_key, badge.label) || badge.pick}</span>
              <span className="font-mono font-semibold tabular-nums text-fg">
                {badge.state === 'missing' ? '—' : formatMetricValue(badge.value, badge.unit)}
              </span>
            </span>
          ))}
        </div>
      )}
    </div>
  );
}

function HeaderDiffSection({
  header,
  from,
  to,
  previousIssue,
  viewMode,
}: {
  header: HeaderDiff;
  from: number;
  to: number;
  previousIssue: boolean;
  viewMode: DiffViewMode;
}) {
  const { t } = useTranslation('reports');
  const { resolveLabel } = usePageLabels();
  const deltas = useMemo(
    () => extractHeaderMetricDeltas(header, resolveLabel),
    [header, resolveLabel],
  );

  return (
    <section className="overflow-hidden rounded-[10px] border border-line border-l-[3px] border-l-warn bg-panel">
      <div className="flex flex-wrap items-center justify-between gap-2 border-b border-panel-2 px-4 py-2.5">
        <div className="flex items-center gap-2">
          <h2 className="m-0 text-[13px] font-semibold text-fg">{t('diff.headerTitle')}</h2>
          <Badge tone="warn">{t('diff.badges.changed')}</Badge>
        </div>
      </div>

      <DeltaPillStrip deltas={deltas} />

      <div
        className={cx(
          'grid gap-3 p-4',
          viewMode === 'side-by-side' ? 'grid-cols-1 lg:grid-cols-2' : 'grid-cols-1',
        )}
      >
        <HeaderSnapshotCard header={header.before} label={previousIssue ? t('diff.previousIssue') : `v${from}`} tint="before" />
        <HeaderSnapshotCard header={header.after} label={previousIssue ? t('diff.currentIssue') : `v${to}`} tint="after" />
      </div>
    </section>
  );
}

function BlockDiffCard({
  change,
  from,
  to,
  previousIssue,
  viewMode,
  timezone,
}: {
  change: BlockChange;
  from: number;
  to: number;
  previousIssue: boolean;
  viewMode: DiffViewMode;
  timezone: string | undefined;
}) {
  const { t } = useTranslation('reports');
  const { resolveLabel } = usePageLabels();
  const beforeLabel = previousIssue ? t('diff.previousIssue') : t('diff.beforeLabel', { version: from });
  const afterLabel = previousIssue ? t('diff.currentIssue') : t('diff.afterLabel', { version: to });

  const localizedBefore = useMemo(() => {
    if (!change.before) return undefined;
    return localizeSnapshotBlocks([change.before], undefined, resolveLabel, t)[0];
  }, [change.before, resolveLabel, t]);

  const localizedAfter = useMemo(() => {
    if (!change.after) return undefined;
    return localizeSnapshotBlocks([change.after], undefined, resolveLabel, t)[0];
  }, [change.after, resolveLabel, t]);

  const deltas = useMemo(() => {
    if (!localizedBefore || !localizedAfter || !change.changes.includes('changed')) return [];
    return extractBlockMetricDeltas(localizedBefore, localizedAfter, resolveLabel, t);
  }, [change.changes, localizedAfter, localizedBefore, resolveLabel, t]);

  const sample: ResolvedBlock | undefined = localizedAfter ?? localizedBefore;
  const heading =
    sample?.title ||
    (sample ? t(`blocks.defaultTitle.${sample.type}`, { defaultValue: sample.type }) : change.key);
  const primary = primaryChangeKind(change.changes);
  const movedOnly = change.changes.length === 1 && change.changes[0] === 'moved';
  const movedPos =
    change.before_index !== undefined && change.after_index !== undefined
      ? t('diff.movedFromTo', { from: change.before_index + 1, to: change.after_index + 1 })
      : null;

  const renderContextValue = useMemo(
    () => ({ sources: new Map(), timezone, staticMode: true }),
    [timezone],
  );

  return (
    <section
      className={cx(
        'overflow-hidden rounded-[10px] border border-line bg-panel',
        changeStripeClass[primary],
      )}
    >
      <div className="flex flex-wrap items-center justify-between gap-2 border-b border-panel-2 px-4 py-2.5">
        <div className="flex min-w-0 flex-wrap items-center gap-2">
          <h2 className="m-0 truncate text-[13.5px] font-semibold text-fg">{heading}</h2>
          {sample && (
            <span className="rounded bg-panel-2 px-1.5 py-px font-mono text-[10.5px] text-dim">
              {sample.type}
            </span>
          )}
          <span className="font-mono text-[10.5px] text-dim">#{change.key}</span>
        </div>

        <div className="flex flex-wrap items-center gap-1.5">
          {change.changes.map(kind => (
            <Badge key={kind} tone={changeBadgeTone[kind]}>
              {t(`diff.badges.${kind}`)}
            </Badge>
          ))}
          {movedPos && (
            <span className="inline-flex items-center gap-1 rounded border border-panel-2 bg-bg/60 px-1.5 py-px font-mono text-[11px] text-info">
              <MoveVertical size={11} aria-hidden />
              {movedPos}
            </span>
          )}
        </div>
      </div>

      <DeltaPillStrip deltas={deltas} />

      <PageRenderContext.Provider value={renderContextValue}>
        {movedOnly && localizedAfter ? (
          <div className="space-y-2.5 p-4">
            <p className="m-0 text-xs text-muted">{t('diff.movedOnlyNote')}</p>
            <PageBlockCard block={localizedAfter} staticMode compact spanCols={12} />
          </div>
        ) : viewMode === 'side-by-side' ? (
          <div className="grid grid-cols-1 gap-3 p-4 xl:grid-cols-2">
            <div className="flex min-w-0 flex-col gap-2">
              <div className="flex items-center justify-between text-[11px] font-mono">
                <span className="font-semibold text-muted">{beforeLabel}</span>
                {change.before_index !== undefined && (
                  <span className="text-dim">#{change.before_index + 1}</span>
                )}
              </div>
              {localizedBefore ? (
                <div className="rounded-lg border border-bad-line/40 bg-bad-soft/10 p-2">
                  <PageBlockCard block={localizedBefore} staticMode compact spanCols={12} />
                </div>
              ) : (
                <div className="flex min-h-24 items-center justify-center rounded-lg border border-dashed border-line bg-bg/35 px-3 py-6 text-xs text-dim">
                  {previousIssue ? t('diff.notInPreviousIssue') : t('diff.notInVersion', { version: from })}
                </div>
              )}
            </div>

            <div className="flex min-w-0 flex-col gap-2">
              <div className="flex items-center justify-between text-[11px] font-mono">
                <span className="font-semibold text-muted">{afterLabel}</span>
                {change.after_index !== undefined && (
                  <span className="text-dim">#{change.after_index + 1}</span>
                )}
              </div>
              {localizedAfter ? (
                <div className="rounded-lg border border-ok-line/40 bg-ok-soft/10 p-2">
                  <PageBlockCard block={localizedAfter} staticMode compact spanCols={12} />
                </div>
              ) : (
                <div className="flex min-h-24 items-center justify-center rounded-lg border border-dashed border-line bg-bg/35 px-3 py-6 text-xs text-dim">
                  {previousIssue ? t('diff.notInCurrentIssue') : t('diff.removedInVersion', { version: to })}
                </div>
              )}
            </div>
          </div>
        ) : (
          <div className="flex flex-col gap-3 p-4">
            {localizedBefore && (
              <div className="flex flex-col gap-1.5">
                <span className="font-mono text-[11px] font-semibold text-bad-text">
                  {`− ${beforeLabel}`}
                </span>
                <div className="rounded-lg border border-bad-line/50 bg-bad-soft/15 p-2">
                  <PageBlockCard block={localizedBefore} staticMode compact spanCols={12} />
                </div>
              </div>
            )}
            {localizedAfter && (
              <div className="flex flex-col gap-1.5">
                <span className="font-mono text-[11px] font-semibold text-ok">
                  {`+ ${afterLabel}`}
                </span>
                <div className="rounded-lg border border-ok-line/50 bg-ok-soft/15 p-2">
                  <PageBlockCard block={localizedAfter} staticMode compact spanCols={12} />
                </div>
              </div>
            )}
          </div>
        )}
      </PageRenderContext.Provider>
    </section>
  );
}

function DiffSkeleton() {
  return (
    <div className="space-y-4 animate-pulse motion-reduce:animate-none">
      <div className="h-32 rounded-[10px] border border-panel-2 bg-panel" />
      <div className="h-56 rounded-[10px] border border-panel-2 bg-panel" />
    </div>
  );
}

export function ReportDiffPage() {
  const { t } = useTranslation('reports');
  const { resolveLabel } = usePageLabels();
  const timezone = useTimezone();
  const { id: rawId } = useParams<{ id: string }>();
  const [searchParams, setSearchParams] = useSearchParams();
  const previousIssue = searchParams.get('previous') === '1';
  const [viewMode, setViewMode] = useState<DiffViewMode>('side-by-side');
  const [changeFilter, setChangeFilter] = useState<ChangeFilter>('all');

  const pageId = useMemo(() => {
    const n = Number.parseInt(rawId ?? '', 10);
    return Number.isFinite(n) && n > 0 ? n : null;
  }, [rawId]);

  const rawFrom = searchParams.get('from');
  const rawTo = searchParams.get('to');
  const parsedFrom = useMemo(() => {
    const n = Number.parseInt(rawFrom ?? '', 10);
    return Number.isFinite(n) && n > 0 ? n : null;
  }, [rawFrom]);
  const parsedTo = useMemo(() => {
    const n = Number.parseInt(rawTo ?? '', 10);
    return Number.isFinite(n) && n > 0 ? n : null;
  }, [rawTo]);

  const detail = usePageDetail(pageId, null);
  const page = detail.data;

  useEffect(() => {
    if (previousIssue || !page || page.current_version < 2) return;
    if (parsedFrom !== null && parsedTo !== null) return;
    const defaultFrom = parsedFrom ?? Math.max(1, page.current_version - 1);
    const defaultTo = parsedTo ?? page.current_version;
    setSearchParams(
      prev => {
        const next = new URLSearchParams(prev);
        next.set('from', String(defaultFrom));
        next.set('to', String(defaultTo));
        return next;
      },
      { replace: true },
    );
  }, [page, parsedFrom, parsedTo, previousIssue, setSearchParams]);

  const fromVersion = parsedFrom ?? (page && page.current_version >= 2 ? page.current_version - 1 : null);
  const toVersion = parsedTo ?? (page && page.current_version >= 2 ? page.current_version : null);

  const diffQuery = usePageDiff(pageId, fromVersion, toVersion, previousIssue);

  const versionOptions = useMemo(() => {
    const set = new Set<number>();
    if (page && page.current_version > 0) {
      const maxCount = Math.min(20, page.current_version);
      for (let i = 0; i < maxCount; i += 1) {
        const v = page.current_version - i;
        if (v >= 1) set.add(v);
      }
    }
    if (fromVersion !== null) set.add(fromVersion);
    if (toVersion !== null) set.add(toVersion);
    return [...set].sort((a, b) => b - a);
  }, [fromVersion, page, toVersion]);

  const setPair = (nextFrom: number | null, nextTo: number | null) => {
    setSearchParams(
      prev => {
        const next = new URLSearchParams(prev);
        if (nextFrom !== null) next.set('from', String(nextFrom));
        if (nextTo !== null) next.set('to', String(nextTo));
        return next;
      },
      { replace: true },
    );
  };

  const diff = diffQuery.isError ? undefined : diffQuery.data;
  const counts = useMemo(() => {
    const c: Record<BlockChangeKind, number> = { added: 0, removed: 0, changed: 0, moved: 0 };
    for (const b of diff?.blocks ?? []) {
      for (const kind of b.changes) c[kind] += 1;
    }
    return c;
  }, [diff]);

  const activeCategories = (Object.keys(counts) as BlockChangeKind[]).filter(k => counts[k] > 0).length;
  const filteredBlocks = useMemo(() => {
    if (!diff) return [];
    if (changeFilter === 'all') return diff.blocks;
    return diff.blocks.filter(b => b.changes.includes(changeFilter));
  }, [changeFilter, diff]);

  if (pageId === null) {
    return (
      <Page>
        <PageHeader
          title={t('detail.invalidTitle')}
          actions={
            <Link to="/reports" className={buttonClass({ variant: 'secondary', size: 'sm' })}>
              <ArrowLeft size={13} aria-hidden />
              {t('detail.backToGallery')}
            </Link>
          }
        />
        <EmptyState title={t('detail.invalidTitle')}>{t('detail.invalidHint')}</EmptyState>
      </Page>
    );
  }

  const pageTitle = page
    ? resolveLabel(page.title_key, page.title) || t('detail.loadingTitle', { id: pageId })
    : t('detail.loadingTitle', { id: pageId });

  const backTarget =
    !previousIssue && page && toVersion && toVersion !== page.current_version
      ? `/reports/${pageId}/v/${toVersion}`
      : `/reports/${pageId}`;

  const isVersionUnavailable =
    diffQuery.error instanceof ApiError && diffQuery.error.code === 'pages.version_unavailable';
  const isPreviousIssueUnavailable =
    diffQuery.error instanceof ApiError && diffQuery.error.code === 'pages.previous_issue_unavailable';
  const isPage404 =
    (detail.error instanceof ApiError && detail.error.status === 404) ||
    (diffQuery.error instanceof ApiError && diffQuery.error.status === 404 && !isVersionUnavailable && !isPreviousIssueUnavailable);

  return (
    <Page>
      <header className="flex flex-col gap-3">
        <div className="flex flex-wrap items-center justify-between gap-2">
          <Link
            to={backTarget}
            className="motion-fast inline-flex items-center gap-1.5 text-xs font-medium text-muted transition-colors hover:text-fg"
          >
            <ArrowLeft size={13} aria-hidden />
            <span>{t('diff.backToReport')}</span>
          </Link>
        </div>

        <div className="flex flex-wrap items-center gap-2.5">
          <h1 className="m-0 break-words text-[20px] font-semibold leading-snug tracking-tight text-fg sm:text-[22px]">
            {pageTitle}
          </h1>
          <Badge tone="accent">
            <span className="inline-flex items-center gap-1">
              <GitCompare size={11} aria-hidden />
              {t(previousIssue ? 'diff.comparePreviousIssue' : 'diff.title')}
            </span>
          </Badge>
        </div>
      </header>

      <div className="flex flex-wrap items-center justify-between gap-3 rounded-[10px] border border-line bg-panel p-3">
        <div className="flex flex-wrap items-center gap-2">
          {previousIssue && diff?.before_path && diff.after_path && (
            <>
              <Link to={diff.before_path} className={buttonClass({ variant: 'secondary', size: 'sm' })}>
                {t('diff.previousIssue')} <span className="font-mono text-dim">v{diff.from}</span>
              </Link>
              <Link to={diff.after_path} className={buttonClass({ variant: 'secondary', size: 'sm' })}>
                {t('diff.currentIssue')} <span className="font-mono text-dim">v{diff.to}</span>
              </Link>
            </>
          )}
          {!previousIssue && fromVersion !== null && toVersion !== null && versionOptions.length > 0 && (
            <>
              <div className="flex items-center gap-1.5">
                <span className="text-xs text-dim">{t('diff.fromLabel')}</span>
                <div className="min-w-[8.5rem] shrink-0">
                  <Select
                    value={String(fromVersion)}
                    onValueChange={val => setPair(Number.parseInt(val, 10), toVersion)}
                  >
                    <SelectTrigger className="h-8 w-auto min-w-[8.5rem] whitespace-nowrap font-mono text-xs" aria-label={t('diff.fromLabel')}>
                      <SelectValue />
                    </SelectTrigger>
                    <SelectContent>
                      {versionOptions.map(v => (
                        <SelectItem key={v} value={String(v)}>
                          {page && v === page.current_version
                            ? t('detail.versionLatest', { version: v })
                            : `v${v}`}
                        </SelectItem>
                      ))}
                    </SelectContent>
                  </Select>
                </div>
              </div>

              <IconButton
                label={t('diff.swap')}
                onClick={() => setPair(toVersion, fromVersion)}
              >
                <ArrowLeftRight size={14} aria-hidden />
              </IconButton>

              <div className="flex items-center gap-1.5">
                <span className="text-xs text-dim">{t('diff.toLabel')}</span>
                <div className="min-w-[8.5rem] shrink-0">
                  <Select
                    value={String(toVersion)}
                    onValueChange={val => setPair(fromVersion, Number.parseInt(val, 10))}
                  >
                    <SelectTrigger className="h-8 w-auto min-w-[8.5rem] whitespace-nowrap font-mono text-xs" aria-label={t('diff.toLabel')}>
                      <SelectValue />
                    </SelectTrigger>
                    <SelectContent>
                      {versionOptions.map(v => (
                        <SelectItem key={v} value={String(v)}>
                          {page && v === page.current_version
                            ? t('detail.versionLatest', { version: v })
                            : `v${v}`}
                        </SelectItem>
                      ))}
                    </SelectContent>
                  </Select>
                </div>
              </div>
            </>
          )}
        </div>

        <ToggleChips
          single
          aria-label={t('diff.viewMode')}
          value={[viewMode]}
          onChange={vals => {
            const next = vals[0] as DiffViewMode | undefined;
            if (next) setViewMode(next);
          }}
          options={[
            { value: 'side-by-side', label: t('diff.sideBySide') },
            { value: 'unified', label: t('diff.unified') },
          ]}
        />
      </div>

      {isPage404 ? (
        <div className="rounded-[12px] border border-line bg-panel">
          <EmptyState
            tone="neutral"
            title={t('detail.notFoundTitle')}
            action={
              <Link to="/reports" className={buttonClass({ variant: 'secondary', size: 'sm' })}>
                <ArrowLeft size={13} aria-hidden />
                {t('detail.backToGallery')}
              </Link>
            }
          >
            {describeError(detail.error ?? diffQuery.error, t('detail.notFoundHint'))}
          </EmptyState>
        </div>
      ) : isPreviousIssueUnavailable ? (
        <div className="rounded-[12px] border border-line bg-panel">
          <EmptyState title={t('diff.previousIssueUnavailable')} />
        </div>
      ) : isVersionUnavailable ? (
        <div className="rounded-[12px] border border-warn/35 bg-warn-soft/20">
          <EmptyState
            tone="neutral"
            title={t('diff.versionUnavailableTitle')}
            action={
              <div className="flex flex-wrap items-center gap-2">
                {page && page.current_version >= 2 && (
                  <Button
                    size="sm"
                    variant="primary"
                    onClick={() => setPair(page.current_version - 1, page.current_version)}
                  >
                    {t('diff.compareLatestTwo', {
                      from: page.current_version - 1,
                      to: page.current_version,
                    })}
                  </Button>
                )}
                <Link to={`/reports/${pageId}`} className={buttonClass({ variant: 'secondary', size: 'sm' })}>
                  {t('detail.backToLatest')}
                </Link>
              </div>
            }
          >
            {t('diff.versionUnavailableHint')}
          </EmptyState>
        </div>
      ) : !previousIssue && page && page.current_version < 2 && (fromVersion === null || toVersion === null || fromVersion === toVersion) ? (
        <div className="rounded-[12px] border border-line bg-panel">
          <EmptyState
            title={t('diff.singleVersionNotice')}
            action={
              <Link to={`/reports/${pageId}`} className={buttonClass({ variant: 'secondary', size: 'sm' })}>
                {t('diff.backToReport')}
              </Link>
            }
          />
        </div>
      ) : !previousIssue && fromVersion !== null && toVersion !== null && fromVersion === toVersion ? (
        <div className="rounded-[12px] border border-line bg-panel">
          <EmptyState title={t('diff.sameVersionNotice', { version: fromVersion })} />
        </div>
      ) : detail.isPending || diffQuery.isPending ? (
        <DiffSkeleton />
      ) : diffQuery.isError ? (
        <div className="rounded-[12px] border border-line bg-panel">
          <EmptyState
            tone="bad"
            title={t('diff.loadFailed')}
            action={
              <Button size="sm" variant="primary" onClick={() => void diffQuery.refetch()}>
                {t('gallery.retry')}
              </Button>
            }
          >
            {describeError(diffQuery.error, t('detail.notFoundHint'))}
          </EmptyState>
        </div>
      ) : !diff ? null : !diff.header && diff.blocks.length === 0 ? (
        <div className="flex items-center gap-2.5 rounded-[12px] border border-ok-line/60 bg-ok-soft/20 px-4 py-4">
          <CheckCircle2 size={18} aria-hidden className="shrink-0 text-ok" />
          <div>
            <p className="m-0 text-sm font-semibold text-fg">
              {previousIssue ? t('diff.noIssueChanges') : t('diff.noChangesTitle', { from: diff.from, to: diff.to })}
            </p>
            <p className="m-0 mt-0.5 text-xs text-muted">{t('diff.noChangesHint')}</p>
          </div>
        </div>
      ) : (
        <div className="space-y-4">
          <div className="flex flex-wrap items-center justify-between gap-2.5">
            <div className="flex flex-wrap items-center gap-1.5">
              {counts.added > 0 && <Badge tone="ok">{t('diff.summary.added', { count: counts.added })}</Badge>}
              {counts.removed > 0 && <Badge tone="bad">{t('diff.summary.removed', { count: counts.removed })}</Badge>}
              {counts.changed > 0 && <Badge tone="warn">{t('diff.summary.changed', { count: counts.changed })}</Badge>}
              {counts.moved > 0 && <Badge tone="info">{t('diff.summary.moved', { count: counts.moved })}</Badge>}
            </div>

            {activeCategories > 1 && (
              <ToggleChips
                single
                aria-label={t('diff.filterAll')}
                value={[changeFilter]}
                onChange={vals => {
                  const next = (vals[0] as ChangeFilter | undefined) ?? 'all';
                  setChangeFilter(next);
                }}
                options={[
                  { value: 'all', label: t('diff.filterAll') },
                  ...(counts.added > 0 ? [{ value: 'added', label: t('diff.badges.added') }] : []),
                  ...(counts.removed > 0 ? [{ value: 'removed', label: t('diff.badges.removed') }] : []),
                  ...(counts.changed > 0 ? [{ value: 'changed', label: t('diff.badges.changed') }] : []),
                  ...(counts.moved > 0 ? [{ value: 'moved', label: t('diff.badges.moved') }] : []),
                ]}
              />
            )}
          </div>

          {diff.header && (changeFilter === 'all' || changeFilter === 'changed') && (
            <HeaderDiffSection header={diff.header} from={diff.from} to={diff.to} previousIssue={previousIssue} viewMode={viewMode} />
          )}

          {filteredBlocks.length === 0 ? (
            diff.header && (changeFilter === 'all' || changeFilter === 'changed') ? null : (
              <div className="rounded-[12px] border border-line bg-panel">
                <EmptyState title={t('diff.emptyFiltered')} />
              </div>
            )
          ) : (
            <div className="space-y-3.5">
              {filteredBlocks.map(change => (
                <BlockDiffCard
                  key={change.key}
                  change={change}
                  from={diff.from}
                  to={diff.to}
                  previousIssue={previousIssue}
                  viewMode={viewMode}
                  timezone={timezone}
                />
              ))}
            </div>
          )}
        </div>
      )}
    </Page>
  );
}
