import { FlaskConical, Plus, Search } from 'lucide-react';
import { useEffect, useMemo, useState } from 'react';
import { useTranslation } from 'react-i18next';
import { useCatalogEntries } from '../../../lib/catalog';
import { Button, Drawer, EmptyState, Input, Panel, useKept } from '../../../ui';
import { SourceBadge, useCanEditCatalog } from '../../../ui/catalog';
import { cx } from '../../../ui/cx';
import { closeProfiles, genericProfile, openProfiles, profilesDir, useProfilesRequest, useVendorProfiles, type ProfileTryResult, type ProfilesRequest, type SnmpVendorProfileSummary } from './api';
import { ProfileEditor } from './ProfileEditor';
import { ProfileTry } from './ProfileTry';
import { useWords } from './words';

function MatchSummary({ p }: { p: SnmpVendorProfileSummary }) {
  const { t } = useTranslation('topoRules');
  const oids = p.match.sys_object_id ?? [];
  const words = p.match.sys_descr ?? [];
  if (!oids.length && !words.length) return <span className="text-xs text-dim">{p.name === genericProfile ? t('profiles.fallbackRow') : t('profiles.noMatch')}</span>;
  const chips = [...oids.slice(0, 2).map(o => ({ o, mono: true })), ...words.slice(0, 3).map(o => ({ o, mono: false }))];
  const more = oids.length + words.length - chips.length;
  return (
    <span className="flex min-w-0 flex-wrap items-center gap-1">
      {chips.map(c => <span key={c.o} className={cx('max-w-[180px] truncate rounded bg-panel-2 px-1.5 text-xs leading-5 text-muted', c.mono && 'font-mono')}>{c.o}</span>)}
      {more > 0 && <span className="text-xs text-dim">+{more}</span>}
    </span>
  );
}

/**
 * Settings → network discovery: the SNMP vendor profiles that decide what a device is and which
 * OIDs are read from it, with a try for "what would this device land on".
 */
