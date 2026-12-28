import type { MouseEvent } from 'react';
import { useTranslation } from 'react-i18next';
import { formatPercent } from '../../../lib/format';
import { Tooltip } from '../../../ui';
import { NodeRestartMark } from '../../restarts/RestartMark';
import type { MapTier } from './api';
import { dualEdgeRuntimes, type DeployCard, type DeployChip, type DeployHostInfo } from './deployModel';
import { middleEllipsisToWidth, statusDotClass, statusDotShape, tierTokens, tierTone } from './visual';

/** Compact 16px tier badge inside a 24px deployment chip (audit §3.6: tier colors <= 24px). */
function ChipTierBadge({ tier, abbr }: { tier: MapTier; abbr: string }) {
  const kind = tier === 'app' ? 'service' : tier === 'data' ? 'middleware' : 'middleware';
  const tone = tierTone({ kind, tier, role: '' });
  const tokens = tierTokens(tone);
  const label = (abbr || '••').slice(0, 2);

  if (tier === 'app') {
    return (
      <svg aria-hidden width="16" height="16" viewBox="0 0 16 16" fill="none" className="shrink-0">
        <polygon
          points="8,1.5 13.6,4.75 13.6,11.25 8,14.5 2.4,11.25 2.4,4.75"
          fill={tokens.soft}
          stroke={tokens.fg}
          strokeWidth="1.3"
          strokeLinejoin="round"
        />
        <circle cx="8" cy="8" r="1.6" fill={tokens.fg} opacity="0.8" />
      </svg>
    );
  }

  if (tier === 'data') {
    return (
      <svg aria-hidden width="16" height="16" viewBox="0 0 16 16" fill="none" className="shrink-0">
        <path
          d="M3 4.2v7.8c0 .95 2.24 1.75 5 1.75s5-.8 5-1.75V4.2Z"
          fill={tokens.soft}
          stroke={tokens.fg}
          strokeWidth="1.2"
        />
        <ellipse cx="8" cy="4.2" rx="5" ry="1.75" fill={tokens.soft} stroke={tokens.fg} strokeWidth="1.2" />
        <text
          x="8"
          y="9.6"
          textAnchor="middle"
          dominantBaseline="central"
          fill={tokens.fg}
          fontSize="6.6"
          fontWeight="600"
          fontFamily="var(--font-mono)"
        >
          {label}
        </text>
      </svg>
    );
  }

  return (
    <svg aria-hidden width="16" height="16" viewBox="0 0 16 16" fill="none" className="shrink-0">
      <rect
        x="1"
        y="1"
        width="14"
        height="14"
        rx="4.5"
        fill={tokens.soft}
        stroke={tokens.fg}
        strokeWidth="1.25"
      />
      <text
        x="8"
        y="8.4"
        textAnchor="middle"
        dominantBaseline="central"
        fill={tokens.fg}
        fontSize="6.8"
        fontWeight="600"
        fontFamily="var(--font-mono)"
      >
        {label}
      </text>
    </svg>
  );
}

function HostRackIcon() {
  return (
    <svg aria-hidden width="14" height="14" viewBox="0 0 14 14" fill="none" className="shrink-0 text-muted">
      <rect x="1.5" y="1.5" width="11" height="4.8" rx="1.2" stroke="currentColor" strokeWidth="1.25" />
      <rect x="1.5" y="7.7" width="11" height="4.8" rx="1.2" stroke="currentColor" strokeWidth="1.25" />
      <circle cx="3.5" cy="3.9" r="0.7" fill="currentColor" />
      <circle cx="3.5" cy="10.1" r="0.7" fill="currentColor" />
    </svg>
  );
}

