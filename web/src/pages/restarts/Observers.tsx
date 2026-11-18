import { useTranslation } from 'react-i18next';
import { Badge, Tooltip } from '../../ui';
import { useRestartObservers } from './api';

/**
 * One line per form of the device: watched, watched without the journal (unit properties only),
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
        const form = t(`form.${o.form}`);
        // A watched form carries a detail only when it is watched in a reduced way (unit properties for systemd).
        const reduced = o.observable && !!o.detail;
        const code = o.reason.replaceAll(':', '_');
        const reason = !o.observable && o.reason ? t(`coverage.reason.${code}`, { defaultValue: o.reason }) : '';
        const why = o.observable
          ? (reduced ? o.detail : '')
          : reason && o.detail ? t('observers.whyDetail', { reason, detail: o.detail }) : reason || o.detail;
        const badge = <Badge tone={!o.observable ? 'bad' : reduced ? 'warn' : 'neutral'}>{form} · {t(!o.observable ? 'observers.off' : reduced ? 'observers.reduced' : 'observers.on')}</Badge>;
        return why ? (
          <Tooltip key={o.form} content={why}>
            <span tabIndex={0} className="rounded-sm outline-offset-2">{badge}</span>
          </Tooltip>
        ) : <span key={o.form}>{badge}</span>;
      })}
    </>
  );
}
