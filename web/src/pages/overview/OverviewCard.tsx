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
  /** Distribution of the available samples. */
  visual?: ReactNode;
}) {
  const showFooterTip = Boolean(detail && footer);
  return (
    <Link to={to} className="overview-module">
      <span className="overview-module-name">
        <Icon size={16} strokeWidth={1.75} aria-hidden />
        <span>{label}</span>
        <span className={live ? 'sr-only' : 'overview-module-action'}>{action}</span>
        <ArrowRight size={14} aria-hidden />
      </span>
      <span className="overview-module-value">
        <span className={live ? 'text-fg' : 'text-dim'}>{value}</span>
        {unit && <span className="shrink-0 whitespace-nowrap text-muted">{unit}</span>}
        {visual}
      </span>
      <span className="overview-module-state">
        {badge && <StatusPill tone={badge.tone}>{badge.label}</StatusPill>}
        {showFooterTip ? (
          <Tooltip content={footer}>
            <span className="min-w-0 flex-1 truncate text-muted">{detail}</span>
          </Tooltip>
        ) : (
          <span className="min-w-0 flex-1 break-words text-muted">{detail || footer}</span>
        )}
      </span>
    </Link>
  );
}
