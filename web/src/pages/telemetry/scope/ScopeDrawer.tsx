import { useQuery } from '@tanstack/react-query';
import { Lock, Plus, X } from 'lucide-react';
import { useEffect, useId, useMemo, useState, type KeyboardEvent } from 'react';
import { useTranslation } from 'react-i18next';
import { errorText } from '../../../lib/api';
import { issueAt, unclaimedIssues, useCatalogEntry, type CatalogEntry } from '../../../lib/catalog';
import { useMe } from '../../../lib/session';
import { BlockError, Button, Drawer, DropdownMenu, DropdownMenuContent, DropdownMenuItem, DropdownMenuTrigger, InfoTip, Input, Spinner, Tooltip } from '../../../ui';
import { EntryMenu, IssueList, RestoreDialog, SourceBadge, TryPanel, useCanEditCatalog, useEntrySave, type FieldSpec } from '../../../ui/catalog';
import { cx } from '../../../ui/cx';
import type { TimeRange } from '../common';
import { fetchServiceNames } from '../servicesApi';
import {
  dimensions, initialScopeForm, kinds, lockedNames, namePattern, scopeAfter, scopeDir, scopeKey, scopeLayer, spanMetricLabels, tryScope,
  type ScopeForm, type ScopeTryResult, type ServiceScope,
} from './api';

/**
 * A list that only grows: the names below the console's layer are locked chips, the ones added here
 * can go again. Order matters (the first name with a value wins), so new names join at the end.
 */
function AppendList({ locked, value, onChange, pattern, disabled, label, invalid }: {
  locked: string[]; value: string[]; onChange: (v: string[]) => void; pattern: RegExp; disabled: boolean; label: string; invalid?: boolean;
}) {
  const { t } = useTranslation('telemetry');
  const [draft, setDraft] = useState('');
  const [shaking, setShaking] = useState(false);
  const [refused, setRefused] = useState(false);
  const add = () => {
    const word = draft.trim().replace(/,$/, '');
    if (!word) return;
    if (!pattern.test(word)) { setRefused(true); setShaking(true); return; }
    if (!locked.includes(word) && !value.includes(word)) onChange([...value, word]);
    setDraft(''); setRefused(false);
  };
  const onKeyDown = (e: KeyboardEvent<HTMLInputElement>) => {
    if (e.nativeEvent.isComposing) return;
    if (e.key === 'Enter' || e.key === ',') { e.preventDefault(); add(); }
    else if (e.key === 'Backspace' && draft === '' && value.length) onChange(value.slice(0, -1));
  };
  return (
    <div
      onMouseDown={e => { if (e.target === e.currentTarget) { e.preventDefault(); e.currentTarget.querySelector('input')?.focus(); } }}
      onAnimationEnd={e => { if (e.target === e.currentTarget) setShaking(false); }}
      className={cx('motion-fast flex min-h-8 w-full flex-wrap items-center gap-1 rounded-lg border bg-bg px-1 py-[3px] transition-colors focus-within:border-accent-fg',
        invalid || refused ? 'border-bad' : 'border-line-strong hover:border-dim', shaking && 'ui-shake', disabled && 'opacity-60')}
    >
      {locked.map(name => (
        <Tooltip key={name} content={t('scope.lockedHint')}>
          <span tabIndex={0} className="inline-flex h-6 items-center gap-1 rounded-md bg-panel-2/70 px-2 font-mono text-xs text-muted">
            <Lock size={10} aria-hidden className="text-dim" />{name}
          </span>
        </Tooltip>
      ))}
      {value.map(name => (
        <span key={name} className="chat-pop inline-flex h-6 items-center gap-0.5 rounded-md bg-accent-soft pl-2 pr-0.5 font-mono text-xs text-accent-text">
          {name}
          <button type="button" disabled={disabled} aria-label={t('scope.remove', { name })} onClick={() => onChange(value.filter(v => v !== name))}
            className="motion-fast grid size-5 place-items-center rounded text-accent-fg/70 transition-colors hover:bg-accent/30 hover:text-fg disabled:pointer-events-none"><X size={11} aria-hidden /></button>
        </span>
      ))}
      {!disabled && (
        <input value={draft} aria-label={label} aria-invalid={invalid || refused || undefined} spellCheck={false} data-quiet-focus
          onChange={e => { setDraft(e.target.value); setRefused(false); }} onKeyDown={onKeyDown} onBlur={add} placeholder={t('scope.addPlaceholder')}
          className="h-6 min-w-[96px] flex-1 border-0 bg-transparent px-1.5 font-mono text-xs text-fg outline-none placeholder:font-sans placeholder:text-dim" />
      )}
    </div>
  );
}

function useScopeFields(): FieldSpec[] {
  const { t } = useTranslation('telemetry');
  return useMemo(() => dimensions.flatMap(d => kinds.map(k => ({
    path: `${d}.${k}`,
    label: t('scope.field', { dimension: t(`scope.dimensions.${d}`), kind: t(`scope.kinds.${k}`) }),
  }))), [t]);
}

