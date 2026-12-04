import type { TFunction } from 'i18next';
import {
  Activity, Bell, Bug, Cpu, FileText, Network, ScrollText, Server, Shield, Terminal, TriangleAlert,
  type LucideIcon,
} from 'lucide-react';
import { useCallback } from 'react';
import { useTranslation } from 'react-i18next';
import { formatNumber } from '../../lib/format';
import { Badge, Count, Tooltip, type Tone } from '../../ui';
import { cx } from '../../ui/cx';
import { formatSpan } from '../investigate/format';
import {
  validLevels,
  type Category, type CheckState, type DeviceScanStatus, type Level, type LevelCounts as Counts, type RuleSource,
} from './api';

export const levelTone: Record<Level, Tone> = {
  critical: 'bad',
  high: 'warn',
  medium: 'info',
  low: 'neutral',
};

export const scanTone: Record<DeviceScanStatus, Tone> = {
  ok: 'ok',
  edge_outdated: 'warn',
  failed: 'bad',
  offline: 'neutral',
  pending: 'neutral',
};

const levelDot: Record<Level, string> = {
  critical: 'bg-bad',
  high: 'bg-warn',
  medium: 'bg-info',
  low: 'bg-line-strong',
};

const levelValueText: Record<Level, string> = {
  critical: 'text-bad-text',
  high: 'text-warn',
  medium: 'text-info',
  low: 'text-fg',
};

const categoryIcons: Record<Category, LucideIcon> = {
  security: Shield,
  fault: TriangleAlert,
  anomaly: Activity,
  malware: Bug,
};

const sourceIcons: Record<RuleSource, LucideIcon> = {
  file: FileText,
  proc: Cpu,
  log: ScrollText,
  command: Terminal,
  network: Network,
  facts: Server,
  alert: Bell,
};

const ruleNamespaces = {
  security: 'hostRulesSecurity',
  fault: 'hostRulesFault',
  anomaly: 'hostRulesAnomaly',
  malware: 'hostRulesMalware',
} as const;

export const allRuleNamespaces = [
  'hostRulesSecurity',
  'hostRulesFault',
  'hostRulesAnomaly',
  'hostRulesMalware',
];

export interface RuleText {
  title: string;
  desc: string;
  fix: string;
}

/** Reads a rule's localized title, description and remediation from its category namespace; falls back to ID. */
export function useRuleText(): (id: string, category?: Category) => RuleText {
  const { t, i18n } = useTranslation(allRuleNamespaces);
  return useCallback(
    (id: string, category?: Category): RuleText => {
      const ns = category
        ? ruleNamespaces[category]
        : allRuleNamespaces.find(candidate => i18n.exists(`${id}.title`, { ns: candidate }));
      if (!ns || !i18n.exists(`${id}.title`, { ns })) {
        return { title: id, desc: '', fix: '' };
      }
      return {
        title: t(`${id}.title`, { ns }) || id,
        desc: i18n.exists(`${id}.desc`, { ns }) ? t(`${id}.desc`, { ns }) : '',
        fix: i18n.exists(`${id}.fix`, { ns }) ? t(`${id}.fix`, { ns }) : '',
      };
    },
    [t, i18n],
  );
}

/** Words one reporting threshold of a rule ("Usage ≥ 80%"); falls back to "name value". */
export function useRuleParamText(): (id: string, category: Category, name: string, value: number) => string {
  const { t, i18n } = useTranslation(allRuleNamespaces);
  return useCallback(
    (id: string, category: Category, name: string, value: number): string => {
      const ns = ruleNamespaces[category];
      const shown = formatNumber(value, { maximumFractionDigits: 3 });
      const key = `${id}.params.${name}`;
      return i18n.exists(key, { ns }) ? t(key, { ns, value: shown }) : `${name} ${shown}`;
    },
    [t, i18n],
  );
}

/** A threshold's sentence with U+0000 where the value goes, for putting a number field there. */
export function useRuleParamSentence(): (id: string, category: Category, name: string) => string {
  const { t, i18n } = useTranslation(allRuleNamespaces);
  return useCallback(
    (id: string, category: Category, name: string): string => {
      const ns = ruleNamespaces[category];
      const key = `${id}.params.${name}`;
      return i18n.exists(key, { ns }) ? t(key, { ns, value: '\u0000' }) : `${name} \u0000`;
    },
    [t, i18n],
  );
}

export function CategoryLabel({ category, className }: { category: Category; className?: string }) {
  const { t } = useTranslation('security');
  const Icon = categoryIcons[category];
  return (
    <span className={cx('inline-flex items-center gap-1.5 whitespace-nowrap text-muted', className)}>
      <Icon size={13} aria-hidden className="shrink-0 text-dim" />
      <span>{t(`category.${category}`)}</span>
    </span>
  );
}

export function SourceLabel({ source }: { source: RuleSource }) {
  const { t } = useTranslation('security');
  const Icon = sourceIcons[source] ?? FileText;
  return (
    <span className="inline-flex items-center gap-1.5 whitespace-nowrap text-muted">
      <Icon size={13} aria-hidden className="shrink-0 text-dim" />
      <span>{t(`rules.source.${source}`, { defaultValue: source })}</span>
    </span>
  );
}

export function LevelBadge({ level }: { level: Level }) {
  const { t } = useTranslation('security');
  return (
    <Badge tone={levelTone[level]}>
      {level === 'critical' ? (
        <span className="inline-flex items-center gap-1.5">
          <span aria-hidden className="size-1.5 shrink-0 rounded-full bg-bad" />
          {t(`level.${level}`)}
        </span>
      ) : (
        t(`level.${level}`)
      )}
    </Badge>
  );
}

