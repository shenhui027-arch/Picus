import { useId, useState } from 'react';
import { useTranslation } from 'react-i18next';
import { Link } from 'react-router';
import { useMe } from '../../lib/session';
import { Button, EmptyState, InfoTip, Input, Panel, Switch } from '../../ui';
import { useChatModels } from '../llm/api';
import { useInvestigationSettings, useSaveInvestigationSettings, type InvestigationSettings } from './api';

const levels = ['P1', 'P2', 'P3', 'P4'];

/** Whether an investigation model is set: without one, automatic investigations are skipped and say so on the incident. */
function ModelStatus({ admin }: { admin: boolean }) {
  const { t } = useTranslation('investigate', { keyPrefix: 'auto' });
  const models = useChatModels(); // only usable models: a default that is disabled is not found
  if (models.isPending) return null;
  if (models.isError) {
    return (
      <p role="alert" className="m-0 text-[13px] text-bad-text">
        {t('modelUnknown')} <button type="button" className="font-semibold underline" onClick={() => void models.refetch()}>{t('retry')}</button>
      </p>
    );
  }
  const id = models.data.defaults.investigation;
  const model = id === null ? undefined : models.data.items.find(item => item.id === id);
  if (model) return <p className="m-0 text-[13px] text-muted">{t('modelOk', { name: model.name })}</p>;
  return (
    <div className="flex flex-col gap-1 rounded-lg border border-warn/40 bg-warn-soft px-3 py-2.5 text-[13px] leading-5">
      <p className="m-0 font-semibold text-warn">{t('modelMissing')}</p>
      <p className="m-0 text-fg">{t('modelMissingHint')}</p>
      {admin && <Link to="/settings/models" className="self-start font-semibold text-accent-fg hover:underline">{t('modelGo')}</Link>}
    </div>
  );
}

