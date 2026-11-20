import { useQueryClient } from '@tanstack/react-query';
import { ArrowLeft, FlaskConical, Plus, Trash2 } from 'lucide-react';
import { useEffect, useMemo, useRef, useState } from 'react';
import { useTranslation } from 'react-i18next';
import { diffValues, fieldRule, issueAt, patchOver, unclaimedIssues, useCatalogEntry, useFieldRules, type CatalogEntry } from '../../../lib/catalog';
import { Badge, Button, IconButton, InfoTip, Input, Popover, PopoverContent, PopoverTrigger, Switch, ToggleChips, Tooltip } from '../../../ui';
import { EntryMenu, IssueList, RestoreDialog, SourceBadge, useCanEditCatalog, useEntrySave } from '../../../ui/catalog';
import { cx } from '../../../ui/cx';
import {
  componentLayer, componentsDir, iconKeys, matchKeys, readOnlyMatchKeys, traitKeys,
  type ComponentFamily, type ComponentRole, type ComponentTryInput, type ComponentTryResult, type MatchKey, type MatchLists, type PortUse,
} from './api';
import { ChipsField } from './ChipsField';
import { ComponentTry } from './ComponentTry';
import { PortsEditor, Row, Section } from './parts';
import { FamilyIcon, useComponentFields, useWords } from './words';

const familyPattern = /^[a-z0-9-]+$/;
const clone = <T,>(v: T): T => (v == null ? v : (JSON.parse(JSON.stringify(v)) as T));
const lower = (s: string) => s.toLowerCase();

/** Features of a family or a role: the console's additions beside the locked ones from below. */
function MatchRows({ match, below, onChange, hit, prefix, disabled, lockNote, idPrefix }: {
  match: MatchLists | undefined;
  below: MatchLists | undefined;
  onChange: (match: MatchLists) => void;
  hit: (field: MatchKey, value: string) => boolean;
  prefix: string;
  disabled: boolean;
  lockNote?: string;
  idPrefix: string;
}) {
  const { t } = useTranslation('topoRules');
  const lockedOf = (key: MatchKey) => (below?.[key] ?? []);
  const ownOf = (key: MatchKey) => (match?.[key] ?? []).filter(v => !lockedOf(key).some(b => lower(b) === lower(v)));
  // Weak and suffix features come from server files only; they read with the process names.
  const extraLocked = readOnlyMatchKeys.flatMap(key => [...(match?.[key] ?? [])].map(v => ({ key, v })));
  return (
    <>
      {matchKeys.map(key => {
        const locked = key === 'process' ? [...lockedOf(key), ...extraLocked.map(x => x.v)] : lockedOf(key);
        const kindOf = (word: string) => extraLocked.find(x => x.v === word)?.key;
        return (
          <Row key={key} label={t(`field.match.${key}`)} htmlFor={`${idPrefix}-${key}`}>
            <ChipsField
              id={`${idPrefix}-${key}`}
              locked={locked}
              value={ownOf(key)}
              onChange={next => onChange({ ...match, [key]: [...lockedOf(key), ...next] })}
              hits={word => hit(kindOf(word) ?? key, word)}
              lockNote={lockNote}
              disabled={disabled}
              placeholder={t(`placeholder.${key}`)}
              decorate={word => {
                const k = kindOf(word);
                return k ? <span className="rounded bg-bg/60 px-1 font-sans text-[10px] text-dim">{t(`chips.${k}`)}</span> : null;
              }}
              aria-label={`${prefix}${t(`field.match.${key}`)}`}
            />
          </Row>
        );
      })}
    </>
  );
}

