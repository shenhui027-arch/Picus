import { useQueryClient } from '@tanstack/react-query';
import { ChevronRight, FlaskConical, Lock, Plus, X } from 'lucide-react';
import { useEffect, useMemo, useRef, useState } from 'react';
import { useTranslation } from 'react-i18next';
import { diffValues, fieldRule, issueAt, patchOver, unclaimedIssues, useCatalogEntry, useFieldRules, type CatalogEntry } from '../../../lib/catalog';
import { Badge, Button, IconButton, Input, Select, SelectContent, SelectItem, SelectTrigger, SelectValue, Switch, ToggleChips, Tooltip } from '../../../ui';
import { EntryMenu, IssueList, RestoreDialog, SourceBadge, useCanEditCatalog, useEntrySave, type FieldSpec } from '../../../ui/catalog';
import { cx } from '../../../ui/cx';
import {
  deviceSubtypes, genericProfile, oidPattern, profileLayer, profilesDir,
  type ProfileSubtype, type ProfileTable, type ProfileTryInput, type ProfileTryResult, type SnmpVendorProfile,
} from './api';
import { ChipsField } from './ChipsField';
import { ProfileTry } from './ProfileTry';
import { Row, Section } from './parts';
import { useWords } from './words';

const profilePattern = /^[a-z0-9]+(-[a-z0-9]+)*$/;
const clone = <T,>(v: T): T => (v == null ? v : (JSON.parse(JSON.stringify(v)) as T));
const none = 'none';
/** The unit a column's value is in, as the Edge reads it; the console cannot change it. */
const units: Record<string, string> = { 'interfaces.speed': 'bit/s', 'interfaces.high_speed': 'Mbit/s' };
/** The columns an enum names the values of. */
const enumColumns: Record<string, string[]> = {
  'interfaces.oper_status': ['oper_status'],
  'lldp.chassis_id_subtype': ['loc_chassis_id_subtype', 'rem_chassis_id_subtype'],
  'lldp.port_id_subtype': ['loc_port_id_subtype', 'rem_port_id_subtype'],
  'cdp.address_type': ['address_type'],
  'fdb.status': ['dot1q_status', 'dot1d_status'],
};
const tableOrder = ['interfaces', 'addresses', 'lldp', 'cdp', 'bridge', 'fdb', 'arp'];

export function useProfileFields(): FieldSpec[] {
  const { t } = useTranslation('topoRules');
  const w = useWords();
  return [
    { path: 'name', hidden: true },
    { path: 'samples', hidden: true },
    { path: 'extends', label: t('profile.extends') },
    { path: 'match.sys_object_id', label: t('profile.oid') },
    { path: 'match.sys_descr', label: t('profile.descr') },
    { path: 'device.kind', label: t('profile.kind'), format: v => w.deviceKind(String(v ?? '')) },
    { path: 'device.default_subtype', label: t('profile.defaultSubtype'), format: v => w.subtype(String(v ?? '')) },
    { path: 'device.subtypes[subtype=*].sys_descr', label: ([s]) => t('profile.keywordsOf', { subtype: w.subtype(s) }) },
    { path: 'device.subtypes', label: t('profile.subtypeRules'), format: v => (v && typeof v === 'object' ? `${w.subtype((v as ProfileSubtype).subtype ?? '')}：${(v as ProfileSubtype).sys_descr.join(' / ')}` : String(v)) },
    { path: 'tables.*.disabled', render: (c, [table]) => (c.after ? t('profile.tableOff', { table: w.table(table) }) : t('profile.tableOn', { table: w.table(table) })) },
    { path: 'tables.*.columns.*', label: ([table, column]) => `${w.table(table)} · ${w.column(table, column)}` },
    { path: 'tables.*.enums.*.*', label: ([table, e, value]) => t('profile.enumOf', { table: w.table(table), name: w.enumName(table, e), value }) },
  ];
}

