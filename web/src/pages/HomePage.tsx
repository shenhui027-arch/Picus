import type { ReactNode } from 'react';
import { useTranslation } from 'react-i18next';
import { Link } from 'react-router';
import { formatDuration, formatNumber } from '../lib/format';
import { useComponents, type ComponentStatus } from '../lib/session';
import { Panel, StatusPill, type Tone } from '../ui';
import { useDevices } from './devices/api';
import { DeviceStatus } from './devices/status';
import { useIncidents } from './incidents/api';
import { assigneeName, incidentDuration, SeverityBadge } from './incidents/parts';

const statusTone: Record<ComponentStatus['status'], Tone> = { ok: 'ok', down: 'bad', not_configured: 'neutral' };
const noteColor = { bad: 'text-bad', warn: 'text-warn', quiet: 'text-dim' };

/** One headline number that leads to the page behind it. `value` is undefined while loading and null when the read failed. */
function Tile({ to, label, value, total, note, tone = 'quiet' }: { to: string; label: string; value: number | null | undefined; total?: number; note?: ReactNode; tone?: keyof typeof noteColor }) {
  return (
    <Link to={to} className="motion-fast flex min-w-0 flex-1 flex-col gap-1 rounded-[10px] border border-line bg-panel px-4 py-3.5 transition-colors hover:border-line-strong hover:bg-panel-2">
      <span className="text-[13px] leading-5 text-muted">{label}</span>
      {value === undefined ? (
        <span aria-hidden className="ui-skeleton my-1 h-7 w-16 rounded-md" />
      ) : (
        <span className="text-[28px] font-semibold leading-9 tabular-nums text-white">
          {value === null ? '—' : formatNumber(value)}
          {total !== undefined && value !== null && <span className="text-base font-normal text-dim"> / {formatNumber(total)}</span>}
        </span>
      )}
      <span className={`min-h-[18px] text-xs leading-[18px] ${noteColor[tone]}`}>{note}</span>
    </Link>
  );
}

/** The workbench: what needs attention right now, from the modules that have data. Nothing here is decoration. */
export function HomePage() {
  const { t } = useTranslation('home');
  const incidents = useIncidents({ status: 'firing,acknowledged', severity: '', page: 1 });
  const devices = useDevices();
  const components = useComponents();

  const active = incidents.data?.items ?? [];
  const urgent = active.filter(incident => incident.severity === 'P1').length;
  const fleet = devices.data?.items ?? [];
  const online = fleet.filter(device => device.status === 'online').length;
  const troubled = fleet.filter(device => device.health !== 'ok');
  const down = components.data?.filter(component => component.status === 'down').length ?? 0;

  return (
    <div className="flex flex-col gap-4 px-7 py-5">
      <h1 className="text-xl font-semibold leading-7">{t('title')}</h1>

      <div className="flex flex-wrap gap-4">
        <Tile
          to="/incidents" label={t('tiles.incidents')}
          value={incidents.isError ? null : incidents.data?.total}
          note={incidents.isError ? t('loadFailed') : urgent > 0 && t('notes.urgent', { count: urgent })}
          tone="bad"
        />
        <Tile
          to="/devices" label={t('tiles.devices')}
          value={devices.isError ? null : devices.data && online} total={devices.data?.total}
          note={devices.isError ? t('loadFailed') : fleet.length - online > 0 && t('notes.offline', { count: fleet.length - online })}
          tone={devices.isError ? 'bad' : 'warn'}
        />
        <Tile
          to="/settings/about" label={t('tiles.components')}
          value={components.isError ? null : components.data && components.data.filter(component => component.status === 'ok').length} total={components.data?.length}
          note={components.isError ? t('loadFailed') : down > 0 && t('notes.down', { count: down })}
          tone="bad"
        />
      </div>

      {active.length > 0 && (
        <Panel title={t('activeIncidents')} actions={<Link to="/incidents" className="text-[13px] text-accent-fg hover:underline">{t('allIncidents')}</Link>}>
          <ul className="text-[13px]">
            {active.slice(0, 6).map(incident => (
              <li key={incident.id} className="border-t border-panel-2 first:border-t-0">
                <Link to={`/incidents/${incident.id}`} className="motion-fast flex items-center gap-3 px-4 py-2.5 transition-colors hover:bg-panel-2">
                  <SeverityBadge severity={incident.severity} />
                  <span className="min-w-0 flex-1 truncate font-medium">{incident.title}</span>
                  <span className="w-40 shrink-0 truncate font-mono text-xs text-muted max-[1100px]:hidden">{incident.service}</span>
                  <span className="w-24 shrink-0 text-right tabular-nums text-muted">{formatDuration(incidentDuration(incident))}</span>
                  <span className={`w-24 shrink-0 truncate text-right ${assigneeName(incident) ? '' : 'text-dim'}`}>{assigneeName(incident) || t('unassigned')}</span>
                </Link>
              </li>
            ))}
          </ul>
        </Panel>
      )}

      {troubled.length > 0 && (
        <Panel title={t('attention')} actions={<Link to="/devices" className="text-[13px] text-accent-fg hover:underline">{t('allDevices')}</Link>}>
          <ul className="text-[13px]">
            {troubled.slice(0, 6).map(device => (
              <li key={device.id} className="flex items-center gap-3 border-t border-panel-2 px-4 py-2.5 first:border-t-0">
                <span className="w-56 shrink-0 truncate font-mono text-xs leading-5">{device.name}</span>
                <span className="w-36 shrink-0 font-mono text-xs text-muted">{device.primary_ip}</span>
                <DeviceStatus device={device} />
              </li>
            ))}
          </ul>
        </Panel>
      )}

      {components.data && (
        <Panel title={t('components.title')}>
          <ul className="text-[13px]">
            {components.data.map(component => (
              <li key={component.name} className="flex items-center gap-3 border-t border-panel-2 px-4 py-2.5 first:border-t-0">
                <span className="w-28 shrink-0 font-medium">{component.name}</span>
                <span className="w-36 shrink-0 text-muted">{t(`components.role.${component.name}`, { defaultValue: component.role })}</span>
                <StatusPill tone={statusTone[component.status]}>{t(`components.status.${component.status}`)}</StatusPill>
                <span className="min-w-0 flex-1 text-muted">
                  {component.code ? t(`components.detail.${component.code}`, { value: component.value, defaultValue: component.detail }) : component.detail}
                </span>
              </li>
            ))}
          </ul>
        </Panel>
      )}
    </div>
  );
}