function TryResult({ result, form, setForm, editable }: { result: ScopeTryResult; form: ScopeForm; setForm: (f: ScopeForm) => void; editable: boolean }) {
  const { t } = useTranslation('telemetry');
  if (result.error) return <p role="alert" className="m-0 text-[13px] text-bad">{errorText(result.error.code, { detail: result.error.message }, result.error.message)}</p>;
  if (!result.found) return <p className="m-0 text-[13px] text-muted">{t('scope.try.notFound', { service: result.service })}</p>;
  const distinct = result.scopes.filter(s => s.namespace || s.environment);
  const configured = new Set(dimensions.flatMap(d => form[d].labels));
  const others = result.label_names.filter(n => !spanMetricLabels.has(n) && !configured.has(n) && !result.scopes.some(s => s.namespace_label === n || s.environment_label === n));
  const cell = (value: string, label: string) => value
    ? <span className="flex flex-col"><span className="font-mono text-[12.5px] text-fg">{value}</span><span className="font-mono text-[11px] text-dim">{label}</span></span>
    : <span className="text-dim">—</span>;
  return (
    <div className="flex flex-col gap-3">
      <div className={cx('flex items-center gap-2 rounded-lg border px-3 py-2 text-[13px]',
        result.ambiguous ? 'border-warn/40 bg-warn-soft text-warn' : 'border-ok-line bg-ok-soft text-ok')}>
        <span className={cx('size-1.5 rounded-full', result.ambiguous ? 'bg-warn' : 'bg-ok')} aria-hidden />
        {result.ambiguous ? t('scope.try.ambiguous', { count: distinct.length }) : distinct.length ? t('scope.try.single') : t('scope.try.unscoped')}
      </div>
      <div className="overflow-hidden rounded-lg border border-line">
        <table className="w-full border-collapse text-left text-[13px]">
          <thead>
            <tr className="border-b border-line text-xs text-dim">
              <th className="px-3 py-1.5 font-medium">{t('scope.dimensions.namespace')}</th>
              <th className="px-3 py-1.5 font-medium">{t('scope.dimensions.environment')}</th>
            </tr>
          </thead>
          <tbody>
            {result.scopes.map((s, i) => (
              <tr key={i} className="border-b border-panel-2 align-top last:border-0">
                <td className="px-3 py-1.5">{cell(s.namespace, s.namespace_label)}</td>
                <td className="px-3 py-1.5">{cell(s.environment, s.environment_label)}</td>
              </tr>
            ))}
          </tbody>
        </table>
      </div>
      {others.length > 0 && (
        <div className="flex flex-wrap items-center gap-1.5">
          <span className="text-xs text-dim">{t('scope.try.otherLabels')}</span>
          {others.map(name => editable ? (
            <DropdownMenu key={name}>
              <DropdownMenuTrigger asChild>
                <button type="button" className="motion-fast inline-flex h-6 items-center gap-1 rounded-md border border-dashed border-line-strong px-2 font-mono text-xs text-muted transition-colors hover:border-accent-fg/60 hover:text-fg">
                  <Plus size={11} aria-hidden />{name}
                </button>
              </DropdownMenuTrigger>
              <DropdownMenuContent>
                {dimensions.map(d => (
                  <DropdownMenuItem key={d} onSelect={() => setForm({ ...form, [d]: { ...form[d], labels: [...form[d].labels, name] } })}>
                    {t('scope.try.addTo', { dimension: t(`scope.dimensions.${d}`) })}
                  </DropdownMenuItem>
                ))}
              </DropdownMenuContent>
            </DropdownMenu>
          ) : <span key={name} className="rounded-md bg-panel-2 px-2 font-mono text-xs leading-6 text-muted">{name}</span>)}
        </div>
      )}
    </div>
  );
}