function SubtypeRules({ rules, below, onChange, disabled, hitWord, lockNote }: {
  rules: ProfileSubtype[];
  below: ProfileSubtype[];
  onChange: (rules: ProfileSubtype[]) => void;
  disabled: boolean;
  hitWord?: string;
  lockNote?: string;
}) {
  const { t } = useTranslation('topoRules');
  const w = useWords();
  const id = (r: ProfileSubtype) => (r.fallback ? '__fallback' : r.subtype ?? '');
  const free = deviceSubtypes.filter(s => !rules.some(r => r.subtype === s && !r.fallback));
  const [adding, setAdding] = useState<string>('');
  return (
    <div className="flex flex-col gap-2">
      {rules.map((rule, i) => {
        const old = below.find(b => id(b) === id(rule));
        const locked = old?.sys_descr ?? [];
        return (
          <div key={id(rule)} className="ui-reveal grid gap-1.5 sm:grid-cols-[120px_minmax(0,1fr)] sm:items-start sm:gap-3">
            <span className="text-[13px] leading-8">{rule.fallback ? t('subtype.fallback') : w.subtype(rule.subtype ?? '')}</span>
            <ChipsField locked={locked} value={rule.sys_descr.filter(x => !locked.includes(x))} mono={false} disabled={disabled} lockNote={lockNote}
              hits={word => !!hitWord && word.toLowerCase() === hitWord.toLowerCase()}
              aria-label={t('profile.keywordsOf', { subtype: rule.fallback ? t('subtype.fallback') : w.subtype(rule.subtype ?? '') })}
              onChange={next => {
                const words = [...locked, ...next];
                onChange(words.length || old ? rules.map((r, j) => (j === i ? { ...r, sys_descr: words } : r)) : rules.filter((_, j) => j !== i));
              }} />
          </div>
        );
      })}
      {!disabled && free.length > 0 && (
        <div className="flex items-center gap-2">
          <Select value={adding || none} onValueChange={v => setAdding(v === none ? '' : v)}>
            <span className="w-[170px]"><SelectTrigger aria-label={t('profile.addRule')}><SelectValue /></SelectTrigger></span>
            <SelectContent>
              <SelectItem value={none}>{t('profile.addRule')}</SelectItem>
              {free.map(s => <SelectItem key={s} value={s}>{w.subtype(s)}</SelectItem>)}
            </SelectContent>
          </Select>
          <Button size="sm" disabled={!adding} onClick={() => { onChange([...rules, { subtype: adding, sys_descr: [] }]); setAdding(''); }}><Plus size={14} aria-hidden />{t('profile.add')}</Button>
        </div>
      )}
    </div>
  );
}

