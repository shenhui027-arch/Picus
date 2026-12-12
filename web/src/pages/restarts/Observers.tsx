import { useTranslation } from 'react-i18next';
import { Badge, Tooltip, type Tone } from '../../ui';
import { useRestartObservers, type RestartObserver } from './api';

/**
 * How one form reads: watched and how (systemd: the journal, or polling unit properties), or not watched and why.
 * A form without a mode carries a detail only when it is watched in a reduced way.
 */
export function observerLook(o: RestartObserver, t: ReturnType<typeof useTranslation>['t']): { label: string; tone: Tone; why: string } {
  const form = t(`form.${o.form}`);
  const mode = o.observable ? o.mode ?? '' : '';
  const reduced = o.observable && (mode ? mode === 'properties' : !!o.detail);
  const code = o.reason.replaceAll(':', '_');
  const reason = !o.observable && o.reason ? t(`coverage.reason.${code}`, { defaultValue: o.reason }) : '';
  const why = o.observable
    ? mode === 'properties' ? t('observers.propertiesHint') : o.detail
    : reason && o.detail ? t('observers.whyDetail', { reason, detail: o.detail }) : reason || o.detail;
  const state = !o.observable
    ? t('observers.off')
    : mode ? t(`observers.mode.${mode}`, { defaultValue: mode }) : t(reduced ? 'observers.reduced' : 'observers.on');
  return { label: `${form} · ${state}`, tone: !o.observable ? 'bad' : reduced ? 'warn' : 'neutral', why };
}

/**
 * One line per form of the device: watched and how (journal or unit properties for systemd),
 * or not watched and why. Forms that do not apply here are left out.
 */
export function RestartObservers({ deviceId }: { deviceId: number }) {
  const { t } = useTranslation('restarts');
  const query = useRestartObservers(deviceId);
  if (query.isPending) return <span aria-hidden className="ui-skeleton inline-block h-5 w-24 rounded" />;
  if (query.isError && !query.data) {
    return (
      <>
        <span className="text-xs text-bad-text">{query.error.message}</span>
        <button type="button" onClick={() => void query.refetch()} className="text-xs font-medium text-accent-fg hover:underline">{t('observers.retry')}</button>
      </>
    );
  }
  const reported = query.data?.items ?? [];
  if (reported.length === 0) return <span className="text-dim">{t('observers.none')}</span>;
  const items = reported.filter(o => o.reason !== 'not_applicable');
  if (items.length === 0) return <span className="text-dim">{t('observers.notApplicable')}</span>;
  return (
    <>
      {items.map(o => {
        const { label, tone, why } = observerLook(o, t);
        const badge = <Badge tone={tone}>{label}</Badge>;
        return why ? (
          <Tooltip key={o.form} content={why}>
            <span tabIndex={0} className="rounded-sm outline-offset-2">{badge}</span>
          </Tooltip>
        ) : <span key={o.form}>{badge}</span>;
      })}
    </>
  );
}