export function LevelCounts({ counts, onPick, active }: { counts: Counts; onPick?: (level: Level) => void; active?: Level }) {
  const { t } = useTranslation('security');
  if (!onPick) {
    return (
      <div className="flex flex-wrap items-center gap-x-3.5 gap-y-1 text-xs">
        {validLevels.map(level => {
          const count = counts[level];
          const zero = count === 0;
          return (
            <span key={level} className={cx('motion-fast inline-flex items-center gap-1.5 transition-opacity', zero && 'opacity-45')}>
              <span aria-hidden className={cx('size-1.5 shrink-0 rounded-full', levelDot[level])} />
              <span className="text-muted">{t(`level.${level}`)}</span>
              <Count value={count} className={cx('font-semibold tabular-nums', zero ? 'text-dim' : levelValueText[level])} />
            </span>
          );
        })}
      </div>
    );
  }
  return (
    <div role="group" aria-label={t('columns.level')} className="flex flex-wrap items-center gap-1.5">
      {validLevels.map(level => {
        const count = counts[level];
        const isSelected = active === level;
        const zero = count === 0 && !isSelected;
        return (
          <button
            key={level}
            type="button"
            aria-pressed={isSelected}
            onClick={() => onPick(level)}
            className={cx(
              'motion-fast inline-flex h-7 items-center gap-1.5 rounded-md border px-2.5 text-xs transition-[background-color,border-color,color,opacity,transform] active:scale-[0.97]',
              isSelected
                ? 'border-accent bg-accent-soft font-medium text-accent-text'
                : cx('border-line bg-bg/60 hover:border-line-strong hover:bg-panel-2', zero && 'opacity-50 hover:opacity-80'),
            )}
          >
            <span aria-hidden className={cx('size-1.5 shrink-0 rounded-full', levelDot[level])} />
            <span className={isSelected ? 'text-accent-text' : 'text-muted'}>{t(`level.${level}`)}</span>
            <Count
              value={count}
              className={cx('font-semibold tabular-nums', isSelected ? 'text-accent-text' : zero ? 'text-dim' : levelValueText[level])}
            />
          </button>
        );
      })}
    </div>
  );
}

const stateTone: Record<CheckState, Tone> = {
  ok: 'ok',
  degraded: 'warn',
  failed: 'bad',
  not_applicable: 'neutral',
  unsupported: 'neutral',
  pending: 'neutral',
  disabled: 'neutral',
};

export function detailText(detail: string, t: TFunction): string {
  if (!detail) return '';
  const sep = detail.indexOf(':');
  const code = (sep >= 0 ? detail.slice(0, sep) : detail).trim();
  if (!/^[a-z0-9_]+$/.test(code)) return detail;
  const path = sep >= 0 ? detail.slice(sep + 1).trim() : '';
  return t(`detail.${code}`, { path, defaultValue: detail }).trim();
}

export function skipReasonText(reason: string, t: TFunction): string {
  if (!reason) return '';
  const sep = reason.indexOf(':');
  const code = (sep >= 0 ? reason.slice(0, sep) : reason).trim();
  if (!/^[a-z0-9_]+$/.test(code)) return reason;
  const label = t(`skip.${code}`, { defaultValue: code });
  const rest = sep >= 0 ? reason.slice(sep + 1).trim() : '';
  if (!rest) return label;
  return `${label} · ${detailText(rest, t)}`;
}

export function CheckStateBadge({ state, detail }: { state: CheckState; detail?: string }) {
  const { t } = useTranslation('security');
  const badge = <Badge tone={stateTone[state]}>{t(`state.${state}`)}</Badge>;
  if (!detail) return badge;
  return (
    <Tooltip content={detailText(detail, t)}>
      <span tabIndex={0} className="inline-flex cursor-help rounded outline-offset-2">{badge}</span>
    </Tooltip>
  );
}

/** Rule estimated cost: "<0.1s" under 100ms, else seconds to one decimal place. */
export function formatCostMs(ms: number): string {
  if (ms < 100) return '<0.1s';
  return `${formatNumber(ms / 1000, { minimumFractionDigits: 1, maximumFractionDigits: 1 })}s`;
}

/** Actual measured milliseconds for rule / host runs. */
export function formatActualMs(ms: number): string {
  if (ms < 1000) return `${formatNumber(Math.max(1, Math.round(ms)))}ms`;
  return `${formatNumber(ms / 1000, { maximumFractionDigits: 1 })}s`;
}

/** Run duration for task / run rows. */
export function formatRunDuration(ms: number): string {
  if (ms <= 0) return '—';
  if (ms < 1000) return `${formatNumber(Math.round(ms))}ms`;
  return formatSpan(ms);
}

export const taskIntervalPresets = [0, 5, 15, 30, 60, 360, 1440] as const;

export function useTaskIntervalLabel(): (minutes: number) => string {
  const { t } = useTranslation('security', { keyPrefix: 'tasks.interval' });
  return useCallback(
    (minutes: number) => {
      if (minutes <= 0) return t('manual');
      if (minutes === 5 || minutes === 15 || minutes === 30 || minutes === 60 || minutes === 360 || minutes === 1440) {
        return t(`m${minutes}`);
      }
      if (minutes % 1440 === 0) return t('days', { count: minutes / 1440 });
      if (minutes % 60 === 0) return t('hours', { count: minutes / 60 });
      return t('minutes', { count: minutes });
    },
    [t],
  );
}