function EnumRows({ table, name, values, below, options, onChange, disabled }: {
  table: string; name: string; values: Record<string, string>; below: Record<string, string>; options: string[];
  onChange: (values: Record<string, string>) => void; disabled: boolean;
}) {
  const { t } = useTranslation('topoRules');
  const w = useWords();
  const [value, setValue] = useState('');
  const [meaning, setMeaning] = useState(options[0] ?? '');
  const entries = Object.entries(values).sort(([a], [b]) => Number(a) - Number(b));
  const add = () => {
    if (!/^-?\d+$/.test(value) || !meaning) return;
    onChange({ ...values, [value]: meaning });
    setValue('');
  };
  return (
    <div className="flex flex-col gap-1.5">
      <div className="flex flex-wrap gap-1.5">
        {entries.map(([v, n]) => {
          const fromBelow = below[v] !== undefined;
          return (
            <span key={v} className="ui-reveal inline-flex h-7 items-center gap-1 rounded-md border border-line bg-bg pl-2 pr-0.5 text-xs">
              <span className="font-mono tabular-nums">{v}</span>
              <ChevronRight size={11} aria-hidden className="text-dim" />
              <Select value={n} onValueChange={next => onChange({ ...values, [v]: next })} disabled={disabled}>
                <SelectTrigger aria-label={t('profile.enumOf', { table: w.table(table), name: w.enumName(table, name), value: v })} className="h-6 w-auto gap-1 border-0 bg-transparent px-1 text-xs"><SelectValue /></SelectTrigger>
                <SelectContent>{[...new Set([...options, n])].map(o => <SelectItem key={o} value={o}>{w.enumName(table, o)}</SelectItem>)}</SelectContent>
              </Select>
              {fromBelow
                ? <span className="grid size-5 place-items-center text-dim"><Lock size={10} aria-label={t('locked')} /></span>
                : !disabled && <button type="button" aria-label={t('chips.remove', { word: v })} onClick={() => { const next = { ...values }; delete next[v]; onChange(next); }} className="motion-fast grid size-5 place-items-center rounded text-dim hover:bg-line-strong hover:text-fg"><X size={11} aria-hidden /></button>}
            </span>
          );
        })}
      </div>
      {!disabled && (
        <div className="flex items-center gap-1.5">
          <span className="w-24"><Input aria-label={t('profile.enumValue')} value={value} inputMode="numeric" placeholder={t('profile.enumValue')} onChange={e => setValue(e.target.value.replace(/[^\d-]/g, ''))}
            onKeyDown={e => { if (e.key === 'Enter') add(); }} className="font-mono" /></span>
          <ChevronRight size={12} aria-hidden className="text-dim" />
          <Select value={meaning} onValueChange={setMeaning}>
            <span className="w-[150px]"><SelectTrigger aria-label={t('profile.enumMeaning')}><SelectValue /></SelectTrigger></span>
            <SelectContent>{options.map(o => <SelectItem key={o} value={o}>{w.enumName(table, o)}</SelectItem>)}</SelectContent>
          </Select>
          <IconButton label={t('profile.add')} onClick={add} disabled={!value}><Plus size={14} aria-hidden /></IconButton>
        </div>
      )}
    </div>
  );
}

