import { ArrowLeft, ChevronRight, FlaskConical, Lock, Plus, RotateCcw, X } from 'lucide-react';
import { useEffect, useMemo, useRef, useState, type ReactNode } from 'react';
import { useTranslation } from 'react-i18next';
import { errorText } from '../../../lib/api';
import { issueAt, unclaimedIssues, validateCatalog, type CatalogEntry, type CatalogIssue } from '../../../lib/catalog';
import { useMe } from '../../../lib/session';
import { Badge, Button, IconButton, Input, Labels, Select, SelectContent, SelectGroup, SelectItem, SelectLabel, SelectTrigger, SelectValue, Spinner, Tooltip } from '../../../ui';
import { EntryMenu, IssueList, RestoreDialog, SourceBadge, TryPanel, useCanEditCatalog, useEntrySave, type FieldSpec } from '../../../ui/catalog';
import { cx } from '../../../ui/cx';
import { formatUnit } from '../common';
import { actualName, detection, dialectDir, tryDialect, type Capability, type Detection, type Dialect, type DialectSeries, type DialectTryResult } from './api';
import { afterValue, capabilityPath, initialForm, isDirty, metricNamePattern, placeholders, uiLayer, unknownTokens, validPrefix, type DialectForm } from './form';
import { capabilityTitle, roleName, seriesMeaning } from './labels';
import { PromqlInput, type PlaceholderHint } from './PromqlInput';
import type { Coverage } from '../metricsApi';

const detectionTone: Record<Detection, 'ok' | 'neutral' | 'bad'> = { detected: 'ok', absent: 'neutral', failed: 'bad', unknown: 'neutral' };

export function DetectionDot({ state, className }: { state: Detection; className?: string }) {
  return (
    <span aria-hidden className={cx('inline-block size-1.5 shrink-0 rounded-full', {
      detected: 'bg-ok shadow-[0_0_0_3px] shadow-ok/15', absent: 'bg-line-strong', failed: 'bg-bad', unknown: 'bg-dim/50',
    }[state], className)} />
  );
}

function Section({ title, aside, children, id }: { title: ReactNode; aside?: ReactNode; children: ReactNode; id?: string }) {
  return (
    <section id={id} className="flex scroll-mt-4 flex-col gap-3">
      <div className="flex min-h-6 items-center gap-2">
        <h3 className="m-0 text-[13px] font-semibold text-fg">{title}</h3>
        {aside}
      </div>
      {children}
    </section>
  );
}

function Locked() {
  const { t } = useTranslation('telemetry');
  return (
    <Tooltip content={t('dialects.locked')}>
      <span tabIndex={0} className="inline-grid size-5 shrink-0 place-items-center rounded text-dim"><Lock size={11} aria-label={t('dialects.locked')} /></span>
    </Tooltip>
  );
}

/** Problems from the server while editing, before anything is saved; viewers do not check. */
function useLiveIssues(key: string, value: unknown, enabled: boolean): CatalogIssue[] {
  const [issues, setIssues] = useState<CatalogIssue[]>([]);
  const json = JSON.stringify(value);
  useEffect(() => {
    if (!enabled) { setIssues([]); return; }
    let live = true;
    const timer = setTimeout(() => {
      validateCatalog(dialectDir, { key, value: JSON.parse(json) }).then(r => { if (live) setIssues(r.errors); }, () => {});
    }, 450);
    return () => { live = false; clearTimeout(timer); };
  }, [key, json, enabled]);
  return issues;
}

function useFields(dialect: Dialect): FieldSpec[] {
  const { t } = useTranslation('telemetry');
  return useMemo(() => {
    const title = (id: string) => {
      const c = dialect.capabilities?.find(x => x.id === id);
      return c ? capabilityTitle(t, dialect.object, c) : id;
    };
    const nameOf = (v: unknown) => (v && typeof v === 'object' ? String((v as { name?: string; id?: string }).name ?? (v as { id?: string }).id) : String(v));
    return [
      { path: 'dialect', hidden: true },
      { path: 'metric_prefix', label: t('dialects.prefix.label'), format: v => (v ? String(v) : t('dialects.prefix.none')) },
      { path: 'series', render: c => (c.kind === 'added' ? t('dialects.change.seriesAdded', { name: nameOf(c.after) }) : t('dialects.change.seriesRemoved', { name: nameOf(c.before) })) },
      { path: 'capabilities[id=*].query', label: ([id]) => t('dialects.change.query', { name: title(id) }) },
      { path: 'capabilities[id=*].requires', label: ([id]) => t('dialects.change.requires', { name: title(id) }) },
      { path: 'capabilities', render: c => (c.kind === 'added' ? t('dialects.change.capabilityChanged', { name: title(nameOf(c.after)) }) : t('dialects.change.capabilityRestored', { name: title(nameOf(c.before)) })) },
    ];
  }, [dialect, t]);
}