export function VendorProfiles() {
  const { t } = useTranslation('topoRules');
  const w = useWords();
  const profiles = useVendorProfiles();
  const entries = useCatalogEntries(profilesDir);
  const canEdit = useCanEditCatalog(profilesDir);
  const [query, setQuery] = useState('');
  const [trying, setTrying] = useState(false);
  const [landed, setLanded] = useState<ProfileTryResult | null>(null);
  const source = useMemo(() => new Map((entries.data ?? []).map(e => [e.key, e.source])), [entries.data]);
  const q = query.trim().toLowerCase();
  const items = (profiles.data ?? []).filter(p => !q || [p.name, ...(p.match.sys_descr ?? []), ...(p.match.sys_object_id ?? [])].some(s => s.toLowerCase().includes(q)));
  return (
    <>
      <Panel
        title={<span className="inline-flex items-center gap-2">{t('profiles.title')}<span className="font-normal tabular-nums text-dim">{profiles.data?.length ?? ''}</span></span>}
        actions={(
          <span className="flex items-center gap-2">
            <Button size="sm" aria-pressed={trying} onClick={() => { setTrying(v => !v); setLanded(null); }}><FlaskConical size={14} aria-hidden />{t('try.title')}</Button>
            {canEdit && <Button size="sm" onClick={() => openProfiles({ profile: undefined, probe: undefined })}><Plus size={14} aria-hidden />{t('profiles.new')}</Button>}
          </span>
        )}
      >
        {trying && (
          <div className="ui-reveal border-b border-panel-2 p-4">
            <ProfileTry entryKey={genericProfile} value={{ name: genericProfile }} onResult={setLanded} />
          </div>
        )}
        <div className="border-b border-panel-2 px-4 py-2.5">
          <div className="relative max-w-[320px]">
            <Search size={14} aria-hidden className="pointer-events-none absolute left-2.5 top-1/2 -translate-y-1/2 text-dim" />
            <Input aria-label={t('profiles.search')} value={query} onChange={e => setQuery(e.target.value)} placeholder={t('profiles.search')} className="pl-8" />
          </div>
        </div>
        {profiles.isPending && <div className="flex flex-col gap-2 p-4">{[0, 1, 2, 3].map(i => <div key={i} className="ui-skeleton h-9 rounded-lg" />)}</div>}
        {profiles.isError && <EmptyState tone="bad" title={t('profiles.failed')} action={<Button onClick={() => void profiles.refetch()}>{t('retry')}</Button>}>{profiles.error.message}</EmptyState>}
        {profiles.data && (
          <div role="table" aria-label={t('profiles.title')} className="text-[13px]">
            <div role="row" className="hidden grid-cols-[minmax(150px,1.1fr)_minmax(120px,0.9fr)_minmax(0,2.2fr)_110px] gap-3 border-b border-panel-2 px-4 py-2 text-xs text-dim md:grid">
              <span role="columnheader">{t('profiles.colVendor')}</span><span role="columnheader">{t('profiles.colType')}</span>
              <span role="columnheader">{t('profiles.colMatch')}</span><span role="columnheader">{t('profiles.colSource')}</span>
            </div>
            {items.map(p => {
              const hit = landed?.profile === p.name;
              return (
                <button key={p.name} role="row" type="button" onClick={() => openProfiles({ profile: p.name })}
                  className={cx('motion-fast grid w-full grid-cols-[minmax(0,1fr)_auto] gap-x-3 gap-y-1 border-b border-panel-2/70 px-4 py-2.5 text-left transition-colors last:border-b-0 md:grid-cols-[minmax(150px,1.1fr)_minmax(120px,0.9fr)_minmax(0,2.2fr)_110px] md:items-center',
                    hit ? 'bg-accent-soft/60 shadow-[inset_2px_0_0_var(--color-accent)]' : 'hover:bg-panel-2/40')}>
                  <span role="cell" className="flex min-w-0 flex-col">
                    <span className="truncate font-mono font-medium">{p.name}</span>
                    {p.extends && p.extends !== genericProfile && <span className="truncate text-[11px] text-dim">{t('profiles.extendsShort', { name: p.extends })}</span>}
                  </span>
                  <span role="cell" className="text-muted md:order-none">
                    {w.deviceKind(p.host ? 'host' : p.kind)}{!p.host && p.default_subtype ? ` · ${w.subtype(p.default_subtype)}` : ''}
                  </span>
                  <span role="cell" className="col-span-2 min-w-0 md:col-span-1"><MatchSummary p={p} /></span>
                  <span role="cell" className="hidden md:block"><SourceBadge source={source.get(p.name) ?? 'builtin'} /></span>
                </button>
              );
            })}
            {items.length === 0 && <p className="m-0 px-4 py-6 text-[13px] text-dim">{t('profiles.empty')}</p>}
          </div>
        )}
      </Panel>
      <ProfilesDrawer />
    </>
  );
}

/** The vendor profile editor in a drawer; opened from the settings list or a device on the topology. */
export function ProfilesDrawer() {
  const { t } = useTranslation('topoRules');
  const request = useProfilesRequest();
  const kept = useKept<ProfilesRequest>(request);
  const profiles = useVendorProfiles();
  const [created, setCreated] = useState<string | null>(null);
  useEffect(() => { setCreated(null); }, [request]);
  const name = created ?? kept?.profile ?? null;
  const isNew = !created && !!kept && !kept.profile;
  return (
    <Drawer open={request != null} onClose={closeProfiles} width="w-[min(820px,100vw)]"
      title={isNew ? t('profiles.new') : t('profiles.drawerTitle')}>
      {kept && (
        <div key={`${kept.seq}-${name ?? 'new'}`} className="page-enter min-h-full">
          <ProfileEditor name={isNew ? null : name} create={isNew} probe={created ? undefined : kept.probe}
            profiles={(profiles.data ?? []).map(p => p.name)} onCreated={setCreated} />
        </div>
      )}
    </Drawer>
  );
}
