import { Lock, Sparkles } from 'lucide-react';
import { useLayoutEffect, useMemo, useRef, useState } from 'react';
import { useTranslation } from 'react-i18next';
import { cx } from '../../../ui/cx';
import type { BlockWidth, CoverBlock, PageKind, PageSnapshot, ResolvedBlock } from '../types';
import { PageView } from './PageView';

const VIRTUAL_W = 960;
const VIRTUAL_H = 540;

const kpiTypes = new Set(['stats', 'scorecard', 'comparison']);

function coverBlockWidth(block: CoverBlock, nonKpiCount: number): BlockWidth {
  if (kpiTypes.has(block.type)) return 'full';
  if (nonKpiCount <= 1) return 'full';
  if (nonKpiCount === 2) return 'half';
  return 'half';
}

function coverToSnapshot({
  cover,
  title,
  titleKey,
  summary,
  summaryKey,
}: {
  cover?: CoverBlock[] | null;
  title?: string;
  titleKey?: string;
  summary?: string;
  summaryKey?: string;
}): PageSnapshot {
  const raw = cover ?? [];
  const kpis = raw.filter(b => kpiTypes.has(b.type));
  const visuals = raw.filter(b => !kpiTypes.has(b.type));
  const ordered = [...kpis, ...visuals];
  const nonKpiCount = visuals.length;

  const blocks: ResolvedBlock[] = ordered.map(b => ({
    key: b.key,
    type: b.type,
    title: b.title,
    title_key: b.title_key,
    title_params: b.title_params,
    width: coverBlockWidth(b, nonKpiCount),
    state: b.state,
    truncated: b.truncated,
    data: b.kind && b.data && typeof b.data === 'object' && !('kind' in b.data)
      ? { ...(b.data as Record<string, unknown>), kind: b.kind }
      : b.data,
  }));

  return {
    header: {
      title: title ?? '',
      title_key: titleKey,
      summary: summary ?? '',
      summary_key: summaryKey,
    },
    blocks,
    sources: [],
  };
}

/**
 * Scaled-to-fit 16:9 live dashboard preview: renders the real `PageView` at a fixed
 * 960px virtual desktop width and scales down proportionally via ResizeObserver so
 * gallery cards, assistant artifacts, and template previews match the full report.
 */
export function CoverPreview({
  snapshot,
  cover,
  title,
  titleKey,
  summary,
  summaryKey,
  object,
  path,
  templateLabel,
  partial,
  status,
  kind,
  example,
}: {
  snapshot?: PageSnapshot;
  cover?: CoverBlock[] | null;
  title?: string;
  titleKey?: string;
  summary?: string;
  summaryKey?: string;
  object?: string;
  path?: string;
  templateLabel?: string;
  partial?: boolean;
  status?: string;
  kind?: PageKind | string;
  example?: boolean;
}) {
  const { t } = useTranslation('reports');
  const hostRef = useRef<HTMLDivElement>(null);
  const [scale, setScale] = useState(0.36);

  useLayoutEffect(() => {
    const el = hostRef.current;
    if (!el) return;
    const update = () => {
      const width = el.clientWidth;
      if (width > 0) setScale(width / VIRTUAL_W);
    };
    update();
    if (typeof ResizeObserver === 'undefined') return;
    const observer = new ResizeObserver(update);
    observer.observe(el);
    return () => observer.disconnect();
  }, []);

  const effectiveSnapshot = useMemo(() => {
    if (snapshot && (snapshot.blocks.length > 0 || !cover?.length)) return snapshot;
    const coverSnapshot = coverToSnapshot({
      cover,
      title: title || object,
      titleKey,
      summary,
      summaryKey,
    });
    return snapshot ? { ...snapshot, blocks: coverSnapshot.blocks } : coverSnapshot;
  }, [cover, object, snapshot, summary, summaryKey, title, titleKey]);

  const eyebrow =
    templateLabel ||
    (kind ? t(`kinds.${kind}`, { defaultValue: kind }) : '') ||
    object ||
    '';

  const hasContent = effectiveSnapshot.blocks.length > 0;

  return (
    <div
      ref={hostRef}
      className="relative aspect-[16/9] w-full select-none overflow-hidden rounded-t-[11px] border-b border-line bg-code-bg"
    >
      <div
        inert
        style={{
          width: VIRTUAL_W,
          minHeight: VIRTUAL_H,
          transform: `scale(${scale})`,
          transformOrigin: 'top left',
        }}
        className={cx(
          'pointer-events-none absolute left-0 top-0 px-6 pb-6 pt-5',
          'bg-[radial-gradient(circle_at_top_left,color-mix(in_srgb,var(--color-accent)_8%,transparent),transparent_55%)]',
        )}
      >
        <PageView
          snapshot={effectiveSnapshot}
          preview
          eyebrow={eyebrow}
          meta={path}
          status={status}
        />
        {!hasContent && (
          <div className="mt-4 flex h-64 items-center justify-center rounded-[10px] border border-dashed border-line-strong/70 bg-panel/40 text-sm text-dim">
            {t('blocks.missingData')}
          </div>
        )}
      </div>

      <div
        aria-hidden
        className="pointer-events-none absolute inset-x-0 bottom-0 h-10 bg-linear-to-t from-code-bg via-code-bg/40 to-transparent"
      />

      {(example || partial) && (
        <div className="pointer-events-none absolute right-2.5 top-2.5 flex items-center gap-1.5">
          {example && (
            <span className="inline-flex items-center gap-1 rounded bg-accent-soft/95 px-1.5 py-0.5 text-[10.5px] font-medium text-accent-text shadow-xs">
              <Sparkles size={10} aria-hidden />
              {t('templates.exampleBadge')}
            </span>
          )}
          {partial && (
            <span className="inline-flex items-center gap-1 rounded bg-warn-soft/95 px-1.5 py-0.5 text-[10.5px] text-warn shadow-xs">
              <Lock size={10} aria-hidden />
              {t('gallery.partialBadge')}
            </span>
          )}
        </div>
      )}
    </div>
  );
}