/** The labels each role resolved to, as chips: the one in use stands out among the candidates. */
function LabelMap({ dialect, resolved }: { dialect: Dialect; resolved: Record<string, string> }) {
  const { t } = useTranslation('telemetry');
  const roles = Object.entries(dialect.labels ?? {});
  if (roles.length === 0) return <p className="m-0 text-[13px] text-dim">{t('dialects.labels.none')}</p>;
  return (
    <div className="grid grid-cols-[minmax(84px,auto)_minmax(0,1fr)] items-center gap-x-4 gap-y-2 rounded-lg border border-line bg-bg/50 px-3 py-2.5">
      {roles.map(([role, r]) => {
        const options = [...new Set([...(r.candidates ?? []), ...(r.default ? [r.default] : [])])];
        const used = resolved[role];
        return (
          <div key={role} className="contents">
            <span className="text-[13px] text-muted">{roleName(t, role)}</span>
            <span className="flex min-w-0 flex-wrap items-center gap-1">
              {options.map(label => (
                <span key={label} className={cx('inline-flex h-6 items-center rounded-md px-2 font-mono text-xs motion-fast transition-colors',
                  label === used ? 'bg-accent-soft text-accent-text ring-1 ring-accent-fg/40' : 'bg-panel-2/60 text-dim')}>
                  {label}
                </span>
              ))}
              {options.length === 0 && <span className="text-xs text-dim">{t('dialects.labels.fromAny')}</span>}
              {used && !options.includes(used) && <span className="inline-flex h-6 items-center rounded-md bg-accent-soft px-2 font-mono text-xs text-accent-text ring-1 ring-accent-fg/40">{used}</span>}
              <span className="ml-auto"><Locked /></span>
            </span>
          </div>
        );
      })}
    </div>
  );
}