function ScopeBody({ entry, services }: { entry: CatalogEntry<ServiceScope>; services: string[] }) {
  const { t } = useTranslation('telemetry');
  const canEdit = useCanEditCatalog(scopeDir);
  const canTry = useMe().data?.role !== 'viewer';
  const fields = useScopeFields();
  const saver = useEntrySave({ dir: scopeDir, fields, title: t('scope.saveTitle') });
  const [form, setForm] = useState(() => initialScopeForm(entry));
  useEffect(() => setForm(initialScopeForm(entry)), [entry.version]); // eslint-disable-line react-hooks/exhaustive-deps
  const value = scopeLayer(form);
  const dirty = JSON.stringify(value) !== JSON.stringify(scopeLayer(initialScopeForm(entry)));

  const [restoring, setRestoring] = useState(false);
  const [service, setService] = useState('');
  const [trying, setTrying] = useState(false);
  const [tried, setTried] = useState<ScopeTryResult | null>(null);
  const [tryError, setTryError] = useState('');
  const run = () => {
    if (!service.trim()) return;
    setTrying(true); setTryError('');
    tryScope(value, service.trim()).then(setTried, (e: Error) => setTryError(e.message)).finally(() => setTrying(false));
  };
  const listId = useId();

  return (
    <div className="flex min-h-full flex-col">
      <div className="flex flex-1 flex-col gap-5 px-5 py-5">
        {dimensions.map(d => (
          <section key={d} className="flex flex-col gap-3 rounded-xl border border-line bg-bg/40 p-4">
            <h3 className="m-0 text-[13px] font-semibold">{t(`scope.dimensions.${d}`)}</h3>
            {kinds.map(k => {
              const path = `${d}.${k}`;
              const error = issueAt(saver.issues, path);
              return (
                <div key={k} className="flex flex-col gap-1.5">
                  <span className="flex items-center gap-1 text-xs text-muted">{t(`scope.kinds.${k}`)}<InfoTip>{t(`scope.kindHints.${k}`)}</InfoTip></span>
                  <AppendList locked={lockedNames(entry, d, k)} value={form[d][k]} pattern={namePattern[k]} disabled={!canEdit} invalid={!!error}
                    label={t('scope.field', { dimension: t(`scope.dimensions.${d}`), kind: t(`scope.kinds.${k}`) })}
                    onChange={v => setForm({ ...form, [d]: { ...form[d], [k]: v } })} />
                  {error && <p role="alert" className="ui-reveal m-0 text-xs text-bad">{error}</p>}
                </div>
              );
            })}
          </section>
        ))}

        {canTry && (
          <TryPanel running={trying} onRun={run} error={tryError}
            inputs={
              <>
                <Input value={service} onChange={e => setService(e.target.value)} onKeyDown={e => e.key === 'Enter' && run()} list={listId}
                  placeholder={t('scope.try.placeholder')} aria-label={t('scope.try.service')} className="font-mono text-xs" spellCheck={false} />
                <datalist id={listId}>{[...new Set(services)].map(s => <option key={s} value={s} />)}</datalist>
              </>
            }
            result={tried ? <TryResult result={tried} form={form} setForm={setForm} editable={canEdit} /> : undefined}
          />
        )}
      </div>
      {canEdit && (
        <footer className={cx('sticky bottom-0 flex flex-col gap-2 border-t border-line bg-panel/95 px-5 py-3 backdrop-blur motion-base transition-[opacity,transform]',
          dirty ? 'translate-y-0 opacity-100' : 'pointer-events-none translate-y-2 opacity-0')} aria-hidden={!dirty}>
          <IssueList issues={unclaimedIssues(saver.issues, dimensions.flatMap(d => kinds.map(k => `${d}.${k}`)))} />
          <div className="flex justify-end gap-2">
            <Button onClick={() => { setForm(initialScopeForm(entry)); saver.clearIssues(); }}>{t('dialects.discard')}</Button>
            <Button variant="primary" disabled={!dirty || saver.saving}
              onClick={() => (Object.keys(value).length === 0 && entry.layers.ui ? setRestoring(true) : saver.request({ key: scopeKey, value, base_version: entry.version, before: entry.effective, after: scopeAfter(entry, form) }))}>
              {saver.saving && <Spinner />}{t('dialects.save')}
            </Button>
          </div>
        </footer>
      )}
      {saver.dialog}
      <RestoreDialog open={restoring} onOpenChange={setRestoring} dir={scopeDir} entry={entry} fields={fields} />
    </div>
  );
}

/* Fetch all name suggestions only when the drawer opens. */
export function ServiceScopeDrawer({ range, services, open, onClose }: {
  range: TimeRange; services: string[]; open: boolean; onClose: () => void;
}) {
  // Load the editor's labels before mounting the focus trap. Suspending it after the
  // catalogue response arrives loses the opener on the first keyboard interaction.
  const { t } = useTranslation(['telemetry', 'catalog']);
  const names = useQuery({
    queryKey: ['telemetry', 'serviceNames', range.start, range.end],
    queryFn: () => fetchServiceNames(range),
    enabled: open,
    staleTime: 30_000,
    retry: false,
  });
  const entry = useCatalogEntry<ServiceScope>(scopeDir, open ? scopeKey : null);
  const fields = useScopeFields();
  return (
    <Drawer open={open} onClose={onClose} width="w-[min(600px,100vw)]"
      title={t('scope.title')}
      meta={entry.data && <span className="flex"><SourceBadge source={entry.data.source} /></span>}
      actions={entry.data && <EntryMenu dir={scopeDir} entry={entry.data} title={t('scope.title')} fields={fields} />}>
      {entry.isPending ? (
        <div className="flex flex-col gap-3 p-5">{[0, 1].map(i => <div key={i} className="ui-skeleton h-36 rounded-xl" />)}</div>
      ) : entry.isError ? (
        <BlockError message={entry.error.message} onRetry={() => void entry.refetch()} className="p-5" />
      ) : entry.data && <ScopeBody entry={entry.data} services={names.data ?? services} />}
    </Drawer>
  );
}
