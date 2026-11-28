import { Copy, LineChart, Pencil, Trash2 } from 'lucide-react';
import { useId, type ReactNode } from 'react';
import { useTranslation } from 'react-i18next';
import { incidentTitle } from '../incidents/parts';
import { Link } from 'react-router';
import { useCatalogEntry } from '../../lib/catalog';
import { Ago, Badge, Button, Drawer, Switch, toast, Tooltip } from '../../ui';
import { EntryMenu, restoreTarget, SourceBadge } from '../../ui/catalog';
import { useTimezone } from '../incidents/time';
import { AnomalyNoiseCard } from './AnomalyNoiseCard';
import { AnomalyParamsCard } from './AnomalyParamsCard';
import { isAnomaly, isUnsaved, ruleMetricsHref, rulesDir, useSetAnomalyMode, type Rule, type RuleDelivery, type RuleValue, type SeverityLevel } from './api';
import { AnomalyCategoryBadge, AnomalyFormBadge, LevelLabel, SourceLabel, StatePill, useRuleFields } from './parts';

function Section({ title, children }: { title: string; children: ReactNode }) {
  return (
    <section className="flex flex-col gap-1.5 border-b border-panel-2 px-5 py-4 last:border-b-0">
      <h3 className="text-xs font-medium text-dim">{title}</h3>
      {children}
    </section>
  );
}

const missing = <span className="text-dim">—</span>;

function Pairs({ pairs }: { pairs: Record<string, string> }) {
  const entries = Object.entries(pairs);
  if (entries.length === 0) return missing;
  return (
    <div className="flex flex-wrap gap-1.5">
      {entries.map(([key, value]) => (
        <span key={key} className="max-w-full break-all rounded-md bg-panel-2 px-2 py-0.5 font-mono text-xs text-fg">{key}=<span className="text-muted">{value}</span></span>
      ))}
    </div>
  );
}

