import { Info } from 'lucide-react';
import { useState } from 'react';
import { Link } from 'react-router';
import { useMe } from '../../lib/session';
import { Button, EmptyState, Panel } from '../../ui';
import { useModels } from '../llm/api';
import { useInvestigationSettings, useSaveInvestigationSettings, actionErrorMessage, type InvestigationSettings } from './api';
import { strings } from './strings';

const levels = ['P1', 'P2', 'P3', 'P4'];

function InfoTip({ text }: { text: string }) {
  return <span title={text} role="img" aria-label={text} className="inline-flex text-dim"><Info size={14} aria-hidden /></span>;
}

/** Whether an investigation model is set: without one, automatic investigations are skipped and say so on the incident. */
function ModelStatus() {
  const models = useModels();
  if (models.isPending) return null;
  if (models.isError) return <p className="m-0 text-[13px] text-muted">{strings.autoModelUnknown}</p>;
  const id = models.data.defaults.investigation;
  const model = id === null ? undefined : models.data.items.find(item => item.id === id);
  if (model) return <p className="m-0 text-[13px] text-muted">{strings.autoModelOk(model.name)}</p>;
  return (
    <div className="flex flex-col gap-1 rounded-lg border border-warn/40 bg-warn-soft px-3 py-2.5 text-[13px] leading-5">
      <p className="m-0 font-semibold text-warn">{strings.autoModelMissing}</p>
      <p className="m-0 text-fg">{strings.autoModelMissingHint}</p>
      <Link to="/settings/models" className="font-semibold text-accent-fg hover:underline">{strings.autoModelGo}</Link>
    </div>
  );
}

function SettingsForm({ saved, admin }: { saved: InvestigationSettings; admin: boolean }) {
  const save = useSaveInvestigationSettings();
  const [enabled, setEnabled] = useState(saved.enabled);
  const [severities, setSeverities] = useState(new Set(saved.severities));
  const [concurrent, setConcurrent] = useState(String(saved.max_concurrent));
  const [done, setDone] = useState(false);
  const limit = Number(concurrent);
  const validLimit = Number.isInteger(limit) && limit >= 1 && limit <= 8;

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
        save.mutate({ enabled, severities: levels.filter(level => severities.has(level)), max_concurrent: limit }, { onSuccess: () => setDone(true) });
      }}
    >
      <label className="flex items-start gap-2.5 text-[13px]">
        <input type="checkbox" checked={enabled} disabled={!admin} onChange={event => { setDone(false); setEnabled(event.target.checked); }} className="mt-1" />
        <span>
          <span className="inline-flex items-center gap-1.5 font-medium">{strings.autoEnabled}<InfoTip text={strings.autoEnabledHint} /></span>
        </span>
      </label>

      <fieldset className="m-0 flex flex-col gap-1.5 border-0 p-0" disabled={!admin}>
        <legend className="mb-1 p-0 text-[13px] font-medium"><span className="inline-flex items-center gap-1.5">{strings.autoSeverities}<InfoTip text={strings.autoSeveritiesHint} /></span></legend>
        <div className="flex flex-wrap gap-4">
          {levels.map(level => (
            <label key={level} className="inline-flex items-center gap-1.5 text-[13px]">
              <input type="checkbox" checked={severities.has(level)} onChange={() => toggle(level)} />
              <span className="font-mono">{level}</span>
            </label>
          ))}
        </div>
      </fieldset>

      <div className="flex flex-col gap-1">
        <label htmlFor="investigate-concurrent" className="inline-flex items-center gap-1.5 text-[13px] font-medium">{strings.autoConcurrent}<InfoTip text={strings.autoConcurrentHint} /></label>
        <input
          id="investigate-concurrent"
          type="number"
          min={1}
          max={8}
          step={1}
          value={concurrent}
          disabled={!admin}
          onChange={event => { setDone(false); setConcurrent(event.target.value); }}
          aria-invalid={!validLimit}
          className="h-8 w-24 rounded-lg border border-line-strong bg-bg px-2.5 text-[13px] text-fg disabled:opacity-60"
        />
      </div>

      {admin && (
        <div className="flex flex-wrap items-center gap-3">
          <Button type="submit" variant="primary" disabled={save.isPending || !validLimit}>{strings.autoSave}</Button>
          {done && <span role="status" className="text-[13px] text-ok">{strings.autoSaved}</span>}
          {save.isError && <span role="alert" className="text-[13px] text-bad">{actionErrorMessage(save.error)}</span>}
        </div>
      )}
    </form>
  );
}

/** Settings → automatic investigation: whether a new incident gets an investigation by itself, for which severities, and how many run at once. */
export function AutoSection() {
  const me = useMe();
  const settings = useInvestigationSettings();
  const admin = me.data?.role === 'admin';

  return (
    <div className="flex flex-col gap-4">
      <div>
        <h2 className="text-base font-semibold leading-6">{strings.autoTitle}</h2>
      </div>
      {me.data && !admin && <p className="m-0 text-[13px] text-muted">{strings.autoAdminOnly}</p>}
      <ModelStatus />
      <Panel>
        {settings.isPending && <EmptyState title={strings.autoLoading} />}
        {settings.isError && (
          <EmptyState tone="bad" title={strings.autoLoadFailed} action={<Button onClick={() => void settings.refetch()}>{strings.retry}</Button>}>
            {settings.error.message}
          </EmptyState>
        )}
        {settings.data && <SettingsForm saved={settings.data} admin={admin} />}
      </Panel>
    </div>
  );
}