function HostMetricBar({ label, value }: { label: string; value: number }) {
  const pct = Math.max(0, Math.min(100, value));
  const barCls = pct >= 90 ? 'bg-bad' : pct >= 80 ? 'bg-warn' : 'bg-muted/70';
  const textCls = pct >= 90 ? 'font-medium text-bad-text' : pct >= 80 ? 'font-medium text-warn' : 'text-muted';
  return (
    <div className="flex min-w-0 flex-1 flex-wrap items-center justify-between gap-1 @[380px]:flex-nowrap">
      <span className="shrink-0 text-[11px] font-medium text-dim">{label}</span>
      <span className="order-last h-1 w-full overflow-hidden rounded-full bg-panel-2 @[380px]:order-none @[380px]:flex-1">
        <span className={`block h-full rounded-full ${barCls}`} style={{ width: `${pct}%` }} />
      </span>
      <span className={`shrink-0 font-mono text-[11px] tabular-nums ${textCls}`}>{formatPercent(value, 'percent')}</span>
    </div>
  );
}

function leftHealthBarClass(host: DeployHostInfo): string {
  if (!host.online) return 'bg-line-strong';
  if (host.status === 'bad') return 'bg-bad';
  if (host.status === 'warn') return 'bg-warn';
  if (host.status === 'ok') return 'bg-ok';
  return 'bg-line-strong';
}

/**
 * A single host card in the deployment grid (§5.6, audit §2.3):
 * - Left bar exclusively encodes host health.
 * - Managed hosts explain missing or expired samples separately from connection state.
 * - Sections follow business systems -> middleware & data -> platform, with 24px member chips.
 */
