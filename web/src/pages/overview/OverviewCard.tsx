import type { LucideIcon } from 'lucide-react';
import { ArrowRight } from 'lucide-react';
import type { ReactNode } from 'react';
import { Link } from 'react-router';
import { StatusPill, Tooltip, type Tone } from '../../ui';

/** One section of an overview page as a card: its headline number and health, and the way in. */
export function OverviewCard({
  to,
  icon: Icon,
  label,
  badge,
  value,
  unit,
  live,
  detail,
  footer,
  action,
  visual,
}: {
  to: string;
  icon: LucideIcon;
  label: string;
  badge: { tone: Tone; label: string } | null;
  /** '—' when there is nothing to count yet. */
  value: ReactNode;
  unit?: string;
  /** Whether the section has anything in it; an idle one is drawn quieter. */
  live: boolean;
  detail?: ReactNode;
  footer?: ReactNode;
  action: string;
  /** A small chart beside the number: how the count splits, or how full something is. */
  visual?: ReactNode;
}) {
  const iconTone = !live
    ? 'bg-panel-2/70 text-dim'
    : badge?.tone === 'bad'
      ? 'bg-bad-soft text-bad-text'
      : badge?.tone === 'warn'
        ? 'bg-warn-soft text-warn'
        : 'bg-accent-soft text-accent-text';

  return (
    <Link
      to={to}
      className="group motion-fast flex min-h-[156px] min-w-0 flex-col rounded-[10px] border border-line bg-panel p-4 transition-[background-color,border-color,transform] hover:-translate-y-px hover:border-line-strong hover:bg-panel-2/40 focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-accent"
    >
      <div className="flex items-start justify-between gap-3">
        <div className="flex min-w-0 items-center gap-2.5">
          <span className={`grid size-8 shrink-0 place-items-center rounded-lg ${iconTone}`}>
            <Icon size={16} strokeWidth={1.8} aria-hidden />
          </span>
          <span className="truncate text-sm font-semibold text-fg">{label}</span>
        </div>
        {badge && <StatusPill tone={badge.tone}>{badge.label}</StatusPill>}
      </div>

      <div className="my-3 flex min-h-[52px] items-center justify-between gap-3">
        <div className="flex items-baseline gap-2">
          <span className={`text-[28px] font-semibold leading-none tabular-nums tracking-tight ${live ? 'text-fg' : 'text-dim'}`}>{value}</span>
          {unit && <span className="text-xs text-dim">{unit}</span>}
        </div>
        {visual}
      </div>

      <div className="mt-auto flex flex-col gap-2 border-t border-panel-2 pt-2.5 text-xs">
        {detail && (
          <Tooltip content={detail} disabled={typeof detail !== 'string'}>
            <div className="truncate text-muted">{detail}</div>
          </Tooltip>
        )}
        <div className="flex items-center justify-between gap-2 text-dim">
          <span className="min-w-0 truncate">{footer}</span>
          <span className="motion-fast inline-flex shrink-0 items-center gap-1 font-medium text-muted group-hover:translate-x-0.5 group-hover:text-fg">
            {action}
            <ArrowRight size={13} aria-hidden />
          </span>
        </div>
      </div>
    </Link>
  );
}
