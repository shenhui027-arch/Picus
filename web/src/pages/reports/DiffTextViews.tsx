import { useMemo } from 'react';
import { useTranslation } from 'react-i18next';
import { cx } from '../../ui/cx';
import { diffParagraphs, hasSentenceChanges, type PointDiffItem, type SentenceDiffSegment } from './diffText';

export type DiffViewMode = 'side-by-side' | 'unified';

export function SentenceDiffInline({ segments }: { segments: SentenceDiffSegment[] }) {
  return (
    <>
      {segments.map((seg, idx) => {
        if (seg.kind === 'removed') {
          return (
            <del
              key={idx}
              className="rounded bg-bad-soft px-1 py-px text-bad-text line-through decoration-bad/60"
            >
              {seg.text}
            </del>
          );
        }
        if (seg.kind === 'added') {
          return (
            <ins
              key={idx}
              className="rounded bg-ok-soft px-1 py-px font-medium text-ok no-underline"
            >
              {seg.text}
            </ins>
          );
        }
        return (
          <span key={idx} className="text-fg/85">
            {seg.text}
          </span>
        );
      })}
    </>
  );
}

export function SentenceDiffSide({
  segments,
  side,
}: {
  segments: SentenceDiffSegment[];
  side: 'before' | 'after';
}) {
  const visible = segments.filter(seg =>
    side === 'before' ? seg.kind !== 'added' : seg.kind !== 'removed',
  );
  if (visible.length === 0) {
    return <span className="text-dim">—</span>;
  }
  return (
    <>
      {visible.map((seg, idx) => {
        if (seg.kind === 'removed') {
          return (
            <span key={idx} className="rounded bg-bad-soft px-1 py-px text-bad-text">
              {seg.text}
            </span>
          );
        }
        if (seg.kind === 'added') {
          return (
            <span key={idx} className="rounded bg-ok-soft px-1 py-px font-medium text-ok">
              {seg.text}
            </span>
          );
        }
        return (
          <span key={idx} className="text-muted">
            {seg.text}
          </span>
        );
      })}
    </>
  );
}

export function PointListDiffView({
  items,
  viewMode,
  beforeLabel,
  afterLabel,
}: {
  items: PointDiffItem[];
  viewMode: DiffViewMode;
  beforeLabel: string;
  afterLabel: string;
}) {
  if (items.length === 0) return null;

  if (viewMode === 'unified') {
    return (
      <ul className="m-0 flex list-none flex-col gap-1.5 p-0 text-[13px] leading-5">
        {items.map((item, idx) => {
          if (item.kind === 'removed') {
            return (
              <li key={idx} className="flex items-start gap-2 rounded bg-bad-soft/35 px-2.5 py-1 text-bad-text">
                <span aria-hidden className="shrink-0 font-semibold select-none">−</span>
                <span className="min-w-0 break-words line-through decoration-bad/60">{item.beforeText}</span>
              </li>
            );
          }
          if (item.kind === 'added') {
            return (
              <li key={idx} className="flex items-start gap-2 rounded bg-ok-soft/35 px-2.5 py-1 text-ok">
                <span aria-hidden className="shrink-0 font-semibold select-none">+</span>
                <span className="min-w-0 break-words font-medium">{item.afterText}</span>
              </li>
            );
          }
          if (item.kind === 'changed' && item.segments) {
            return (
              <li key={idx} className="flex items-start gap-2 rounded bg-panel-2/40 px-2.5 py-1">
                <span aria-hidden className="shrink-0 font-semibold text-warn select-none">~</span>
                <span className="min-w-0 break-words">
                  <SentenceDiffInline segments={item.segments} />
                </span>
              </li>
            );
          }
          return (
            <li key={idx} className="flex items-start gap-2 px-2.5 py-0.5 text-muted">
              <span aria-hidden className="shrink-0 text-dim select-none">·</span>
              <span className="min-w-0 break-words">{item.afterText ?? item.beforeText}</span>
            </li>
          );
        })}
      </ul>
    );
  }

  const leftItems = items.filter(i => i.kind !== 'added');
  const rightItems = items.filter(i => i.kind !== 'removed');

  return (
    <div className="grid grid-cols-1 gap-4 lg:grid-cols-2">
      <div className="min-w-0 border-l-2 border-l-bad pl-3">
        <p className="m-0 mb-1.5 text-[12px] font-semibold leading-4 text-bad-text">{`− ${beforeLabel}`}</p>
        {leftItems.length === 0 ? (
          <p className="m-0 text-[13px] text-dim">—</p>
        ) : (
          <ul className="m-0 flex list-none flex-col gap-1.5 p-0 text-[13px] leading-5">
            {leftItems.map((item, idx) => (
              <li key={idx} className="flex items-start gap-1.5 break-words">
                <span
                  aria-hidden
                  className={cx(
                    'shrink-0 select-none',
                    item.kind === 'removed' ? 'font-semibold text-bad-text' : 'text-dim',
                  )}
                >
                  {item.kind === 'removed' ? '−' : '·'}
                </span>
                <span className="min-w-0 break-words">
                  {item.kind === 'changed' && item.segments ? (
                    <SentenceDiffSide segments={item.segments} side="before" />
                  ) : item.kind === 'removed' ? (
                    <span className="rounded bg-bad-soft px-1 py-px text-bad-text">{item.beforeText}</span>
                  ) : (
                    <span className="text-muted">{item.beforeText}</span>
                  )}
                </span>
              </li>
            ))}
          </ul>
        )}
      </div>

      <div className="min-w-0 border-l-2 border-l-ok pl-3">
        <p className="m-0 mb-1.5 text-[12px] font-semibold leading-4 text-ok">{`+ ${afterLabel}`}</p>
        {rightItems.length === 0 ? (
          <p className="m-0 text-[13px] text-dim">—</p>
        ) : (
          <ul className="m-0 flex list-none flex-col gap-1.5 p-0 text-[13px] leading-5">
            {rightItems.map((item, idx) => (
              <li key={idx} className="flex items-start gap-1.5 break-words">
                <span
                  aria-hidden
                  className={cx(
                    'shrink-0 select-none',
                    item.kind === 'added' ? 'font-semibold text-ok' : 'text-dim',
                  )}
                >
                  {item.kind === 'added' ? '+' : '·'}
                </span>
                <span className="min-w-0 break-words">
                  {item.kind === 'changed' && item.segments ? (
                    <SentenceDiffSide segments={item.segments} side="after" />
                  ) : item.kind === 'added' ? (
                    <span className="rounded bg-ok-soft px-1 py-px font-medium text-ok">{item.afterText}</span>
                  ) : (
                    <span className="text-muted">{item.afterText}</span>
                  )}
                </span>
              </li>
            ))}
          </ul>
        )}
      </div>
    </div>
  );
}

