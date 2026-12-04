import { useQueries } from '@tanstack/react-query';
import { CalendarClock, Lock, Plus, X } from 'lucide-react';
import { useEffect, useMemo, useState } from 'react';
import { useTranslation } from 'react-i18next';
import { api } from '../../lib/api';
import { catalogKeys, fieldRule, issueAt, unclaimedIssues, useCatalogEntries, useFieldRules, type CatalogEntry } from '../../lib/catalog';
import { BlockError, Badge, Button, IconButton, Input, Tooltip } from '../../ui';
import { EntryMenu, IssueList, SourceBadge, useCanEditCatalog, useEntrySave, type FieldSpec } from '../../ui/catalog';
import { cx } from '../../ui/cx';

/** The catalog of end-of-support dates: one entry per platform, keyed by its lower-case name. */
const eolDir = 'os-eol';

interface Platform extends Record<string, unknown> {
  platform: string;
  aliases?: string[];
  releases?: Record<string, string>;
}

interface Row {
  key: number;
  version: string;
  date: string;
  /** Comes from below (a server file or the default): the console can change its date, not remove it. */
  locked: boolean;
}

const today = () => new Date().toISOString().slice(0, 10);

/** Days from today to `date` (negative once past). */
function daysTo(date: string): number {
  return Math.round((Date.parse(`${date}T00:00:00Z`) - Date.parse(`${today()}T00:00:00Z`)) / 86_400_000);
}

/** The release a version falls under, the way the check matches it: the longest release that is the version or a prefix of it at a dot. */
export function releaseOf(releases: Record<string, string>, version: string): string | undefined {
  const v = version.trim();
  return Object.keys(releases).filter(r => v === r || v.startsWith(`${r}.`)).sort((a, b) => b.length - a.length)[0];
}

function useEolFields(): FieldSpec[] {
  const { t } = useTranslation('security');
  return useMemo(() => [
    { path: 'platform', hidden: true },
    { path: 'samples', hidden: true },
    { path: 'releases.*', label: ([v]) => t('eol.releaseOf', { version: v }) },
    { path: 'aliases', label: t('eol.aliases') },
  ], [t]);
}

function Status({ date }: { date: string }) {
  const { t } = useTranslation('security');
  if (!/^\d{4}-\d{2}-\d{2}$/.test(date)) return null;
  const days = daysTo(date);
  if (days < 0) return <Badge tone="bad">{t('eol.ended', { count: -days })}</Badge>;
  if (days <= 180) return <Badge tone="warn">{t('eol.endsIn', { count: days })}</Badge>;
  return <Badge tone="neutral">{t('eol.supported')}</Badge>;
}

