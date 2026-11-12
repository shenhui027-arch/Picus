import { useEffect, useId, useRef, useState, type FormEvent, type ReactNode } from 'react';
import { useMe } from '../../lib/session';
import { Button, EmptyState, Panel, StatusPill } from '../../ui';
import { useDevices } from '../devices/api';
import { useTimezone } from '../incidents/time';
import { useDeleteSnmpProfile, useDiscovery, useSaveSnmpProfile, useSnmpProfiles, type SnmpProfile, type SnmpProfileInput, type SnmpVersion } from './api';
import { DiscoveryStatus, RunResult } from './DiscoveryStatus';
import { InfoTip } from './InfoTip';
import { reducedMotion } from './motion';
import { t } from './text';
import './topology.css';

const authProtocols = ['MD5', 'SHA', 'SHA224', 'SHA256', 'SHA384', 'SHA512'];
const privProtocols = ['DES', 'AES', 'AES192', 'AES256'];
const targetsPlaceholder = '10.0.0.1\n10.0.1.0/24\nsw-core-01:1161';

const th = 'px-2 py-2 font-medium first:pl-4 last:pr-4';
const td = 'px-2 py-2.5 align-top first:pl-4 last:pr-4';
const inputClass = 'h-8 w-full rounded-lg border border-line-strong bg-bg px-2.5 text-[13px] text-fg placeholder:text-dim disabled:opacity-60';

function Field({ label, hint, help, children }: { label: string; hint?: string; help?: string; children: (props: { id: string; 'aria-describedby'?: string }) => ReactNode }) {
  const id = useId();
  return (
    <div className="flex flex-col gap-1">
      <span className="flex items-center gap-1">
        <label htmlFor={id} className="text-[13px] font-medium">{label}</label>
        {help && <InfoTip label={label} text={help} />}
      </span>
      {children({ id, 'aria-describedby': hint ? `${id}-hint` : undefined })}
      {hint && <p id={`${id}-hint`} className="text-xs text-dim">{hint}</p>}
    </div>
  );
}

/**
 * Adds or edits an SNMP profile, opened in place above the list (the NetBox list-plus-form habit).
 * Credentials live in this form's state only (never in the URL, storage or logs) and are never
 * returned by the server: on edit an empty field means "keep".
 */
