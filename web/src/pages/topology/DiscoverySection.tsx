import { Radar } from 'lucide-react';
import { useEffect, useId, useRef, useState, type FormEvent, type ReactNode } from 'react';
import { useTranslation } from 'react-i18next';
import { useMe, useTimezone } from '../../lib/session';
import {
  Badge, Button, ConfirmDialog, EmptyState, Field, InfoTip, Input, Panel,
  Select, SelectContent, SelectItem, SelectTrigger, SelectValue, SkeletonRows, Spinner, Switch, Table, TableScroll, TBody, Td, Textarea, Th, THead, toast, Tr,
} from '../../ui';
import { useDevices } from '../devices/api';
import { useDeleteSnmpProfile, useDiscovery, useSaveSnmpProfile, useSnmpProfiles, type SnmpProfile, type SnmpProfileInput, type SnmpVersion } from './api';
import { DiscoveryStatus, RunResult } from './DiscoveryStatus';
import { motionMs } from './motion';
import { VendorProfiles } from './rules/VendorProfiles';
import './topology.css';

const authProtocols = ['MD5', 'SHA', 'SHA224', 'SHA256', 'SHA384', 'SHA512'];
const privProtocols = ['DES', 'AES', 'AES192', 'AES256'];
/** Select items cannot have an empty value, so "no protocol" travels as this and is sent as "". */
const none = 'none';
const targetsPlaceholder = '10.0.0.1\n10.0.1.0/24\nsw-core-01:1161';

/** A field label with an explanation behind an info mark instead of a line of hint text. */
function LabelWithTip({ label, tip }: { label: string; tip: string }): ReactNode {
  return <span className="inline-flex items-center gap-1">{label}<InfoTip>{tip}</InfoTip></span>;
}

/**
 * Adds or edits an SNMP profile, opened in place under the list (the NetBox list-plus-form habit).
 * Credentials live in this form's state only (never in the URL, storage or logs) and are never
 * returned by the server: on edit an empty field means "keep".
 */