/** One platform: its aliases and its releases with their end-of-support dates, edited in place. */
function PlatformCard({ entry, canEdit, rules }: { entry: CatalogEntry<Platform>; canEdit: boolean; rules: ReturnType<typeof useFieldRules> }) {
  const { t } = useTranslation('security');
  const fields = useEolFields();
  const saver = useEntrySave({ dir: eolDir, fields });
  const effective = entry.effective ?? { platform: entry.key };
  const below = entry.below_value;
  const [seq] = useState(() => ({ n: 0 }));
  const [rows, setRows] = useState<Row[]>([]);
  const [aliases, setAliases] = useState<string[]>([]);
  const [alias, setAlias] = useState('');
  const reset = () => {
    const releases = effective.releases ?? {};
    setRows(Object.keys(releases).sort((a, b) => a.localeCompare(b, undefined, { numeric: true })).map(v => ({ key: seq.n++, version: v, date: releases[v], locked: !!below?.releases?.[v] })));
    setAliases(effective.aliases ?? []);
    setAlias('');
  };
  // eslint-disable-next-line react-hooks/exhaustive-deps
  useEffect(reset, [entry.version, JSON.stringify(entry.effective)]);

  const releases = Object.fromEntries(rows.filter(r => r.version.trim()).map(r => [r.version.trim(), r.date]));
  const after: Platform = { platform: effective.platform, ...(aliases.length ? { aliases } : {}), releases };
  const dirty = JSON.stringify(after.releases) !== JSON.stringify(effective.releases ?? {}) || JSON.stringify(aliases) !== JSON.stringify(effective.aliases ?? []);
  const lockedAliases = new Set(below?.aliases ?? []);
  const aliasRule = fieldRule(rules, 'aliases');
  const releaseRule = fieldRule(rules, 'releases');
  const badRow = (r: Row) => !r.version.trim() || !/^\d{4}-\d{2}-\d{2}$/.test(r.date);

  const save = () => {
    // The console layer holds only what differs from below: changed or new releases, new aliases.
    const changed = Object.fromEntries(Object.entries(releases).filter(([v, d]) => below?.releases?.[v] !== d));
    const added = aliases.filter(a => !lockedAliases.has(a));
    const value: Platform = { platform: effective.platform, ...(added.length ? { aliases: added } : {}), ...(Object.keys(changed).length ? { releases: changed } : {}) };
    saver.request({ key: entry.key, value, base_version: entry.version, before: { aliases: effective.aliases ?? [], releases: effective.releases ?? {} }, after: { aliases, releases } });
  };

  return (
    <article className="flex flex-col gap-2.5 rounded-xl border border-line bg-panel px-4 py-3">
      <header className="flex flex-wrap items-center gap-2">
        <span className="text-sm font-semibold text-fg">{effective.platform}</span>
        <SourceBadge source={entry.source} />
        <span className="flex flex-wrap items-center gap-1">
          {aliases.map(a => (
            <span key={a} className="ui-reveal inline-flex items-center gap-1 rounded-md bg-panel-2 px-1.5 text-xs leading-5 text-muted">
              {a}
              {lockedAliases.has(a)
                ? (aliasRule?.note
                    ? <Tooltip content={aliasRule.note}><span tabIndex={0} className="inline-flex rounded-sm outline-offset-2"><Lock size={10} aria-hidden className="text-dim" /></span></Tooltip>
                    : <Lock size={10} aria-hidden className="text-dim" />)
                : canEdit && <button type="button" aria-label={t('eol.removeAlias', { name: a })} className="text-dim hover:text-fg" onClick={() => setAliases(aliases.filter(x => x !== a))}><X size={11} aria-hidden /></button>}
            </span>
          ))}
          {canEdit && (
            <Input value={alias} placeholder={t('eol.addAlias')} aria-label={t('eol.addAlias')} className="h-6 w-28! px-1.5 text-xs"
              onChange={e => setAlias(e.target.value)}
              onKeyDown={e => {
                const v = alias.trim().toLowerCase();
                if (e.key === 'Enter' && v && !aliases.includes(v)) { setAliases([...aliases, v]); setAlias(''); }
              }} />
          )}
        </span>
        <span className="ml-auto"><EntryMenu dir={eolDir} entry={entry} title={effective.platform} fields={fields} /></span>
      </header>
      <ol className="m-0 grid list-none grid-cols-1 gap-1.5 p-0 min-[720px]:grid-cols-2">
        {rows.map(r => (
          <li key={r.key} className="ui-reveal flex items-center gap-2 text-[13px]">
            <Input value={r.version} disabled={!canEdit || r.locked} aria-label={t('eol.version')} placeholder={t('eol.version')}
              aria-invalid={(!r.version.trim() && !!r.date) || undefined}
              onChange={e => setRows(rows.map(x => (x.key === r.key ? { ...x, version: e.target.value } : x)))}
              className="h-7 w-24! px-2 font-mono" />
            <Input type="date" value={r.date} disabled={!canEdit} aria-label={t('eol.date')}
              aria-invalid={(!!issueAt(saver.issues, `releases.${r.version}`) || (!!r.version && !/^\d{4}-\d{2}-\d{2}$/.test(r.date))) || undefined}
              onChange={e => setRows(rows.map(x => (x.key === r.key ? { ...x, date: e.target.value } : x)))}
              className="h-7 w-36! px-2 tabular-nums" />
            <Status date={r.date} />
            {canEdit && (r.locked
              ? (releaseRule?.note
                  ? <Tooltip content={releaseRule.note}><span tabIndex={0} className="inline-flex rounded-sm text-dim outline-offset-2"><Lock size={12} aria-hidden /></span></Tooltip>
                  : <span className="inline-flex text-dim"><Lock size={12} aria-hidden /></span>)
              : <IconButton label={t('eol.removeRelease')} onClick={() => setRows(rows.filter(x => x.key !== r.key))}><X size={14} aria-hidden /></IconButton>)}
          </li>
        ))}
      </ol>
      {canEdit && (
        <div className="flex flex-wrap items-center gap-2">
          <Button size="sm" variant="ghost" onClick={() => setRows([...rows, { key: seq.n++, version: '', date: '', locked: false }])}><Plus size={13} aria-hidden />{t('eol.addRelease')}</Button>
          <span className={cx('ml-auto flex gap-2 motion-fast transition-opacity', dirty ? 'opacity-100' : 'pointer-events-none opacity-0')} aria-hidden={!dirty}>
            <Button size="sm" variant="ghost" onClick={reset}>{t('tuning.discard')}</Button>
            <Button size="sm" variant="primary" disabled={!dirty || rows.some(badRow) || saver.saving} onClick={save}>{t('tuning.save')}</Button>
          </span>
        </div>
      )}
      <IssueList issues={unclaimedIssues(saver.issues, [])} />
      {saver.dialog}
    </article>
  );
}