function ProfileForm({ profile, onDone }: { profile?: SnmpProfile; onDone: () => void }) {
  const devices = useDevices();
  const save = useSaveSnmpProfile(profile?.id ?? null);
  const [name, setName] = useState(profile?.name ?? '');
  const [edge, setEdge] = useState(profile ? String(profile.edge_device_id) : '');
  const [targets, setTargets] = useState((profile?.targets ?? []).join('\n'));
  const [version, setVersion] = useState<SnmpVersion>(profile?.version ?? '2c');
  const [community, setCommunity] = useState('');
  const [username, setUsername] = useState(profile?.username ?? '');
  const [authProtocol, setAuthProtocol] = useState(profile?.auth_protocol ?? 'SHA');
  const [authPassword, setAuthPassword] = useState('');
  const [privProtocol, setPrivProtocol] = useState(profile?.priv_protocol ?? 'AES');
  const [privPassword, setPrivPassword] = useState('');
  const [enabled, setEnabled] = useState(profile?.enabled ?? true);
  // A stored secret is kept when the field is left empty, so it is only required for a new profile
  // (or one switched to a version whose secret was never entered).
  const keeps = !!profile?.has_secret && profile.version === version;
  const keepHint = keeps ? t('settings.kept') : undefined;
  const deviceList = devices.data?.items ?? [];
  // Opened from a row far down the list: bring the form into view.
  const box = useRef<HTMLDivElement>(null);
  useEffect(() => {
    box.current?.scrollIntoView({ block: 'nearest', behavior: reducedMotion() ? 'auto' : 'smooth' });
  }, []);
  const edgeMissing = profile && !deviceList.some(device => device.id === profile.edge_device_id);

  function submit(event: FormEvent) {
    event.preventDefault();
    const input: SnmpProfileInput = {
      name: name.trim(),
      edge_device_id: Number(edge),
      targets: targets.split('\n').map(line => line.trim()).filter(Boolean),
      version,
      enabled,
    };
    if (version === '2c') {
      if (community) input.community = community;
    } else {
      input.username = username.trim();
      input.auth_protocol = authProtocol;
      input.priv_protocol = authProtocol ? privProtocol : '';
      if (authPassword) input.auth_password = authPassword;
      if (privPassword) input.priv_password = privPassword;
    }
    save.mutate(input, { onSuccess: onDone });
  }

  const secret = (label: string, value: string, onChange: (value: string) => void) => (
    <Field label={label}>
      {props => <input {...props} type="password" autoComplete="new-password" required={!keeps} value={value} onChange={event => onChange(event.target.value)} placeholder={keepHint ?? ''} className={inputClass} />}
    </Field>
  );

  return (
    <div ref={box} className="topo-fade-in">
    <Panel title={profile ? t('settings.formEdit', { name: profile.name }) : t('settings.formNew')}>
      <form onSubmit={submit} autoComplete="off" className="grid gap-x-4 gap-y-3 px-4 py-3.5 sm:grid-cols-2">
        <Field label={t('settings.name')}>{props => <input {...props} required value={name} onChange={event => setName(event.target.value)} className={inputClass} />}</Field>
        <Field label={t('settings.edge')} help={t('settings.edgeHelp')}>
          {props => (
            <select {...props} required value={edge} onChange={event => setEdge(event.target.value)} className={inputClass}>
              <option value="" disabled>{t(devices.isPending ? 'settings.edgeLoading' : 'settings.edgePick')}</option>
              {profile && edgeMissing && (
                <option value={String(profile.edge_device_id)}>{t('settings.edgeMissing', { name: profile.edge_device_name || t('settings.edgeFallback', { id: profile.edge_device_id }) })}</option>
              )}
              {deviceList.map(device => (
                <option key={device.id} value={device.id}>{t('settings.edgeOption', { name: device.name, state: t(device.status === 'online' ? 'settings.online' : 'settings.offline') })}</option>
              ))}
            </select>
          )}
        </Field>
        <div className="sm:col-span-2">
          <Field label={t('settings.targets')} hint={t('settings.targetsHint')}>
            {props => (
              <textarea {...props} required rows={4} value={targets} onChange={event => setTargets(event.target.value)} placeholder={targetsPlaceholder} className={`${inputClass} h-auto py-1.5 font-mono text-xs leading-5`} />
            )}
          </Field>
        </div>
        <Field label={t('settings.versionLabel')}>
          {props => (
            <select {...props} value={version} onChange={event => setVersion(event.target.value as SnmpVersion)} className={inputClass}>
              <option value="2c">{t('settings.version', { version: '2c' })}</option>
              <option value="3">{t('settings.version', { version: '3' })}</option>
            </select>
          )}
        </Field>
        {version === '2c' ? (
          secret(t('settings.community'), community, setCommunity)
        ) : (
          <>
            <Field label={t('settings.username')}>{props => <input {...props} required autoComplete="off" value={username} onChange={event => setUsername(event.target.value)} className={inputClass} />}</Field>
            <Field label={t('settings.authProtocol')}>
              {props => (
                <select {...props} value={authProtocol} onChange={event => setAuthProtocol(event.target.value)} className={inputClass}>
                  <option value="">{t('settings.authNone')}</option>
                  {authProtocols.map(value => <option key={value} value={value}>{value}</option>)}
                </select>
              )}
            </Field>
            {authProtocol && secret(t('settings.authPassword'), authPassword, setAuthPassword)}
            {authProtocol && (
              <Field label={t('settings.privProtocol')}>
                {props => (
                  <select {...props} value={privProtocol} onChange={event => setPrivProtocol(event.target.value)} className={inputClass}>
                    <option value="">{t('settings.privNone')}</option>
                    {privProtocols.map(value => <option key={value} value={value}>{value}</option>)}
                  </select>
                )}
              </Field>
            )}
            {authProtocol && privProtocol && secret(t('settings.privPassword'), privPassword, setPrivPassword)}
          </>
        )}
        <label className="inline-flex items-center gap-2 text-[13px] sm:col-span-2">
          <input type="checkbox" role="switch" checked={enabled} onChange={event => setEnabled(event.target.checked)} className="accent-accent" />{t('settings.enable')}
        </label>
        {save.isError && <p role="alert" className="text-[13px] text-bad sm:col-span-2">{save.error.message}</p>}
        <div className="flex gap-2 sm:col-span-2">
          <Button type="submit" variant="primary" disabled={save.isPending}>{t(save.isPending ? 'settings.saving' : 'settings.save')}</Button>
          <Button onClick={onDone}>{t('settings.cancel')}</Button>
        </div>
      </form>
    </Panel>
    </div>
  );
}

