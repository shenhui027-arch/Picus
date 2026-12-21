import { BarChart3, ChevronDown, ChevronUp, HelpCircle, Table2 } from 'lucide-react';
import { useState, type ReactNode } from 'react';
import { useTranslation } from 'react-i18next';
import { IconButton } from '../IconButton';
import { Tooltip } from '../Tooltip';

/** Shared wrapper adding Chart <-> Data Table switching, hint popover icon, and optional collapse. */
export function InteractiveChartFrame({
  title,
  hint,
  extra,
  showTableToggle = true,
  collapsible = false,
  defaultCollapsed = false,
  table,
  renderTable,
  children,
  className = '',
}: {
  title?: ReactNode;
  hint?: ReactNode;
  extra?: ReactNode;
  showTableToggle?: boolean;
  collapsible?: boolean;
  defaultCollapsed?: boolean;
  table?: ReactNode;
  renderTable?: () => ReactNode;
  children: ReactNode;
  className?: string;
}) {
  const { t } = useTranslation('ui');
  const [view, setView] = useState<'chart' | 'table'>('chart');
  const [collapsed, setCollapsed] = useState(defaultCollapsed);
  const hasTable = Boolean(renderTable || table);
  const hasToolbar = Boolean(title || hint || extra || (showTableToggle && hasTable) || collapsible);
  const hintLabel = typeof hint === 'string' ? hint : t('chart.interactionHint');

  return (
    <div className={`min-w-0 ${className}`}>
      {hasToolbar && (
        <div className="mb-1.5 flex flex-wrap items-center justify-between gap-2">
          <div className="flex min-w-0 items-center gap-1.5">
            {title && <span className="truncate text-xs font-medium text-muted">{title}</span>}
          </div>
          <div className="flex shrink-0 items-center gap-1">
            {!collapsed && extra}
            {!collapsed && hint && (
              <Tooltip content={hint}>
                <button
                  type="button"
                  aria-label={hintLabel}
                  className="motion-fast grid size-6 shrink-0 place-items-center rounded-md text-dim transition-colors hover:text-fg"
                >
                  <HelpCircle size={13} aria-hidden />
                </button>
              </Tooltip>
            )}
            {showTableToggle && hasTable && !collapsed && (
              <Tooltip content={t(view === 'chart' ? 'chart.tableView' : 'chart.chartView')}>
                <IconButton
                  size="sm"
                  label={t('chart.toggleView')}
                  aria-pressed={view === 'table'}
                  onClick={() => setView(v => (v === 'chart' ? 'table' : 'chart'))}
                >
                  {view === 'chart' ? <Table2 size={14} aria-hidden /> : <BarChart3 size={14} aria-hidden />}
                </IconButton>
              </Tooltip>
            )}
            {collapsible && (
              <IconButton
                size="sm"
                label={t(collapsed ? 'chart.expand' : 'chart.collapse')}
                aria-expanded={!collapsed}
                onClick={() => setCollapsed(v => !v)}
              >
                {collapsed ? <ChevronDown size={14} aria-hidden /> : <ChevronUp size={14} aria-hidden />}
              </IconButton>
            )}
          </div>
        </div>
      )}
      {!collapsed && (view === 'table' && hasTable ? (renderTable ? renderTable() : table) : children)}
    </div>
  );
}

// Preserve source precision alongside units from display formatters (e.g. 1.2k vs 1234).
export function selectionValue(value: number | null | undefined, format?: (v: number) => string): string {
  if (value == null || !Number.isFinite(value)) return '—';
  const raw = String(value);
  const label = format?.(value);
  if (!label) return raw;
  return label.startsWith(raw) && !/[\d.,]/.test(label[raw.length] ?? '') ? label : `${label} (${raw})`;
}