function ProfileForm({ profile, onDone }: { profile?: SnmpProfile; onDone: () => void }) {
  const { t } = useTranslation('topology');
  const devices = useDevices();
  const save = useSaveSnmpProfile(profile?.id ?? null);
  const enabledId = useId();
  const [name, setName] = useState(profile?.name ?? '');
  const [edge, setEdge] = useState(profile ? String(profile.edge_device_id) : '');
  const [targets, setTargets] = useState((profile?.targets ?? []).join('\n'));
  const [version, setVersion] = useState<SnmpVersion>(profile?.version ?? '2c');
  const [community, setCommunity] = useState('');
  const [username, setUsername] = useState(profile?.username ?? '');
  const [authProtocol, setAuthProtocol] = useState(profile ? profile.auth_protocol || none : 'SHA');
  const [authPassword, setAuthPassword] = useState('');
  const [privProtocol, setPrivProtocol] = useState(profile ? profile.priv_protocol || none : 'AES');
  const [privPassword, setPrivPassword] = useState('');
  const [enabled, setEnabled] = useState(profile?.enabled ?? true);
  // A stored secret is kept when its field is left empty, so it is only required where none was
  // stored: a new profile, another version, or a protocol the profile did not use before.
  const stored = !!profile?.has_secret && profile.version === version;
  const keepsCommunity = stored && version === '2c';
  const keepsAuth = stored && version === '3' && !!profile.auth_protocol;
  const keepsPriv = stored && version === '3' && !!profile.priv_protocol;
  const deviceList = devices.data?.items ?? [];
  const edgeMissing = profile && !deviceList.some(device => device.id === profile.edge_device_id);
  // Opened from a row far down the list: bring the form into view.
  const box = useRef<HTMLDivElement>(null);
  useEffect(() => {
    box.current?.querySelector('input')?.focus({ preventScroll: true });
    box.current?.scrollIntoView({ block: 'nearest', behavior: motionMs('base') ? 'smooth' : 'auto' });
  }, []);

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
      const auth = authProtocol === none ? '' : authProtocol;
      input.username = username.trim();
      input.auth_protocol = auth;
      input.priv_protocol = auth && privProtocol !== none ? privProtocol : '';
      if (authPassword) input.auth_password = authPassword;
      if (privPassword) input.priv_password = privPassword;
    }
    save.mutate(input, { onSuccess: onDone });
  }

  const secret = (label: string, value: string, onChange: (value: string) => void, keeps: boolean) => (
    <Field label={label}>
      {control => <Input {...control} type="password" autoComplete="new-password" required={!keeps} value={value} onChange={event => onChange(event.target.value)} placeholder={keeps ? t('settings.kept') : ''} />}
    </Field>
  );
  const hasAuth = version === '3' && authProtocol !== none;
  const blank = name.trim() === '' || targets.trim() === '' || (version === '3' && username.trim() === '');

  return (
    <div ref={box} className="topo-fade-in">
      <Panel title={profile ? t('settings.formEdit', { name: profile.name }) : t('settings.formNew')}>
        <form onSubmit={submit} autoComplete="off" className="grid gap-x-4 gap-y-3 px-4 py-3.5 sm:grid-cols-2">
          <Field label={t('settings.name')}>{control => <Input {...control} required value={name} onChange={event => setName(event.target.value)} />}</Field>
          <Field label={<LabelWithTip label={t('settings.edge')} tip={t('settings.edgeHelp')} />}>
            {control => (
              <Select value={edge} onValueChange={setEdge}>
                <SelectTrigger {...control}><SelectValue placeholder={t('settings.edgePick')} /></SelectTrigger>
                <SelectContent>
                  {profile && edgeMissing && (
                    <SelectItem value={String(profile.edge_device_id)}>{t('settings.edgeMissing', { name: profile.edge_device_name || t('settings.edgeFallback', { id: profile.edge_device_id }) })}</SelectItem>
                  )}
                  {deviceList.map(device => (
                    <SelectItem key={device.id} value={String(device.id)}>{t('settings.edgeOption', { name: device.name, state: t(device.status === 'online' ? 'settings.online' : 'settings.offline') })}</SelectItem>
                  ))}
                </SelectContent>
              </Select>
            )}
          </Field>
          <div className="sm:col-span-2">
            <Field label={<LabelWithTip label={t('settings.targets')} tip={t('settings.targetsHelp')} />}>
              {control => <Textarea {...control} required rows={4} value={targets} onChange={event => setTargets(event.target.value)} placeholder={targetsPlaceholder} className="font-mono text-xs!" />}
            </Field>
          </div>
          <Field label={t('settings.versionLabel')}>
            {control => (
              <Select value={version} onValueChange={value => setVersion(value as SnmpVersion)}>
                <SelectTrigger {...control}><SelectValue /></SelectTrigger>
                <SelectContent>
                  <SelectItem value="2c">{t('settings.version', { version: '2c' })}</SelectItem>
                  <SelectItem value="3">{t('settings.version', { version: '3' })}</SelectItem>
                </SelectContent>
              </Select>
            )}
          </Field>
          {version === '2c' ? (
            secret(t('settings.community'), community, setCommunity, keepsCommunity)
          ) : (
            <>
              <Field label={t('settings.username')}>{control => <Input {...control} required autoComplete="off" value={username} onChange={event => setUsername(event.target.value)} />}</Field>
              <Field label={t('settings.authProtocol')}>
                {control => (
                  <Select value={authProtocol} onValueChange={setAuthProtocol}>
                    <SelectTrigger {...control}><SelectValue /></SelectTrigger>
                    <SelectContent>
                      <SelectItem value={none}>{t('settings.authNone')}</SelectItem>
                      {authProtocols.map(value => <SelectItem key={value} value={value}>{value}</SelectItem>)}
                    </SelectContent>
                  </Select>
                )}
              </Field>
              {hasAuth && secret(t('settings.authPassword'), authPassword, setAuthPassword, keepsAuth)}
              {hasAuth && (
                <Field label={t('settings.privProtocol')}>
                  {control => (
                    <Select value={privProtocol} onValueChange={setPrivProtocol}>
                      <SelectTrigger {...control}><SelectValue /></SelectTrigger>
                      <SelectContent>
                        <SelectItem value={none}>{t('settings.privNone')}</SelectItem>
                        {privProtocols.map(value => <SelectItem key={value} value={value}>{value}</SelectItem>)}
                      </SelectContent>
                    </Select>
                  )}
                </Field>
              )}
              {hasAuth && privProtocol !== none && secret(t('settings.privPassword'), privPassword, setPrivPassword, keepsPriv)}
            </>
          )}
          <span className="inline-flex items-center gap-2 text-[13px] sm:col-span-2">
            <Switch id={enabledId} checked={enabled} onCheckedChange={setEnabled} />
            <label htmlFor={enabledId}>{t('settings.enable')}</label>
          </span>
          {save.isError && <p role="alert" className="ui-reveal text-[13px] leading-5 text-bad sm:col-span-2">{save.error.message}</p>}
          <div className="flex gap-2 sm:col-span-2">
            <Button type="submit" variant="primary" disabled={save.isPending || edge === '' || blank}>{t(save.isPending ? 'settings.saving' : 'settings.save')}</Button>
            <Button onClick={onDone}>{t('settings.cancel')}</Button>
          </div>
        </form>
      </Panel>
    </div>
  );
}