function SeriesList({ below, form, setForm, present, editable, issues }: {
  below: DialectSeries[]; form: DialectForm; setForm: (f: DialectForm) => void; present: Set<string> | null; editable: boolean; issues: CatalogIssue[];
}) {
  const { t } = useTranslation('telemetry');
  const [all, setAll] = useState(false);
  const [name, setName] = useState('');
  const [meaning, setMeaning] = useState('');
  const [refused, setRefused] = useState('');
  const rows = [...below.map(s => ({ s, added: false })), ...form.added.map(s => ({ s, added: true }))];
  const shown = all ? rows : rows.slice(0, 8);
  const taken = new Set(rows.map(r => r.s.name));
  const add = () => {
    const n = name.trim();
    const m = meaning.trim();
    if (!metricNamePattern.test(n)) return setRefused(t('dialects.series.badName'));
    if (taken.has(n)) return setRefused(t('dialects.series.taken'));
    if (!m) return setRefused(t('dialects.series.needMeaning'));
    setForm({ ...form, added: [...form.added, { name: n, meaning: m }] });
    setName(''); setMeaning(''); setRefused('');
  };
  return (
    <div className="flex flex-col gap-2">
      <ul className="m-0 flex list-none flex-col divide-y divide-panel-2 overflow-hidden rounded-lg border border-line p-0">
        {shown.map(({ s, added }, i) => {
          const actual = actualName(form.prefix, s.name);
          const error = added ? issueAt(issues, `series[${form.added.indexOf(s)}]`) : undefined;
          return (
            <li key={s.name} className={cx('group grid grid-cols-[auto_minmax(0,1fr)_auto] items-center gap-x-3 px-3 py-1.5 sm:grid-cols-[auto_minmax(0,1.1fr)_minmax(0,1fr)_auto]', added && 'bg-accent-soft/30', i >= 8 && 'ui-reveal')}>
              <DetectionDot state={present == null ? 'unknown' : present.has(actual) ? 'detected' : 'absent'} />
              <span className="min-w-0 truncate font-mono text-xs text-code-fg" title={actual}>
                {form.prefix && <span className="text-accent-text">{form.prefix}</span>}{s.name}
              </span>
              <span className="col-start-2 min-w-0 truncate text-xs text-muted sm:col-start-auto" title={seriesMeaning(t, s)}>{seriesMeaning(t, s)}{error && <span className="ml-2 text-bad">{error}</span>}</span>
              <span className="col-start-3 row-span-2 row-start-1 sm:col-start-auto sm:row-span-1 sm:row-start-auto">
                {added
                  ? <IconButton label={t('dialects.series.remove', { name: s.name })} tone="danger" disabled={!editable} onClick={() => setForm({ ...form, added: form.added.filter(x => x !== s) })}><X size={13} aria-hidden /></IconButton>
                  : <Locked />}
              </span>
            </li>
          );
        })}
      </ul>
      {rows.length > 8 && (
        <button type="button" onClick={() => setAll(!all)} className="motion-fast self-start rounded px-1 text-xs text-accent-fg transition-colors hover:text-accent-text">
          {all ? t('dialects.series.less') : t('dialects.series.more', { count: rows.length })}
        </button>
      )}
      {editable && (
        <div className="flex flex-col gap-1">
          <div className="flex flex-wrap items-center gap-2">
            <Input value={name} onChange={e => { setName(e.target.value); setRefused(''); }} onKeyDown={e => e.key === 'Enter' && add()}
              placeholder={t('dialects.series.namePlaceholder')} aria-label={t('dialects.series.name')} className="w-[min(260px,100%)] flex-1 font-mono text-xs" spellCheck={false} />
            <Input value={meaning} onChange={e => { setMeaning(e.target.value); setRefused(''); }} onKeyDown={e => e.key === 'Enter' && add()}
              placeholder={t('dialects.series.meaningPlaceholder')} aria-label={t('dialects.series.meaning')} className="w-[min(220px,100%)] flex-1" />
            <Button size="sm" onClick={add} disabled={!name.trim()}><Plus size={13} aria-hidden />{t('dialects.series.add')}</Button>
          </div>
          {refused && <p role="alert" className="ui-reveal m-0 text-xs text-bad">{refused}</p>}
        </div>
      )}
    </div>
  );
}

function RequiresEditor({ value, options, onChange, disabled }: { value: string[]; options: string[]; onChange: (v: string[]) => void; disabled: boolean }) {
  const { t } = useTranslation('telemetry');
  const rest = options.filter(o => !value.includes(o));
  return (
    <div className="flex flex-wrap items-center gap-1">
      {value.map(name => (
        <span key={name} className="chat-pop inline-flex h-6 items-center gap-0.5 rounded-md bg-panel-2 pl-2 pr-0.5 font-mono text-[11.5px] text-fg">
          {name}
          <button type="button" disabled={disabled} aria-label={t('dialects.requires.remove', { name })} onClick={() => onChange(value.filter(v => v !== name))}
            className="motion-fast grid size-5 place-items-center rounded text-dim transition-colors hover:bg-line-strong hover:text-fg disabled:pointer-events-none"><X size={11} aria-hidden /></button>
        </span>
      ))}
      {value.length === 0 && <span className="text-xs text-dim">{t('dialects.requires.none')}</span>}
      {!disabled && rest.length > 0 && (
        <Select value="" onValueChange={v => onChange([...value, v])}>
          <SelectTrigger aria-label={t('dialects.requires.add')} className="h-6 w-auto! gap-1 border-dashed px-2 text-xs text-muted"><Plus size={12} aria-hidden /><span>{t('dialects.requires.add')}</span></SelectTrigger>
          <SelectContent>{rest.map(o => <SelectItem key={o} value={o} className="font-mono text-xs">{o}</SelectItem>)}</SelectContent>
        </Select>
      )}
    </div>
  );
}