/** One rule in full: the facts the table has no room for, and the actions that fit the rule's source. */
export function RuleDetail({ open, rule, canWrite, canToggleAnomaly, delivery, toggling, severities, categoryRuleCount, onClose, onEdit, onCopy, onToggle, onDelete }: {
  open: boolean;
  rule: Rule | null;
  canWrite: boolean;
  canToggleAnomaly: boolean;
  delivery: RuleDelivery['mode'] | undefined;
  /** The value being saved while a switch is in flight; undefined when idle. */
  toggling: boolean | undefined;
  severities: SeverityLevel[];
  categoryRuleCount: number;
  onClose: () => void;
  onEdit: (rule: Rule) => void;
  onCopy: (rule: Rule) => void;
  onToggle: (rule: Rule, enabled: boolean) => void;
  onDelete: (rule: Rule) => void;
}) {
  const { t } = useTranslation(['alertrules', 'incidents']);
  const timezone = useTimezone();
  const switchID = useId();
  // A rule the catalog does not know can only be looked at.
  const custom = rule?.source === 'custom' && !isUnsaved(rule);
  const anomaly = rule && isAnomaly(rule) ? rule.anomaly : null;
  const fields = useRuleFields();
  const setMode = useSetAnomalyMode();
  const entry = useCatalogEntry<RuleValue>(rulesDir, open && custom ? rule.name : null);
  // Only a rule the console created can be deleted; one from a server file is restored from the menu.
  const canDelete = !!entry.data?.layers.ui && restoreTarget(entry.data) === 'none';

  return (
    <Drawer
      open={open}
      onClose={onClose}
      title={
        rule ? (
          <span className="flex flex-wrap items-baseline gap-x-2 gap-y-0.5">
            <span>{rule.name}</span>
            {anomaly?.title && <span className="text-[13px] font-normal text-muted">{anomaly.title}</span>}
          </span>
        ) : ''
      }
      actions={custom && entry.data ? <EntryMenu dir={rulesDir} entry={entry.data} title={rule.name} fields={fields} /> : undefined}
      meta={rule && (
        <div className="flex flex-wrap items-center gap-2">
          <StatePill rule={rule} delivery={delivery} />
          <LevelLabel rule={rule} />
          <SourceLabel rule={rule} />
          {anomaly && <AnomalyCategoryBadge category={anomaly.category} />}
          {anomaly && <AnomalyFormBadge form={anomaly.form} family={anomaly.family} />}
          {rule.catalog_source && <SourceBadge source={rule.catalog_source} />}
          {rule.state !== 'firing' && rule.pending_count > 0 && <Badge tone="warn">{t('detail.pending', { count: rule.pending_count })}</Badge>}
        </div>
      )}
      footer={rule && (
        <>
          {canWrite && custom && (
            <span className="inline-flex items-center gap-2">
              <Switch id={switchID} checked={toggling ?? rule.enabled} disabled={toggling !== undefined} onCheckedChange={enabled => onToggle(rule, enabled)} />
              <label htmlFor={switchID} className="cursor-pointer select-none text-[13px]">{t('detail.enabled')}</label>
            </span>
          )}
          {anomaly && (
            <Tooltip content={t('anomaly.toggleHint')}>
              <span tabIndex={canToggleAnomaly ? undefined : 0} className="inline-flex items-center gap-2 rounded [&>button:disabled]:pointer-events-none">
                <Switch id={switchID} checked={toggling ?? rule.enabled} disabled={!canToggleAnomaly || toggling !== undefined} onCheckedChange={enabled => onToggle(rule, enabled)} />
                <label htmlFor={switchID} className={canToggleAnomaly ? 'cursor-pointer select-none text-[13px]' : 'cursor-not-allowed select-none text-[13px] text-muted'}>{t('detail.enabled')}</label>
              </span>
            </Tooltip>
          )}
          <span className="flex-1" />
          <Link
            to={ruleMetricsHref(rule)}
            className="motion-fast inline-flex h-[34px] shrink-0 items-center gap-1.5 rounded-lg border border-line-strong bg-panel px-3 text-[13px] font-medium text-fg transition-[background-color,transform] hover:bg-panel-2 active:scale-[0.98]"
          >
            <LineChart size={15} aria-hidden />{t('actions.viewInMetrics')}
          </Link>
          {canWrite && rule.source === 'builtin' && <Button onClick={() => onCopy(rule)}><Copy size={15} aria-hidden />{t('actions.copy')}</Button>}
          {canWrite && custom && (
            <>
              <Button onClick={() => onEdit(rule)}><Pencil size={15} aria-hidden />{t('actions.edit')}</Button>
              {canDelete && <Button variant="danger" onClick={() => onDelete(rule)}><Trash2 size={15} aria-hidden />{t('actions.delete')}</Button>}
            </>
          )}
        </>
      )}
    >
      {rule && (
        <div key={rule.key} className="ui-swap">
          {anomaly && (
            <div className="flex flex-col gap-3 border-b border-panel-2 px-5 py-4">
              <AnomalyNoiseCard
                anomaly={anomaly}
                canChange={canToggleAnomaly}
                changing={setMode.isPending}
                onModeChange={mode => setMode.mutate({ rule, mode }, {
                  onError: error => toast({ title: t('noise.changeFailed'), description: error.message, tone: 'bad' }),
                })}
              />
              <AnomalyParamsCard
                anomaly={anomaly}
                duration={rule.for}
                severity={rule.severity}
                severities={severities}
                canEdit={canWrite || canToggleAnomaly}
                categoryRuleCount={categoryRuleCount}
              />
            </div>
          )}

          <Section title={t('detail.expr')}>
            <pre className="m-0 max-h-60 overflow-auto whitespace-pre-wrap break-all rounded-lg bg-code-bg px-3 py-2.5 font-mono text-xs leading-5 text-code-fg">{rule.expr}</pre>
            <div className="mt-1 flex items-baseline gap-2 text-[13px]">
              <span className="text-dim">{t('columns.for')}</span>
              <span className="font-mono text-xs">{rule.for || t('forNow')}</span>
            </div>
          </Section>

          {rule.incidents.length > 0 && (
            <Section title={t('detail.incidents')}>
              <ul className="m-0 flex list-none flex-col gap-1 p-0">
                {rule.incidents.map(incident => (
                  <li key={incident.id}>
                    <Link to={`/incidents/${incident.id}`} className="motion-fast -mx-2 flex items-baseline gap-2 rounded-md px-2 py-1 text-[13px] transition-colors hover:bg-panel-2">
                      <span className="tabular-nums text-dim">#{incident.id}</span>
                      <span className="min-w-0 truncate font-medium text-fg">{incidentTitle(incident, t)}</span>
                    </Link>
                  </li>
                ))}
              </ul>
            </Section>
          )}

          <Section title={t('detail.evaluation')}>
            <div className="flex flex-wrap items-center gap-x-6 gap-y-1.5 text-[13px]">
              <span className="inline-flex items-center gap-2">
                <span className="text-dim">{t('detail.lastEvaluation')}</span>
                {rule.last_evaluation ? <Ago at={rule.last_evaluation} timezone={timezone} /> : missing}
              </span>
              <span className="inline-flex items-center gap-2">
                <span className="text-dim">{t('detail.health')}</span>
                <span className={rule.health === 'err' ? 'text-bad-text' : rule.health === 'ok' ? 'text-ok' : 'text-muted'}>{t(`health.${rule.health}`)}</span>
              </span>
            </div>
            {rule.last_error && (
              <p role="alert" className="m-0 break-words rounded-lg border border-bad-line bg-bad-soft px-3 py-2 font-mono text-xs leading-5 text-bad-text">{rule.last_error}</p>
            )}
          </Section>

          <Section title={t('detail.labels')}><Pairs pairs={rule.labels} /></Section>

          <Section title={t('detail.annotations')}>
            {rule.annotations.summary || rule.annotations.description ? (
              <div className="flex flex-col gap-2 text-[13px] leading-5">
                {rule.annotations.summary && <p className="m-0 font-medium">{rule.annotations.summary}</p>}
                {rule.annotations.description && <p className="m-0 whitespace-pre-wrap text-muted">{rule.annotations.description}</p>}
              </div>
            ) : missing}
          </Section>

          <Section title={t('detail.location')}>
            <dl className="m-0 flex flex-col gap-1 text-[13px]">
              <div className="flex gap-3"><dt className="w-10 shrink-0 text-dim">{t('detail.group')}</dt><dd className="m-0 min-w-0 break-all font-mono text-xs leading-5">{rule.group || '—'}</dd></div>
              <div className="flex gap-3"><dt className="w-10 shrink-0 text-dim">{t('detail.file')}</dt><dd className="m-0 min-w-0 break-all font-mono text-xs leading-5">{rule.file || '—'}</dd></div>
            </dl>
          </Section>

          {(custom || (!!anomaly && (!!rule.updated_at || !!rule.updated_by))) && (
            <Section title={t('detail.updated')}>
              <div className="flex flex-wrap items-center gap-x-2 text-[13px]">
                {rule.updated_by && <span>{rule.updated_by}</span>}
                {rule.updated_at ? <Ago at={rule.updated_at} timezone={timezone} /> : missing}
              </div>
            </Section>
          )}
        </div>
      )}
    </Drawer>
  );
}