/** Deleting a profile asks first; the dialog says it cannot be undone and what happens to what it found. */
function DeleteProfile({ profile }: { profile: SnmpProfile }) {
  const { t } = useTranslation('topology');
  const remove = useDeleteSnmpProfile();
  const [open, setOpen] = useState(false);
  return (
    <>
      <Button size="sm" variant="danger" onClick={() => setOpen(true)}>{t('settings.delete')}</Button>
      <ConfirmDialog
        open={open}
        onOpenChange={next => { if (!remove.isPending) setOpen(next); }}
        title={t('settings.deleteTitle', { name: profile.name })}
        confirm={t('settings.confirmDelete')}
        pending={remove.isPending}
        onConfirm={() => remove.mutate(profile.id, {
          onSuccess: () => setOpen(false),
          onError: error => toast({ title: error.message, tone: 'bad' }),
        })}
      >
        {t('settings.deleteConfirm')}
      </ConfirmDialog>
    </>
  );
}

function ProfileRow({ profile, now, isAdmin, onEdit }: { profile: SnmpProfile; now: string | undefined; isAdmin: boolean; onEdit: () => void }) {
  const { t } = useTranslation('topology');
  const timezone = useTimezone();
  const targets = profile.targets ?? [];
  return (
    <Tr>
      <Td className="min-w-[160px] max-w-[260px] break-words align-top font-semibold">{profile.name}</Td>
      <Td className="whitespace-nowrap align-top">{profile.edge_device_name || <span className="text-bad">{t('settings.edgeGone')}</span>}</Td>
      <Td className="whitespace-nowrap align-top font-mono text-xs leading-5">
        {targets.slice(0, 3).map(target => <span key={target} className="block">{target}</span>)}
        {targets.length > 3 && <span className="block text-dim">{t('settings.moreTargets', { count: targets.length })}</span>}
      </Td>
      <Td className="whitespace-nowrap align-top">{t('settings.version', { version: profile.version })}</Td>
      <Td className="align-top"><Badge tone={profile.enabled ? 'ok' : 'neutral'}>{t(profile.enabled ? 'settings.enabled' : 'settings.disabled')}</Badge></Td>
      <Td className="min-w-[200px] max-w-[300px] align-top">
        {/* Until the server clock arrives, ages are measured against the browser's. */}
        {profile.last_run ? <RunResult run={profile.last_run} now={now ?? new Date().toISOString()} timezone={timezone} /> : <span className="text-muted">{t('discovery.neverRun')}</span>}
      </Td>
      {isAdmin && (
        <Td className="whitespace-nowrap align-top">
          <span className="flex gap-1.5">
            <Button size="sm" onClick={onEdit}>{t('settings.edit')}</Button>
            <DeleteProfile profile={profile} />
          </span>
        </Td>
      )}
    </Tr>
  );
}