function TableCard({ name, table, below, onChange, disabled, issues }: {
  name: string; table: ProfileTable; below: ProfileTable; onChange: (table: ProfileTable) => void; disabled: boolean; issues: (path: string) => string | undefined;
}) {
  const { t } = useTranslation('topoRules');
  const w = useWords();
  const [open, setOpen] = useState(false);
  const off = !!table.disabled;
  const offBelow = !!below.disabled;
  const columns = Object.entries(table.columns ?? {});
  const changed = columns.filter(([c, oid]) => oid !== below.columns?.[c]).length + Object.entries(table.enums ?? {}).reduce((n, [e, v]) => n + Object.keys(v).filter(k => v[k] !== below.enums?.[e]?.[k]).length, 0);
  return (
    <div className={cx('overflow-hidden rounded-xl border border-line motion-fast transition-colors', open ? 'bg-bg/40' : 'hover:bg-panel-2/30', off && 'opacity-70')}>
      <div className="flex items-center gap-3 px-3.5 py-2.5">
        <button type="button" aria-expanded={open} onClick={() => setOpen(o => !o)} className="flex min-w-0 flex-1 items-center gap-2 text-left">
          <ChevronRight size={14} aria-hidden className={cx('shrink-0 text-dim motion-fast transition-transform', open && 'rotate-90')} />
          <span className="text-[13px] font-medium">{w.table(name)}</span>
          <span className="font-mono text-[11px] text-dim">{name}</span>
          <span className="text-xs tabular-nums text-dim">{t('profile.columns', { count: columns.length })}</span>
          {changed > 0 && <Badge tone="accent">{t('profile.changedCount', { count: changed })}</Badge>}
        </button>
        <Tooltip content={offBelow ? t('profile.offBelow') : t(off ? 'profile.tableOffShort' : 'profile.tableOnShort')}>
          <span tabIndex={-1} className="inline-flex"><Switch checked={!off} disabled={disabled || offBelow} aria-label={t('profile.collect', { table: w.table(name) })} onCheckedChange={on => onChange({ ...table, disabled: !on })} /></span>
        </Tooltip>
      </div>
      {open && (
        <div className="ui-reveal border-t border-panel-2 px-3.5 pb-3.5 pt-2">
          <table className="w-full border-collapse text-[13px]">
            <thead>
              <tr className="text-left text-xs text-dim">
                <th className="py-1.5 pr-3 font-medium">{t('profile.colMeaning')}</th>
                <th className="py-1.5 pr-3 font-medium">OID</th>
                <th className="hidden py-1.5 font-medium sm:table-cell">{t('profile.colConvert')}</th>
              </tr>
            </thead>
            <tbody>
              {columns.map(([column, oid]) => {
                const edited = oid !== below.columns?.[column];
                const error = issues(`tables.${name}.columns.${column}`);
                const enums = Object.entries(enumColumns).filter(([k, cols]) => k.startsWith(`${name}.`) && cols.includes(column)).map(([k]) => k.split('.')[1]);
                return (
                  <tr key={column} className="border-t border-panel-2/70 align-top">
                    <td className="py-1.5 pr-3">
                      <div className="leading-7">{w.column(name, column)}</div>
                      <div className="font-mono text-[11px] leading-4 text-dim">{column}</div>
                    </td>
                    <td className="w-[46%] py-1.5 pr-3">
                      <Input aria-label={t('profile.oidOf', { column: w.column(name, column) })} value={oid} disabled={disabled} aria-invalid={!!error || !oidPattern.test(oid) || undefined}
                        onChange={e => onChange({ ...table, columns: { ...table.columns, [column]: e.target.value.trim() } })}
                        className={cx('h-7 font-mono text-xs', edited && 'border-accent/70')} />
                      {error && <p className="m-0 mt-1 text-xs text-bad">{error}</p>}
                      {edited && below.columns?.[column] && (
                        <button type="button" disabled={disabled} onClick={() => onChange({ ...table, columns: { ...table.columns, [column]: below.columns![column] } })}
                          className="motion-fast mt-0.5 text-[11px] text-dim transition-colors hover:text-fg">{t('profile.was', { oid: below.columns[column] })}</button>
                      )}
                    </td>
                    <td className="hidden py-1.5 text-xs leading-7 text-muted sm:table-cell">
                      {units[`${name}.${column}`] && <span className="rounded bg-panel-2 px-1.5 font-mono">{units[`${name}.${column}`]}</span>}
                      {enums.map(e => <span key={e} className="rounded bg-panel-2 px-1.5">{t('profile.enumHere', { name: w.enumName(name, e) })}</span>)}
                    </td>
                  </tr>
                );
              })}
            </tbody>
          </table>
          {Object.entries(table.enums ?? {}).map(([e, values]) => (
            <div key={e} className="mt-3 flex flex-col gap-1.5 border-t border-panel-2/70 pt-3">
              <span className="text-xs font-medium text-muted">{t('profile.enumTitle', { name: w.enumName(name, e) })}</span>
              <EnumRows table={name} name={e} values={values} below={below.enums?.[e] ?? {}} disabled={disabled}
                options={[...new Set(Object.values(below.enums?.[e] ?? values))]}
                onChange={next => onChange({ ...table, enums: { ...table.enums, [e]: next } })} />
            </div>
          ))}
        </div>
      )}
    </div>
  );
}

/**
 * One SNMP vendor profile: which devices it is for (sysObjectID prefixes, sysDescr keywords), what
 * kind of device they are, and the OIDs of the tables read from them.
 */