export function DeployHostCard({
  card,
  fullCard,
  colIndex,
  rowIndex,
  expandedSections,
  selectedKey,
  hoveredKey,
  hoveredMembers,
  onToggleSection,
  onSelectHost,
  onSelectChip,
  onHoverChip,
}: {
  card: DeployCard;
  fullCard?: DeployCard;
  colIndex: number;
  rowIndex: number;
  expandedSections: ReadonlySet<string>;
  selectedKey: string | null;
  hoveredKey: string | null;
  hoveredMembers: ReadonlySet<string> | null;
  onToggleSection: (sectionId: string) => void;
  onSelectHost: (host: DeployHostInfo) => void;
  onSelectChip: (chip: DeployChip) => void;
  onHoverChip: (info: { chip: DeployChip; host: DeployHostInfo; event: MouseEvent<HTMLButtonElement> } | null) => void;
}) {
  const { t } = useTranslation(['topology', 'devices']);
  const { host, sections } = card;
  const fullSectionByKey = new Map((fullCard ?? card).sections.map(s => [s.key, s]));
  const dualRuntimes = dualEdgeRuntimes(host.edgeRuntimes);
  const dualRuntimeText =
    dualRuntimes.length >= 2
      ? dualRuntimes.map(r => t(`devices:edgeAgents.runtime.${r}`)).join(t('devices:edgeAgents.join'))
      : '';

  const hostSelected = selectedKey === `host:${host.id}`;
  const cardToneCls = !host.online
    ? 'deploy-card-offline'
    : host.status === 'bad'
      ? 'deploy-card-bad'
      : host.status === 'warn'
        ? 'deploy-card-warn'
        : '';
  const cardFocusCls = hostSelected ? 'deploy-card-focus' : '';

  const totalAbnormal = sections.reduce((sum, s) => sum + s.abnormal, 0);
  const hasBadWorkload = (fullCard ?? card).sections.some(s => s.chips.some(c => c.status === 'bad'));
  const metrics = host.metrics;
  const hasCpu = typeof metrics?.cpu === 'number' && Number.isFinite(metrics.cpu);
  const hasMem = typeof metrics?.memory === 'number' && Number.isFinite(metrics.memory);
  const hasDisk = typeof metrics?.disk === 'number' && Number.isFinite(metrics.disk);
  const hasAnyMetric = hasCpu || hasMem || hasDisk;

  return (
    <article
      data-deploy-card={host.id}
      data-deploy-col={colIndex}
      style={{ gridColumn: colIndex + 1, gridRow: rowIndex + 1 }}
      className={`deploy-card flex min-h-0 min-w-0 max-h-[clamp(16rem,100cqh,28rem)] flex-col ${cardToneCls} ${cardFocusCls}`}
    >
      <span aria-hidden className={`deploy-host-bar ${leftHealthBarClass(host)}`} />

      {/* Host header row */}
      <div className="flex shrink-0 items-center gap-2 pb-1.5 pl-4 pr-3 pt-2.5">
        <Tooltip content={t(`status.${host.status}`)}>
          <span
            aria-label={t(`status.${host.status}`)}
            data-status-shape={statusDotShape(host.status)}
            className={`shrink-0 ${statusDotClass(host.status)}`}
          />
        </Tooltip>

        <Tooltip content={[host.name, host.address, t(`status.${host.status}`)].filter(Boolean).join(' · ')}>
          <button
            type="button"
            onClick={() => onSelectHost(host)}
            aria-pressed={hostSelected}
            className="motion-fast flex min-w-0 flex-1 items-center gap-2 rounded-md px-1 py-0.5 text-left transition-colors hover:bg-panel-2/70"
          >
            <HostRackIcon />
            <span className="min-w-0 truncate text-[13px] font-semibold leading-5 text-fg">{host.name}</span>
            {host.address && host.address !== host.name && (
              <span className="max-w-1/2 truncate font-mono text-[11px] tabular-nums text-topo-sub">{host.address}</span>
            )}
            {!host.online && (
              <span className="shrink-0 rounded border border-line-strong bg-panel-2 px-1.5 py-px text-[11px] leading-[14px] text-muted">
                {t('status.offline')}
              </span>
            )}
          </button>
        </Tooltip>

        <NodeRestartMark ids={[host.id]} />
        {dualRuntimeText && (
          <Tooltip content={t('devices:edgeAgents.oneDevice', { runtimes: dualRuntimeText })}>
            <span
              className="shrink-0 whitespace-nowrap rounded border border-info/30 bg-info-soft px-1.5 py-px text-[10.5px] font-medium leading-[15px] text-info"
            >
              {dualRuntimeText}
            </span>
          </Tooltip>
        )}

        {totalAbnormal > 0 && (
          <span
            className={`shrink-0 rounded-full px-1.5 py-0.5 text-[11px] font-medium leading-none tabular-nums ${
              host.status === 'bad' || hasBadWorkload ? 'bg-bad-soft text-bad-text' : 'bg-warn-soft text-warn'
            }`}
          >
            {t('host.abnormal', { count: totalAbnormal })}
          </span>
        )}
      </div>

      {host.sampleIssue && (
        <div className="shrink-0 pb-1.5 pl-4 pr-3 text-xs text-muted">
          {t('devices:status.online')} · {t(`devices:status.${host.sampleIssue}`)}
        </div>
      )}
      {hasAnyMetric && (
        <div className="@container flex shrink-0 items-center gap-3 pb-2 pl-4 pr-3">
          {hasCpu && <HostMetricBar label={t('summary.cpu')} value={metrics!.cpu!} />}
          {hasMem && <HostMetricBar label={t('summary.memory')} value={metrics!.memory!} />}
          {hasDisk && <HostMetricBar label={t('summary.disk')} value={metrics!.disk!} />}
        </div>
      )}

      {/* Business system & dependency sections */}
      <div data-deploy-body className="ui-scroll flex min-h-0 grow flex-col gap-2.5 overflow-y-auto pb-3 pl-4 pr-3">
        {sections.map(sec => {
          const secId = `${host.id}:${sec.key}`;
          const expanded = expandedSections.has(secId);
          const fullSec = fullSectionByKey.get(sec.key) ?? sec;
          const visibleChips = expanded ? fullSec.chips : sec.chips;
          const hiddenCount = expanded ? 0 : sec.more;

          return (
            <section key={sec.key} className="shrink-0 border-t border-line/80 pt-2">
              <div className="mb-1.5 flex items-center justify-between gap-2">
                <div className="flex min-w-0 items-center gap-1.5">
                  <h3 className="truncate text-[12px] font-semibold leading-4 text-fg">{sec.title}</h3>
                  <span className="shrink-0 font-mono text-[11px] tabular-nums text-topo-sub">{sec.total}</span>
                </div>
                {sec.abnormal > 0 && (
                  <span className="shrink-0 text-[11px] font-medium tabular-nums text-bad-text">
                    {t('host.abnormal', { count: sec.abnormal })}
                  </span>
                )}
              </div>

              <div className="flex flex-wrap items-center gap-1.5">
                {visibleChips.map(chip => {
                  const isSelected = selectedKey === chip.key;
                  const isHoveredMatch = hoveredMembers ? hoveredMembers.has(chip.key) : false;
                  const isDimmed = Boolean(hoveredMembers && !isHoveredMatch);
                  const isSelfHovered = hoveredKey === chip.key;

                  const chipStateCls =
                    chip.status === 'bad'
                      ? 'deploy-chip-bad'
                      : chip.status === 'warn'
                        ? 'deploy-chip-warn'
                        : '';
                  const chipFocusCls =
                    isSelected || isHoveredMatch || isSelfHovered ? 'deploy-chip-focus' : '';
                  const chipDimCls = isDimmed ? 'deploy-chip-dim' : '';

                  const roleText =
                    chip.member?.role === 'primary'
                      ? t('deploy.rolePrimary')
                      : chip.member?.role === 'replica'
                        ? t('deploy.roleReplica')
                        : '';

                  return (
                    <Tooltip key={`${chip.key}-${chip.member?.index ?? 0}`} content={chip.fullName} disabled={isSelfHovered}>
                      <button
                        type="button"
                        data-deploy-chip={chip.key}
                        data-deploy-host={host.id}
                        aria-pressed={isSelected}
                        onClick={() => onSelectChip(chip)}
                        onMouseEnter={event => onHoverChip({ chip, host, event })}
                        onMouseMove={event => onHoverChip({ chip, host, event })}
                        onMouseLeave={() => onHoverChip(null)}
                        className={`deploy-chip ${chipStateCls} ${chipFocusCls} ${chipDimCls}`}
                      >
                        <ChipTierBadge tier={chip.tier} abbr={chip.abbr} />
                        <span className="min-w-0 max-w-[180px] truncate text-[11.5px] font-medium text-fg">
                          {middleEllipsisToWidth(chip.label, 170, 11.5, 500)}
                        </span>
                        {roleText && (
                          <span className="shrink-0 text-[11px] text-muted">{roleText}</span>
                        )}
                        {chip.member && (
                          <span className="shrink-0 font-mono text-[11px] tabular-nums text-topo-sub">
                            {chip.member.index}/{chip.member.total}
                          </span>
                        )}
                        {!chip.member && chip.count && chip.count > 1 && (
                          <span className="shrink-0 font-mono text-[11px] tabular-nums text-topo-sub">
                            ×{chip.count}
                          </span>
                        )}
                        <NodeRestartMark ids={chip.nodeIds} variant="inline" />
                        {(chip.status === 'bad' || chip.status === 'warn') && (
                          <span
                            aria-hidden
                            data-status-shape={statusDotShape(chip.status)}
                            className={`shrink-0 ${chip.status === 'bad' ? 'flow-dot-bad' : 'flow-dot-warn'}`}
                          />
                        )}
                      </button>
                    </Tooltip>
                  );
                })}

                {hiddenCount > 0 && (
                  <button
                    type="button"
                    onClick={() => onToggleSection(secId)}
                    className="deploy-chip-more"
                  >
                    +{hiddenCount}
                  </button>
                )}
                {expanded && sec.more > 0 && (
                  <button
                    type="button"
                    onClick={() => onToggleSection(secId)}
                    className="deploy-chip-more"
                  >
                    {t('host.lessSection')}
                  </button>
                )}
              </div>
            </section>
          );
        })}
      </div>
    </article>
  );
}