export function TextBodyDiffView({
  beforeBody,
  afterBody,
  viewMode,
  beforeLabel,
  afterLabel,
}: {
  beforeBody: string;
  afterBody: string;
  viewMode: DiffViewMode;
  beforeLabel: string;
  afterLabel: string;
}) {
  const { t } = useTranslation('reports');
  const paragraphs = useMemo(() => diffParagraphs(beforeBody, afterBody), [beforeBody, afterBody]);
  if (paragraphs.length === 0) return null;

  // Align matching paragraphs even after a one-sided insertion.
  const row = (segments: SentenceDiffSegment[], index: number) => {
    if (viewMode === 'unified') return <p key={index} className="m-0"><SentenceDiffInline segments={segments} /></p>;
    return (
      <div key={index} className="grid gap-x-5 gap-y-1.5 @min-[640px]/diff:grid-cols-2">
        {(['before', 'after'] as const).map(side => {
          const before = side === 'before';
          if (!segments.some(s => s.kind !== (before ? 'added' : 'removed'))) {
            return <div key={side} aria-hidden className="hidden @min-[640px]/diff:block" />;
          }
          return (
            <p key={side} className="m-0 min-w-0">
              <span className={cx('me-2 text-xs font-semibold @min-[640px]/diff:hidden', before ? 'text-bad-text' : 'text-ok')}>
                {before ? beforeLabel : afterLabel}
              </span>
              <SentenceDiffSide segments={segments} side={side} />
            </p>
          );
        })}
      </div>
    );
  };

  const rows = [];
  for (let i = 0; i < paragraphs.length;) {
    const start = i;
    while (i < paragraphs.length && !hasSentenceChanges(paragraphs[i])) i++;
    const count = i - start;
    if (count >= 3 && count < paragraphs.length) {
      rows.push(
        <details key={start} className="space-y-2">
          <summary className="cursor-pointer rounded bg-panel-2/50 px-3 py-1.5 text-xs font-medium text-muted hover:text-fg">
            {t('diff.unchangedParagraphs', { count })}
          </summary>
          {paragraphs.slice(start, i).map((segments, index) => row(segments, start + index))}
        </details>,
      );
    } else {
      for (let j = start; j < i; j++) rows.push(row(paragraphs[j], j));
    }
    if (i < paragraphs.length) {
      rows.push(row(paragraphs[i], i));
      i++;
    }
  }

  return (
    <div className="@container/diff space-y-2.5 text-[14px] leading-[22px] [overflow-wrap:anywhere]">
      {viewMode === 'side-by-side' && (
        <div className="hidden grid-cols-2 gap-5 text-xs font-semibold @min-[640px]/diff:grid">
          <span className="text-bad-text">{`− ${beforeLabel}`}</span>
          <span className="text-ok">{`+ ${afterLabel}`}</span>
        </div>
      )}
      {rows}
    </div>
  );
}