export function ProfileEditor({ name, create, probe, profiles, onCreated }: {
  name: string | null;
  create?: boolean;
  probe?: ProfileTryInput;
  /** Every profile's name, for the parent picker. */
  profiles: string[];
  onCreated: (name: string) => void;
}) {
  const { t } = useTranslation('topoRules');
  const w = useWords();
  const client = useQueryClient();
  const rules = useFieldRules(profilesDir);
  const canEdit = useCanEditCatalog(profilesDir);
  const fields = useProfileFields();
  const isNew = !!create;
  const entry = useCatalogEntry<SnmpVendorProfile>(profilesDir, isNew ? null : name);
  // A new profile starts from generic's tables, the ones it inherits.
  const generic = useCatalogEntry<SnmpVendorProfile>(profilesDir, isNew ? genericProfile : null);
  const saver = useEntrySave({
    dir: profilesDir, fields,
    onSaved: result => { void client.invalidateQueries({ queryKey: ['topology', 'vendor-profiles'] }); if (isNew) onCreated(result.entry.key); },
  });
  const data = entry.data as CatalogEntry<SnmpVendorProfile> | undefined;
  const below = isNew ? null : data?.below_value ?? null;
  const initial = useMemo<SnmpVendorProfile | null>(() => {
    if (isNew) return { name: '', extends: genericProfile, match: { sys_object_id: [], sys_descr: [] }, device: { kind: 'network', subtypes: [] }, tables: clone(generic.data?.effective?.tables) ?? {} };
    return data?.effective ? clone(data.effective) : null;
  }, [isNew, data?.effective, generic.data?.effective]);
  const [form, setForm] = useState<SnmpVendorProfile | null>(initial);
  // eslint-disable-next-line react-hooks/exhaustive-deps
  useEffect(() => { setForm(initial); saver.clearIssues(); }, [initial]);
  const [tryOpen, setTryOpen] = useState(!!probe);
  const [tried, setTried] = useState<ProfileTryResult | null>(null);
  useEffect(() => { setTryOpen(!!probe); setTried(null); }, [probe, name]);
  const tryBox = useRef<HTMLDivElement>(null);
  const [restoring, setRestoring] = useState(false);

  if (!isNew && entry.isPending) return <div className="flex flex-col gap-3 p-6">{[0, 1, 2, 3].map(i => <div key={i} className="ui-skeleton h-12 rounded-lg" />)}</div>;
  if (!isNew && entry.isError) return <p role="alert" className="m-0 p-6 text-[13px] text-bad">{entry.error.message}</p>;
  if (!form) return null;

  const isGeneric = form.name === genericProfile;
  const locked = !canEdit;
  const effective = isNew ? null : data?.effective ?? null;
  // A new profile writes only what differs from the tables it inherits.
  const layer = isNew
    ? profileLayer(form, { name: form.name, tables: generic.data?.effective?.tables }, null)
    : profileLayer(form, below, (data?.ui_value as Partial<SnmpVendorProfile> | null) ?? null);
  const changes = diffValues(effective, form).filter(c => c.path !== 'name');
  const nameValid = profilePattern.test(form.name) && form.name.length <= 64 && !profiles.includes(form.name);
  const dirty = isNew ? form.name !== '' : changes.length > 0;
  const set = (patch: Partial<SnmpVendorProfile>) => setForm(f => (f ? { ...f, ...patch } : f));
  const setDevice = (patch: Partial<NonNullable<SnmpVendorProfile['device']>>) => setForm(f => (f ? { ...f, device: { ...f.device, ...patch } } : f));
  const lockedOid = below?.match?.sys_object_id ?? [];
  const lockedDescr = below?.match?.sys_descr ?? [];
  const hitHere = tried && tried.profile === form.name ? tried : null;
  const tryKey = isNew ? (nameValid ? form.name : '') : name!;
  const openTry = () => { setTryOpen(true); requestAnimationFrame(() => tryBox.current?.scrollIntoView({ block: 'nearest', behavior: 'smooth' })); };
  // Nothing left over what is below: that is a restore, not a save that would pin today's values.
  const nothingOver = !isNew && patchOver(below, layer, 'name') === null;
  const save = () => {
    if (nothingOver) { if (data?.layers.ui) setRestoring(true); return; }
    saver.request({ key: isNew ? form.name : name!, value: layer, base_version: isNew ? 0 : data!.version, before: effective, after: form });
  };
  const tables = Object.entries(form.tables ?? {}).sort(([a], [b]) => tableOrder.indexOf(a) - tableOrder.indexOf(b));

  return (
    <div className="flex min-h-full flex-col">
      <div className="flex flex-1 flex-col gap-5 px-5 pb-6 pt-5">
        <header className="flex flex-wrap items-start gap-3">
          <div className="flex min-w-0 flex-1 flex-col gap-1.5">
            {isNew ? (
              <div className="flex flex-col gap-1">
                <label htmlFor="new-profile" className="text-[13px] font-medium">{t('profile.name')}</label>
                <span className="block max-w-[320px]"><Input id="new-profile" data-autofocus className="font-mono" value={form.name} placeholder="acme-switch"
                  aria-invalid={(form.name !== '' && !nameValid) || !!issueAt(saver.issues, 'name') || undefined} onChange={e => set({ name: e.target.value.toLowerCase() })} /></span>
                <p className={cx('m-0 text-xs', form.name !== '' && !nameValid ? 'text-bad' : 'text-dim')}>{issueAt(saver.issues, 'name') ?? t(profiles.includes(form.name) ? 'profile.nameTaken' : 'profile.nameHint')}</p>
              </div>
            ) : (
              <div className="flex flex-wrap items-center gap-2">
                <h3 className="m-0 font-mono text-base font-semibold">{form.name}</h3>
                {data && <SourceBadge source={data.source} />}
              </div>
            )}
            {!isGeneric && (
              <div className="flex items-center gap-2 text-xs text-muted">
                <span>{t('profile.extends')}</span>
                <Select value={form.extends || genericProfile} onValueChange={v => set({ extends: v })} disabled={locked}>
                  <span className="w-[190px]"><SelectTrigger aria-label={t('profile.extends')} className="font-mono"><SelectValue /></SelectTrigger></span>
                  <SelectContent>{profiles.filter(p => p !== form.name).map(p => <SelectItem key={p} value={p} className="font-mono">{p}</SelectItem>)}</SelectContent>
                </Select>
              </div>
            )}
          </div>
          <div className="flex shrink-0 items-center gap-1">
            <Button size="sm" onClick={openTry} disabled={!tryKey}><FlaskConical size={14} aria-hidden />{t('try.title')}</Button>
            {!isNew && data && <EntryMenu dir={profilesDir} entry={data} title={form.name} fields={fields} />}
          </div>
        </header>

        {tryOpen && (
          <div ref={tryBox}>
            {tryKey ? <ProfileTry entryKey={tryKey} value={layer} probe={probe} onResult={setTried} /> : <p className="m-0 rounded-xl border border-line bg-bg/60 p-4 text-[13px] text-dim">{t('try.needName')}</p>}
          </div>
        )}

        <Section title={t('profile.match')} error={issueAt(saver.issues, 'match')}>
          {isGeneric ? <p className="m-0 text-[13px] text-dim">{t('profile.genericMatch')}</p> : (
            <>
              <Row label={t('profile.oid')} htmlFor="p-oid">
                <ChipsField id="p-oid" locked={lockedOid} value={(form.match?.sys_object_id ?? []).filter(x => !lockedOid.includes(x))} disabled={locked}
                  accept={word => oidPattern.test(word)} placeholder={t('placeholder.add')} lockNote={fieldRule(rules, 'match')?.note}
                  hits={word => !!hitHere?.oid_prefix && word.replace(/^\./, '') === hitHere.oid_prefix.replace(/^\./, '')}
                  onChange={next => set({ match: { ...form.match, sys_object_id: [...lockedOid, ...next] } })} />
              </Row>
              <Row label={t('profile.descr')} htmlFor="p-descr">
                <ChipsField id="p-descr" mono={false} locked={lockedDescr} value={(form.match?.sys_descr ?? []).filter(x => !lockedDescr.includes(x))} disabled={locked}
                  placeholder={t('placeholder.add')} lockNote={fieldRule(rules, 'match')?.note}
                  hits={word => !!hitHere?.descr_keyword && word.toLowerCase() === hitHere.descr_keyword.toLowerCase()}
                  onChange={next => set({ match: { ...form.match, sys_descr: [...lockedDescr, ...next] } })} />
              </Row>
            </>
          )}
        </Section>

        <Section title={t('profile.device')} error={issueAt(saver.issues, 'device')}>
          <Row label={t('profile.kind')}>
            <ToggleChips single aria-label={t('profile.kind')} disabled={locked} value={[form.device?.kind || 'network']} onChange={([kind]) => setDevice({ kind })}
              options={['network', 'host'].map(k => ({ value: k, label: w.deviceKind(k) }))} />
          </Row>
          {(form.device?.kind || 'network') === 'network' && (
            <>
              <Row label={t('profile.defaultSubtype')}>
                <Select value={form.device?.default_subtype || none} onValueChange={v => setDevice({ default_subtype: v === none ? '' : v })} disabled={locked}>
                  <span className="block w-[200px]"><SelectTrigger aria-label={t('profile.defaultSubtype')}><SelectValue /></SelectTrigger></span>
                  <SelectContent>
                    <SelectItem value={none}>{t('subtype.byBridge')}</SelectItem>
                    {deviceSubtypes.map(s => <SelectItem key={s} value={s}>{w.subtype(s)}</SelectItem>)}
                  </SelectContent>
                </Select>
              </Row>
              <Row label={t('profile.subtypeRules')}>
                <SubtypeRules rules={form.device?.subtypes ?? []} below={below?.device?.subtypes ?? []} disabled={locked}
                  hitWord={hitHere?.subtype_by === 'keyword' || hitHere?.subtype_by === 'fallback' ? hitHere.subtype_keyword : undefined}
                  lockNote={fieldRule(rules, 'device.subtypes[*].sys_descr')?.note ?? fieldRule(rules, 'device.subtypes')?.note}
                  onChange={subtypes => setDevice({ subtypes })} />
              </Row>
            </>
          )}
        </Section>

        <Section title={t('profile.tables')} error={issueAt(saver.issues, 'tables')}>
          {tables.map(([tableName, table]) => (
            <TableCard key={tableName} name={tableName} table={table} below={(isNew ? generic.data?.effective?.tables : below?.tables)?.[tableName] ?? {}} disabled={locked}
              issues={path => issueAt(saver.issues, path)}
              onChange={next => set({ tables: { ...form.tables, [tableName]: next } })} />
          ))}
        </Section>

        <IssueList issues={unclaimedIssues(saver.issues, ['name', 'match', 'device', 'tables', 'extends'])} />
      </div>
      {canEdit && (
        <footer className="sticky bottom-0 z-[1] flex items-center gap-2 border-t border-panel-2 bg-panel/95 px-5 py-3 backdrop-blur">
          <span className="flex-1 text-xs text-muted">{dirty && !isNew ? t('footer.changes', { count: changes.length }) : ''}</span>
          {dirty && !isNew && <Button onClick={() => setForm(initial)}>{t('footer.discard')}</Button>}
          <Button variant="primary" disabled={!dirty || (isNew && !nameValid) || saver.saving} onClick={save}>{isNew ? t('footer.create') : t('footer.save')}</Button>
        </footer>
      )}
      {saver.dialog}
      {data && <RestoreDialog open={restoring} onOpenChange={setRestoring} dir={profilesDir} entry={data} fields={fields} onDone={() => void client.invalidateQueries({ queryKey: ['topology', 'vendor-profiles'] })} />}
    </div>
  );
}
