import { FlaskConical, Plus, X } from 'lucide-react';
import { useEffect, useMemo, useState } from 'react';
import { useTranslation } from 'react-i18next';
import { issueAt, unclaimedIssues, useCatalogEntry } from '../../lib/catalog';
import { formatNumber } from '../../lib/format';
import { Button, IconButton, Input, Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from '../../ui';
import { EntryMenu, IssueList, SourceBadge, useEntrySave, type FieldSpec } from '../../ui/catalog';
import { cx } from '../../ui/cx';
import { checkLayer, checksDir, validLevels, type Level, type RuleItem, type RuleLevelStep } from './api';
import { LevelBadge, levelTone, useRuleParamSentence, useRuleParamText } from './parts';

const none = '__none__';

interface Step {
  key: number;
  bound: string;
  level: Level;
}

/** Steps go from the strictest bound to the loosest; `dir` says whether a bound is a floor (min) or a ceiling (max). */
function toSteps(steps: RuleLevelStep[], next: () => number): Step[] {
  return steps.map(s => ({ key: next(), bound: String(s.min ?? s.max ?? ''), level: s.level }));
}

/** The level a value lands on, the same way the platform levels a report: the first step it passes, else "otherwise". */
function levelOf(value: number, steps: { bound: number; level: Level }[], ceiling: boolean, otherwise: Level | ''): Level | '' {
  for (const step of steps) if (ceiling ? value <= step.bound : value >= step.bound) return step.level;
  return otherwise;
}

/** The sentence of a threshold with a number field where its value goes: "负载 ≥ 核数 × [2.5]". */
function ParamSentence({ text, value, onChange, range, invalid, label }: {
  text: string; value: string; onChange: (v: string) => void; range: [number, number] | null; invalid: boolean; label: string;
}) {
  const [before, after = ''] = text.split('\u0000');
  return (
    <span className="inline-flex flex-wrap items-center gap-1.5 text-[13px] text-fg">
      {before && <span>{before.trim()}</span>}
      <Input
        aria-label={label} inputMode="decimal" value={value} aria-invalid={invalid || undefined}
        onChange={event => onChange(event.target.value)}
        className="h-7 w-20! px-2 text-right font-mono tabular-nums"
      />
      {after && <span>{after.trim()}</span>}
      {range && <span className="text-xs tabular-nums text-dim">{formatNumber(range[0])}–{formatNumber(range[1])}</span>}
    </span>
  );
}

/** The ladder as a band: each level's share of the axis, strictest at the right. */
function LadderBand({ steps, ceiling, otherwise }: { steps: { bound: number; level: Level }[]; ceiling: boolean; otherwise: Level | '' }) {
  const bounds = steps.map(s => s.bound).filter(Number.isFinite);
  if (bounds.length === 0) return null;
  const lo = Math.min(...bounds), hi = Math.max(...bounds);
  const span = hi - lo || Math.max(Math.abs(hi), 1);
  const min = lo - span * 0.35, max = hi + span * 0.35;
  const at = (v: number) => ((v - min) / (max - min)) * 100;
  // Segments left to right along the axis.
  const sorted = [...steps].sort((a, b) => a.bound - b.bound);
  const segments: { from: number; to: number; level: Level | '' }[] = [];
  if (ceiling) {
    let from = 0;
    for (const s of sorted) { segments.push({ from, to: at(s.bound), level: s.level }); from = at(s.bound); }
    segments.push({ from, to: 100, level: otherwise });
  } else {
    segments.push({ from: 0, to: at(sorted[0].bound), level: otherwise });
    sorted.forEach((s, i) => segments.push({ from: at(s.bound), to: i + 1 < sorted.length ? at(sorted[i + 1].bound) : 100, level: s.level }));
  }
  const fill: Record<string, string> = { bad: 'bg-bad/70', warn: 'bg-warn/70', info: 'bg-info/60', neutral: 'bg-dim/40', ok: 'bg-ok/60', accent: 'bg-accent/60' };
  return (
    <div aria-hidden className="relative h-2 w-full overflow-hidden rounded-full bg-panel-2">
      {segments.map((seg, i) => (
        <span key={i} className={cx('motion-base absolute inset-y-0 transition-[left,width]', seg.level ? fill[levelTone[seg.level]] : 'bg-transparent')}
          style={{ left: `${seg.from}%`, width: `${Math.max(seg.to - seg.from, 0)}%` }} />
      ))}
    </div>
  );
}

/**
 * Tuning a check in place: its reporting thresholds, its level or level ladder, a try-it, and the
 * catalog's source badge, history and restore. Saves go into the console's layer of the catalog.
 */
export function RuleTuning({ rule, title, canEdit }: { rule: RuleItem; title: string; canEdit: boolean }) {
  const { t } = useTranslation('security');
  const paramText = useRuleParamText();
  const entry = useCatalogEntry(checksDir, rule.id);
  const paramSentence = useRuleParamSentence();
  const sentence = (name: string) => paramSentence(rule.id, rule.category, name);

  const ladder = rule.levels;
  const ceiling = !!ladder?.steps.some(s => s.max !== undefined);
  const [seq] = useState(() => ({ n: 0 }));
  const next = () => seq.n++;
  const [params, setParams] = useState<Record<string, string>>({});
  const [steps, setSteps] = useState<Step[]>([]);
  const [otherwise, setOtherwise] = useState<Level | ''>('');
  const [level, setLevel] = useState<Level>(rule.level);
  const [probe, setProbe] = useState('');
  const reset = () => {
    setParams(Object.fromEntries(rule.params.map(p => [p.name, String(p.value)])));
    setSteps(ladder ? toSteps(ladder.steps, next) : []);
    setOtherwise(ladder?.otherwise ?? '');
    setLevel(rule.level);
  };
  // The form follows the check whenever the saved values change (a save, a restore, a rollback).
  // eslint-disable-next-line react-hooks/exhaustive-deps
  useEffect(reset, [rule.version, rule.catalog_source, JSON.stringify(rule.params), JSON.stringify(rule.levels), rule.level]);

  const levelName = (l: string) => (l ? t(`level.${l}`) : t('tuning.notReported'));
  const fields: FieldSpec[] = useMemo(() => [
    { path: 'id', hidden: true },
    { path: 'enabled', label: t('tuning.enabled'), format: v => t(v === false ? 'tuning.off' : 'tuning.on') },
    { path: 'level', label: t('tuning.level'), format: v => levelName(String(v)) },
    { path: 'params.*', label: () => t('tuning.threshold'), format: (v, [name]) => paramText(rule.id, rule.category, name, Number(typeof v === 'object' && v ? (v as { value: number }).value : v)) },
    { path: 'levels.otherwise', label: t('tuning.otherwise'), format: v => levelName(String(v ?? '')) },
    {
      path: 'levels', label: t('tuning.ladder'),
      format: v => {
        const list = Array.isArray(v) ? v : (v as { steps?: RuleLevelStep[] })?.steps ?? [];
        return (list as RuleLevelStep[]).map(s => `${s.max !== undefined ? '≤' : '≥'} ${formatNumber(s.min ?? s.max ?? 0)} ${levelName(s.level)}`).join(t('tuning.separator')) || t('tuning.none');
      },
    },
  // eslint-disable-next-line react-hooks/exhaustive-deps
  ], [t, rule.id, rule.category, paramText]);
  const saver = useEntrySave({ dir: checksDir, fields });

  const numeric = (v: string) => v.trim() !== '' && Number.isFinite(Number(v));
  const paramValues = Object.fromEntries(rule.params.map(p => [p.name, numeric(params[p.name] ?? '') ? Number(params[p.name]) : p.value]));
  const stepValues = steps.filter(s => numeric(s.bound)).map(s => ({ bound: Number(s.bound), level: s.level }));
  const bad = {
    params: rule.params.filter(p => !numeric(params[p.name] ?? '') || (p.range && (Number(params[p.name]) < p.range[0] || Number(params[p.name]) > p.range[1]))).map(p => p.name),
    steps: steps.filter(s => !numeric(s.bound)).map(s => s.key),
  };
  const levelsValue = ladder ? { steps: stepValues.map(s => (ceiling ? { max: s.bound, level: s.level } : { min: s.bound, level: s.level })), otherwise } : undefined;
  const dirty = rule.params.some(p => paramValues[p.name] !== p.value)
    || (ladder && JSON.stringify(levelsValue) !== JSON.stringify({ steps: ladder.steps.map(s => (ceiling ? { max: s.max, level: s.level } : { min: s.min, level: s.level })), otherwise: ladder.otherwise }))
    || (rule.level_editable && level !== rule.level);

  const current = { enabled: rule.enabled, level: rule.level, params: Object.fromEntries(rule.params.map(p => [p.name, p.value])), levels: ladder ? { steps: ladder.steps, otherwise: ladder.otherwise } : undefined };
  const after = { ...current, level: rule.level_editable ? level : rule.level, params: paramValues, levels: levelsValue };
  const save = () => {
    const layer = checkLayer(rule, { params: paramValues, ...(ladder ? { levels: levelsValue } : {}), ...(rule.level_editable ? { level } : {}) });
    saver.request({ key: rule.id, value: layer ?? { id: rule.id }, base_version: rule.version, before: current, after });
  };

  const probeValue = numeric(probe) ? Number(probe) : null;
  const gate = rule.params.find(p => p.attr && ladder && p.attr === ladder.attr);
  const gated = gate && probeValue !== null && (gate.name.endsWith('_max') ? probeValue > paramValues[gate.name] : probeValue < paramValues[gate.name]);
  const probed = probeValue === null ? null : gated ? '' : ladder ? levelOf(probeValue, stepValues, ceiling, otherwise) : rule.level;

  const claimed = [...rule.params.map(p => `params.${p.name}`), 'levels', 'level'];
  if (rule.params.length === 0 && !ladder && !rule.level_editable) return null;
  const readOnly = !canEdit;

  return (
    <section className="flex flex-col gap-3 rounded-xl border border-line bg-panel px-4 py-3" aria-label={t('tuning.title')} onClick={event => event.stopPropagation()}>
      <div className="flex items-center gap-2">
        <span className="text-xs font-semibold text-muted">{t('tuning.title')}</span>
        <SourceBadge source={rule.catalog_source} />
        <span className="ml-auto">{entry.data && <EntryMenu dir={checksDir} entry={entry.data} title={title} fields={fields} />}</span>
      </div>

      {rule.params.map(p => (
        <div key={p.name} className="flex flex-col gap-1">
          <ParamSentence
            text={sentence(p.name)} value={params[p.name] ?? ''} range={p.range} label={t('tuning.threshold')}
            invalid={bad.params.includes(p.name) || !!issueAt(saver.issues, `params.${p.name}`)}
            onChange={v => { setParams({ ...params, [p.name]: v }); saver.clearIssues(); }}
          />
          {issueAt(saver.issues, `params.${p.name}`) && <p className="ui-reveal m-0 text-xs text-bad">{issueAt(saver.issues, `params.${p.name}`)}</p>}
        </div>
      ))}

      {rule.level_editable && (
        <div className="flex items-center gap-2 text-[13px]">
          <span className="shrink-0 whitespace-nowrap text-muted">{t('tuning.level')}</span>
          <Select value={level} onValueChange={v => setLevel(v as Level)} disabled={readOnly}>
            <SelectTrigger className="h-7 w-28!" aria-label={t('tuning.level')}><SelectValue /></SelectTrigger>
            <SelectContent>{validLevels.map(l => <SelectItem key={l} value={l}>{t(`level.${l}`)}</SelectItem>)}</SelectContent>
          </Select>
        </div>
      )}

      {ladder && (
        <div className="flex flex-col gap-2">
          <span className="text-[13px] text-muted">{t('tuning.ladder')}</span>
          <LadderBand steps={stepValues} ceiling={ceiling} otherwise={otherwise} />
          <ol className="m-0 flex list-none flex-col gap-1.5 p-0">
            {steps.map(step => (
              <li key={step.key} className="ui-reveal flex items-center gap-2 text-[13px]">
                <span className="w-4 text-center text-dim">{ceiling ? '≤' : '≥'}</span>
                <Input aria-label={t('tuning.bound')} inputMode="decimal" value={step.bound} disabled={readOnly}
                  aria-invalid={bad.steps.includes(step.key) || undefined}
                  onChange={event => { setSteps(steps.map(s => (s.key === step.key ? { ...s, bound: event.target.value } : s))); saver.clearIssues(); }}
                  className="h-7 w-20! px-2 text-right font-mono tabular-nums" />
                <span aria-hidden className="text-dim">→</span>
                <Select value={step.level} onValueChange={v => setSteps(steps.map(s => (s.key === step.key ? { ...s, level: v as Level } : s)))} disabled={readOnly}>
                  <SelectTrigger className="h-7 w-28!" aria-label={t('tuning.level')}><SelectValue /></SelectTrigger>
                  <SelectContent>{validLevels.map(l => <SelectItem key={l} value={l}>{t(`level.${l}`)}</SelectItem>)}</SelectContent>
                </Select>
                {!readOnly && steps.length > 1 && (
                  <IconButton label={t('tuning.removeStep')} onClick={() => setSteps(steps.filter(s => s.key !== step.key))}><X size={14} aria-hidden /></IconButton>
                )}
              </li>
            ))}
          </ol>
          <div className="flex flex-wrap items-center gap-3 text-[13px]">
            {!readOnly && steps.length < 4 && (
              <Button size="sm" variant="ghost" onClick={() => setSteps([...steps, { key: next(), bound: '', level: 'low' }])}><Plus size={13} aria-hidden />{t('tuning.addStep')}</Button>
            )}
            <span className="inline-flex items-center gap-2">
              <span className="shrink-0 whitespace-nowrap text-muted">{t('tuning.otherwise')}</span>
              <Select value={otherwise || none} onValueChange={v => setOtherwise(v === none ? '' : (v as Level))} disabled={readOnly}>
                <SelectTrigger className="h-7 w-28!" aria-label={t('tuning.otherwise')}><SelectValue /></SelectTrigger>
                <SelectContent>
                  <SelectItem value={none}>{t('tuning.notReported')}</SelectItem>
                  {validLevels.map(l => <SelectItem key={l} value={l}>{t(`level.${l}`)}</SelectItem>)}
                </SelectContent>
              </Select>
            </span>
          </div>
          {issueAt(saver.issues, 'levels') && <p className="ui-reveal m-0 text-xs text-bad">{issueAt(saver.issues, 'levels')}</p>}
        </div>
      )}

      {(ladder || gate) && (
        <div className="flex flex-wrap items-center gap-2 rounded-lg bg-bg/60 px-3 py-2 text-[13px]">
          <FlaskConical size={14} aria-hidden className="text-accent-fg" />
          <span className="shrink-0 whitespace-nowrap text-muted">{t('tuning.try')}</span>
          <Input aria-label={t('tuning.tryValue')} inputMode="decimal" value={probe} placeholder={t('tuning.tryValue')} onChange={event => setProbe(event.target.value)}
            className="h-7 w-24! px-2 text-right font-mono tabular-nums" />
          {probed !== null && (
            <span className="ui-reveal inline-flex items-center gap-1.5">
              <span aria-hidden className="text-dim">→</span>
              {probed ? <LevelBadge level={probed} /> : <span className="text-dim">{t(gated ? 'tuning.belowGate' : 'tuning.notReported')}</span>}
            </span>
          )}
        </div>
      )}

      <IssueList issues={unclaimedIssues(saver.issues, claimed)} />
      {!readOnly && (
        <div className={cx('flex items-center justify-end gap-2 motion-fast transition-opacity', dirty ? 'opacity-100' : 'pointer-events-none opacity-0')} aria-hidden={!dirty}>
          <Button size="sm" variant="ghost" onClick={reset}>{t('tuning.discard')}</Button>
          <Button size="sm" variant="primary" disabled={!dirty || bad.params.length > 0 || bad.steps.length > 0 || saver.saving} onClick={save}>{t('tuning.save')}</Button>
        </div>
      )}
      {saver.dialog}
    </section>
  );
}