function SettingsForm({ saved, admin }: { saved: InvestigationSettings; admin: boolean }) {
  const { t } = useTranslation('investigate', { keyPrefix: 'auto' });
  const save = useSaveInvestigationSettings();
  const [enabled, setEnabled] = useState(saved.enabled);
  const [severities, setSeverities] = useState(new Set(saved.severities));
  const [concurrent, setConcurrent] = useState(String(saved.max_concurrent));
  const [useMcp, setUseMcp] = useState(saved.use_mcp);
  const [allowPropose, setAllowPropose] = useState(saved.allow_propose ?? false);
  const [perHour, setPerHour] = useState(String(saved.max_per_hour));
  const [done, setDone] = useState(false);
  const enabledID = useId();
  const mcpID = useId();
  const proposeID = useId();
  const perHourID = useId();
  const concurrentID = useId();
  const limit = Number(concurrent);
  const validLimit = Number.isInteger(limit) && limit >= 1 && limit <= 8;
  const hourly = Number(perHour);
  const validHourly = Number.isInteger(hourly) && hourly >= 1 && hourly <= 100;
  const used = saved.used_this_hour;

  const toggle = (level: string) => {
    setDone(false);
    setSeverities(current => {
      const next = new Set(current);
      if (!next.delete(level)) next.add(level);
      return next;
    });
  };

  return (
    <form
      className="flex flex-col gap-4 px-4 py-4"
      onSubmit={event => {
        event.preventDefault();
        setDone(false);
        save.mutate(
          { enabled, severities: levels.filter(level => severities.has(level)), max_concurrent: limit, use_mcp: useMcp, allow_propose: allowPropose, max_per_hour: hourly },
          { onSuccess: () => setDone(true) },
        );
      }}
    >
      <div className="flex items-center gap-2.5 text-[13px]">
        <Switch id={enabledID} checked={enabled} disabled={!admin} onCheckedChange={next => { setDone(false); setEnabled(next); }} />
        <label htmlFor={enabledID} className="font-medium">{t('enabled')}</label>
        <InfoTip>{t('enabledHint')}</InfoTip>
      </div>

      <fieldset className="m-0 flex flex-col gap-1.5 border-0 p-0" disabled={!admin}>
        <legend className="mb-1 p-0 text-[13px] font-medium"><span className="inline-flex items-center gap-1.5">{t('severities')}<InfoTip>{t('severitiesHint')}</InfoTip></span></legend>
        <div className="flex flex-wrap gap-4">
          {levels.map(level => (
            <label key={level} className="inline-flex items-center gap-1.5 text-[13px]">
              <input type="checkbox" checked={severities.has(level)} onChange={() => toggle(level)} className="accent-accent" />
              <span className="font-mono">{level}</span>
            </label>
          ))}
        </div>
      </fieldset>

      <div className="flex flex-col gap-1">
        <label htmlFor={concurrentID} className="inline-flex items-center gap-1.5 text-[13px] font-medium">{t('concurrent')}<InfoTip>{t('concurrentHint')}</InfoTip></label>
        <div className="w-24">
          <Input
            id={concurrentID}
            type="number"
            min={1}
            max={8}
            step={1}
            value={concurrent}
            disabled={!admin}
            onChange={event => { setDone(false); setConcurrent(event.target.value); }}
            aria-invalid={!validLimit || undefined}
          />
        </div>
      </div>

      <div className="flex flex-col gap-1.5">
        <label htmlFor={perHourID} className="inline-flex items-center gap-1.5 text-[13px] font-medium">{t('perHour')}<InfoTip>{t('perHourHint')}</InfoTip></label>
        <div className="w-24">
          <Input
            id={perHourID}
            type="number"
            min={1}
            max={100}
            step={1}
            value={perHour}
            disabled={!admin}
            onChange={event => { setDone(false); setPerHour(event.target.value); }}
            aria-invalid={!validHourly || undefined}
          />
        </div>
        <div className="flex items-center gap-2 pt-0.5 text-xs tabular-nums text-muted">
          <div
            role="progressbar" aria-label={t('usedThisHour', { used, max: saved.max_per_hour })} aria-valuemin={0} aria-valuemax={saved.max_per_hour} aria-valuenow={Math.min(used, saved.max_per_hour)}
            className="h-1.5 w-32 overflow-hidden rounded-full bg-panel-2"
          >
            <div className={`h-full rounded-full ${used >= saved.max_per_hour ? 'bg-warn' : 'bg-accent'}`} style={{ width: `${Math.min(100, (used / saved.max_per_hour) * 100)}%` }} />
          </div>
          <span>{t('usedThisHour', { used, max: saved.max_per_hour })}</span>
        </div>
      </div>

      <div className="flex flex-wrap items-center justify-between gap-2 rounded-lg border border-panel-2 bg-bg/40 px-3 py-2 text-[13px]">
        <span className="inline-flex items-center gap-1.5 font-medium text-muted">
          {t('reportLanguage')}
          <InfoTip>{t('reportLanguageTip')}</InfoTip>
        </span>
        <span className="font-mono text-xs text-fg">{saved.report_language || t('reportLanguageDefault')}</span>
      </div>

      <div className="flex items-center gap-2.5 text-[13px]">
        <Switch id={mcpID} checked={useMcp} disabled={!admin} onCheckedChange={next => { setDone(false); setUseMcp(next); }} />
        <label htmlFor={mcpID} className="font-medium">{t('useMcp')}</label>
        <InfoTip>{t('useMcpHint')}</InfoTip>
      </div>

      <div className="flex items-center gap-2.5 text-[13px]">
        <Switch id={proposeID} checked={allowPropose} disabled={!admin} onCheckedChange={next => { setDone(false); setAllowPropose(next); }} />
        <label htmlFor={proposeID} className="font-medium">{t('allowPropose')}</label>
        <InfoTip>{t('allowProposeHint')}</InfoTip>
      </div>

      {admin && (
        <div className="flex flex-wrap items-center gap-3">
          <Button type="submit" variant="primary" disabled={save.isPending || !validLimit || !validHourly}>{t('save')}</Button>
          {done && <span role="status" className="ui-reveal text-[13px] text-ok">{t('saved')}</span>}
          {save.isError && <span role="alert" className="ui-reveal text-[13px] text-bad">{save.error.message}</span>}
        </div>
      )}
    </form>
  );
}

/** Settings → automatic investigation: whether a new incident gets an investigation by itself, for which severities, and how many run at once and per hour, and whether they may use external MCP tools. */
export function AutoSection() {
  const { t } = useTranslation('investigate', { keyPrefix: 'auto' });
  const me = useMe();
  const settings = useInvestigationSettings();
  const admin = me.data?.role === 'admin';

  return (
    <div className="flex max-w-[720px] flex-col gap-4">
      <div>
        <h2 className="text-base font-semibold leading-6">{t('title')}</h2>
      </div>
      {me.data && !admin && <p className="m-0 text-[13px] text-muted">{t('adminOnly')}</p>}
      <ModelStatus admin={admin} />
      <Panel>
        {settings.isPending && <EmptyState compact title={t('loading')} />}
        {settings.isError && (
          <EmptyState tone="bad" title={t('loadFailed')} action={<Button onClick={() => void settings.refetch()}>{t('retry')}</Button>}>
            {settings.error.message}
          </EmptyState>
        )}
        {settings.data && <SettingsForm saved={settings.data} admin={admin} />}
      </Panel>
    </div>
  );
}
