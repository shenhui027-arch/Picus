import { Download, FileDown, TriangleAlert, UploadCloud } from 'lucide-react';
import { useState } from 'react';
import { useTranslation } from 'react-i18next';
import { Badge, buttonClass, StatusPill, Tooltip, type Tone } from '../../ui';
import { cx } from '../../ui/cx';
import { SeverityBadge } from '../incidents/parts';
import type { Severity } from '../incidents/api';
import type { FieldSpec } from '../../ui/catalog';
import { isUnsaved, ruleFileURL, type Rule, type RuleDelivery, type RuleState } from './api';
import { ManagedDeliveryButton } from '../managed/ManagedDelivery';

const stateTone: Record<RuleState, Tone> = { firing: 'bad', pending: 'warn', inactive: 'ok', disabled: 'neutral', unknown: 'neutral' };

/** Where a rule is now. A firing rule says how many alerts it has; a state that could not be read says so rather than passing for "not firing". */
export function StatePill({ rule, delivery }: { rule: Pick<Rule, 'state' | 'firing_count' | 'source'>; delivery?: RuleDelivery['mode'] }) {
  const { t } = useTranslation('alertrules');
  const label = t(`state.${rule.state}`);
  const pill = <StatusPill tone={stateTone[rule.state]}>{rule.state === 'firing' && rule.firing_count > 0 ? `${label} · ${rule.firing_count}` : label}</StatusPill>;
  if (rule.state !== 'unknown' || (rule.source !== 'custom' && rule.source !== 'anomaly')) return pill;
  // A saved rule not loaded yet: the bundled Prometheus reloads at once, a ruler takes a moment, a file waits for whoever deploys it.
  const hint = t(delivery === 'file' ? 'stateHint.file' : delivery === 'ruler' ? 'stateHint.ruler' : 'stateHint.unloaded');
  return <Tooltip content={hint}><span tabIndex={0} className="inline-flex rounded-sm">{pill}</span></Tooltip>;
}

/** The incident level with the severity label it came from; a rule without the label gets the level by default, and says so on hover. */
export function LevelLabel({ rule }: { rule: Pick<Rule, 'severity' | 'incident_severity'> }) {
  const { t } = useTranslation('alertrules');
  const badge = <SeverityBadge severity={rule.incident_severity as Severity} />;
  if (rule.severity) {
    return <span className="inline-flex items-center gap-1.5">{badge}<span className="text-muted">{t(`severity.${rule.severity}`, { defaultValue: rule.severity })}</span></span>;
  }
  return (
    <Tooltip content={t('level.default', { level: rule.incident_severity })}>
      <span tabIndex={0} className="inline-flex items-center gap-1.5 rounded-sm">{badge}<span className="text-dim">—</span></span>
    </Tooltip>
  );
}

export function SourceLabel({ rule }: { rule: Pick<Rule, 'source' | 'catalog_source'> }) {
  const { t } = useTranslation('alertrules');
  const tone: Tone = rule.source === 'custom' ? 'accent' : rule.source === 'anomaly' ? 'info' : 'neutral';
  const badge = <Badge tone={tone}>{t(`source.${rule.source}`)}</Badge>;
  if (!isUnsaved(rule)) return badge;
  return (
    <span className="inline-flex items-center gap-1.5">
      {badge}
      <Tooltip content={t('unsaved.hint')}><span tabIndex={0} className="inline-flex rounded-sm"><Badge tone="warn">{t('unsaved.label')}</Badge></span></Tooltip>
    </span>
  );
}

/** Category badge for an anomaly detection rule (latency, error_rate, saturation, backlog). */
export function AnomalyCategoryBadge({ category }: { category: string }) {
  const { t } = useTranslation('alertrules');
  return <Badge tone="info">{t(`anomaly.category.${category}`, { defaultValue: category })}</Badge>;
}