function CapabilityRow({ dialect, seriesNames, c, base, form, setForm, editable, issuePaths, issues, onTry, resolved }: {
  dialect: Dialect; seriesNames: string[]; c: Capability; base: Capability | undefined; form: DialectForm; setForm: (f: DialectForm) => void; editable: boolean;
  issuePaths: { query: string | null; requires: string | null }; issues: CatalogIssue[]; onTry: () => void; resolved: Record<string, string>;
}) {
  const { t } = useTranslation('telemetry');
  const [open, setOpen] = useState(false);
  const query = form.queries[c.id] ?? c.query;
  const requires = form.requires[c.id] ?? c.requires ?? [];
  const modified = base != null && (query !== base.query || JSON.stringify([...requires].sort()) !== JSON.stringify([...(base.requires ?? [])].sort()));
  const hints: PlaceholderHint[] = placeholders(dialect, c).map(p => ({
    token: p.token,
    hint: p.kind === 'filled' ? t(`dialects.ph.${p.token.slice(1)}`)
      : p.kind === 'role' ? t('dialects.ph.role', { role: roleName(t, p.token.slice(1)), label: resolved[p.token.slice(1)] || '—' })
      : p.kind === 'matchers' ? t('dialects.ph.matchers', { role: roleName(t, p.token.slice(1, -'_matchers'.length)) })
      : t('dialects.ph.var', { value: dialect.vars?.[p.token.slice(1)] ?? '' }),
  }));
  const queryError = issuePaths.query ? issueAt(issues, issuePaths.query) : undefined;
  const flagged = !!queryError || unknownTokens(query, hints.map(h => h.token)).length > 0 || !query.trim();
  const title = capabilityTitle(t, dialect.object, c);
  return (
    <li className={cx('rounded-lg border motion-fast transition-colors', open ? 'border-line-strong bg-panel-2/25' : 'border-line hover:border-line-strong')}>
      <button type="button" aria-expanded={open} onClick={() => setOpen(!open)} className="flex w-full items-center gap-2.5 px-3 py-2 text-left">
        <ChevronRight size={14} aria-hidden className={cx('shrink-0 text-dim motion-fast transition-transform', open && 'rotate-90')} />
        <span className="min-w-0 truncate text-[13px] font-medium text-fg">{title}</span>
        <span className="hidden min-w-0 truncate font-mono text-[11px] text-dim sm:inline">{c.id}</span>
        <span className="ml-auto flex shrink-0 items-center gap-1.5">
          {flagged && <span className="size-1.5 rounded-full bg-bad" aria-label={t('dialects.capability.problem')} />}
          {modified && <Badge tone="accent">{t('dialects.capability.modified')}</Badge>}
        </span>
      </button>
      <div className={cx('grid motion-base transition-[grid-template-rows]', open ? 'grid-rows-[1fr]' : 'grid-rows-[0fr]')}>
        <div className="min-h-0 overflow-hidden" inert={!open}>
          {(
            <div className="flex flex-col gap-3 px-3 pb-3 pt-0.5">
              <PromqlInput value={query} onChange={v => setForm({ ...form, queries: { ...form.queries, [c.id]: v } })} hints={hints}
                disabled={!editable} error={queryError} label={t('dialects.capability.query', { name: title })} />
              {c.use !== 'rca' && (
                <div className="flex flex-col gap-1.5">
                  <span className="text-xs text-dim">{t('dialects.requires.label')}</span>
                  <RequiresEditor value={requires} options={seriesNames} disabled={!editable}
                    onChange={v => setForm({ ...form, requires: { ...form.requires, [c.id]: v } })} />
                  {issuePaths.requires && issueAt(issues, issuePaths.requires) && <p className="m-0 text-xs text-bad">{issueAt(issues, issuePaths.requires)}</p>}
                </div>
              )}
              <div className="flex flex-wrap items-center gap-2">
                <Button size="sm" onClick={onTry}><FlaskConical size={13} aria-hidden />{t('dialects.try.thisOne')}</Button>
                {modified && editable && base && (
                  <Button size="sm" variant="ghost" onClick={() => setForm({ ...form, queries: { ...form.queries, [c.id]: base.query }, requires: { ...form.requires, [c.id]: base.requires ?? [] } })}>
                    <RotateCcw size={13} aria-hidden />{t('dialects.capability.reset')}
                  </Button>
                )}
              </div>
            </div>
          )}
        </div>
      </div>
    </li>
  );
}

function ProblemLine({ problem }: { problem: { code: string; message: string } }) {
  return <p role="alert" className="ui-reveal m-0 text-[13px] text-bad">{errorText(problem.code, { detail: problem.message }, problem.message)}</p>;
}

