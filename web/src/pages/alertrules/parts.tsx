import { TriangleAlert } from 'lucide-react';
import { useTranslation } from 'react-i18next';
import { Badge, StatusPill, Tooltip, type Tone } from '../../ui';
import { SeverityBadge } from '../incidents/parts';
import type { Severity } from '../incidents/api';
import type { Rule, RuleState } from './api';

const stateTone: Record<RuleState, Tone> = { firing: 'bad', pending: 'warn', inactive: 'ok', disabled: 'neutral', unknown: 'info' };

/** Where a rule is now. A firing rule says how many alerts it has; a state that could not be read says so rather than passing for "not firing". */
export function StatePill({ rule }: { rule: Pick<Rule, 'state' | 'firing_count'> }) {
  const { t } = useTranslation('alertrules');
  const label = t(`state.${rule.state}`);
  return <StatusPill tone={stateTone[rule.state]}>{rule.state === 'firing' && rule.firing_count > 0 ? `${label} · ${rule.firing_count}` : label}</StatusPill>;
}

/** The incident level with the severity label it came from; a rule without the label gets the level by default, and says so on hover. */
export function LevelLabel({ rule }: { rule: Pick<Rule, 'severity' | 'incident_severity'> }) {
  const { t } = useTranslation('alertrules');
  const badge = <SeverityBadge severity={rule.incident_severity as Severity} />;
  if (rule.severity) {
    return <span className="inline-flex items-center gap-1.5">{badge}<span className="text-muted">{rule.severity}</span></span>;
  }
  return (
    <Tooltip content={t('level.default', { level: rule.incident_severity })}>
      <span tabIndex={0} className="inline-flex items-center gap-1.5 rounded-sm">{badge}<span className="text-dim">—</span></span>
    </Tooltip>
  );
}

export function SourceLabel({ source }: { source: Rule['source'] }) {
  const { t } = useTranslation('alertrules');
  return <Badge tone={source === 'custom' ? 'accent' : 'neutral'}>{t(`source.${source}`)}</Badge>;
}

/** A warning mark for a rule Prometheus failed to evaluate; the error is on hover. */
export function EvalError({ error }: { error: string }) {
  const { t } = useTranslation('alertrules');
  return (
    <Tooltip content={error}>
      <span tabIndex={0} role="img" aria-label={t('evalError')} className="inline-flex shrink-0 rounded-sm text-warn"><TriangleAlert size={14} aria-hidden /></span>
    </Tooltip>
  );
}

/** The expression in a tooltip: long ones wrap instead of running off the screen. */
export function ExprTip({ expr }: { expr: string }) {
  return <span className="block max-h-56 overflow-y-auto whitespace-pre-wrap break-all font-mono">{expr}</span>;
}