/** Runtime form badge for an anomaly detection rule (service, host, container, pod, process, component). */
export function AnomalyFormBadge({ form, family }: { form: string; family?: string }) {
  const { t } = useTranslation('alertrules');
  const label = t(`anomaly.form.${form}`, { defaultValue: form });
  return <Badge tone="neutral">{family ? `${label} · ${family}` : label}</Badge>;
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

/**
 * Where the saved rules go when the Prometheus is not the bundled one: pushed to a ruler, or a file
 * to deploy; and whether what runs there still matches.
 */
export function DeliveryBar({ delivery }: { delivery: RuleDelivery }) {
  const { t } = useTranslation('alertrules');
  const [open, setOpen] = useState(false);
  const drift = delivery.drift;
  const differences = drift?.state === 'drifted' ? drift.differences ?? [] : [];
  // Settings the runtime API cannot show as written were not compared: matching the rest is not "in sync".
  const unverified = drift?.state === 'unreadable' ? [] : drift?.unverified ?? [];
  const partial = drift?.state === 'in_sync' && unverified.length > 0;
  const tone: Tone = !drift ? 'neutral' : drift.state === 'in_sync' ? (partial ? 'info' : 'ok') : 'warn';
  const state = !drift ? '' : drift.state === 'drifted' ? t('delivery.drifted', { count: differences.length })
    : partial ? t('delivery.visibleInSync') : t(`delivery.${drift.state === 'in_sync' ? 'inSync' : 'unreadable'}`);
  const unverifiedText = unverified.map(field => t(`delivery.field.${field}`)).join(t('delivery.separator'));
  return (
    <section aria-label={t('delivery.title')} className="ui-reveal rounded-xl border border-line bg-panel/40">
      <div className="flex flex-wrap items-center gap-x-3 gap-y-2 px-3.5 py-2.5">
        <span className={cx('grid size-8 shrink-0 place-items-center rounded-lg', delivery.mode === 'unknown' ? 'bg-warn-soft text-warn' : 'bg-panel-2 text-muted')}>
          {delivery.mode === 'ruler' ? <UploadCloud size={15} aria-hidden /> : delivery.mode === 'unknown' ? <TriangleAlert size={15} aria-hidden /> : <FileDown size={15} aria-hidden />}
        </span>
        <div className="flex min-w-0 flex-[1_1_240px] flex-col">
          <span className="flex flex-wrap items-center gap-2 text-[13px] font-medium">
            {t(`delivery.mode.${delivery.mode}`, { namespace: delivery.namespace })}
            {drift && (
              <button type="button" disabled={differences.length === 0 && !drift.message && unverified.length === 0} onClick={() => setOpen(o => !o)} aria-expanded={open}
                className="motion-fast inline-flex rounded outline-offset-2 transition-opacity enabled:hover:opacity-80">
                <Badge tone={tone}>{state}</Badge>
              </button>
            )}
          </span>
          <span className="text-xs text-dim">{t(`delivery.hint.${delivery.mode}`)}</span>
        </div>
        <div className="flex flex-wrap items-center gap-1.5">
          {delivery.mode === 'file' && <ManagedDeliveryButton kind="prometheus_rules" />}
          <a href={ruleFileURL} download className={buttonClass({ size: 'sm', variant: delivery.mode === 'file' ? 'secondary' : 'ghost' })}>
            <Download size={14} aria-hidden />{t('delivery.download')}
          </a>
        </div>
      </div>
      <div className={cx('motion-base grid transition-[grid-template-rows,opacity]', open ? 'grid-rows-[1fr] opacity-100' : 'grid-rows-[0fr] opacity-0')} aria-hidden={!open}>
        <div className="overflow-hidden">
          <div className="flex flex-col gap-1 border-t border-line px-3.5 py-2.5 text-xs">
            {drift?.message && <p className="m-0 text-muted">{drift.message}</p>}
            {differences.map((d, i) => <p key={i} className="m-0 flex gap-2 text-muted"><span className="text-warn" aria-hidden>•</span>{d}</p>)}
            {unverified.length > 0 && <p className="m-0 text-dim">{t('delivery.unverified', { fields: unverifiedText })}</p>}
          </div>
        </div>
      </div>
    </section>
  );
}