/** Settings → network discovery: the SNMP polling profiles, and how each discovery source is doing. */
export function DiscoverySection() {
  const { t } = useTranslation(['topology', 'telemetry']);
  const me = useMe();
  const timezone = useTimezone();
  const discovery = useDiscovery();
  const profiles = useSnmpProfiles(me.data?.role === 'admin');
  const [editing, setEditing] = useState<SnmpProfile | 'new' | null>(null);
  const isAdmin = me.data?.role === 'admin';
  const items = profiles.data?.items ?? [];
  const emptyProfiles = Boolean(profiles.data) && items.length === 0;

  return (
    <div className="flex max-w-[1120px] flex-col gap-4">
      <div className="flex flex-wrap items-center gap-x-3 gap-y-2">
        <h2 className="flex min-w-0 flex-[1_1_320px] items-center gap-1 text-base font-semibold leading-6">
          {t('settings.title')}
          <InfoTip>{t('settings.about')}</InfoTip>
        </h2>
        {isAdmin && profiles.data && !editing && !emptyProfiles && <Button variant="primary" onClick={() => setEditing('new')}>{t('settings.add')}</Button>}
      </div>

      <Panel title={t('settings.profiles')}>
        {me.data && !isAdmin && <EmptyState compact title={t('settings.adminOnly')} />}
        {isAdmin && profiles.isPending && <EmptyState compact icon={<Spinner size={18} />} title={t('settings.loading')} />}
        {profiles.isError && !profiles.data && (
          <EmptyState tone="bad" title={t('settings.failed')} action={<Button onClick={() => void profiles.refetch()}>{t('settings.retry')}</Button>}>{profiles.error.message}</EmptyState>
        )}
        {profiles.data && items.length === 0 && (
          <EmptyState
            icon={<Radar size={18} strokeWidth={1.8} />}
            title={t('settings.emptyTitle')}
            action={isAdmin && !editing ? <Button variant="primary" onClick={() => setEditing('new')}>{t('settings.add')}</Button> : undefined}
          >
            {t('settings.emptyHint')}
          </EmptyState>
        )}
        {items.length > 0 && (
          <TableScroll aria-label={t('settings.profiles')}>
            <Table className="min-w-[820px]">
              <THead>
                <Tr>
                  <Th>{t('settings.colName')}</Th><Th>{t('settings.colEdge')}</Th><Th>{t('settings.colTargets')}</Th>
                  <Th>{t('settings.colVersion')}</Th><Th>{t('settings.colState')}</Th><Th>{t('settings.colLastRun')}</Th>
                  {isAdmin && <Th>{t('settings.colActions')}</Th>}
                </Tr>
              </THead>
              <TBody>
                {items.map(profile => <ProfileRow key={profile.id} profile={profile} now={discovery.data?.now} isAdmin={isAdmin} onEdit={() => setEditing(profile)} />)}
              </TBody>
            </Table>
          </TableScroll>
        )}
      </Panel>

      {editing && <ProfileForm key={editing === 'new' ? 'new' : editing.id} profile={editing === 'new' ? undefined : editing} onDone={() => setEditing(null)} />}

      <VendorProfiles />

      <Panel title={t('settings.status')}>
        <div className="px-4 py-3.5">
          {discovery.isPending && <SkeletonRows rows={3} />}
          {discovery.isError && !discovery.data && (
            <EmptyState tone="bad" title={t('settings.statusFailed')} action={<Button onClick={() => void discovery.refetch()}>{t('settings.retry')}</Button>}>{discovery.error.message}</EmptyState>
          )}
          {discovery.data && <DiscoveryStatus discovery={discovery.data} timezone={timezone} />}
        </div>
      </Panel>
    </div>
  );
}