function TryResult({ result, unit }: { result: DialectTryResult; unit: string }) {
  const { t } = useTranslation('telemetry');
  const found = result.series.filter(s => s.present).length;
  const q = result.query;
  return (
    <div className="flex flex-col gap-3">
      <div className="flex flex-wrap items-center gap-x-3 gap-y-1.5 text-[13px]">
        <DetectionDot state={result.error ? 'failed' : result.detected ? 'detected' : 'absent'} />
        <span className="text-fg">{t('dialects.try.found', { found, total: result.series.length })}</span>
        {Object.keys(result.labels).length > 0 && (
          <span className="flex flex-wrap gap-1">
            {Object.entries(result.labels).map(([role, label]) => (
              <span key={role} className="rounded bg-panel-2 px-1.5 text-[11.5px] leading-5 text-muted">{roleName(t, role)} <span className="font-mono text-accent-text">{label}</span></span>
            ))}
          </span>
        )}
      </div>
      {result.error && <ProblemLine problem={result.error} />}
      {q && (
        <div className="flex flex-col gap-2.5">
          <div className="flex flex-col gap-1">
            <span className="text-xs text-dim">{t('dialects.try.executed')}</span>
            <pre className="m-0 max-h-40 overflow-auto whitespace-pre-wrap break-all rounded-lg border border-line bg-code-bg px-3 py-2 font-mono text-[12px] leading-5 text-code-fg">{q.executed || q.template}</pre>
          </div>
          {q.placeholders.length > 0 && (
            <div className="flex flex-wrap gap-1">
              {q.placeholders.map(p => (
                <span key={p.token} className="inline-flex max-w-full items-center gap-1 truncate rounded bg-panel-2 px-1.5 font-mono text-[11.5px] leading-5">
                  <span className="text-accent-text">{p.token}</span><span className="text-dim">→</span><span className="truncate text-code-fg">{p.value || '—'}</span>
                </span>
              ))}
            </div>
          )}
          {q.error ? <ProblemLine problem={q.error} /> : q.total === 0 ? (
            <p className="m-0 text-[13px] text-muted">{t('dialects.try.noSeries')}</p>
          ) : (
            <div className="overflow-hidden rounded-lg border border-line">
              <table className="w-full border-collapse text-[12.5px]">
                <tbody>
                  {q.series.map((s, i) => (
                    <tr key={i} className="border-b border-panel-2 last:border-0">
                      <td className="px-3 py-1.5"><Labels labels={s.labels} /></td>
                      <td className="whitespace-nowrap px-3 py-1.5 text-right font-mono tabular-nums text-fg">{s.value == null ? '—' : formatUnit(s.value, unit)}</td>
                    </tr>
                  ))}
                </tbody>
              </table>
              {q.total > q.series.length && <p className="m-0 border-t border-panel-2 px-3 py-1.5 text-xs text-dim">{t('dialects.try.more', { shown: q.series.length, total: q.total })}</p>}
            </div>
          )}
          {q.warnings.map((w, i) => <p key={i} className="m-0 text-xs text-warn">{w}</p>)}
        </div>
      )}
    </div>
  );
}