function ProfileRow({ profile, now, isAdmin, onEdit }: { profile: SnmpProfile; now: string | undefined; isAdmin: boolean; onEdit: () => void }) {
  const timezone = useTimezone();
  const remove = useDeleteSnmpProfile();
  const [confirming, setConfirming] = useState(false);
  const targets = profile.targets ?? [];
  return (
    <tr className="border-t border-panel-2">
      <td className={`${td} whitespace-nowrap font-semibold`}>{profile.name}</td>
      <td className={`${td} whitespace-nowrap`}>{profile.edge_device_name || <span className="text-bad">{t('settings.edgeGone')}</span>}</td>
      <td className={`${td} max-w-[220px] break-all font-mono text-xs leading-5`}>
        {targets.slice(0, 3).map(target => <span key={target} className="block">{target}</span>)}
        {targets.length > 3 && <span className="block text-dim">{t('settings.moreTargets', { count: targets.length })}</span>}
      </td>
      <td className={`${td} whitespace-nowrap`}>{t('settings.version', { version: profile.version })}</td>
      <td className={td}><StatusPill tone={profile.enabled ? 'ok' : 'neutral'}>{t(profile.enabled ? 'settings.enabled' : 'settings.disabled')}</StatusPill></td>
      <td className={`${td} max-w-[260px]`}>
        {profile.last_run && now ? <RunResult run={profile.last_run} now={now} timezone={timezone} /> : <span className="text-muted">{t('discovery.neverRun')}</span>}
      </td>
      {isAdmin && (
        <td className={td}>
          {confirming ? (
            <span className="flex flex-wrap items-center gap-2">
              <span className="text-muted">{t('settings.deleteConfirm')}</span>
              <Button size="sm" variant="danger" disabled={remove.isPending} onClick={() => remove.mutate(profile.id)}>{t('settings.confirmDelete')}</Button>
              <Button size="sm" variant="ghost" onClick={() => setConfirming(false)}>{t('settings.cancel')}</Button>
            </span>
          ) : (
            <span className="flex flex-wrap gap-1.5">
              <Button size="sm" onClick={onEdit}>{t('settings.edit')}</Button>
              <Button size="sm" variant="ghost" onClick={() => setConfirming(true)}>{t('settings.delete')}</Button>
            </span>
          )}
          {remove.isError && <p role="alert" className="mt-1 text-xs text-bad">{remove.error.message}</p>}
        </td>
      )}
    </tr>
  );
}

/** Settings → network discovery: how each discovery source is doing, and the SNMP polling profiles. */
export function DiscoverySection() {
  const me = useMe();
  const timezone = useTimezone();
  const discovery = useDiscovery();
  const profiles = useSnmpProfiles();
  const [editing, setEditing] = useState<SnmpProfile | 'new' | null>(null);
  const isAdmin = me.data?.role === 'admin';
  const items = profiles.data?.items ?? [];

  return (
    <div className="flex flex-col gap-4">
      <div className="flex flex-wrap items-center gap-x-3 gap-y-2">
        <h2 className="flex min-w-0 flex-[1_1_320px] items-center gap-1 text-base font-semibold leading-6">
          {t('settings.title')}
          <InfoTip label={t('settings.about')} text={t('settings.aboutText')} />
        </h2>
        {isAdmin && profiles.data && !editing && <Button variant="primary" onClick={() => setEditing('new')}>{t('settings.add')}</Button>}
      </div>

      <Panel title={t('settings.profiles')} actions={me.data && !isAdmin ? <span className="text-xs text-dim">{t('settings.readOnly')}</span> : undefined} className="overflow-x-auto">
        {profiles.isPending && <EmptyState title={t('settings.loading')} />}
        {profiles.isError && (
          <EmptyState tone="bad" title={t('settings.failed')} action={<Button onClick={() => void profiles.refetch()}>{t('settings.retry')}</Button>}>{profiles.error.message}</EmptyState>
        )}
        {profiles.data && items.length === 0 && (
          <EmptyState title={t('settings.emptyTitle')} action={isAdmin && !editing ? <Button onClick={() => setEditing('new')}>{t('settings.add')}</Button> : undefined} />
        )}
        {items.length > 0 && (
          <table className="w-full min-w-[820px] border-collapse text-left text-[13px] leading-5">
            <thead className="text-xs text-dim">
              <tr>
                <th className={th}>{t('settings.colName')}</th><th className={th}>{t('settings.colEdge')}</th><th className={th}>{t('settings.colTargets')}</th>
                <th className={th}>{t('settings.colVersion')}</th><th className={th}>{t('settings.colState')}</th><th className={th}>{t('settings.colLastRun')}</th>
                {isAdmin && <th className={th}>{t('settings.colActions')}</th>}
              </tr>
            </thead>
            <tbody>
              {items.map(profile => <ProfileRow key={profile.id} profile={profile} now={discovery.data?.now} isAdmin={isAdmin} onEdit={() => setEditing(profile)} />)}
            </tbody>
          </table>
        )}
      </Panel>

      {editing && <ProfileForm key={editing === 'new' ? 'new' : editing.id} profile={editing === 'new' ? undefined : editing} onDone={() => setEditing(null)} />}

      <Panel title={t('settings.status')}>
        <div className="px-4 py-3.5">
          {discovery.isPending && <p role="status" className="text-[13px] text-muted">{t('settings.statusLoading')}</p>}
          {discovery.isError && (
            <EmptyState tone="bad" title={t('settings.statusFailed')} action={<Button onClick={() => void discovery.refetch()}>{t('settings.retry')}</Button>}>{discovery.error.message}</EmptyState>
          )}
          {discovery.data && <DiscoveryStatus discovery={discovery.data} timezone={timezone} />}
        </div>
      </Panel>
    </div>
  );
}