function IconPicker({ value, onChange, disabled }: { value: string; onChange: (icon: string) => void; disabled: boolean }) {
  const { t } = useTranslation('topoRules');
  const w = useWords();
  const [open, setOpen] = useState(false);
  return (
    <Popover open={open} onOpenChange={setOpen}>
      <Tooltip content={t('field.icon')}>
        <PopoverTrigger asChild disabled={disabled}>
          <button type="button" aria-label={t('icon.pick', { icon: w.icon(value) })}
            className="motion-fast grid size-11 shrink-0 place-items-center rounded-xl border border-line bg-bg text-accent-fg transition-[border-color,transform] hover:border-dim active:scale-95 disabled:opacity-70">
            <FamilyIcon icon={value} size={20} />
          </button>
        </PopoverTrigger>
      </Tooltip>
      <PopoverContent className="w-[264px] p-2">
        <div role="listbox" aria-label={t('field.icon')} className="grid grid-cols-4 gap-1">
          {iconKeys.map(key => (
            <button key={key} type="button" role="option" aria-selected={key === value} onClick={() => { onChange(key); setOpen(false); }}
              className={cx('motion-fast flex flex-col items-center gap-1 rounded-lg px-1 py-2 text-[11px] transition-colors', key === value ? 'bg-accent-soft text-accent-text' : 'text-muted hover:bg-panel-2 hover:text-fg')}>
              <FamilyIcon icon={key} size={18} />
              <span className="w-full truncate text-center">{w.icon(key)}</span>
            </button>
          ))}
        </div>
      </PopoverContent>
    </Popover>
  );
}

function RoleCard({ role, below, onChange, onRemove, hit, disabled, rules, familyKey }: {
  role: ComponentRole;
  below: ComponentRole | undefined;
  onChange: (role: ComponentRole) => void;
  onRemove?: () => void;
  hit: (field: MatchKey | 'port', value: string) => boolean;
  disabled: boolean;
  rules: ReturnType<typeof useFieldRules>;
  familyKey: string;
}) {
  const { t } = useTranslation('topoRules');
  const id = `role-${familyKey}-${role.role}`;
  const belowPorts = new Set((below?.ports ?? []).map(p => p.port));
  return (
    <div className="ui-reveal flex flex-col gap-3 rounded-xl border border-line bg-bg/40 p-3.5">
      <div className="flex flex-wrap items-center gap-2">
        <span className="w-[200px] max-w-full">
          <Input aria-label={t('roles.display', { role: role.role })} value={role.display ?? ''} placeholder={role.role} disabled={disabled}
            onChange={e => onChange({ ...role, display: e.target.value })} className="font-medium" />
        </span>
        <Tooltip content={below ? fieldRule(rules, 'roles[*].role')?.note ?? t('locked') : t('roles.key')}>
          <span tabIndex={0} className="rounded bg-panel-2 px-1.5 font-mono text-xs leading-5 text-muted">{role.role}</span>
        </Tooltip>
        {(role.required_port ?? 0) > 0 && (
          <Tooltip content={below ? fieldRule(rules, 'roles[*].required_port')?.note ?? t('locked') : t('roles.requiredPortTip')}>
            <span tabIndex={0}><Badge tone="info">{t('roles.requiredPort', { port: role.required_port })}</Badge></span>
          </Tooltip>
        )}
        <span className="flex-1" />
        {onRemove && !disabled && <IconButton tone="danger" label={t('roles.remove', { role: role.display || role.role })} onClick={onRemove}><Trash2 size={14} aria-hidden /></IconButton>}
      </div>
      <MatchRows match={role.match} below={below?.match} onChange={match => onChange({ ...role, match })} hit={(f, v) => hit(f, v)}
        prefix={`${role.display || role.role} · `} disabled={disabled} lockNote={fieldRule(rules, 'roles[*].match')?.note} idPrefix={id} />
      <Row label={t('field.ports')}>
        <PortsEditor ports={role.ports ?? []} locked={p => belowPorts.has(p)} onChange={ports => onChange({ ...role, ports })} hit={p => hit('port', String(p))}
          disabled={disabled} lockNote={fieldRule(rules, 'roles[*].ports')?.note} />
      </Row>
    </div>
  );
}

function NewRole({ onAdd, taken }: { onAdd: (role: ComponentRole) => void; taken: string[] }) {
  const { t } = useTranslation('topoRules');
  const [name, setName] = useState('');
  const [port, setPort] = useState('');
  const valid = /^[a-z0-9_-]+$/i.test(name) && !taken.some(r => lower(r) === lower(name));
  const add = () => {
    if (!valid) return;
    onAdd({ role: name, display: '', ports: [], match: {}, ...(Number(port) > 0 ? { required_port: Number(port) } : {}) });
    setName(''); setPort('');
  };
  return (
    <div className="flex flex-wrap items-center gap-2">
      <span className="w-[160px]"><Input aria-label={t('roles.newKey')} value={name} placeholder={t('roles.newKey')} onChange={e => setName(e.target.value.trim())} onKeyDown={e => { if (e.key === 'Enter') add(); }} className="font-mono" /></span>
      <span className="w-[140px]"><Input aria-label={t('roles.newPort')} value={port} inputMode="numeric" placeholder={t('roles.newPort')} onChange={e => setPort(e.target.value.replace(/\D/g, ''))} className="font-mono" /></span>
      <InfoTip>{t('roles.requiredPortTip')}</InfoTip>
      <Button size="sm" disabled={!valid} onClick={add}><Plus size={14} aria-hidden />{t('roles.add')}</Button>
    </div>
  );
}

