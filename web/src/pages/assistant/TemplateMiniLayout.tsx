import type { BlockWidth, PageTemplate, TemplateBlock } from '../reports/types';
import { cx } from '../../ui/cx';
import type { AssistantTemplateOption } from './templates';

const widthSpanClass: Record<BlockWidth, string> = {
  full: 'col-span-12',
  'two-thirds': 'col-span-8',
  half: 'col-span-6',
  'one-third': 'col-span-4',
};

const categoryAccentBar: Record<string, string> = {
  incident: 'bg-bad/75',
  analysis: 'bg-accent-fg/80',
  periodic: 'bg-ok/75',
  chart: 'bg-info/80',
};

function BlockMicroGlyph({ block, compact }: { block: TemplateBlock; compact?: boolean }) {
  const type = block.type as string;
  if (type === 'chart' || type === 'sparkline') {
    const kind = block.kind ?? 'line';
    if (kind === 'bar' || kind === 'stacked_bar') {
      return (
        <div className="flex h-full w-full items-end gap-[2px] px-1 pb-0.5 pt-1" aria-hidden>
          <span className="h-[45%] flex-1 rounded-[1px] bg-info/45" />
          <span className="h-[80%] flex-1 rounded-[1px] bg-info/70" />
          <span className="h-[60%] flex-1 rounded-[1px] bg-info/55" />
          <span className="h-[95%] flex-1 rounded-[1px] bg-accent-fg/80" />
          {!compact && <span className="h-[52%] flex-1 rounded-[1px] bg-info/45" />}
        </div>
      );
    }
    if (kind === 'pie' || kind === 'donut') {
      return (
        <div className="flex h-full w-full items-center justify-center" aria-hidden>
          <span className={cx('rounded-full border-2 border-info/70 border-t-accent-fg', compact ? 'size-2.5' : 'size-4')} />
        </div>
      );
    }
    if (kind === 'gauge' || kind === 'progress') {
      return (
        <div className="flex h-full w-full items-center px-1" aria-hidden>
          <span className="h-1 w-full overflow-hidden rounded-full bg-line">
            <span className="block h-full w-[68%] rounded-full bg-ok/80" />
          </span>
        </div>
      );
    }
    return (
      <svg viewBox="0 0 48 16" preserveAspectRatio="none" className="block h-full w-full px-0.5" aria-hidden>
        <polyline
          fill="none"
          stroke="var(--color-info)"
          strokeWidth={compact ? '2.2' : '1.7'}
          strokeLinecap="round"
          strokeLinejoin="round"
          points="2,13 11,9 20,11 29,4 38,6 46,2"
        />
      </svg>
    );
  }

  if (type === 'stats' || type === 'scorecard') {
    return (
      <div className="flex h-full w-full items-center gap-1 px-1" aria-hidden>
        <span className="h-1.5 flex-1 rounded-xs bg-accent-fg/65" />
        <span className="h-1.5 flex-1 rounded-xs bg-fg/35" />
        <span className="h-1.5 flex-1 rounded-xs bg-ok/65" />
      </div>
    );
  }

  if (type === 'comparison' || type === 'compare_card') {
    return (
      <div className="flex h-full w-full items-center gap-1 px-1" aria-hidden>
        <span className="h-1.5 flex-1 rounded-xs bg-muted/40" />
        <span className="h-1.5 flex-1 rounded-xs bg-info/70" />
      </div>
    );
  }

  if (type === 'what_if') {
    return (
      <div className="flex h-full w-full flex-col justify-center gap-0.5 px-1" aria-hidden>
        <span className="relative block h-[2px] w-full rounded-full bg-line-strong">
          <span className="absolute -top-[2px] left-[62%] size-1.5 rounded-full bg-accent-fg" />
        </span>
        {!compact && (
          <span className="relative block h-[2px] w-full rounded-full bg-line-strong">
            <span className="absolute -top-[2px] left-[32%] size-1.5 rounded-full bg-info" />
          </span>
        )}
      </div>
    );
  }

  if (type === 'visual_canvas') {
    return (
      <div className="flex h-full w-full items-center justify-center gap-1 px-1" aria-hidden>
        <span className="size-2 rounded-xs bg-accent-fg/60" />
        <span className="h-1.5 flex-1 rounded-xs bg-info/45" />
      </div>
    );
  }

  if (type === 'timeline' || type === 'waterfall') {
    return (
      <div className="flex h-full w-full flex-col justify-center gap-[2px] px-1" aria-hidden>
        <span className="h-[2px] w-[55%] rounded-full bg-warn/75" />
        <span className="ml-[22%] h-[2px] w-[58%] rounded-full bg-info/70" />
      </div>
    );
  }

  if (type === 'topology') {
    return (
      <div className="flex h-full w-full items-center justify-center gap-1 px-1" aria-hidden>
        <span className="size-1.5 rounded-full bg-info/80" />
        <span className="h-px w-2 bg-line-strong" />
        <span className="size-1.5 rounded-full bg-accent-fg/85" />
        <span className="h-px w-2 bg-line-strong" />
        <span className="size-1.5 rounded-full bg-ok/80" />
      </div>
    );
  }

  if (type === 'callout') {
    return (
      <div className="flex h-full w-full items-center gap-1 px-1" aria-hidden>
        <span className="h-2.5 w-[2px] shrink-0 rounded-full bg-accent-fg/80" />
        <span className="h-1 w-[72%] rounded-full bg-muted/40" />
      </div>
    );
  }

  return (
    <div className="flex h-full w-full flex-col justify-center gap-[2px] px-1" aria-hidden>
      <span className="h-[2px] w-[85%] rounded-full bg-muted/35" />
      <span className="h-[2px] w-[62%] rounded-full bg-muted/25" />
    </div>
  );
}