/** One dialect: where its metrics are found, which label names each object, and the queries its panels run. */
export function DialectEditor({ entry, coverage, onBack }: { entry: CatalogEntry<Dialect>; coverage: Coverage | undefined; onBack?: () => void }) {
  const { t } = useTranslation('telemetry');
  const dialect = entry.effective!;
  const below = entry.below_value ?? dialect;
  const canEdit = useCanEditCatalog(dialectDir);
  const canTry = useMe().data?.role !== 'viewer';
  const [form, setForm] = useState(() => initialForm(entry));
  const [tried, setTried] = useState<{ result: DialectTryResult; form: string } | null>(null);
  const fields = useFields(dialect);
  const saver = useEntrySave({ dir: dialectDir, fields, title: t('dialects.saveTitle', { name: dialect.display }) });
  // A save, a restore or a server file change brings a new version: the form starts over from it.
  useEffect(() => { setForm(initialForm(entry)); setTried(null); }, [entry.version, entry.key]); // eslint-disable-line react-hooks/exhaustive-deps

  const value = useMemo(() => uiLayer(entry, form), [entry, form]);
  const dirty = isDirty(entry, form);
  const live = useLiveIssues(entry.key, value, dirty && canEdit);
  const issues = saver.issues.length ? saver.issues : live;
  const probe = detection(coverage, dialect);

  const [tryCap, setTryCap] = useState('');
  const [trying, setTrying] = useState(false);
  const [tryError, setTryError] = useState('');
  const tryRef = useRef<HTMLDivElement>(null);
  const runTry = (capability = tryCap) => {
    setTrying(true); setTryError('');
    const snapshot = JSON.stringify(form);
    tryDialect(entry.key, value, capability).then(
      result => {
        setTried({ result, form: snapshot });
        requestAnimationFrame(() => tryRef.current?.scrollIntoView({ behavior: 'smooth', block: 'start' }));
      },
      (e: Error) => setTryError(e.message),
    ).finally(() => setTrying(false));
  };
  const tryCapability = (id: string) => {
    setTryCap(id);
    runTry(id);
  };
  // The probe of the last try stands for the series while the prefix and the added series are what was tried.
  const triedNow = tried && (() => { const f = JSON.parse(tried.form) as DialectForm; return f.prefix === form.prefix && JSON.stringify(f.added) === JSON.stringify(form.added); })();
  const present = triedNow ? new Set(tried!.result.series.filter(s => s.present).map(s => s.name)) : probe.state === 'detected' || probe.state === 'absent' ? probe.present : null;
  const resolved = triedNow ? tried!.result.labels : probe.labels;

  const prefixIssue = issueAt(issues, 'metric_prefix')
    ?? (!validPrefix(form.prefix) ? t('dialects.prefix.invalid') : !form.prefix && below.metric_prefix ? t('dialects.prefix.cannotClear', { prefix: below.metric_prefix }) : undefined);
  const caps = dialect.capabilities ?? [];
  const localBlocked = !!prefixIssue || caps.some(c => !(form.queries[c.id] ?? c.query).trim());
  const claimed = ['metric_prefix', 'series', ...caps.flatMap(c => [capabilityPath(entry, form, c.id, 'query'), capabilityPath(entry, form, c.id, 'requires')].filter((p): p is string => !!p))];
  const allSeries = [...below.series, ...form.added];
  const panels = caps.filter(c => c.use !== 'rca');
  const rca = caps.filter(c => c.use === 'rca');
  const tryUnit = caps.find(c => c.id === (tried?.result.query?.capability ?? tryCap))?.unit ?? 'number';

  // Taking every change back leaves nothing for the console's layer: that is a restore, not an empty save.
  const [restoring, setRestoring] = useState(false);
  const save = () => Object.keys(value).length === 1 && entry.layers.ui ? setRestoring(true) : saver.request({ key: entry.key, value, base_version: entry.version, before: dialect, after: afterValue(entry, form) });
  const row = (c: Capability) => (
    <CapabilityRow key={c.id} dialect={dialect} seriesNames={allSeries.map(s => s.name)} c={c} base={below.capabilities?.find(x => x.id === c.id)} form={form} setForm={setForm} editable={canEdit}
      issuePaths={{ query: capabilityPath(entry, form, c.id, 'query'), requires: capabilityPath(entry, form, c.id, 'requires') }}
      issues={issues} resolved={resolved} onTry={() => tryCapability(c.id)} />
  );

  return (
    <div className="flex min-h-full flex-col">
      <header className="flex flex-wrap items-center gap-x-2.5 gap-y-2 border-b border-panel-2 px-4 py-3.5 md:px-6">
        {onBack && <IconButton label={t('dialects.back')} onClick={onBack} className="-ml-1 min-[900px]:hidden"><ArrowLeft size={16} aria-hidden /></IconButton>}
        <h2 className="m-0 min-w-0 truncate text-base font-semibold">{dialect.display}</h2>
        <Badge tone="neutral">{t(`dialects.objects.${dialect.object}`)}</Badge>
        <Badge tone={detectionTone[probe.state]}>{t(`dialects.detection.${probe.state}`)}</Badge>
        <SourceBadge source={entry.source} />
        <span className="ml-auto">
          <EntryMenu dir={dialectDir} entry={entry} title={dialect.display} fields={fields}
            onTry={canTry ? () => { tryRef.current?.scrollIntoView({ behavior: 'smooth', block: 'center' }); } : undefined} />
        </span>
      </header>

      <div className="flex flex-1 flex-col gap-7 px-4 py-5 md:px-6">
        <Section title={t('dialects.prefix.label')}>
          <div className="flex flex-col gap-1.5">
            <div className="flex flex-wrap items-center gap-3">
              <Input value={form.prefix} onChange={e => setForm({ ...form, prefix: e.target.value.trim() })} disabled={!canEdit} spellCheck={false}
                aria-label={t('dialects.prefix.label')} aria-invalid={prefixIssue ? true : undefined} placeholder={t('dialects.prefix.placeholder')} className="w-48! font-mono text-xs" />
              {form.prefix && <span className="ui-reveal flex min-w-0 items-center gap-1.5 font-mono text-xs text-dim">
                <span className="truncate">{dialect.series[0]?.name}</span>
                <span aria-hidden>→</span>
                <span className="truncate text-code-fg"><span className="text-accent-text">{form.prefix}</span>{dialect.series[0]?.name}</span>
              </span>}
            </div>
            {prefixIssue && <p role="alert" className="ui-reveal m-0 text-xs text-bad">{prefixIssue}</p>}
          </div>
        </Section>

        <Section title={t('dialects.labels.title')}>
          <LabelMap dialect={dialect} resolved={resolved} />
        </Section>

        <Section title={t('dialects.series.title')} aside={present && <span className="text-xs tabular-nums text-dim">{t('dialects.series.present', { found: allSeries.filter(s => present.has(actualName(form.prefix, s.name))).length, total: allSeries.length })}</span>}>
          <SeriesList below={below.series} form={form} setForm={setForm} present={present} editable={canEdit} issues={issues} />
        </Section>

        {panels.length > 0 && (
          <Section title={t('dialects.capability.panels')}>
            <ul className="m-0 flex list-none flex-col gap-1.5 p-0">{panels.map(row)}</ul>
          </Section>
        )}
        {rca.length > 0 && (
          <Section title={t('dialects.capability.rca')}>
            <ul className="m-0 flex list-none flex-col gap-1.5 p-0">{rca.map(row)}</ul>
          </Section>
        )}

        {canTry && (
          <div ref={tryRef} className="scroll-mt-4">
            <TryPanel
              running={trying}
              onRun={() => runTry()}
              error={tryError}
              inputs={
                <Select value={tryCap || '-'} onValueChange={v => setTryCap(v === '-' ? '' : v)}>
                  <SelectTrigger aria-label={t('dialects.try.capability')} className="w-[min(320px,100%)]!"><SelectValue /></SelectTrigger>
                  <SelectContent>
                    <SelectItem value="-">{t('dialects.try.probeOnly')}</SelectItem>
                    {panels.length > 0 && <SelectGroup><SelectLabel>{t('dialects.capability.panels')}</SelectLabel>{panels.map(c => <SelectItem key={c.id} value={c.id}>{capabilityTitle(t, dialect.object, c)}</SelectItem>)}</SelectGroup>}
                    {rca.length > 0 && <SelectGroup><SelectLabel>{t('dialects.capability.rca')}</SelectLabel>{rca.map(c => <SelectItem key={c.id} value={c.id}>{capabilityTitle(t, dialect.object, c)}</SelectItem>)}</SelectGroup>}
                  </SelectContent>
                </Select>
              }
              result={tried ? <TryResult result={tried.result} unit={tryUnit} /> : undefined}
            />
          </div>
        )}
      </div>

      {canEdit && (
        <footer className={cx('sticky bottom-0 z-10 flex flex-col gap-2 border-t border-line bg-panel/95 px-4 py-3 backdrop-blur motion-base transition-[opacity,transform] md:px-6',
          dirty ? 'translate-y-0 opacity-100' : 'pointer-events-none translate-y-2 opacity-0')} aria-hidden={!dirty}>
          <IssueList issues={unclaimedIssues(issues, claimed)} />
          <div className="flex items-center justify-end gap-2">
            <Button onClick={() => { setForm(initialForm(entry)); saver.clearIssues(); }}>{t('dialects.discard')}</Button>
            <Button variant="primary" disabled={!dirty || localBlocked || saver.saving} onClick={save}>{saver.saving && <Spinner />}{t('dialects.save')}</Button>
          </div>
        </footer>
      )}
      {saver.dialog}
      <RestoreDialog open={restoring} onOpenChange={setRestoring} dir={dialectDir} entry={entry} fields={fields} />
    </div>
  );
}