const emptyFamily = (family: string): ComponentFamily => ({ family, display: '', kind: 'middleware', icon: 'generic', traits: [], match: {}, ports: [], roles: [] });

/**
 * One component family as people read it: how it is recognized (process names, main classes, images),
 * its roles and their ports, and how it behaves. Things from the built-in catalog or a server file
 * are locked chips; the save writes only what the console adds.
 */
export function ComponentEditor({ familyKey, create, probe, onBack, onCreated }: {
  /** The family to edit; null with `create` for a new one. */
  familyKey: string | null;
  create?: Partial<ComponentFamily>;
  probe?: ComponentTryInput;
  /** Narrow screens: back to the list. */
  onBack?: () => void;
  onCreated: (family: string) => void;
}) {
  const { t } = useTranslation('topoRules');
  const w = useWords();
  const client = useQueryClient();
  const rules = useFieldRules(componentsDir);
  const canEdit = useCanEditCatalog(componentsDir);
  const fields = useComponentFields();
  const entry = useCatalogEntry<ComponentFamily>(componentsDir, familyKey);
  const isNew = familyKey == null;
  const saver = useEntrySave({
    dir: componentsDir, fields,
    onSaved: result => {
      void client.invalidateQueries({ queryKey: ['topology-catalog'] });
      if (isNew) onCreated(result.entry.key);
    },
  });
  const data = entry.data as CatalogEntry<ComponentFamily> | undefined;
  const below = isNew ? null : data?.below_value ?? null;
  const initial = useMemo<ComponentFamily | null>(() => {
    if (isNew) return { ...emptyFamily(''), ...clone(create) };
    return data?.effective ? clone(data.effective) : null;
  }, [isNew, create, data?.effective]);
  const [form, setForm] = useState<ComponentFamily | null>(initial);
  useEffect(() => { setForm(initial); saver.clearIssues(); /* a new entry or a reload resets the form */ // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [initial]);
  const [tryOpen, setTryOpen] = useState(!!probe);
  const [tried, setTried] = useState<ComponentTryResult | null>(null);
  useEffect(() => { setTryOpen(!!probe); setTried(null); }, [probe, familyKey]);
  const tryBox = useRef<HTMLDivElement>(null);
  const [restoring, setRestoring] = useState(false);

  if (!isNew && entry.isPending) return <div className="flex flex-col gap-3 p-6">{[0, 1, 2, 3].map(i => <div key={i} className="ui-skeleton h-12 rounded-lg" />)}</div>;
  if (!isNew && entry.isError) return <p role="alert" className="m-0 p-6 text-[13px] text-bad">{entry.error.message}</p>;
  if (!form) return null;

  const key = isNew ? form.family : familyKey;
  const locked = !canEdit;
  const exists = !!below;
  const effective = isNew ? null : data?.effective ?? null;
  const layer = componentLayer(form, below, isNew ? null : (data?.ui_value as Partial<ComponentFamily> | null) ?? null);
  const changes = diffValues(effective, form).filter(c => c.path !== 'family');
  const dirty = isNew ? form.family !== '' : changes.length > 0;
  const keyValid = familyPattern.test(form.family);
  const set = (patch: Partial<ComponentFamily>) => setForm(f => (f ? { ...f, ...patch } : f));

  // What the last try matched, for this family: those chips and ports glow.
  const hitSet = new Set((tried?.family === form.family ? tried.hits ?? [] : []).map(h => `${lower(h.role ?? '')}|${h.field}|${lower(h.value)}`));
  const hit = (role: string) => (field: string, value: string) => hitSet.has(`${lower(role)}|${field}|${lower(value)}`);
  const belowPorts = new Set((below?.ports ?? []).map(p => p.port));
  const belowTraits = below?.traits ?? [];
  const title = form.display || form.family || t('list.new');

  // Nothing left over what is below: that is a restore, not a save that would pin today's values.
  const nothingOver = !isNew && patchOver(below, layer, 'family') === null;
  const save = () => {
    if (nothingOver) { if (data?.layers.ui) setRestoring(true); return; }
    saver.request({ key: key!, value: layer, base_version: isNew ? 0 : data!.version, before: effective, after: form });
  };
  const openTry = () => { setTryOpen(true); requestAnimationFrame(() => tryBox.current?.scrollIntoView({ block: 'nearest', behavior: 'smooth' })); };
  const tryKey = isNew ? (keyValid ? form.family : '') : familyKey!;

  return (
    <div className="flex min-h-full flex-col">
      <div className="flex flex-1 flex-col gap-5 px-5 pb-6 pt-5">
        <header className="flex items-start gap-3">
          {onBack && <IconButton label={t('list.back')} onClick={onBack} className="mt-2 md:hidden"><ArrowLeft size={16} aria-hidden /></IconButton>}
          <IconPicker value={form.icon || 'generic'} onChange={icon => set({ icon })} disabled={locked} />
          <div className="flex min-w-0 flex-1 flex-col gap-1">
            <input aria-label={t('field.display')} value={form.display ?? ''} placeholder={form.family || t('field.display')} disabled={locked} onChange={e => set({ display: e.target.value })}
              className="motion-fast h-9 w-full rounded-lg border border-transparent bg-transparent px-1.5 text-base font-semibold text-fg transition-colors placeholder:text-dim hover:border-line-strong focus-visible:border-accent-fg disabled:cursor-default" />
            <div className="flex flex-wrap items-center gap-1.5 px-1.5 text-xs text-muted">
              {!isNew && <span className="font-mono">{form.family}</span>}
              {!isNew && (
                <Tooltip content={fieldRule(rules, 'kind')?.note ?? t('locked')}>
                  <span tabIndex={0}><Badge>{w.kind(form.kind ?? '')}</Badge></span>
                </Tooltip>
              )}
              {!isNew && data && <SourceBadge source={data.source} />}
              {form.protocol_family && <span className="text-dim">{t('field.protocolFamily', { family: form.protocol_family })}</span>}
            </div>
          </div>
          <div className="flex shrink-0 items-center gap-1">
            <Button size="sm" onClick={openTry} disabled={!tryKey}><FlaskConical size={14} aria-hidden />{t('try.title')}</Button>
            {!isNew && data && <EntryMenu dir={componentsDir} entry={data} title={title} fields={fields} />}
          </div>
        </header>

        {isNew && (
          <div className="grid gap-3 sm:grid-cols-2">
            <div className="flex flex-col gap-1">
              <label htmlFor="new-family" className="text-[13px] font-medium">{t('field.family')}</label>
              <Input id="new-family" data-autofocus className="font-mono" value={form.family} aria-invalid={(form.family !== '' && !keyValid) || !!issueAt(saver.issues, 'family') || undefined}
                onChange={e => set({ family: e.target.value.toLowerCase() })} placeholder="acme-cache" />
              <p className={cx('m-0 text-xs', form.family !== '' && !keyValid ? 'text-bad' : 'text-dim')}>{issueAt(saver.issues, 'family') ?? t('field.familyHint')}</p>
            </div>
            <div className="flex flex-col gap-1">
              <span id="new-kind" className="text-[13px] font-medium">{t('field.kind')}</span>
              <ToggleChips aria-labelledby="new-kind" single value={[form.kind ?? 'middleware']} onChange={([kind]) => set({ kind })}
                options={(['middleware', 'collector', 'tool'] as const).map(k => ({ value: k, label: w.kind(k) }))} />
            </div>
          </div>
        )}

        {tryOpen && (
          <div ref={tryBox}>
            {tryKey
              ? <ComponentTry entryKey={tryKey} value={layer} probe={probe} onResult={setTried} />
              : <p className="m-0 rounded-xl border border-line bg-bg/60 p-4 text-[13px] text-dim">{t('try.needKey')}</p>}
          </div>
        )}

        <Section title={t('section.features')} error={issueAt(saver.issues, 'match')}>
          <MatchRows match={form.match} below={below?.match} onChange={match => set({ match })} hit={hit('')} prefix="" disabled={locked}
            lockNote={fieldRule(rules, 'match')?.note} idPrefix="family" />
          <Row label={t('field.labels')}>
            <div className="flex flex-wrap items-center gap-1.5 py-1">
              <code className={cx('rounded-md bg-panel-2 px-2 py-0.5 font-mono text-xs text-muted', hit('')('label', 'picus.component') && 'bg-accent-soft text-accent-text')}>picus.component={form.family || '…'}</code>
              {(form.roles ?? []).length > 0 && <code className="rounded-md bg-panel-2 px-2 py-0.5 font-mono text-xs text-dim">picus.role={(form.roles ?? [])[0].role}</code>}
              <InfoTip>{t('field.labelsTip')}</InfoTip>
            </div>
          </Row>
        </Section>

        <Section title={t('field.ports')} error={issueAt(saver.issues, 'ports')}>
          <PortsEditor ports={form.ports ?? []} locked={p => exists && belowPorts.has(p)} onChange={(ports: PortUse[]) => set({ ports })} hit={p => hit('')('port', String(p))}
            disabled={locked} lockNote={fieldRule(rules, 'ports')?.note} />
        </Section>

        <Section title={<span className="inline-flex items-center gap-1.5">{t('field.roles')}<span className="font-normal tabular-nums text-dim">{(form.roles ?? []).length || ''}</span></span>} error={issueAt(saver.issues, 'roles')}>
          {(form.roles ?? []).map((role, i) => {
            const old = (below?.roles ?? []).find(r => lower(r.role) === lower(role.role));
            return (
              <RoleCard key={role.role} role={role} below={old} familyKey={form.family} rules={rules} disabled={locked}
                hit={(field, value) => hit(role.role)(field, value) || (field === 'port' && hit('')('port', value))}
                onChange={next => set({ roles: (form.roles ?? []).map((r, j) => (j === i ? next : r)) })}
                onRemove={old ? undefined : () => set({ roles: (form.roles ?? []).filter((_, j) => j !== i) })} />
            );
          })}
          {!locked && <NewRole taken={(form.roles ?? []).map(r => r.role)} onAdd={role => set({ roles: [...(form.roles ?? []), role] })} />}
        </Section>

        <Section title={t('section.behaviour')} error={issueAt(saver.issues, 'traits')}>
          {traitKeys.map(trait => {
            const on = (form.traits ?? []).includes(trait);
            const fixed = exists && belowTraits.includes(trait);
            return (
              <label key={trait} className="flex items-center gap-3 text-[13px]">
                <Switch checked={on} disabled={locked || fixed} aria-label={t(`trait.${trait}`)}
                  onCheckedChange={next => set({ traits: next ? [...(form.traits ?? []), trait] : (form.traits ?? []).filter(x => x !== trait) })} />
                <span className="font-medium">{t(`trait.${trait}`)}</span>
                <InfoTip>{fixed ? fieldRule(rules, 'traits')?.note ?? t('locked') : t(`trait.${trait}Tip`)}</InfoTip>
              </label>
            );
          })}
        </Section>

        <IssueList issues={unclaimedIssues(saver.issues, ['family', 'match', 'ports', 'roles', 'traits'])} />
      </div>

      {canEdit && (
        <footer className="sticky bottom-0 z-[1] flex items-center gap-2 border-t border-panel-2 bg-panel/95 px-5 py-3 backdrop-blur">
          <span className="flex-1 text-xs text-muted">{dirty && !isNew ? t('footer.changes', { count: changes.length }) : ''}</span>
          {dirty && !isNew && <Button onClick={() => setForm(initial)}>{t('footer.discard')}</Button>}
          <Button variant="primary" disabled={!dirty || (isNew && !keyValid) || saver.saving} onClick={save}>{isNew ? t('footer.create') : t('footer.save')}</Button>
        </footer>
      )}
      {saver.dialog}
      {data && <RestoreDialog open={restoring} onOpenChange={setRestoring} dir={componentsDir} entry={data} fields={fields} onDone={() => void client.invalidateQueries({ queryKey: ['topology-catalog'] })} />}
    </div>
  );
}