/**
 * Crisp 12-column miniature schematic preview of a report template's block layout.
 * Used as a cover strip in ConvertReportDialog (`variant="card"`) and as a compact
 * layout indicator in TemplatePicker (`variant="icon"`).
 */
export function TemplateMiniLayout({
  template,
  variant = 'card',
  active = false,
}: {
  template: PageTemplate | AssistantTemplateOption;
  variant?: 'card' | 'icon';
  active?: boolean;
}) {
  const visibleBlocks = (template.blocks ?? []).filter(b => !b.fold);
  const blocks = (visibleBlocks.length > 0 ? visibleBlocks : template.blocks ?? []).slice(0, variant === 'icon' ? 4 : 6);
  const accentBar = categoryAccentBar[template.category ?? 'analysis'] ?? 'bg-accent-fg/75';

  if (variant === 'icon') {
    return (
      <span
        aria-hidden
        className={cx(
          'flex h-7 w-10 shrink-0 flex-col gap-[2px] overflow-hidden rounded-md border p-1 transition-colors motion-fast',
          active ? 'border-accent-fg/60 bg-panel' : 'border-line bg-bg/80',
        )}
      >
        <span className={cx('h-[2px] w-4 rounded-full', accentBar)} />
        <span className="grid flex-1 grid-cols-12 gap-[2px]">
          {blocks.length > 0 ? (
            blocks.map(blk => (
              <span
                key={blk.key}
                className={cx(
                  'min-h-[6px] overflow-hidden rounded-[2px] bg-panel-2/90',
                  widthSpanClass[blk.width] ?? 'col-span-12',
                )}
              >
                <BlockMicroGlyph block={blk} compact />
              </span>
            ))
          ) : (
            <span className="col-span-12 rounded-[2px] bg-panel-2/90" />
          )}
        </span>
      </span>
    );
  }

  return (
    <div
      aria-hidden
      className={cx(
        'relative flex h-[54px] w-full flex-col gap-1 overflow-hidden rounded-lg border px-2 py-1.5 transition-colors motion-fast',
        active ? 'border-accent-fg/35 bg-panel/95' : 'border-line/80 bg-panel/70',
      )}
    >
      <div className="flex items-center gap-1.5">
        <span className={cx('h-1 w-5 rounded-full', accentBar)} />
        <span className="h-1 w-10 rounded-full bg-line-strong/80" />
        <span className="ml-auto h-1 w-4 rounded-full bg-line/90" />
      </div>
      <div className="grid min-h-0 flex-1 grid-cols-12 gap-1">
        {blocks.length > 0 ? (
          blocks.map(blk => (
            <div
              key={blk.key}
              className={cx(
                'min-h-[14px] overflow-hidden rounded-[4px] border border-line/65 bg-panel-2/65',
                widthSpanClass[blk.width] ?? 'col-span-12',
              )}
            >
              <BlockMicroGlyph block={blk} />
            </div>
          ))
        ) : (
          <div className="col-span-12 rounded-[4px] border border-line/65 bg-panel-2/65" />
        )}
      </div>
    </div>
  );
}
