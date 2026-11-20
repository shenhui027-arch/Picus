import { TriangleAlert } from 'lucide-react';
import { useTranslation } from 'react-i18next';
import { Badge, StatusPill, Tooltip, type Tone } from '../../ui';
import { SeverityBadge } from '../incidents/parts';
import type { Severity } from '../incidents/api';
import type { FieldSpec } from '../../ui/catalog';
import { isUnsaved, type Rule, type RuleState } from './api';

const stateTone: Record<RuleState, Tone> = { firing: 'bad', pending: 'warn', inactive: 'ok', disabled: 'neutral', unknown: 'neutral' };

/** Where a rule is now. A firing rule says how many alerts it has; a state that could not be read says so rather than passing for "not firing". */
export function StatePill({ rule, readonlyReason }: { rule: Pick<Rule, 'state' | 'firing_count' | 'source'>; readonlyReason?: string }) {
  const { t } = useTranslation('alertrules');
  const label = t(`state.${rule.state}`);
  const pill = <StatusPill tone={stateTone[rule.state]}>{rule.state === 'firing' && rule.firing_count > 0 ? `${label} · ${rule.firing_count}` : label}</StatusPill>;
  if (rule.state !== 'unknown' || rule.source !== 'custom') return pill;
  // A saved rule that is not loaded yet, or one whose state cannot be known because the data source is another instance.
  const hint = t(readonlyReason === 'external_source' ? 'stateHint.external' : 'stateHint.unloaded');
  return <Tooltip content={hint}><span tabIndex={0} className="inline-flex rounded-sm">{pill}</span></Tooltip>;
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

export function SourceLabel({ rule }: { rule: Pick<Rule, 'source' | 'catalog_source'> }) {
  const { t } = useTranslation('alertrules');
  const badge = <Badge tone={rule.source === 'custom' ? 'accent' : 'neutral'}>{t(`source.${rule.source}`)}</Badge>;
  if (!isUnsaved(rule)) return badge;
  return (
    <span className="inline-flex items-center gap-1.5">
      {badge}
      <Tooltip content={t('unsaved.hint')}><span tabIndex={0} className="inline-flex rounded-sm"><Badge tone="warn">{t('unsaved.label')}</Badge></span></Tooltip>
    </span>
  );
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

/** The rule's fields as the history and the save confirmation name them. */
export function useRuleFields(): FieldSpec[] {
  const { t } = useTranslation('alertrules');
  return [
    { path: 'name', label: t('editor.name') },
    { path: 'expr', label: t('editor.expr') },
    { path: 'for', label: t('editor.for'), format: v => (v ? String(v) : t('editor.forNow')) },
    { path: 'severity', label: t('editor.severity') },
    { path: 'labels.*', label: ([name]) => t('fields.label', { name }) },
    { path: 'labels', label: t('editor.labels') },
    { path: 'summary', label: t('editor.summary') },
    { path: 'description', label: t('editor.description') },
    { path: 'enabled', label: t('editor.enabled'), format: v => t(v === false ? 'fields.off' : 'fields.on') },
  ];
}