/** A new platform: its name, then releases are added on its card. */
function NewPlatform({ onDone }: { onDone: () => void }) {
  const { t } = useTranslation('security');
  const fields = useEolFields();
  const saver = useEntrySave({ dir: eolDir, fields, onSaved: onDone });
  const [name, setName] = useState('');
  const [version, setVersion] = useState('');
  const [date, setDate] = useState('');
  const ok = name.trim() && version.trim() && /^\d{4}-\d{2}-\d{2}$/.test(date);
  const value = { platform: name.trim().toLowerCase(), releases: { [version.trim()]: date } };
  return (
    <div className="ui-reveal flex flex-wrap items-center gap-2 rounded-xl border border-dashed border-line-strong px-4 py-3 text-[13px]">
      <Input value={name} placeholder={t('eol.platform')} aria-label={t('eol.platform')} onChange={e => setName(e.target.value)} className="h-7 w-32! px-2" />
      <Input value={version} placeholder={t('eol.version')} aria-label={t('eol.version')} onChange={e => setVersion(e.target.value)} className="h-7 w-24! px-2 font-mono" />
      <Input type="date" value={date} aria-label={t('eol.date')} onChange={e => setDate(e.target.value)} className="h-7 w-36! px-2" />
      <Button size="sm" variant="primary" disabled={!ok || saver.saving}
        onClick={() => saver.request({ key: value.platform, value, base_version: 0, before: null, after: value })}>{t('eol.create')}</Button>
      <IssueList issues={saver.issues} />
      {saver.dialog}
    </div>
  );
}

/**
 * The end-of-support dates the "OS out of support" check uses, edited where the check is: one card
 * per platform, a date picker per release, and a try-it that tells which date a version gets.
 */
export function EolEditor() {
  const { t } = useTranslation('security');
  const canEdit = useCanEditCatalog(eolDir);
  const rules = useFieldRules(eolDir);
  const list = useCatalogEntries(eolDir);
  const keys = list.data?.map(e => e.key) ?? [];
  const entries = useQueries({
    queries: keys.map(key => ({
      queryKey: catalogKeys.entry(eolDir, key),
      queryFn: () => api<CatalogEntry<Platform>>(`/catalog/${eolDir}/entries/${encodeURIComponent(key)}`),
    })),
  });
  const [adding, setAdding] = useState(false);
  const [probe, setProbe] = useState({ platform: '', version: '' });

  const loaded = entries.map(q => q.data).filter((e): e is CatalogEntry<Platform> => !!e);
  const failedEntry = entries.find(q => q.isError && !q.data);
  const target = loaded.find(e => {
    const p = probe.platform.trim().toLowerCase();
    return p && (e.key === p || (e.effective?.aliases ?? []).includes(p));
  });
  const release = target && probe.version.trim() ? releaseOf(target.effective?.releases ?? {}, probe.version) : undefined;

  return (
    <section className="flex flex-col gap-3" aria-label={t('eol.title')} onClick={event => event.stopPropagation()}>
      <div className="flex items-center gap-2">
        <CalendarClock size={14} aria-hidden className="text-dim" />
        <span className="text-xs font-semibold text-muted">{t('eol.title')}</span>
        {canEdit && !adding && <Button size="sm" variant="ghost" className="ml-auto" onClick={() => setAdding(true)}><Plus size={13} aria-hidden />{t('eol.addPlatform')}</Button>}
      </div>
      {adding && <NewPlatform onDone={() => setAdding(false)} />}
      {list.isPending && <div role="status" aria-label={t('common:loading')} className="ui-skeleton h-24 rounded-xl" />}
      {list.isError && !list.data && (
        <BlockError message={list.error.message} onRetry={() => void list.refetch()} className="px-0 py-2" />
      )}
      {failedEntry && (
        <BlockError message={failedEntry.error.message} onRetry={() => void failedEntry.refetch()} className="px-0 py-2" />
      )}
      <div className="flex flex-col gap-2">
        {loaded.map(e => <PlatformCard key={e.key} entry={e} canEdit={canEdit} rules={rules} />)}
      </div>
      <div className="flex flex-wrap items-center gap-2 rounded-lg bg-bg/60 px-3 py-2 text-[13px]">
        <span className="shrink-0 whitespace-nowrap text-muted">{t('tuning.try')}</span>
        <Input value={probe.platform} placeholder={t('eol.platform')} aria-label={t('eol.platform')} onChange={e => setProbe({ ...probe, platform: e.target.value })} className="h-7 w-28! px-2" />
        <Input value={probe.version} placeholder={t('eol.versionExample')} aria-label={t('eol.version')} onChange={e => setProbe({ ...probe, version: e.target.value })} className="h-7 w-32! px-2 font-mono" />
        {probe.platform.trim() && probe.version.trim() && (
          <span className="ui-reveal inline-flex items-center gap-1.5">
            <span aria-hidden className="text-dim">→</span>
            {target && release
              ? <><span className="font-mono tabular-nums">{target.effective?.releases?.[release]}</span><Status date={target.effective?.releases?.[release] ?? ''} /></>
              : <span className="text-dim">{t(target ? 'eol.noRelease' : 'eol.noPlatform')}</span>}
          </span>
        )}
      </div>
    </section>
  );
}
